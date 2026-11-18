package core

import (
	"errors"
	"maps"
	"slices"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/logical"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/util"
)

func (e *Engine) publishWrites(
	op *session.Operation,
	ref ids.TxRef,
	writes map[ids.ObjectAddress][]storage.RowVersion,
	deletes map[ids.ObjectAddress]*visibility.PrivateDeletes,
	scope *StatementScope,
) error {
	owner := session.TxOwnerOf(ref)
	if op == nil ||
		op.Self != op ||
		op.Session == nil ||
		op.Session.Transactions == nil ||
		owner == nil ||
		ref.Domain() != DomainOf(e) ||
		ref.Session() != op.Session.SessionToken ||
		owner != op.Session.Transactions ||
		ref.ID() == 0 ||
		ref != owner.Ref {
		return errors.New("stuntgres: foreign or stale publication transaction")
	}
	if owner.State != session.TxActive && owner.State != session.TxImplicit {
		return errors.New("stuntgres: inactive publication transaction")
	}
	var authority *session.CatalogAuthority
	if scope != nil {
		authority = scope.CatalogAuthority
	}
	owner.Mu.Lock()
	changes := owner.Catalog
	owner.Mu.Unlock()
	return e.publishRows(op, ref, writes, deletes, changes, authority, scope)
}

func (e *Engine) publishRows(
	op *session.Operation,
	ref ids.TxRef,
	writes map[ids.ObjectAddress][]storage.RowVersion,
	deletes map[ids.ObjectAddress]*visibility.PrivateDeletes,
	c *session.Journal,
	authority *session.CatalogAuthority,
	scope *StatementScope,
) error {
	var err error
	writes, deletes, c, err = e.prepareTemporaryCommit(op, ref, writes, deletes, c, scope)
	if err != nil {
		return err
	}
	return e.publishTransaction(op, ref, writes, deletes, c, authority, nil, scope)
}

// A reserved empty container is not a write. PREPARE is the explicit exception:
// even an otherwise empty prepared transaction needs a retained public identity.
func publishNeedsXID(
	writes map[ids.ObjectAddress][]storage.RowVersion,
	deletes map[ids.ObjectAddress]*visibility.PrivateDeletes,
	c *session.Journal,
	phase *session.TwoPhasePublish,
) bool {
	if phase != nil && phase.Preparing {
		return true
	}
	if c != nil && (len(c.Descriptors) != 0 || len(c.Names) != 0 || len(c.DefaultACLs) != 0 || len(c.InitialPrivileges) != 0 ||
		len(c.Generators) != 0 || len(c.Storage) != 0 || len(c.Statistics) != 0 || c.Roles != nil ||
		index.JournalOf(c.Indexes).Pending()) {
		return true
	}
	for _, rows := range writes {
		if len(rows) != 0 {
			return true
		}
	}
	for _, deletion := range deletes {
		if deletion != nil && len(deletion.Rows) != 0 {
			return true
		}
	}
	return false
}

