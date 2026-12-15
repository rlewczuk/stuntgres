package core

import (
	"cmp"
	"errors"
	"fmt"
	"slices"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/parser"

	"stuntgres/internal/sqlstate"
)

type explicitLockTarget struct {
	ref    ids.ObjectRef
	parent ids.ObjectAddress // Set for implicit partition descendants.
	name   string
	only   bool
}

func (s *StatementScope) acquireExplicitLocks(stmt *parser.LockTable) error {
	s.Owner.Mu.Lock()
	active := s.Owner.InTransactionBlock() || s.invocation.depth != 0
	s.Owner.Mu.Unlock()
	if !active {
		return sqlstate.New("25P01", "LOCK TABLE can only be used in transaction blocks")
	}
	e := s.Engine()
	mode := table.ExplicitLockMode(stmt.Mode)
	policy := ordinaryLockPolicy(s.Op)
	policy.NoWait = stmt.Nowait
	for _, target := range stmt.Targets {
		e.Mu.Lock()
		auth, err := e.StatementAuthorizationLocked(s.Op, stmt)
		var ref ids.ObjectRef
		if err == nil && s.TxRef.Epoch() != e.Catalog.State.Epoch() {
			err = ids.ErrCatalogReplaced
		}
		if err == nil {
			ref, err = e.ResolveRelationReference(auth, target.Name, true)
		}
		invoker := auth.State.CurrentUser
		e.Mu.Unlock()
		if err != nil {
			return err
		}
		relation := explicitLockTarget{ref: ref, name: catalog.ObjectNameText(target.Name), only: target.Only}
		if err := s.acquireExplicitRelation(stmt, relation, mode, policy, invoker, invoker, nil); err != nil {
			return err
		}
	}
	return nil
}

// View sources and partition descendants retain their original identities.
func (s *StatementScope) acquireExplicitRelation(
	stmt *parser.LockTable,
	target explicitLockTarget,
	mode lock.Mode,
	policy lock.Policy,
	actor, invoker authorization.PrincipalRef,
	ancestors []ids.ObjectRef,
) error {
	ref := target.ref
	for _, ancestor := range ancestors {
		if ancestor == ref {
			return nil
		}
	}
	e := s.Engine()
	e.Mu.Lock()
	_, _, err := s.inspectExplicitRelationLocked(stmt, target, mode, actor)
	e.Mu.Unlock()
	if err != nil {
		return err
	}
	request, err := e.Locks.StartAcquire(s.Op.Context(), s.LockTicket, lock.Resource{ObjectRef: ref}, mode, policy)
	if errors.Is(err, lock.ErrUnavailable) {
		return sqlstate.New("55P03", fmt.Sprintf("could not obtain lock on relation \"%s\"", target.name))
	}
	if request != nil {
		if s.ReplacementRead {
			e.ReplacementMu.RUnlock()
			s.ReplacementRead = false
		}
		err = request.Wait()
	}
	if err != nil {
		return err
	}
	e.Mu.Lock()
	d, read, err := s.inspectExplicitRelationLocked(stmt, target, mode, actor)
	var descendants []explicitLockTarget
	if err == nil && !target.only && target.parent == (ids.ObjectAddress{}) && d.Partition != nil {
		descendants, err = s.explicitPartitionDescendantsLocked(read, ref)
	}
	e.Mu.Unlock()
	if err != nil {
		return err
	}
	for _, child := range descendants {
		if err := s.acquireExplicitRelation(stmt, child, mode, policy, actor, invoker, ancestors); err != nil {
			return err
		}
	}
	if d.RelationKind != catalog.ViewRelation {
		return nil
	}
	principal := d.Owner
	if stored.ViewOf(d).Invoker() {
		principal = invoker
	}
	ancestors = append(ancestors, ref)
	for _, source := range stored.ViewOf(d).Sources() {
		e.Mu.Lock()
		view := e.PrivateCatalogLocked(s.PendingCatalog())
		child, ok := view.Relation(source.Ref.Address)
		use, useErr := stored.ViewUseReference(view, d, source.Ref)
		valid := ok && useErr == nil
		e.Mu.Unlock()
		if !valid {
			return ids.ErrCatalogReplaced
		}
		if child.RelationKind == catalog.MaterializedViewRelation {
			return analyze.TableKindError(child, "lock")
		}
		if child.RelationKind != catalog.TableRelation && child.RelationKind != catalog.PartitionedRelation && child.RelationKind != catalog.ViewRelation {
			continue
		}
		sourceTarget := explicitLockTarget{ref: use, name: child.Name(), only: source.Only}
		if err := s.acquireExplicitRelation(stmt, sourceTarget, mode, policy, principal, invoker, ancestors); err != nil {
			return err
		}
	}
	return nil
}

func (s *StatementScope) inspectExplicitRelationLocked(
	stmt *parser.LockTable, target explicitLockTarget, mode lock.Mode, actor authorization.PrincipalRef,
) (*catalog.Relation, catalog.Read, error) {
	e := s.Engine()
	ref := target.ref
	if ref.Domain() != e.Catalog.Domain || ref.Epoch != e.Catalog.State.Epoch() || s.TxRef.Epoch() != e.Catalog.State.Epoch() {
		return nil, catalog.Read{}, ids.ErrCatalogReplaced
	}
	auth, err := e.StatementAuthorizationLocked(s.Op, stmt)
	if err != nil {
		return nil, catalog.Read{}, err
	}
	d, ok := auth.Catalog.Relation(ref.Address)
	if !ok {
		return nil, catalog.Read{}, ids.ErrCatalogReplaced
	}
	if target.parent != (ids.ObjectAddress{}) {
		if d.Membership == nil || d.Membership.Parent != target.parent {
			return nil, catalog.Read{}, ids.ErrCatalogReplaced
		}
		// The named ancestor's grant authorizes locks on its partitions.
		return d, auth.Catalog, nil
	}
	if !target.only || d.View != nil {
		if err := table.InheritanceTargetGuard(auth.Catalog, d); err != nil {
			return nil, catalog.Read{}, err
		}
	}
	auth.State.CurrentUser = actor
	return d, auth.Catalog, table.CheckExplicitLock(auth.View, auth, ref, d, mode)
}

// Capture the tree at the root grant so waits cannot add newly attached
// descendants. Breadth-first traversal orders each sibling group by OID.
func (s *StatementScope) explicitPartitionDescendantsLocked(read catalog.Read, root ids.ObjectRef) ([]explicitLockTarget, error) {
	snapshot := s.PendingDetachSnapshot()
	targets := []explicitLockTarget{{ref: root}}
	for i := 0; i < len(targets); i++ {
		parent := read.MustRelation(targets[i].ref.Address)
		children := slices.Clone(partition.EffectiveChildren(read, parent, snapshot))
		slices.SortFunc(children, func(a, b ids.ObjectAddress) int {
			return cmp.Compare(a.ObjectID, b.ObjectID)
		})
		for _, address := range children {
			child, ok := read.Relation(address)
			if !ok {
				return nil, ids.ErrCatalogReplaced
			}
			targets = append(targets, explicitLockTarget{
				ref: root.Domain().Ref(root.Epoch, address), parent: parent.Address(), name: child.Name(),
			})
		}
	}
	return targets[1:], nil
}
