package core

import (
	"fmt"
	"maps"
	"slices"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
	"stuntgres/internal/util"
)

type ginOwnerCapture struct {
	owner                *session.TransactionOwner
	twoPhase             *session.TwoPhaseTransaction
	ref                  ids.TxRef
	revision             uint64
	writes, nextWrites   map[ids.ObjectAddress][]storage.RowVersion
	journal, nextJournal *session.Journal
	saves, nextSaves     []session.SavepointMark
	eligibleSaves        []bool
	deletes              map[ids.ObjectAddress]*visibility.PrivateDeletes
	claimed              bool
	changed              bool
}

// ginMaintenanceTarget preserves index_open's kind check before recovery and
// the AM/TEMP/owner checks. Recovery is supplied by the runtime's recovery fact;
// like pg_is_in_recovery, the embedded engine currently supplies false.
func ginMaintenanceTarget(auth AuthorizationView, target *catalog.Relation, recovery bool, token ids.SessionToken) error {
	if target.RelationKind != catalog.IndexRelation || target.SQLIndex == nil {
		return sqlstate.New("42809", fmt.Sprintf("\"%s\" is not an index", target.Name()))
	}
	if recovery {
		return &sqlstate.Error{
			Severity:            "ERROR",
			SeverityUnlocalized: "ERROR",
			Code:                "55000",
			Message:             "recovery is in progress",
			Hint:                "GIN pending list cannot be cleaned up during recovery.",
		}
	}
	parent, _ := auth.Catalog.Relation(target.SQLIndex.Parent)
	if target.SQLIndex.Method != catalog.GinMethod || target.SQLIndex.MethodIdentity() != 2742 || parent != nil && parent.Partition != nil {
		return sqlstate.New("42809", fmt.Sprintf("\"%s\" is not a GIN index", target.Name()))
	}
	if ns, ok := auth.Catalog.Namespace(target.Namespace()); ok && ns.Temporary != (ids.SessionToken{}) && ns.Temporary != token {
		return sqlstate.New("0A000", "cannot access temporary indexes of other sessions")
	}
	return auth.Check(access.Requirement{Object: auth.Ref(target.Address()), OwnerOnly: true})
}

