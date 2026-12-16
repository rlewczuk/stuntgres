package contrib

import (
	"fmt"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"

	"stuntgres/internal/engine/routine"
	"stuntgres/internal/sqlstate"
)

// Pageinspect captures only immutable catalog descriptors. No physical state or
// table rows are consulted. Engine.Mu protects admission, never byte decoding.
func (rt Runtime[A, H]) Pageinspect(n plan.InstalledPageinspectExpr, oid uint32) (exec.PageinspectDescriptor, error) {
	return capturePageinspect(rt.Host, n, oid, nil)
}

// PageinspectHeap captures the physical heap attribute facts of relation oid.
func (rt Runtime[A, H]) PageinspectHeap(n plan.InstalledPageinspectExpr, oid uint32) ([]sqltype.HeapStoredColumn, error) {
	var columns []sqltype.HeapStoredColumn
	_, err := capturePageinspect(rt.Host, n, oid, &columns)
	return columns, err
}

func capturePageinspect[A Authority](
	h pageinspectHost[A],
	n plan.InstalledPageinspectExpr,
	oid uint32,
	heap *[]sqltype.HeapStoredColumn,
) (exec.PageinspectDescriptor, error) {
	var empty exec.PageinspectDescriptor
	if err := h.Active(); err != nil {
		return empty, err
	}
	h.LockEngine()
	auth, err := h.RoutineAuthorizationLocked()
	if err == nil {
		err = pageinspectAuthority(auth.Access(), n)
	}
	var target *catalog.Relation
	var ref ids.ObjectRef
	if err == nil && (n.Member == "brin_page_items" || n.Member == "gist_page_items" || heap != nil) {
		ref = h.CatalogDomain().Ref(auth.Access().Catalog.Epoch(), ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: ids.OID(oid)})
		target, _ = auth.Access().Catalog.Relation(ref.Address)
		if target == nil {
			err = sqlstate.New("XX000", fmt.Sprintf("could not open relation with OID %d", oid))
		}
	}
	h.UnlockEngine()
	if err != nil || target == nil {
		return empty, err
	}
	var contribution lock.RelationContribution
	defer h.LockManager().ReleaseRelation(&contribution)
	if err := h.AcquireRelationContribution(ref, lock.AccessShare, &contribution); err != nil {
		return empty, err
	}
	if heap == nil && n.Member == "gist_page_items" {
		return captureGistPageinspect(h, n, ref, target)
	}
	h.LockOwnerEngine()
	defer h.UnlockOwnerEngine()
	auth, err = readmitPageinspectLocked(h, n, ref, target)
	if err != nil {
		return empty, err
	}
	read := auth.Access().Catalog
	if heap != nil {
		*heap, err = pageinspectHeapColumns(target)
		return empty, err
	}
	if target.RelationKind != catalog.IndexRelation || target.SQLIndex == nil {
		return empty, sqlstate.New("42809", fmt.Sprintf("\"%s\" is not an index", target.Name()))
	}
	if target.SQLIndex.Method != catalog.BrinMethod {
		return empty, sqlstate.New("42809", fmt.Sprintf("\"%s\" is not a BRIN index", target.Name()))
	}
	parent, ok := read.Relation(target.SQLIndex.Parent)
	if !ok {
		return empty, ids.ErrCatalogReplaced
	}
	bindings, err := index.BindBrinIndex(read, parent, target.SQLIndex)
	if err != nil {
		return empty, err
	}
	columns := make([]sqltype.BrinStoredColumn, len(bindings))
	for i, b := range bindings {
		storage, ok := read.LookupType(sqltype.ID(b.Class.StorageOID()))
		if !ok {
			return empty, fmt.Errorf("stuntgres: missing BRIN stored type")
		}
		columns[i], err = sqltype.BindBrinStoredColumn(b.Usage, b.Class, storage)
		if err != nil {
			return empty, err
		}
	}
	return exec.PageinspectDescriptor{Brin: columns}, nil
}

func readmitPageinspectLocked[A Authority](h Host[A], n plan.InstalledPageinspectExpr, ref ids.ObjectRef, target *catalog.Relation) (A, error) {
	auth, err := h.RoutineAuthorizationLocked()
	if err != nil {
		return auth, err
	}
	if err = pageinspectAuthority(auth.Access(), n); err != nil {
		return auth, err
	}
	read := auth.Access().Catalog
	if ref.Epoch != read.Epoch() || read.Get(ref.Address) != target {
		return auth, ids.ErrCatalogReplaced
	}
	h.MarkTemporaryTargetLocked(ref)
	return auth, nil
}

func pageinspectAuthority(auth access.View, n plan.InstalledPageinspectExpr) error {
	current, ok := auth.Catalog.Procedure(n.Ref.Address)
	if !ok || n.RoutineReference != n.Procedure || !routine.SameRoutineDeclaration(current, n.Procedure) {
		return ids.ErrCatalogReplaced
	}
	if _, err := routine.ValidateStoredRoutineDescriptor(auth.Catalog, n.Procedure); err != nil {
		return err
	}
	if err := extension.ValidatePageinspectIdentity(auth.Catalog, current, n.Ref); err != nil {
		return err
	}
	symbol, err := extension.ProcedureSymbol(auth.Catalog, current)
	if err != nil {
		return err
	}
	if symbol != n.Member {
		return fmt.Errorf("stuntgres: invalid pageinspect call member")
	}
	actor, err := auth.Roles.Descriptor(auth.State.CurrentUser)
	if err != nil {
		return err
	}
	if !actor.Superuser {
		return sqlstate.New("42501", "must be superuser to use raw page functions")
	}
	return nil
}
