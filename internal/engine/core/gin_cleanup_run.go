package core

import (
	"fmt"
	"maps"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/sqltype"
	"stuntgres/internal/util"
)

// ginCleanupRun is the run of one gin_clean_pending_list call after its target
// was authorized and its relation lock acquired: the target index and the
// statement it runs in. It lives in one GinCleanPendingList call.
type ginCleanupRun struct {
	h       *functionHost
	s       *StatementScope
	e       *Engine
	address ids.ObjectAddress
	target  *catalog.Relation
	ref     ids.ObjectRef
	ginCleanupAttempt
}

// ginCleanupAttempt is what one attempt of the GIN cleanup retry loop captures
// under the heap-statistics cohort lock and prepares without it: the locked
// transaction owners, the storage and catalog roots its fence compares, the
// captured owner and two-phase states, the prepared replacements and the page
// estimate. Every attempt starts from a zero ginCleanupAttempt.
type ginCleanupAttempt struct {
	owners        []*session.TransactionOwner
	parentAddress ids.ObjectAddress
	store         *storage.Relation
	root          *storage.IndexRoot
	catalogState  *catalog.State
	frontier      ids.CommitSeq
	generation    uint64
	ends          *storage.DeletionRoot
	rows          []storage.RowVersion
	committedRoot *storage.IndexRoot
	nextRoots     map[ids.ObjectAddress]*storage.IndexRoot
	captures      []ginOwnerCapture
	ownerRefs     []ids.TxRef
	ownerStates   []session.TxState
	ownerCatalogs []*session.Journal
	preparedCount int
	stage         map[ids.ObjectAddress][]storage.RowVersion
	own           map[ids.ObjectAddress][]storage.RowVersion
	journal       *session.Journal
	preparation   index.GinMaintenance
	authorities   []index.GinMaintenanceAuthority
	incidences    int64
	nextStage     map[ids.ObjectAddress][]storage.RowVersion
	nextOwn       map[ids.ObjectAddress][]storage.RowVersion
	nextJournal   *session.Journal
}

// captureLocked rechecks the authorization and the target index and captures
// the storage and index roots, the cohort's transaction owners and two-phase
// transactions whose private rows share the index's heap, and the GIN
// maintenance authorities of their journals. It returns false when the index
// is not valid. It runs under the heap-statistics cohort lock and does not
// release it.
func (r *ginCleanupRun) captureLocked() (bool, error) {
	auth, err := r.s.callableAuthorizationLocked(r.e)
	if err == nil && (r.ref.Epoch != auth.Catalog.Epoch() || auth.Catalog.Get(r.address) != r.target) {
		err = ids.ErrCatalogReplaced
	}
	if err == nil {
		r.h.host().MarkTemporaryTargetLocked(r.ref)
		err = ginMaintenanceTarget(auth, r.target, false, r.s.Op.Session.SessionToken)
	}
	if err != nil {
		return false, err
	}
	if !r.target.SQLIndex.Valid {
		return false, nil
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
		return false, ids.ErrCatalogReplaced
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
		r.ownerCatalogs[i] = owner.Journal()
	}
	r.preparedCount = r.e.twoPhase.Len()
	seen := make(map[ids.TxRef]bool, len(r.owners))
	eligible := func(ref ids.TxRef, journal *session.Journal) bool {
		return ref.Domain() == r.s.TxRef.Domain() && ref.Epoch() == r.s.TxRef.Epoch() && r.e.PrivateStorageLocked(journal, r.parentAddress) == r.store
	}
	for _, owner := range r.owners {
		if (owner.State == session.TxActive || owner.State == session.TxImplicit) && eligible(owner.Ref, owner.Journal()) {
			seen[owner.Ref] = true
			r.captures = append(
				r.captures,
				ginOwnerCapture{
					owner:    owner,
					ref:      owner.Ref,
					revision: owner.GinRevision,
					writes:   owner.Writes,
					journal:  owner.Journal(),
					saves:    owner.Savepoints,
					deletes:  owner.Deletes,
				},
			)
			capture := &r.captures[len(r.captures)-1]
			for _, saved := range owner.Savepoints {
				capture.eligibleSaves = append(capture.eligibleSaves, eligible(owner.Ref, saved.Journal()))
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
	r.stage, r.own, r.journal = r.s.Stage.Rows, r.s.OwnWrites, r.s.StatementCatalog()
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
				captureAuthority(saved.Journal())
				captureAuthority(saved.StatementCatalog)
			}
		}
	}
	return true, nil
}

