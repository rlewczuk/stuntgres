package core

import (
	"slices"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/logical"
	"stuntgres/internal/engine/remote"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/sqltype"
	"stuntgres/internal/util"
)

// publishRun is the run of one publishTransaction call for a transaction with
// private rows or a catalog journal: its inputs and queued effects, the rows and
// journal it publishes (recaptured when a GIN pending-list cleanup replaced
// them), whether its foreign transactions are settled and the Postgres FDW
// cleanup of the install. It lives in one publishTransaction call.
type publishRun struct {
	e               *Engine
	op              *session.Operation
	ref             ids.TxRef
	writes          map[ids.ObjectAddress][]storage.RowVersion
	deletes         map[ids.ObjectAddress]*visibility.PrivateDeletes
	c               *session.Journal
	authority       *session.CatalogAuthority
	phase           *session.TwoPhasePublish
	scope           *StatementScope
	materialize     bool
	actions         []session.NotificationAction
	events          []session.Notification
	changes         []logical.Change
	remoteSettled   bool
	postgresCleanup []remote.PostgresCleanup
	input           sqltype.InputEnvironment
	output          sqltype.OutputEnvironment
	sourceCatalog   *session.Journal
	ginRevision     uint64
	ginInsert       *RestoreInsertCapture
	publishAttempt
}

// publishAttempt is what one attempt of the publish retry loop captures under
// Engine.Mu and prepares without it: the roots its fences compare, the prepared
// row publications, the next catalog, storage and index roots. Every attempt
// starts from a zero publishAttempt.
type publishAttempt struct {
	notifications        *notificationPublish
	nextCatalog          *catalog.State
	prepared             []index.RowPublish
	mergedRoles          bool
	currentRoles         *access.RoleRecord
	current              *catalog.State
	frontier             ids.CommitSeq
	indexStores          map[ids.ObjectAddress]*storage.Relation
	indexPredecessors    map[ids.ObjectAddress]*storage.IndexRoot
	nextSequences        map[ids.ObjectAddress]*storage.SequenceGenerator
	nextStorage          map[ids.ObjectAddress]*storage.Relation
	materializedTokens   map[ids.ObjectAddress]*storage.MaterializedLineage
	disclosure           AuthorizationView
	materializedVersions map[ids.ObjectAddress][]storage.RowVersion
	indexCatalog         *catalog.State
	indexRoots           map[ids.ObjectAddress]*storage.IndexRoot
}

// publishVerdict is how one phase of a publish attempt ends.
type publishVerdict uint8

const (
	publishProceed       publishVerdict = iota // run the next phase of this attempt
	publishRetry                               // a fence failed: start a new attempt
	publishSettleForeign                       // commit the foreign transactions without the lock, then take the fence again
	publishDone                                // the publish is finished: return its error (nil when installed)
)

// beginAttempt starts one attempt of the publish retry loop: it recaptures the
// private rows and journal when a GIN pending-list cleanup replaced them since
// the last capture, then prepares the queued notifications and the private
// catalog of the attempt. Engine.Mu is not held on entry or on return.
func (r *publishRun) beginAttempt() error {
	var err error
	recaptured := false
	r.e.Mu.Lock()
	revision := publishGinRevision(r.ref, r.phase)
	if revision != r.ginRevision {
		if r.phase != nil && !r.phase.Preparing {
			r.writes, r.deletes, r.sourceCatalog = r.phase.Entry.Writes, r.phase.Entry.Deletes, r.phase.Entry.Catalog
		} else {
			owner := session.TxOwnerOf(r.ref)
			r.writes, r.deletes, r.sourceCatalog = owner.Writes, owner.Deletes, owner.Catalog
		}
		r.ginRevision = revision
		recaptured = true
	}
	r.e.Mu.Unlock()
	if recaptured && r.phase == nil {
		r.writes, r.deletes, r.sourceCatalog, err = r.e.prepareTemporaryCommit(r.op, r.ref, r.writes, r.deletes, r.sourceCatalog, r.scope)
		if err != nil {
			return err
		}
	}
	r.c = r.sourceCatalog
	r.notifications = r.e.prepareNotificationPublish(r.op.Session, r.actions, r.events)
	if r.c != nil {
		r.nextCatalog, err = r.e.preparePrivateCatalog(r.op.Context(), r.c, r.ref.Epoch())
		if err != nil {
			return err
		}
	}
	r.prepared = make([]index.RowPublish, 0, len(r.writes)+len(r.deletes))
	return nil
}