// publishTransaction publishes one transaction's private rows, catalog
// journal and queued effects (notifications, logical changes, origin
// progress, statistics). phase is nil for an ordinary commit, has Preparing
// set for PREPARE TRANSACTION, and otherwise names the two-phase entry that
// COMMIT PREPARED publishes. Engine.Mu is not held on entry or on return.
func (e *Engine) publishTransaction(
	op *session.Operation,
	ref ids.TxRef,
	writes map[ids.ObjectAddress][]storage.RowVersion,
	deletes map[ids.ObjectAddress]*visibility.PrivateDeletes,
	c *session.Journal,
	authority *session.CatalogAuthority,
	phase *session.TwoPhasePublish,
	scope *StatementScope,
) error {
	materialize := phase == nil || !phase.Preparing
	actions, events, err := notificationEffects(op, ref, phase, scope)
	if err != nil {
		return err
	}
	changes := logicalEffects(op, phase, scope)
	if len(events) != 0 || publishNeedsXID(writes, deletes, c, phase) {
		e.Mu.Lock()
		var err error
		if phase != nil && !phase.Preparing {
			// The detached identity is not the original session's current child.
			// Never inspect or mark that foreign owner's reused savepoint stack.
			err = e.AssignTopTransactionXIDLocked(ref)
		} else {
			err = e.AssignTransactionXIDLocked(ref)
		}
		e.Mu.Unlock()
		if err != nil {
			return err
		}
	}
	if len(writes) == 0 && len(deletes) == 0 && c == nil {
		return e.publishEmptyTransaction(op, ref, authority, phase, scope, actions, events, changes)
	}
	input, output := op.EffectiveSettings().Presentation()
	if scope != nil {
		input, output = scope.Input, scope.Output
	}
	sourceCatalog := c
	// Both owners mutate physical placement only under Engine.Mu. Unlike SQL
	// savepoint state, this revision never rewinds within an incarnation.
	e.Mu.Lock()
	ginRevision := publishGinRevision(ref, phase)
	var ginAccepted map[ids.ObjectAddress][]storage.RowVersion
	var ginJournal *session.Journal
	if phase != nil && !phase.Preparing {
		ginAccepted, ginJournal = phase.Entry.Writes, phase.Entry.Catalog
	} else {
		owner := session.TxOwnerOf(ref)
		ginAccepted, ginJournal = owner.Writes, owner.Catalog
	}
	e.Mu.Unlock()
	var ginInsert *RestoreInsertCapture
	if replay, ok := op.ReplaySlot.(*restoreReplay); ok && replay.Run.StagingEffects && replay.Ambient.InsertAuthority {
		ginInsert = replay.Statement.GinInsert
	}
	// Before the first physical cleanup, no accepted output can have advanced
	// to main placement. Keep that ordinary publication path free of alias
	// normalization and its extra cancellation polls: the final locked operation
	// preflight remains the installation boundary.
	if ginRevision != 0 {
		writes, err = index.ReconcileGinWrites(op.Context(), writes, ginAccepted)
		if err != nil {
			return err
		}
		sourceCatalog = index.ReconcileGinJournal(sourceCatalog, ginJournal)
	}
	r := publishRun{
		e: e, op: op, ref: ref, writes: writes, deletes: deletes, c: c, authority: authority, phase: phase,
		scope: scope, materialize: materialize, actions: actions, events: events, changes: changes,
		input: input, output: output, sourceCatalog: sourceCatalog, ginRevision: ginRevision,
		ginInsert: ginInsert,
	}
	for {
		r.publishAttempt = publishAttempt{}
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
		var err error
		if r.c != nil {
			r.nextCatalog, err = r.e.preparePrivateCatalog(r.op.Context(), r.c, r.ref.Epoch())
			if err != nil {
				return err
			}
		}
		r.prepared = make([]index.RowPublish, 0, len(r.writes)+len(r.deletes))
		r.e.Mu.Lock()
		if publishGinRevision(r.ref, r.phase) != r.ginRevision {
			r.e.Mu.Unlock()
			continue
		}
		if r.scope != nil {
			if err := r.scope.validateSepgsqlObservations(r.e.Catalog.State); err != nil {
				r.e.Mu.Unlock()
				return err
			}
		}
		if r.ref.Epoch() != r.e.Catalog.State.Epoch() {
			r.e.Mu.Unlock()
			return ids.ErrCatalogReplaced
		}
		r.c, err = r.e.publishRolesLocked(r.op.Context(), r.c)
		if err != nil {
			r.e.Mu.Unlock()
			return err
		}
		if r.c != nil &&
			!index.RoutineSourcesMatch(index.JournalIndexesOrZero(r.c).Candidates, r.e.Catalog.Current(), r.e.Storage.IndexRoots, r.e.Storage.Relations) {
			r.e.Mu.Unlock()
			return catalog.Conflict{}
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
				r.e.Mu.Unlock()
				continue
			}
			if err = r.e.CatalogPreflightLocked(r.c); err != nil {
				r.e.Mu.Unlock()
				return err
			}
			if r.materialize {
				if err = r.e.catalogVisibilityPreflightLocked(r.c); err != nil {
					r.e.Mu.Unlock()
					return err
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
		r.e.Mu.Unlock()
		if err != nil {
			return err
		}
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
	publicationFence:
		sess := r.op.Session
		r.e.Mu.Lock()
		if r.scope != nil {
			if err := r.scope.validateSepgsqlObservations(r.e.Catalog.State); err != nil {
				r.e.Mu.Unlock()
				return err
			}
		}
		if r.scope != nil {
			if err := r.scope.validateInheritanceRelationshipsLocked(r.e); err != nil {
				r.e.Mu.Unlock()
				return err
			}
		}
		sess.Mu.Lock()
		err = PublishOperationLocked(r.e, r.op)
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
			!r.e.notificationPublishUnchangedLocked(r.notifications) ||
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
			sess.Mu.Unlock()
			r.e.Mu.Unlock()
			return err
		}
		if changed {
			sess.Mu.Unlock()
			r.e.Mu.Unlock()
			if r.remoteSettled {
				return catalog.Conflict{}
			}
			continue
		}
		nextRevision := r.e.Catalog.NextRevision()
		if r.c != nil && r.materialize {
			nextRevision = catalog.RevisionFrontier(nextRevision, maps.All(r.c.Descriptors))
		}
		if err := r.e.Visibility.SerializablePrecommitLocked(r.ref); err != nil {
			sess.Mu.Unlock()
			r.e.Mu.Unlock()
			return err
		}
		if err := notificationPublishError(r.notifications); err != nil {
			sess.Mu.Unlock()
			r.e.Mu.Unlock()
			return err
		}
		if r.phase != nil && r.phase.Preparing {
			r.phase.Entry.Writes, r.phase.Entry.Deletes, r.phase.Entry.Catalog = r.writes, r.deletes, r.sourceCatalog
			r.phase.Entry.GinRevision = r.ginRevision
			r.e.installTwoPhaseLocked(r.phase)
			sess.Mu.Unlock()
			r.e.Mu.Unlock()
			return nil
		}
		if r.phase == nil && !r.remoteSettled && foreignPending(session.TxOwnerOf(r.ref)) {
			sess.Mu.Unlock()
			r.e.Mu.Unlock()
			if r.scope != nil {
				if err := r.scope.finishForeignStatements(nil); err != nil {
					return err
				}
			}
			if err := commitForeign(session.TxOwnerOf(r.ref), r.op.Context(), r.ref); err != nil {
				return err
			}
			r.remoteSettled = true
			goto publicationFence
		}
		rolePublication, err := r.e.journalRolePublishLocked(r.c, true)
		if err != nil {
			sess.Mu.Unlock()
			r.e.Mu.Unlock()
			return err
		}
		if r.c != nil {
			r.nextCatalog, err = r.e.prepareReplacementLocatorsLocked(r.nextCatalog, r.nextStorage, func(address ids.ObjectAddress) bool {
				return r.c.Storage[address].Rewritten
			})
			if err != nil {
				sess.Mu.Unlock()
				r.e.Mu.Unlock()
				return err
			}
		}
		var databasePublication DatabasePublish
		if r.c != nil {
			databasePublication, err = r.e.PrepareDatabasePublishLocked(r.nextCatalog)
			if err != nil {
				sess.Mu.Unlock()
				r.e.Mu.Unlock()
				return err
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
		// No callback, allocation or failure remains after this point.
		r.e.installNotificationPublishLocked(r.notifications)
		if r.c != nil {
			for _, shape := range r.c.Storage {
				if shape.Original != nil {
					scanned, tuples := shape.Replacement.Maintenance.Scanned, shape.Replacement.Maintenance.Tuples
					shape.Replacement.Maintenance = shape.Original.Maintenance
					if shape.Truncated {
						shape.Replacement.Maintenance.FrozenXID = 0
						shape.Replacement.Maintenance.Live = 0
						shape.Replacement.Maintenance.Dead = 0
						shape.Replacement.Maintenance.InsertsSince = 0
						shape.Replacement.Maintenance.Scanned = false
						shape.Replacement.Maintenance.Tuples = 0
					}
					if shape.TruncateScanReset {
						shape.Replacement.Maintenance.Scanned = scanned
						shape.Replacement.Maintenance.Tuples = 0
						if scanned {
							shape.Replacement.Maintenance.Tuples = tuples
						}
					}
					if shape.Rewritten && shape.Relation.RelationKind == catalog.MaterializedViewRelation {
						shape.Replacement.Maintenance.FrozenXID = 0
						shape.Replacement.Maintenance.Live = 0
						shape.Replacement.Maintenance.Dead = 0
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
					prior.Version.InsertFullXID = prior.EndFullXID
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
				row.InsertFullXID = r.e.Visibility.FullXIDLocked(r.ref)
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
				if shape.Truncated && shape.Original != nil {
					shape.Replacement.RetainedOrigin = shape.Original.RetainedOrigin
					if shape.Replacement.RetainedOrigin == 0 {
						shape.Replacement.RetainedOrigin = r.current.MustRelation(address).EffectiveStorageLocator(r.e.Catalog.Current())
					}
					shape.Replacement.TruncateBoundary = r.e.Visibility.CommitSeq() + 1
					shape.Original.TruncateLineage = shape.Replacement.TruncateLineage
				}
				if token := r.materializedTokens[address]; token != nil {
					shape.Replacement.RetainedOrigin = shape.Original.RetainedOrigin
					if shape.Replacement.RetainedOrigin == 0 {
						shape.Replacement.RetainedOrigin = r.current.MustRelation(address).EffectiveStorageLocator(r.e.Catalog.Current())
					}
					shape.Replacement.TruncateBoundary = shape.Original.TruncateBoundary
					shape.Original.MaterializedLineage = token
					shape.Replacement.MaterializedLineage = token
				}
				if shape.Rewritten && shape.Relation.RelationKind == catalog.MaterializedViewRelation {
					shape.Replacement.Versions = r.materializedVersions[address]
					for i := range shape.Replacement.Versions {
						shape.Replacement.Versions[i].Born = r.e.Visibility.CommitSeq() + 1
						shape.Replacement.Versions[i].InsertFullXID = r.e.Visibility.FullXIDLocked(r.ref)
						shape.Replacement.Maintenance.RecordBirth(shape.Replacement.Versions[i].InsertFullXID)
						shape.Replacement.Versions[i].Frozen = false
						shape.Replacement.Versions[i].ImportFrozen = false
					}
					n := int64(len(shape.Replacement.Versions))
					shape.Replacement.Maintenance.Inserts += n
					shape.Replacement.Maintenance.InsertsSince += n
					shape.Replacement.Maintenance.Modifications += n
					shape.Replacement.Maintenance.Live = n
				}
				if shape.Relation.RelationKind.Stored() {
					r.e.Visibility.InitializeMaintenanceLocked(shape.Replacement)
				}
			}
			r.e.Storage.ReplaceSequencesLocked(r.nextSequences)
			if cleanup := r.e.installCatalogLocked(
				catalogInstall{
					next:      r.nextCatalog,
					relations: r.nextStorage,
					metadata:  relationMetadata,
					database:  databasePublication,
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
		sess.Mu.Unlock()
		r.e.Mu.Unlock()
		if r.scope != nil && len(r.postgresCleanup) != 0 {
			r.scope.ReleaseReplacementRead()
		}
		return closePostgresCleanup(r.postgresCleanup)
	}
}

// publishEmptyTransaction is publishTransaction for a transaction with no
// private rows and no catalog journal: it publishes the queued
// notifications, logical changes, origin progress, statistics and two-phase
// state. Engine.Mu is not held on entry or on return.
func (e *Engine) publishEmptyTransaction(
	op *session.Operation,
	ref ids.TxRef,
	authority *session.CatalogAuthority,
	phase *session.TwoPhasePublish,
	scope *StatementScope,
	actions []session.NotificationAction,
	events []session.Notification,
	changes []logical.Change,
) error {
	remoteSettled := false
	for {
		notifications := e.prepareNotificationPublish(op.Session, actions, events)
	emptyFence:
		e.Mu.Lock()
		if scope != nil {
			if err := scope.validateSepgsqlObservations(e.Catalog.State); err != nil {
				e.Mu.Unlock()
				return err
			}
		}
		if scope != nil {
			if err := scope.validateInheritanceRelationshipsLocked(e); err != nil {
				e.Mu.Unlock()
				return err
			}
		}
		op.Session.Mu.Lock()
		err := PublishOperationLocked(e, op)
		if err == nil && ref.Epoch() != e.Catalog.State.Epoch() {
			err = ids.ErrCatalogReplaced
		}
		if err == nil {
			err = e.catalogAuthorityPreflightLocked(authority, nil)
		}
		if err == nil {
			err = e.twoPhasePublishPreflightLocked(op, phase)
		}
		if err == nil && op.DiscardRoleResetPending() {
			err = session.ValidateRoleResetLocked(op.Session.Authorization, op.DiscardRoleReset, e.RoleStore.PublishedRead(&e.Catalog.Owner, e.Catalog.Current()))
		}
		if err == nil {
			err = e.Visibility.SerializablePrecommitLocked(ref)
		}
		if err != nil {
			op.Session.Mu.Unlock()
			e.Mu.Unlock()
			return err
		}
		if !e.notificationPublishUnchangedLocked(notifications) {
			op.Session.Mu.Unlock()
			e.Mu.Unlock()
			if remoteSettled {
				return catalog.Conflict{}
			}
			continue
		}
		if err := notificationPublishError(notifications); err != nil {
			op.Session.Mu.Unlock()
			e.Mu.Unlock()
			return err
		}
		if phase == nil && !remoteSettled && foreignPending(session.TxOwnerOf(ref)) {
			op.Session.Mu.Unlock()
			e.Mu.Unlock()
			if scope != nil {
				if err := scope.finishForeignStatements(nil); err != nil {
					return err
				}
			}
			if err := commitForeign(session.TxOwnerOf(ref), op.Context(), ref); err != nil {
				return err
			}
			remoteSettled = true
			goto emptyFence
		}
		// Every replacement and veto precedes this first installation.
		if phase != nil && phase.Preparing {
			e.installTwoPhaseLocked(phase)
		} else {
			e.installNotificationPublishLocked(notifications)
			e.Visibility.SerializableCommittedLocked(ref, e.Visibility.CommitSeq())
			commit, _ := e.recordOriginCommitLocked(ref, op.Session)
			e.recordLogicalCommitLocked(commit, phase, changes, nil)
			publishTransactionStats(e, op.Session, ref, phase, scope)
			e.finishTwoPhaseLocked(phase)
			op.FinishDiscardRoleResetLocked()
		}
		op.Session.Mu.Unlock()
		e.Mu.Unlock()
		return nil
	}
}

// Caller holds Session.mu; row/catalog publication additionally holds Engine.mu.
func PublishOperationLocked(e *Engine, op *session.Operation) error {
	return session.PublicationOperationLocked(DomainOf(e), op)
}

// Called with Engine.Mu, including for a detached claimed finisher.
func publishGinRevision(ref ids.TxRef, phase *session.TwoPhasePublish) uint64 {
	if phase != nil && !phase.Preparing {
		return phase.Entry.GinRevision
	}
	return session.TxOwnerOf(ref).GinRevision
}