// prepareCleanup prepares the cleanup without the lock: it authorizes the
// captured journals, builds the next index root and the replaced private rows,
// journals and savepoints of every captured owner and of the statement, and
// counts the pending-list incidences of the page estimate.
func (r *ginCleanupRun) prepareCleanup() error {
	for _, authority := range r.authorities {
		if err := r.preparation.Authorize(authority); err != nil {
			return err
		}
	}
	nextRoot, err := r.preparation.Root(r.root)
	if err != nil {
		return err
	}
	if r.nextRoots != nil {
		r.nextRoots[r.address] = nextRoot
	}
	// Authenticate every live journal before memoizing any produced row alias.
	for _, capture := range r.captures {
		if _, err := r.preparation.Journal(capture.journal); err != nil {
			return err
		}
		for i, saved := range capture.saves {
			if !capture.eligibleSaves[i] {
				continue
			}
			if _, err := r.preparation.Journal(saved.Journal()); err != nil {
				return err
			}
			if _, err := r.preparation.Journal(saved.StatementCatalog); err != nil {
				return err
			}
		}
	}
	if _, err := r.preparation.Journal(r.journal); err != nil {
		return err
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
			return err
		}
		c.nextWrites, err = r.preparation.Writes(c.writes)
		if err == nil {
			c.nextJournal, err = r.preparation.Journal(c.journal)
		}
		if err != nil {
			return err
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
				var journal *session.Journal
				journal, err = r.preparation.Journal(saved.Journal())
				mapped.InstallJournal(journal)
			}
			if err == nil {
				mapped.StatementCatalog, err = r.preparation.Journal(saved.StatementCatalog)
			}
			if err != nil {
				return err
			}
			if !storage.SameVersionRoot(mapped.Writes[r.parentAddress], saved.Writes[r.parentAddress]) ||
				mapped.Journal() != saved.Journal() ||
				mapped.StatementCatalog != saved.StatementCatalog {
				if !c.changed || len(c.nextSaves) != 0 && &c.nextSaves[0] == &c.saves[0] {
					c.nextSaves = slices.Clone(c.saves)
				}
				c.nextSaves[j] = mapped
				c.changed = true
			}
		}
		if c.changed && c.revision == ^uint64(0) {
			return fmt.Errorf("stuntgres: GIN representation revision exhausted")
		}
	}
	if err := count(r.stage, r.s.Stage.Deletes); err != nil {
		return err
	}
	r.nextStage, err = r.preparation.Writes(r.stage)
	if err != nil {
		return err
	}
	r.nextOwn, err = r.preparation.Writes(r.own)
	if err != nil {
		return err
	}
	r.nextJournal, err = r.preparation.Journal(r.journal)
	if err != nil {
		return err
	}
	for _, batch := range private {
		deferred, err := storage.BuildGin(r.s.Op.Context(), batch.bindings, batch.entries, r.s.Input)
		if err != nil {
			return err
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
		return err
	}
	return nil
}

// fenceLocked rechecks everything the attempt captured and, when nothing
// changed, installs the next index roots and the replaced private rows of the
// captured owners and of the statement. It reports whether something changed,
// so that a new attempt must start. It runs under the heap-statistics cohort
// lock and does not release it.
func (r *ginCleanupRun) fenceLocked(locked []*session.TransactionOwner) (bool, error) {
	auth, err := r.s.callableAuthorizationLocked(r.e)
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
			changed = changed || owner.Ref != r.ownerRefs[i] || owner.State != r.ownerStates[i] || owner.Journal() != r.ownerCatalogs[i]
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
				owner.Journal() != c.journal ||
				!sameGinWriteMaps(owner.Writes, c.writes) ||
				!maps.Equal(owner.Deletes, c.deletes) ||
				len(owner.Savepoints) != len(c.saves)
			if !changed {
				for i, saved := range c.saves {
					now := owner.Savepoints[i]
					changed = changed ||
						now.Serial != saved.Serial ||
						now.Journal() != saved.Journal() ||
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
		return false, err
	}
	if changed {
		return true, nil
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
			c.owner.Writes, c.owner.Savepoints = c.nextWrites, c.nextSaves
			c.owner.InstallJournal(c.nextJournal)
			c.owner.GinRevision++
		} else {
			c.twoPhase.Writes, c.twoPhase.Catalog = c.nextWrites, c.nextJournal
			c.twoPhase.GinRevision++
		}
	}
	r.s.Stage.Rows, r.s.OwnWrites = r.nextStage, r.nextOwn
	r.s.InstallCatalog(r.nextJournal)
	return false, nil
}