// captureLocked takes the capture of the attempt: it rechecks the GIN revision
// and the catalog epoch, rebases the journal's roles onto the published role
// graph, runs the catalog preflights and records the roots the fences compare,
// the row publications and the authorization view of the attempt. It returns
// publishRetry when the GIN revision or the journal's base catalog changed
// since beginAttempt. It neither takes nor releases Engine.Mu.
func (r *publishRun) captureLocked() (publishVerdict, error) {
	var err error
	if publishGinRevision(r.ref, r.phase) != r.ginRevision {
		return publishRetry, nil
	}
	if r.scope != nil {
		if err := r.scope.validateSepgsqlObservations(r.e.Catalog.State); err != nil {
			return publishDone, err
		}
	}
	if r.ref.Epoch() != r.e.Catalog.State.Epoch() {
		return publishDone, ids.ErrCatalogReplaced
	}
	r.c, err = r.e.publishRolesLocked(r.op.Context(), r.c)
	if err != nil {
		return publishDone, err
	}
	if r.c != nil &&
		!index.RoutineSourcesMatch(index.JournalIndexesOrZero(r.c).Candidates, r.e.Catalog.Current(), r.e.Storage.IndexRoots, r.e.Storage.Relations) {
		return publishDone, catalog.Conflict{}
	}
	r.mergedRoles = r.c != nil && r.sourceCatalog != nil && r.c.Roles != r.sourceCatalog.Roles
	r.currentRoles = r.e.RoleStore.Published
	r.current, r.frontier = r.e.Catalog.State, r.e.Visibility.CommitSeq()
	if len(r.e.Storage.IndexRoots) != 0 || r.c != nil {
		captureCatalog := r.current
		if r.nextCatalog != nil {
			captureCatalog = r.nextCatalog
		}
		r.indexStores = index.CaptureIndexStores(r.e.Storage.Relations, captureCatalog)
	}
	r.indexPredecessors = r.e.Storage.IndexRoots
	if r.c != nil {
		if r.c.CachedBase != r.current {
			return publishRetry, nil
		}
		if err = r.e.CatalogPreflightLocked(r.c); err != nil {
			return publishDone, err
		}
		if r.materialize {
			if err = r.e.catalogVisibilityPreflightLocked(r.c); err != nil {
				return publishDone, err
			}
			for address, shape := range r.c.Storage {
				if shape.MaterializedContinuous && shape.Original != nil {
					if r.materializedTokens == nil {
						r.materializedTokens = make(map[ids.ObjectAddress]*storage.MaterializedLineage)
					}
					token := shape.Original.MaterializedLineage
					if token == nil {
						token = &storage.MaterializedLineage{}
					}
					r.materializedTokens[address] = token
				}
			}
			r.nextSequences = make(map[ids.ObjectAddress]*storage.SequenceGenerator, len(r.e.Storage.Sequences)+len(r.c.Generators))
			for a, g := range r.e.Storage.Sequences {
				r.nextSequences[a] = g
			}
			r.nextStorage = make(map[ids.ObjectAddress]*storage.Relation, len(r.e.Storage.Relations))
			for a, store := range r.e.Storage.Relations {
				r.nextStorage[a] = store
			}
		}
	}
	capture := func(a ids.ObjectAddress, rows []storage.RowVersion, deletion *visibility.PrivateDeletes) error {
		original := r.e.Storage.Relations[a]
		store := r.e.PrivateStorageLocked(r.c, a)
		originalRelation, live := r.e.Catalog.State.Relation(a)
		relation := originalRelation
		if r.c != nil {
			relation, live = r.nextCatalog.Relation(a)
		}
		if store == nil || !live || a.SubID != 0 {
			return ids.ErrCatalogReplaced
		}
		r.prepared = append(
			r.prepared,
			index.RowPublish{
				Address:          a,
				Store:            store,
				Original:         original,
				OriginalRelation: originalRelation,
				Relation:         relation,
				Root:             store.Versions,
				Writes:           rows,
				Ends:             store.Ends,
				Retained:         store.Retained,
				Headers:          store.Headers,
				FullXID:          r.e.Visibility.FullXIDLocked(r.ref),
				Deletion:         deletion,
				Generation:       store.Generation,
				SingleSlot:       -1,
			},
		)
		return nil
	}
	for a, rows := range r.writes {
		if err = capture(a, rows, r.deletes[a]); err != nil {
			break
		}
	}
	if err == nil {
		for a, deletion := range r.deletes {
			if _, written := r.writes[a]; written {
				continue
			}
			if err = capture(a, nil, deletion); err != nil {
				break
			}
		}
	}
	if err == nil {
		r.disclosure, err = r.e.AuthorizationLocked(r.op)
		if r.nextCatalog != nil {
			r.disclosure.Catalog = r.e.Catalog.Read(r.nextCatalog)
			r.disclosure.Recapture(r.disclosure.Catalog)
			if r.c != nil && r.c.Roles != nil {
				r.disclosure.RoleRecord = r.c.Roles
				r.disclosure.Recapture(r.disclosure.Catalog)
			}
		}
	}
	if err != nil {
		return publishDone, err
	}
	return publishProceed, nil
}