func (h *functionHost) GinCleanPendingList(oid ids.OID) (int64, error) {
	s, e := h.scope(), h.scope().Engine()
	if err := s.Active(); err != nil {
		return 0, err
	}
	address := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: oid}
	e.Mu.Lock()
	auth, err := s.callableAuthorizationLocked(e)
	var target *catalog.Relation
	var ref ids.ObjectRef
	if err == nil {
		target, _ = auth.Catalog.Relation(address)
		ref = auth.Ref(address)
		if target == nil {
			err = sqlstate.New("XX000", fmt.Sprintf("could not open relation with OID %d", oid))
		}
	}
	e.Mu.Unlock()
	if err != nil {
		return 0, err
	}
	var contribution lock.RelationContribution
	defer e.Locks.ReleaseRelation(&contribution)
	if err := h.host().AcquireRelationContribution(ref, lock.RowExclusive, &contribution); err != nil {
		return 0, err
	}
	r := ginCleanupRun{
		h: h, s: s, e: e, address: address, target: target, ref: ref,
	}
	for {
		r.ginCleanupAttempt = ginCleanupAttempt{}
		var err error
		r.owners, err = r.h.host().LockHeapStatisticsCohort()
		if err != nil {
			return 0, err
		}
		auth, err = r.s.callableAuthorizationLocked(r.e)
		if err == nil && (r.ref.Epoch != auth.Catalog.Epoch() || auth.Catalog.Get(r.address) != r.target) {
			err = ids.ErrCatalogReplaced
		}
		if err == nil {
			r.h.host().MarkTemporaryTargetLocked(r.ref)
			err = ginMaintenanceTarget(auth, r.target, false, r.s.Op.Session.SessionToken)
		}
		if err != nil {
			r.h.host().UnlockHeapStatisticsCohort(r.owners)
			return 0, err
		}
		if !r.target.SQLIndex.Valid {
			r.h.host().UnlockHeapStatisticsCohort(r.owners)
			r.s.Op.EmitNotice(
				session.LevelDebug1,
				sqlstate.Error{Severity: "DEBUG", SeverityUnlocalized: "DEBUG", Code: "55000", Message: fmt.Sprintf("index \"%s\" is not valid", r.target.Name())},
			)
			return 0, nil
		}
		r.parentAddress = r.target.SQLIndex.Parent
		r.store = r.e.PrivateStorageLocked(r.s.PendingCatalog(), r.parentAddress)
		r.root = r.e.Storage.IndexRoots[r.address]
		shared := r.e.Storage.Relations[r.parentAddress] == r.store
		if !shared {
			r.root = nil
		}
		if r.root == nil && r.s.PendingCatalog() != nil {
			r.root = index.JournalIndexesOrZero(r.s.PendingCatalog()).Candidates[r.address].Root
		}
		if r.store == nil || r.root == nil || r.root.Gin == nil {
			r.h.host().UnlockHeapStatisticsCohort(r.owners)
			return 0, ids.ErrCatalogReplaced
		}
		r.catalogState, r.frontier = r.e.Catalog.State, r.e.Visibility.CommitSeq()
		r.generation, r.ends, r.rows = r.store.Generation, r.store.Ends, r.store.Versions
		r.committedRoot = r.e.Storage.IndexRoots[r.address]
		roots, stores := r.e.Storage.IndexRoots, r.e.Storage.Relations
		if shared && r.committedRoot != nil && len(r.root.Gin.Pending) != 0 {
			r.nextRoots = maps.Clone(roots)
		}
		r.captures = make([]ginOwnerCapture, 0, len(r.owners))
		r.ownerRefs = make([]ids.TxRef, len(r.owners))
		r.ownerStates = make([]session.TxState, len(r.owners))
		for i, owner := range r.owners {
			r.ownerRefs[i], r.ownerStates[i] = owner.Ref, owner.State
		}
		r.ownerCatalogs = make([]*session.Journal, len(r.owners))
		for i, owner := range r.owners {
			r.ownerCatalogs[i] = owner.Catalog
		}
		r.preparedCount = r.e.twoPhase.Len()
		seen := make(map[ids.TxRef]bool, len(r.owners))
		eligible := func(ref ids.TxRef, journal *session.Journal) bool {
			return ref.Domain() == r.s.TxRef.Domain() && ref.Epoch() == r.s.TxRef.Epoch() && r.e.PrivateStorageLocked(journal, r.parentAddress) == r.store
		}
		for _, owner := range r.owners {
			if (owner.State == session.TxActive || owner.State == session.TxImplicit) && eligible(owner.Ref, owner.Catalog) {
				seen[owner.Ref] = true
				r.captures = append(
					r.captures,
					ginOwnerCapture{
						owner:    owner,
						ref:      owner.Ref,
						revision: owner.GinRevision,
						writes:   owner.Writes,
						journal:  owner.Catalog,
						saves:    owner.Savepoints,
						deletes:  owner.Deletes,
					},
				)
				capture := &r.captures[len(r.captures)-1]
				for _, saved := range owner.Savepoints {
					capture.eligibleSaves = append(capture.eligibleSaves, eligible(owner.Ref, saved.Catalog))
				}
			}
		}
		for _, prepared := range r.e.twoPhase.All() {
			if prepared.Database == r.e.DatabaseName && !seen[prepared.Ref] && eligible(prepared.Ref, prepared.Catalog) {
				r.captures = append(
					r.captures,
					ginOwnerCapture{
						twoPhase: prepared,
						ref:      prepared.Ref,
						revision: prepared.GinRevision,
						writes:   prepared.Writes,
						journal:  prepared.Catalog,
						deletes:  prepared.Deletes,
						claimed:  prepared.Claimed,
					},
				)
			}
		}
		r.stage, r.own, r.journal = r.s.Stage.Rows, r.s.OwnWrites, r.s.Catalog
		var committedIndex *catalog.Relation
		if r.e.Storage.Relations[r.parentAddress] == r.store {
			committedIndex, _ = r.e.Catalog.State.Relation(r.address)
		}
		targetView := auth.Catalog
		r.preparation = index.GinMaintenance{
			Context:        r.s.Op.Context(),
			Index:          r.target,
			CommittedIndex: committedIndex,
			Store:          r.store,
			Input:          r.s.Input,
			Catalog:        r.e.Catalog.Read(r.catalogState),
			TargetCatalog:  targetView,
			Roots:          roots,
			Stores:         stores,
		}
		capturedJournals := make(map[*session.Journal]bool)
		captureAuthority := func(changes *session.Journal) {
			if capturedJournals[changes] || r.e.PrivateStorageLocked(changes, r.parentAddress) != r.store {
				return
			}
			capturedJournals[changes] = true
			view := r.e.PrivateCatalogLocked(changes)
			descriptor, exists := view.Relation(r.address)
			if !exists || descriptor.SQLIndex == nil {
				return
			}
			parent, exists := view.Relation(r.parentAddress)
			if exists {
				r.authorities = append(
					r.authorities,
					r.preparation.CaptureAuthority(index.GinMaintenanceAuthority{Catalog: view, Index: descriptor, Parent: parent, Journal: changes}),
				)
			}
		}
		captureAuthority(nil)
		captureAuthority(r.s.PendingCatalog())
		for _, capture := range r.captures {
			captureAuthority(capture.journal)
			for i, saved := range capture.saves {
				if capture.eligibleSaves[i] {
					captureAuthority(saved.Catalog)
					captureAuthority(saved.StatementCatalog)
				}
			}
		}
		r.h.host().UnlockHeapStatisticsCohort(r.owners)
		for _, authority := range r.authorities {
			if err := r.preparation.Authorize(authority); err != nil {
				return 0, err
			}
		}
		nextRoot, err := r.preparation.Root(r.root)
		if err != nil {
			return 0, err
		}
		if r.nextRoots != nil {
			r.nextRoots[r.address] = nextRoot
		}
		// Authenticate every live journal before memoizing any produced row alias.
		for _, capture := range r.captures {
			if _, err := r.preparation.Journal(capture.journal); err != nil {
				return 0, err
			}
			for i, saved := range capture.saves {
				if !capture.eligibleSaves[i] {
					continue
				}
				if _, err := r.preparation.Journal(saved.Catalog); err != nil {
					return 0, err
				}
				if _, err := r.preparation.Journal(saved.StatementCatalog); err != nil {
					return 0, err
				}
			}
		}
		if _, err := r.preparation.Journal(r.journal); err != nil {
			return 0, err
		}
		r.incidences = r.preparation.PendingIncidences(r.root)
		identities := make(map[index.RowIdentity]bool, len(r.root.Entries))
		for _, entry := range r.root.Entries {
			identities[index.RowIdentity{Row: entry.Row, Version: entry.Version}] = true
		}
		type pendingBatch struct {
			bindings []sqltype.GinBinding
			entries  []storage.IndexEntry
		}
		private := make(map[*catalog.Relation]*pendingBatch)
		count := func(writes map[ids.ObjectAddress][]storage.RowVersion, deletes map[ids.ObjectAddress]*visibility.PrivateDeletes) error {
			for _, row := range writes[r.parentAddress] {
				identity := index.RowIdentity{Row: row.Row, Version: row.Version}
				if identities[identity] || !visibility.LiveVersion(row, ids.CommitSeq(^uint64(0)), nil, deletes[r.parentAddress]) {
					continue
				}
				output, ok := row.IndexOutputs[r.address]
				if ok && output.Member && output.GinPending {
					bindings, _, accepted, err := r.preparation.OutputBindings(output, row.IndexAdmission)
					if err != nil {
						return err
					}
					if !accepted {
						continue
					}
					identities[identity] = true
					batch := private[output.Index]
					if batch == nil {
						batch = &pendingBatch{bindings: bindings}
						private[output.Index] = batch
					}
					batch.entries = append(batch.entries, storage.IndexEntry{Keys: output.Keys, Row: row.Row, Version: row.Version})
				}
			}
			return nil
		}
		for i := range r.captures {
			c := &r.captures[i]
			if err := count(c.writes, c.deletes); err != nil {
				return 0, err
			}
			c.nextWrites, err = r.preparation.Writes(c.writes)
			if err == nil {
				c.nextJournal, err = r.preparation.Journal(c.journal)
			}
			if err != nil {
				return 0, err
			}
			c.changed = !storage.SameVersionRoot(c.writes[r.parentAddress], c.nextWrites[r.parentAddress]) || c.nextJournal != c.journal
			c.nextSaves = c.saves
			for j, saved := range c.saves {
				if !c.eligibleSaves[j] {
					continue
				}
				mapped := saved
				mapped.Writes, err = r.preparation.Writes(saved.Writes)
				if err == nil {
					mapped.Catalog, err = r.preparation.Journal(saved.Catalog)
				}
				if err == nil {
					mapped.StatementCatalog, err = r.preparation.Journal(saved.StatementCatalog)
				}
				if err != nil {
					return 0, err
				}
				if !storage.SameVersionRoot(mapped.Writes[r.parentAddress], saved.Writes[r.parentAddress]) ||
					mapped.Catalog != saved.Catalog ||
					mapped.StatementCatalog != saved.StatementCatalog {
					if !c.changed || len(c.nextSaves) != 0 && &c.nextSaves[0] == &c.saves[0] {
						c.nextSaves = slices.Clone(c.saves)
					}
					c.nextSaves[j] = mapped
					c.changed = true
				}
			}
			if c.changed && c.revision == ^uint64(0) {
				return 0, fmt.Errorf("stuntgres: GIN representation revision exhausted")
			}
		}
		if err := count(r.stage, r.s.Stage.Deletes); err != nil {
			return 0, err
		}
		r.nextStage, err = r.preparation.Writes(r.stage)
		if err != nil {
			return 0, err
		}
		r.nextOwn, err = r.preparation.Writes(r.own)
		if err != nil {
			return 0, err
		}
		r.nextJournal, err = r.preparation.Journal(r.journal)
		if err != nil {
			return 0, err
		}
		for _, batch := range private {
			deferred, err := storage.BuildGin(r.s.Op.Context(), batch.bindings, batch.entries, r.s.Input)
			if err != nil {
				return 0, err
			}
			// BuildGin's output is main-shaped; here it measures actual already-produced
			// private tokens without installing uncommitted membership in shared roots.
			deferred.Pending = deferred.Columns
			extra := storage.GinPendingIncidences(deferred)
			maximum := int64(^uint64(0) >> 1)
			if extra > maximum-r.incidences {
				r.incidences = maximum
			} else {
				r.incidences += extra
			}
		}
		if err := util.ExecutionCheckpoint(r.s.ActivateRuntime(r.s.executionContext()), "gin.maintenance.prepared"); err != nil {
			return 0, err
		}
		locked, err := r.h.host().LockHeapStatisticsCohort()
		if err != nil {
			return 0, err
		}
		auth, err = r.s.callableAuthorizationLocked(r.e)
		changed := r.e.Catalog.State != r.catalogState ||
			r.e.Visibility.CommitSeq() != r.frontier ||
			r.e.Storage.IndexRoots[r.address] != r.committedRoot ||
			r.store.Generation != r.generation ||
			r.store.Ends != r.ends ||
			!storage.SameVersionRoot(r.store.Versions, r.rows) ||
			!slices.Equal(r.owners, locked)
		changed = changed || r.e.PrivateStorageLocked(r.s.PendingCatalog(), r.parentAddress) != r.store
		changed = changed || r.e.twoPhase.Len() != r.preparedCount
		if r.nextRoots != nil {
			changed = changed || len(r.nextRoots) != len(r.e.Storage.IndexRoots)
			for key, expected := range r.nextRoots {
				if key == r.address {
					expected = r.committedRoot
				}
				if r.e.Storage.IndexRoots[key] != expected {
					changed = true
					break
				}
			}
		}
		if !changed {
			for i, owner := range r.owners {
				changed = changed || owner.Ref != r.ownerRefs[i] || owner.State != r.ownerStates[i] || owner.Catalog != r.ownerCatalogs[i]
			}
		}
		if err == nil && auth.Catalog.Get(r.address) != r.target {
			err = ids.ErrCatalogReplaced
		}
		for _, c := range r.captures {
			if c.owner != nil {
				owner := c.owner
				changed = changed ||
					owner.Ref != c.ref ||
					owner.GinRevision != c.revision ||
					owner.Catalog != c.journal ||
					!sameGinWriteMaps(owner.Writes, c.writes) ||
					!maps.Equal(owner.Deletes, c.deletes) ||
					len(owner.Savepoints) != len(c.saves)
				if !changed {
					for i, saved := range c.saves {
						now := owner.Savepoints[i]
						changed = changed ||
							now.Serial != saved.Serial ||
							now.Catalog != saved.Catalog ||
							now.StatementCatalog != saved.StatementCatalog ||
							!sameGinWriteMaps(now.Writes, saved.Writes)
					}
				}
			} else {
				p := c.twoPhase
				changed = changed ||
					r.e.twoPhase.Lookup(p.GID) != p ||
					p.Claimed != c.claimed ||
					p.GinRevision != c.revision ||
					p.Catalog != c.journal ||
					!sameGinWriteMaps(p.Writes, c.writes) ||
					!maps.Equal(p.Deletes, c.deletes)
			}
		}
		for _, authority := range r.authorities {
			if !authority.SourceCurrent(r.e.Catalog.Current(), r.e.Storage.IndexRoots, r.e.Storage.Relations) {
				changed = true
				break
			}
		}
		if err == nil {
			err = r.s.Op.Context().Err()
		}
		if err != nil {
			r.h.host().UnlockHeapStatisticsCohort(locked)
			return 0, err
		}
		if changed {
			r.h.host().UnlockHeapStatisticsCohort(locked)
			continue
		}
		// Publish an immutable map image, fenced against every unrelated root.
		// All owner replacements and allocations are prepared before this window.
		if r.nextRoots != nil {
			r.e.Storage.ReplaceIndexRootsLocked(r.nextRoots)
		}
		for _, c := range r.captures {
			if !c.changed {
				continue
			}
			if c.owner != nil {
				c.owner.Writes, c.owner.Catalog, c.owner.Savepoints = c.nextWrites, c.nextJournal, c.nextSaves
				c.owner.GinRevision++
			} else {
				c.twoPhase.Writes, c.twoPhase.Catalog = c.nextWrites, c.nextJournal
				c.twoPhase.GinRevision++
			}
		}
		r.s.Stage.Rows, r.s.OwnWrites, r.s.Catalog = r.nextStage, r.nextOwn, r.nextJournal
		r.h.host().UnlockHeapStatisticsCohort(locked)
		return storage.GinPageEstimate(r.incidences), nil
	}
}

func sameGinWriteMaps(a, b map[ids.ObjectAddress][]storage.RowVersion) bool {
	if len(a) != len(b) {
		return false
	}
	for address, rows := range a {
		next, ok := b[address]
		if !ok || !storage.SameVersionRoot(rows, next) {
			return false
		}
	}
	return true
}
