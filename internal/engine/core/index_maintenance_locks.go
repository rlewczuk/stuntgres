package core

import (
	"slices"
	"strings"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/schemadef"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

func (s *StatementScope) acquireIndexMaintenance(stmt parser.Statement) error {
	e := s.Engine()
	if drop, ok := stmt.(*parser.DropIndex); ok && drop.Concurrent.Character != 0 {
		if err := s.concurrentUtilityEligibility("DROP INDEX CONCURRENTLY", "subtransaction"); err != nil {
			return err
		}
	}
	if reindex, ok := stmt.(*parser.Reindex); ok {
		params, err := index.DecodeReindexOptions(reindex)
		if err != nil {
			return err
		}
		if params.Concurrent {
			if err := s.concurrentUtilityEligibility("REINDEX CONCURRENTLY", "subtransaction"); err != nil {
				return err
			}
		}
		if params.HasTablespace {
			e.Mu.Lock()
			var tsErr error
			if s.TxRef.Epoch() != e.Catalog.State.Epoch() {
				tsErr = ids.ErrCatalogReplaced
			} else if auth, err := e.StatementAuthorizationLocked(s.Op, stmt); err != nil {
				tsErr = err
			} else if tsRef, err := schemadef.TablespaceRef(auth.View, params.Tablespace); err != nil {
				tsErr = err
			} else {
				tsErr = schemadef.CheckAlterTablespaceCreate(auth.View, auth, tsRef)
			}
			e.Mu.Unlock()
			if tsErr != nil {
				return tsErr
			}
		}
		global := reindex.Kind.Text == "schema" || reindex.Kind.Text == "database" || reindex.Kind.Text == "system"
		if global {
			if err := s.concurrentUtilityEligibility("REINDEX "+strings.ToUpper(reindex.Kind.Text), "subtransaction"); err != nil {
				return err
			}
			if reindex.Kind.Text == "system" && params.Concurrent {
				return sqlstate.New("0A000", "cannot reindex system catalogs concurrently")
			}
		}
		if global || params.Concurrent {
			if s.ReplacementRead {
				e.ReplacementMu.RUnlock()
				s.ReplacementRead = false
			}
			return nil
		}
	}
	names, ifExists, drop, err := index.MaintenanceNames(stmt)
	if err != nil {
		return err
	}
	g := &index.MaintenanceGrant{Descriptors: make(map[ids.ObjectAddress]*catalog.Relation)}
	e.Mu.Lock()
	fail := func(err error) error { e.Mu.Unlock(); return err }
	if s.TxRef.Epoch() != e.Catalog.State.Epoch() {
		return fail(ids.ErrCatalogReplaced)
	}
	auth, err := e.StatementAuthorizationLocked(s.Op, stmt)
	if err != nil {
		return fail(err)
	}
	for _, name := range names {
		ref, err := e.ResolveRelationReference(auth, name, true)
		if err := g.AddTarget(auth.Catalog, name, ref, err, err != nil && table.RenameMissing(err), drop, ifExists); err != nil {
			return fail(err)
		}
	}
	if err := g.CollectGroup(auth.View, auth, auth.Catalog, stmt, partitionReplayAllowed(s.Op, auth)); err != nil {
		return fail(err)
	}
	if _, isReindex := stmt.(*parser.Reindex); isReindex && len(g.Parents) > 0 {
		if table.VacuumForeignTemp(auth.Catalog, s.Op.Session.SessionToken, g.Descriptors[g.Parents[0].Address]) {
			return fail(sqlstate.New("0A000", "cannot reindex temporary tables of other sessions"))
		}
	}
	if v, ok := g.NeedsAttach(stmt); ok {
		ref, err := e.ResolveRelationReference(auth, v.Partition, true)
		if err != nil {
			return fail(err)
		}
		if err := g.AddAttach(s.Op.Context(), auth.Catalog, ref); err != nil {
			return fail(index.DefaultClassDiagnostic(DDLHost{E: e, Op: s.Op}, auth, err))
		}
	}
	if err := g.FinishPlan(auth.View, stmt); err != nil {
		return fail(err)
	}
	s.indexes().Maintenance = g
	e.Mu.Unlock()
	if s.ReplacementRead {
		e.ReplacementMu.RUnlock()
		s.ReplacementRead = false
	}
	g.SortLockOrder()
	policy := ordinaryLockPolicy(s.Op)
	acquire := func(ref ids.ObjectRef, mode lock.Mode) error {
		request, err := e.Locks.StartAcquire(s.Op.Context(), s.LockTicket, lock.Resource{ObjectRef: ref}, mode, policy)
		if request != nil {
			err = request.Wait()
		}
		if err != nil {
			return err
		}
		e.Mu.Lock()
		defer e.Mu.Unlock()
		auth, err := e.StatementAuthorizationLocked(s.Op, stmt)
		if err != nil {
			return err
		}
		if s.TxRef.Epoch() != e.Catalog.State.Epoch() {
			return ids.ErrCatalogReplaced
		}
		if g.ConcurrentDrop {
			target := g.Targets[0]
			if target.Domain() != auth.CatalogOwner.Domain || target.Epoch != auth.Catalog.Epoch() {
				return ids.ErrCatalogReplaced
			}
			name := names[0]
			currentTarget, lookupErr := e.ResolveRelationReference(auth, name, true)
			if currentTarget != target || lookupErr != nil {
				// Recheck the original spelling after the lock grant without
				// adopting a different incarnation that now owns the name.
				if !table.RenameMissing(lookupErr) {
					return ids.ErrCatalogReplaced
				}
				for address, observed := range g.Descriptors {
					if address != target.Address {
						if current, ok := auth.Catalog.Relation(address); !ok || current != observed {
							return ids.ErrCatalogReplaced
						}
					}
				}
				// The original name can disappear by removal or rename.
				*g = index.MaintenanceGrant{}
				return g.AddTarget(auth.Catalog, name, ids.ObjectRef{}, lookupErr, true, drop, ifExists)
			}
		}
		if err := g.Check(auth.View, auth, stmt, false, partitionReplayAllowed(s.Op, auth)); err != nil {
			return err
		}
		for address, observed := range g.Descriptors {
			current := auth.Catalog.MustRelation(address)
			if g.Partition && current != observed {
				return ids.ErrCatalogReplaced
			}
			g.Descriptors[address] = current
		}
		return nil
	}
	parentMode := g.ParentMode(drop)
	for _, ref := range g.Parents {
		if err := acquire(ref, parentMode); err != nil {
			return err
		}
	}
	if ref := g.ConcurrentDropParentIndex; ref != (ids.ObjectRef{}) {
		if err := acquire(ref, lock.AccessExclusive); err != nil {
			return err
		}
	}
	indexMode := lock.AccessExclusive
	if g.ConcurrentDrop {
		indexMode = lock.ShareUpdateExclusive
	}
	for _, ref := range g.Indexes {
		if err := acquire(ref, indexMode); err != nil {
			return err
		}
	}
	if ref, mode, ok := g.AlterTarget(stmt); ok {
		if !slices.Contains(g.Indexes, ref) {
			if err := acquire(ref, mode); err != nil {
				return err
			}
		}
		s.LockedRef = ref
		s.LockedDescriptor = g.Descriptors[ref.Address]
		s.lockedIdentityOnly = true
	}
	return nil
}
