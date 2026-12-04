package view

import (
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/table"
)

// QueryTableRefs authorizes every executable view occurrence of leaves, then
// expands view bases, partitions and inheritance children into the stored
// relations to capture, appended to refs. Capture callers pass any
// already-required target refs, preserving a single statement frontier. The
// caller has checked that a's catalog belongs to the engine; a reference of
// another domain or epoch is replaced.
// Physical collection can use a retained source topology rather than the
// authorization catalog. A source check admitting a partition occurrence
// admits its whole topology; stored views and ordinary inheritance recurse.
func QueryTableRefs(
	a access.View,
	env RelationAdmission,
	invoker authorization.PrincipalRef,
	leaves []exec.Leaf,
	refs []ids.ObjectRef,
	token ids.SessionToken,
	inherited plan.RowMark,
	restricted settings.RestrictedRelationKinds,
	sourceTopology catalog.Read,
	checkSource func(catalog.Read, *catalog.Relation) error,
) ([]ids.ObjectRef, error) {
	read := a.Catalog
	domain := read.CatalogOwner().Domain
	// Authorize every executable view occurrence before admitting any physical
	// source or target. Only the recursion path detects cycles; shared views
	// retain each occurrence's row marks without a permission cache.
	var active []ids.ObjectRef
	var authorize func(ids.ObjectRef, authorization.PrincipalRef, plan.RowMark) error
	authorize = func(ref ids.ObjectRef, sourceInvoker authorization.PrincipalRef, mark plan.RowMark) error {
		relation, ok := read.Relation(ref.Address)
		if !ok || ref.Domain() != domain || ref.Epoch != read.Epoch() {
			return ids.ErrCatalogReplaced
		}
		if relation.RelationKind != catalog.ViewRelation {
			return nil
		}
		for _, prior := range active {
			if prior == ref {
				return nil
			}
		}
		mark = exec.EffectiveQueryRowMark(relation, mark)
		if err := AuthorizeSource(a, env, ref, stored.ViewOf(relation), sourceInvoker, mark, restricted); err != nil {
			return err
		}
		active = append(active, ref)
		defer func() { active = active[:len(active)-1] }()
		for i, child := range stored.ViewOf(relation).Sources() {
			if child.AnalysisOnly {
				continue
			}
			use, err := stored.ViewUseReference(read, relation, child.Ref)
			if err != nil {
				return err
			}
			// Nested invoker views retain this occurrence's original invoker;
			// each definer view selects its own owner in the canonical check.
			if err := authorize(use, sourceInvoker, stored.ViewLeafRowMark(stored.ViewOf(relation), i, mark)); err != nil {
				return err
			}
		}
		return nil
	}
	for _, leaf := range leaves {
		if !leaf.AnalysisOnly {
			principal := leaf.Principal
			if principal == (authorization.PrincipalRef{}) {
				principal = invoker
			}
			if err := authorize(leaf.Ref, principal, plan.MergeQueryRowMark(inherited, leaf.Mark)); err != nil {
				return nil, err
			}
		}
	}
	for _, ref := range refs {
		relation, ok := read.Relation(ref.Address)
		if !ok || ref.Domain() != domain || ref.Epoch != read.Epoch() {
			return nil, ids.ErrCatalogReplaced
		}
		if err := access.CheckTemporaryStorageAccess(read, relation, token); err != nil {
			return nil, err
		}
	}
	if sourceTopology.State() != nil {
		read = sourceTopology
	}
	var visited map[ids.ObjectRef]bool
	var collect func(ref ids.ObjectRef, only, check bool) error
	collect = func(ref ids.ObjectRef, only, check bool) error {
		relation, ok := read.Relation(ref.Address)
		if !ok || ref.Domain() != domain || ref.Epoch != read.Epoch() {
			return ids.ErrCatalogReplaced
		}
		if check {
			if err := checkSource(read, relation); err != nil {
				return err
			}
		}
		if relation.RelationKind == catalog.ViewRelation {
			if visited[ref] {
				return nil
			}
			if visited == nil {
				visited = make(map[ids.ObjectRef]bool)
			}
			visited[ref] = true
			for _, child := range stored.ViewOf(relation).Sources() {
				if child.AnalysisOnly {
					continue
				}
				use, err := stored.ViewUseReference(read, relation, child.Ref)
				if err != nil {
					return err
				}
				if err := collect(use, child.Only, check); err != nil {
					return err
				}
			}
		}
		if relation.Partition != nil && !only {
			for _, address := range relation.Partition.Children {
				child, ok := read.Relation(address)
				if !ok {
					return ids.ErrCatalogReplaced
				}
				if err := collect(ref.Domain().Ref(ref.Epoch, address), child.Partition == nil, false); err != nil {
					return err
				}
			}
		}
		if (relation.RelationKind == catalog.TableRelation || relation.RelationKind == catalog.ForeignRelation) && !only {
			return table.InheritanceQueryClosure(read, relation, token, func(physical *catalog.Relation) error {
				child := ref
				child.Address = physical.Address()
				return collect(child, true, check && child != ref)
			})
		}
		if relation.RelationKind.Stored() {
			if err := access.CheckTemporaryStorageAccess(read, relation, token); err != nil {
				return err
			}
			for _, prior := range refs {
				if prior == ref {
					return nil
				}
			}
			refs = append(refs, ref)
		}
		return nil
	}
	for _, leaf := range leaves {
		if leaf.AnalysisOnly {
			continue
		}
		if err := collect(leaf.Ref, leaf.Only, checkSource != nil); err != nil {
			return nil, err
		}
	}
	return refs, nil
}
