package core

import (
	"errors"
	"maps"
	"slices"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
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
	enumTempLocks   map[ids.ObjectAddress]*lock.RelationContribution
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
	enumTempBase         *catalog.State
	enumTempFrontier     ids.CommitSeq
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
			r.writes, r.deletes, r.sourceCatalog = owner.Writes, owner.Deletes, owner.Journal()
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
	if r.phase != nil && !r.phase.Preparing && hasPreparedEnumTransport(r.c) {
		if err = r.prepareEnumTempTransport(); err != nil {
			return err
		}
	} else if r.c != nil {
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
	if r.enumTempBase != nil && (r.e.Catalog.State != r.enumTempBase || r.e.Visibility.CommitSeq() != r.enumTempFrontier) {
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
				if shape.MaterializedContinuous && shape.Shape.Original != nil {
					if r.materializedTokens == nil {
						r.materializedTokens = make(map[ids.ObjectAddress]*storage.MaterializedLineage)
					}
					token := shape.Shape.Original.MaterializedLineage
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
				r.nextStorage[a] = shape.Shape.Replacement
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
			if !shape.Shape.Rewritten || shape.Relation.RelationKind != catalog.MaterializedViewRelation {
				continue
			}
			rows := shape.Shape.Replacement.Versions
			preparedRows := false
			for i := range r.prepared {
				p := &r.prepared[i]
				if p.Store != shape.Shape.Replacement {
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
				buildStores[a] = shape.Shape.Replacement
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

// publishAtFence takes Engine.Mu and the session's Mu, rechecks the fences of
// the attempt and installs it (fenceLocked). When foreign transactions must
// commit first, it commits them without the locks and takes the fence again.
// It returns publishRetry when a fence failed and a new attempt must start;
// otherwise publishDone with the error of the publish. Engine.Mu is not held
// on entry or on return.
func (r *publishRun) publishAtFence() (publishVerdict, error) {
	for {
		sess := r.op.Session
		r.e.Mu.Lock()
		if r.scope != nil {
			if err := r.scope.validateSepgsqlObservations(r.e.Catalog.State); err != nil {
				r.e.Mu.Unlock()
				return publishDone, err
			}
		}
		if r.scope != nil {
			if err := r.scope.validateInheritanceRelationshipsLocked(r.e); err != nil {
				r.e.Mu.Unlock()
				return publishDone, err
			}
		}
		sess.Mu.Lock()
		verdict, err := r.fenceLocked(sess)
		sess.Mu.Unlock()
		r.e.Mu.Unlock()
		if err != nil {
			return publishDone, err
		}
		switch verdict {
		case publishRetry:
			if r.remoteSettled {
				return publishDone, catalog.Conflict{}
			}
			return publishRetry, nil
		case publishSettleForeign:
			if r.scope != nil {
				if err := r.scope.finishForeignStatements(nil); err != nil {
					return publishDone, err
				}
			}
			if err := commitForeign(session.TxOwnerOf(r.ref), r.op.Context(), r.ref); err != nil {
				return publishDone, err
			}
			r.remoteSettled = true
			continue
		}
		if r.scope != nil && len(r.postgresCleanup) != 0 {
			r.scope.ReleaseReplacementRead()
		}
		return publishDone, closePostgresCleanup(r.postgresCleanup)
	}
}

// fenceLocked rechecks every fence of the attempt and, when they all hold,
// prepares what the install needs under the lock and installs the attempt: as
// a two-phase entry for PREPARE TRANSACTION, otherwise through installLocked.
// It returns publishRetry when something the attempt captured changed, and
// publishSettleForeign when foreign transactions must commit before the
// install. It runs under Engine.Mu and the session's Mu and releases neither.
func (r *publishRun) fenceLocked(sess *session.Session) (publishVerdict, error) {
	err := PublishOperationLocked(r.e, r.op)
	if err == nil && r.ref.Epoch() != r.e.Catalog.State.Epoch() {
		err = ids.ErrCatalogReplaced
	}
	if err == nil &&
		publishGinRevision(r.ref, r.phase) == r.ginRevision &&
		r.c != nil &&
		!index.RoutineSourcesMatch(index.JournalIndexesOrZero(r.c).Candidates, r.e.Catalog.Current(), r.e.Storage.IndexRoots, r.e.Storage.Relations) {
		err = catalog.Conflict{}
	}
	if err == nil && r.e.Visibility.CommitSeq() == ids.CommitSeq(^uint64(0)) {
		err = errors.New("stuntgres: commit sequence exhausted")
	}
	changed := publishGinRevision(r.ref, r.phase) != r.ginRevision ||
		r.e.RoleStore.Published != r.currentRoles ||
		!r.e.Cluster.notificationPublishUnchangedLocked(r.notifications) ||
		r.e.Catalog.State != r.current ||
		r.c != nil && r.e.Visibility.CommitSeq() != r.frontier ||
		!index.StoresUnchanged(r.e.Storage.Relations, r.indexStores, r.current, r.indexCatalog, r.indexRoots, r.indexPredecessors)
	if err == nil {
		for _, p := range r.prepared {
			if r.e.Storage.Relations[p.Address] != p.Original ||
				p.Store.Generation != p.Generation ||
				p.Store.Ends != p.Ends ||
				p.Store.Retained != p.Retained ||
				p.Store.Headers != p.Headers ||
				!storage.SameVersionRoot(p.Store.Versions, p.Root) {
				changed = true
				break
			}
			current, ok := r.e.Catalog.State.Relation(p.Address)
			if p.OriginalRelation == nil {
				if r.e.Catalog.State.Get(p.Address) != nil {
					err = ids.ErrCatalogReplaced
					break
				}
			} else if !ok || !index.SameRelationRowShape(p.OriginalRelation, current) {
				err = ids.ErrCatalogReplaced
				break
			}
			if p.Store.Generation == ^uint64(0) {
				err = errors.New("stuntgres: storage generation exhausted")
				break
			}
		}
	}
	if err == nil && !changed && r.c != nil {
		err = r.e.CatalogPreflightLocked(r.c)
		if err == nil && r.materialize {
			err = r.e.catalogVisibilityPreflightLocked(r.c)
		}
		if err == nil {
			err = r.e.roleRetirementPreflightLocked(r.c, r.nextCatalog)
		}
	}
	if err == nil {
		err = r.e.catalogAuthorityPreflightLocked(r.authority, r.c)
	}
	if err == nil {
		err = r.e.twoPhasePublishPreflightLocked(r.op, r.phase)
	}
	if err == nil && r.op.DiscardRoleResetPending() {
		err = session.ValidateRoleResetLocked(
			r.op.Session.Authorization,
			r.op.DiscardRoleReset,
			r.e.RoleStore.PublishedRead(&r.e.Catalog.Owner, r.e.Catalog.Current()),
		)
	}
	if err == nil && r.mergedRoles {
		r.c.Roles.Revision, err = r.e.RoleStore.RevisionCandidateLocked()
	}
	if err != nil {
		return publishDone, err
	}
	if changed {
		return publishRetry, nil
	}
	nextRevision := r.e.Catalog.NextRevision()
	if r.c != nil && r.materialize {
		nextRevision = catalog.RevisionFrontier(nextRevision, maps.All(r.c.Descriptors))
	}
	if err := r.e.Visibility.SerializablePrecommitLocked(r.ref); err != nil {
		return publishDone, err
	}
	if err := notificationPublishError(r.notifications); err != nil {
		return publishDone, err
	}
	if r.phase != nil && r.phase.Preparing {
		r.phase.Entry.Writes, r.phase.Entry.Deletes, r.phase.Entry.Catalog = r.writes, r.deletes, r.sourceCatalog
		r.phase.Entry.GinRevision = r.ginRevision
		r.e.installTwoPhaseLocked(r.phase)
		return publishDone, nil
	}
	if r.phase == nil && !r.remoteSettled && foreignPending(session.TxOwnerOf(r.ref)) {
		return publishSettleForeign, nil
	}
	rolePublication, err := r.e.journalRolePublishLocked(r.c, true)
	if err != nil {
		return publishDone, err
	}
	if r.c != nil {
		r.nextCatalog, err = r.e.prepareReplacementLocatorsLocked(r.nextCatalog, r.nextStorage, func(address ids.ObjectAddress) bool {
			return r.c.Storage[address].Shape.Rewritten
		})
		if err != nil {
			return publishDone, err
		}
	}
	var databasePublication DatabasePublish
	if r.c != nil {
		databasePublication, err = r.e.prepareDatabasePublishLocked(r.nextCatalog, r.c.RawDatabaseDML)
		if err != nil {
			return publishDone, err
		}
	}
	var relationMetadata map[ids.ObjectAddress]*storage.RelationMetadata
	if r.c != nil {
		relationMetadata = r.e.prepareRelationMetadataLocked(r.nextCatalog, r.c)
	}
	for _, p := range r.prepared {
		if p.NextHeaders != p.Headers {
			for _, ended := range p.Ended {
				header := p.NextHeaders.Header(ended.Version)
				if header.RepairStamp != ended.RepairStamp {
					continue
				}
				header.End = r.e.Visibility.CommitSeq() + 1
				p.NextHeaders.Versions = p.NextHeaders.Versions.Set(ended.Version, header)
			}
		}
	}
	r.installLocked(sess, nextRevision, rolePublication, databasePublication, relationMetadata)
	return publishDone, nil
}

// installLocked publishes the attempt: notifications, storage maintenance
// counters, row versions, replaced storage, sequences, the catalog, roles,
// index roots, statistics, the commit sequence, origin progress and logical
// changes. Nothing in it can fail. It runs under Engine.Mu and the session's
// Mu and releases neither.
func (r *publishRun) installLocked(
	sess *session.Session,
	nextRevision ids.DefinitionRevision,
	rolePublication *access.RoleRecord,
	databasePublication DatabasePublish,
	relationMetadata map[ids.ObjectAddress]*storage.RelationMetadata,
) {
	// No callback, allocation or failure remains after this point.
	r.e.Cluster.installNotificationPublishLocked(r.notifications)
	if r.c != nil {
		for _, shape := range r.c.Storage {
			if shape.Shape.Original != nil {
				scanned, tuples := shape.Shape.Replacement.Maintenance.Scanned, shape.Shape.Replacement.Maintenance.Tuples
				shape.Shape.Replacement.Maintenance = shape.Shape.Original.Maintenance
				if shape.Truncated {
					shape.Shape.Replacement.Maintenance.FrozenXID = 0
					shape.Shape.Replacement.Maintenance.Live = 0
					shape.Shape.Replacement.Maintenance.Dead = 0
					shape.Shape.Replacement.Maintenance.InsertsSince = 0
					shape.Shape.Replacement.Maintenance.Scanned = false
					shape.Shape.Replacement.Maintenance.Tuples = 0
				}
				if shape.TruncateScanReset {
					shape.Shape.Replacement.Maintenance.Scanned = scanned
					shape.Shape.Replacement.Maintenance.Tuples = 0
					if scanned {
						shape.Shape.Replacement.Maintenance.Tuples = tuples
					}
				}
				if shape.Shape.Rewritten && shape.Relation.RelationKind == catalog.MaterializedViewRelation {
					shape.Shape.Replacement.Maintenance.FrozenXID = 0
					shape.Shape.Replacement.Maintenance.Live = 0
					shape.Shape.Replacement.Maintenance.Dead = 0
				}
			}
		}
	}
	for _, p := range r.prepared {
		p.Store.Headers = p.NextHeaders
		for prior := p.NextRetained; prior != p.Retained; prior = prior.Next {
			prior.End = r.e.Visibility.CommitSeq() + 1
			prior.EndFullXID = r.e.Visibility.FullXIDLocked(r.ref)
			if prior.Version.Born == 0 && !prior.Version.ForcedFrozen {
				prior.Version.Born = prior.End
				prior.Version.Base = 0
				prior.Version.Frozen, prior.Version.ImportFrozen = false, false
				if prior.Version.PendingKeyChange {
					prior.Version.KeyChangedAt = prior.Version.Born
					prior.Version.PendingKeyChange = false
				}
			}
		}
		p.Store.Retained = p.NextRetained
		for i, row := range p.Writes {
			slot := len(p.Root) + i
			if p.Slots != nil {
				slot = p.Slots[i]
			}
			if p.SingleSlot >= 0 {
				slot = p.SingleSlot
			}
			if r.ginInsert != nil {
				r.ginInsert.record(r.ref, p.Address, p.Store, row.Row, row.Version, row.Base == 0)
			}
			if row.Base == 0 {
				p.Store.Maintenance.Inserts++
				p.Store.Maintenance.InsertsSince++
				p.Store.Maintenance.Live++
			} else {
				p.Store.Maintenance.Updates++
			}
			p.Store.Maintenance.Modifications++
			row.Born, row.Base = r.e.Visibility.CommitSeq()+1, 0
			p.Store.Maintenance.RecordBirth(row.InsertFullXID)
			row.Frozen, row.ImportFrozen = false, false
			row.IndexAdmission = nil
			row.IndexOutputs = nil
			row.PrivateHistory = nil
			if row.PendingKeyChange {
				row.KeyChangedAt = row.Born
				row.PendingKeyChange = false
			}
			p.Next[slot] = row
		}
		if p.Deletion != nil {
			for id, candidate := range p.Deletion.All() {
				if candidate.RepairStamp != p.Headers.Header(candidate.Version).RepairStamp {
					continue
				}
				p.Store.Maintenance.Deletes++
				p.Store.Maintenance.Modifications++
				p.Store.Maintenance.Live--
				p.Store.Maintenance.Dead++
				p.NextEnds.Set(
					id,
					storage.RowEnd{Row: id, Version: candidate.Version, End: r.e.Visibility.CommitSeq() + 1, EndFullXID: candidate.EndFullXID, Moved: candidate.Moved},
				)
			}
		}
		p.Store.Ends = p.NextEnds
		p.Store.Versions = p.Next
		p.Store.Generation++
		r.e.Visibility.InitializeMaintenanceLocked(p.Store)
	}
	if r.c != nil {
		for address, shape := range r.c.Storage {
			if shape.Truncated && shape.Shape.Original != nil {
				shape.Shape.Replacement.RetainedOrigin = shape.Shape.Original.RetainedOrigin
				if shape.Shape.Replacement.RetainedOrigin == 0 {
					shape.Shape.Replacement.RetainedOrigin = r.current.MustRelation(address).EffectiveStorageLocator(r.e.Catalog.Current())
				}
				shape.Shape.Replacement.TruncateBoundary = r.e.Visibility.CommitSeq() + 1
				shape.Shape.Original.TruncateLineage = shape.Shape.Replacement.TruncateLineage
			}
			if token := r.materializedTokens[address]; token != nil {
				shape.Shape.Replacement.RetainedOrigin = shape.Shape.Original.RetainedOrigin
				if shape.Shape.Replacement.RetainedOrigin == 0 {
					shape.Shape.Replacement.RetainedOrigin = r.current.MustRelation(address).EffectiveStorageLocator(r.e.Catalog.Current())
				}
				shape.Shape.Replacement.TruncateBoundary = shape.Shape.Original.TruncateBoundary
				shape.Shape.Original.MaterializedLineage = token
				shape.Shape.Replacement.MaterializedLineage = token
			}
			if shape.Shape.Rewritten && shape.Relation.RelationKind == catalog.MaterializedViewRelation {
				shape.Shape.Replacement.Versions = r.materializedVersions[address]
				for i := range shape.Shape.Replacement.Versions {
					shape.Shape.Replacement.Versions[i].Born = r.e.Visibility.CommitSeq() + 1
					shape.Shape.Replacement.Versions[i].InsertFullXID = r.e.Visibility.FullXIDLocked(r.ref)
					shape.Shape.Replacement.Maintenance.RecordBirth(shape.Shape.Replacement.Versions[i].InsertFullXID)
					shape.Shape.Replacement.Versions[i].Frozen = false
					shape.Shape.Replacement.Versions[i].ImportFrozen = false
				}
				n := int64(len(shape.Shape.Replacement.Versions))
				shape.Shape.Replacement.Maintenance.Inserts += n
				shape.Shape.Replacement.Maintenance.InsertsSince += n
				shape.Shape.Replacement.Maintenance.Modifications += n
				shape.Shape.Replacement.Maintenance.Live = n
			}
			if shape.Relation.RelationKind.Stored() {
				r.e.Visibility.InitializeMaintenanceLocked(shape.Shape.Replacement)
			}
		}
		r.e.Storage.ReplaceSequencesLocked(r.nextSequences)
		if cleanup := r.e.installCatalogLocked(
			catalogInstall{
				next:      r.nextCatalog,
				relations: r.nextStorage,
				metadata:  relationMetadata,
				database:  databasePublication,
				noter:     r.e.Visibility.Entries[r.ref].Ticket.Outcome(),
				postgres:  postgresFDWJournalChanged(r.e.Catalog.Read(r.current), r.e.Catalog.Read(r.nextCatalog), r.c),
				locked:    sess,
			},
		); cleanup != nil {
			r.postgresCleanup = cleanup
		}
		r.e.Catalog.InstallRevisionFrontierLocked(nextRevision)
		if r.c.Roles != nil {
			r.e.RoleStore.PublishLocked(rolePublication)
			r.e.RoleStore.AdvanceRevisionFrontierLocked(rolePublication.Revision)
		}
		for a, d := range r.c.Descriptors {
			if ns, ok := d.(*catalog.Namespace); ok && !ns.TemporaryToast && ns.Temporary == sess.SessionToken {
				sess.TemporaryNamespace = a
			}
		}
	}
	index.PreserveUnchangedIndexRoots(r.indexRoots, r.indexPredecessors, r.e.Storage.IndexRoots)
	r.e.Storage.ReplaceIndexRootsLocked(r.indexRoots)
	publishTransactionStats(r.e, sess, r.ref, r.phase, r.scope)
	r.e.Visibility.AdvanceCommitSeqLocked()
	commit, _ := r.e.recordOriginCommitLocked(r.ref, r.op.Session)
	r.e.recordLogicalCommitLocked(commit, r.phase, r.changes, r.c)
	r.e.Visibility.SerializableCommittedLocked(r.ref, r.e.Visibility.CommitSeq())
	r.e.finishTwoPhaseLocked(r.phase)
	r.op.FinishDiscardRoleResetLocked()
}