// preparePublish does the fallible work of the attempt without the lock: it
// readmits the prepared programs under the captured authorization view and
// prepares the row publications, the next storage, sequence and catalog roots
// and the index roots. Engine.Mu is not held on entry or on return.
func (r *publishRun) preparePublish() error {
	if r.scope != nil {
		// This publication attempt captured a new coherent authority.
		// Preserve each actually consumed original actor/recipe, including
		// folded calls and RI-local domain calls whose exec.Context ended.
		if err := r.scope.readmitPreparedPrograms(r.disclosure); err != nil {
			return err
		}
	}
	if r.c != nil {
		for a, shape := range r.c.Storage {
			if r.materialize {
				r.nextStorage[a] = shape.Replacement
			}
		}
		for a, d := range r.c.Descriptors {
			if d == nil && r.materialize {
				delete(r.nextSequences, a)
				delete(r.nextStorage, a)
			}
			if a.ClassID == ids.NamespaceClassID && r.current.Get(a) != d {
				detached := *r.nextCatalog
				r.nextCatalog = &detached
			}
		}
		if r.materialize {
			for a, g := range r.c.Generators {
				if r.nextCatalog.Get(a) != nil {
					r.nextSequences[a] = g
				}
			}
		}
		for a, d := range r.c.Descriptors {
			if a.ClassID == ids.NamespaceClassID && r.current.Get(a) != d {
				if err := r.nextCatalog.AdvanceNamespaceGeneration(); err != nil {
					return err
				}
				break
			}
		}
	}
	for i := range r.prepared {
		if err := index.PrepareRowPublish(&r.prepared[i], r.e.Catalog.Domain, r.ref, r.materialize); err != nil {
			return err
		}
	}
	// Refresh journals and savepoints may retain these private metadata
	// vectors. Birth normalization needs its own vector, not new payloads.
	if r.materialize && r.c != nil {
		for address, shape := range r.c.Storage {
			if !shape.Rewritten || shape.Relation.RelationKind != catalog.MaterializedViewRelation {
				continue
			}
			rows := shape.Replacement.Versions
			preparedRows := false
			for i := range r.prepared {
				p := &r.prepared[i]
				if p.Store != shape.Replacement {
					continue
				}
				rows, preparedRows = p.Next, true
				if len(p.Root) != 0 && len(rows) != 0 && &p.Root[0] == &rows[0] {
					rows = slices.Clone(rows)
					p.Next = rows
				}
				break
			}
			if !preparedRows {
				rows = slices.Clone(rows)
			}
			if len(rows) == 0 {
				continue
			}
			if r.materializedVersions == nil {
				r.materializedVersions = make(map[ids.ObjectAddress][]storage.RowVersion)
			}
			r.materializedVersions[address] = rows
		}
	}
	r.indexCatalog = r.nextCatalog
	if r.indexCatalog == nil {
		r.indexCatalog = r.current
	}
	if len(r.indexPredecessors) != 0 || r.c != nil {
		buildStores := r.indexStores
		var rebuildIndexes map[ids.ObjectAddress]bool
		if r.c != nil && len(r.c.Storage) > 0 {
			buildStores = make(map[ids.ObjectAddress]*storage.Relation, len(r.indexStores))
			for a, store := range r.indexStores {
				buildStores[a] = store
			}
			rebuildIndexes = make(map[ids.ObjectAddress]bool, len(r.c.Storage))
			for a, shape := range r.c.Storage {
				buildStores[a] = shape.Replacement
				rebuildIndexes[a] = true
			}
		}
		var indexErr error
		var rebuildIntents map[ids.ObjectAddress]*catalog.Relation
		var indexCandidates map[ids.ObjectAddress]index.RootCandidate
		if r.c != nil {
			rebuildIntents = index.JournalIndexesOrZero(r.c).Rebuilds
			indexCandidates = index.JournalIndexesOrZero(r.c).Candidates
		}
		var runtimeOwners map[ids.ObjectAddress]authorization.PrincipalRef
		if r.c != nil {
			for address, shape := range r.c.Storage {
				if shape.MaterializedConcurrent {
					if runtimeOwners == nil {
						runtimeOwners = make(map[ids.ObjectAddress]authorization.PrincipalRef)
					}
					runtimeOwners[address] = shape.Relation.Owner
				}
			}
		}
		ctx := r.op.Context()
		if r.scope != nil {
			ctx = r.scope.ActivateRuntime(r.scope.executionContext())
		} else {
			ctx = util.ActivateExecutionPause(ctx)
		}
		r.indexRoots, indexErr = r.e.prepareIndexRoots(
			&exec.Context{
				EvalStatement: exec.EvalStatement{Context: ctx, Host: HostOf(r.scope), Input: r.input, Output: r.output},
				EvalFrame:     exec.EvalFrame{Scope: 1, Frame: 1},
			},
			r.current,
			r.indexCatalog,
			buildStores,
			r.indexPredecessors,
			rebuildIndexes,
			rebuildIntents,
			r.prepared,
			r.materialize,
			r.output,
			&r.disclosure,
			runtimeOwners,
			indexCandidates,
			index.ProgressBinding{},
		)
		if indexErr != nil {
			return indexErr
		}
		for _, root := range r.indexRoots {
			if root != nil && root.Gin != nil {
				if err := util.ExecutionCheckpoint(ctx, "gin.publication.prepared"); err != nil {
					return err
				}
				break
			}
		}
	}
	return nil
}
