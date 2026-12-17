package view

import (
	"fmt"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/sqlstate"
)

type updatableLayer struct {
	Relation   *catalog.Relation
	Project    *plan.ProjectNode
	Source     *catalog.Relation
	Leaf       stored.ViewLeaf
	SourceRef  ids.ObjectRef
	Direct     []int
	Predicate  []expr.Expr
	Occurrence int
}

func resolveUpdatableLayer(
	read catalog.Read,
	relation *catalog.Relation,
	leafCheck func(sourceLeaf stored.ViewLeaf) error,
	predicates bool,
) (updatableLayer, string, error) {
	layer := updatableLayer{Relation: relation}
	definition := stored.ViewOf(relation)
	if definition == nil {
		return layer, "", ids.ErrCatalogReplaced
	}
	var (
		project    *plan.ProjectNode
		sourceNode *plan.SourceNode
		predicate  []expr.Expr
		reason     string
	)
	if predicates {
		project, sourceNode, predicate, reason = stored.ViewWriteShape(relation)
	} else {
		project, sourceNode, reason = stored.ViewUpdatabilityShape(relation)
	}
	if reason != "" {
		return layer, reason, nil
	}
	layer.Project = project
	layer.Predicate = predicate
	layer.Occurrence = sourceNode.Occurrence
	if sourceNode.Occurrence < 0 || sourceNode.Occurrence >= len(definition.Sources()) {
		return layer, "", ids.ErrCatalogReplaced
	}
	leaf := definition.Sources()[sourceNode.Occurrence]
	layer.Leaf = leaf
	use, err := stored.ViewUseReference(read, relation, leaf.Ref)
	if err != nil {
		return layer, "", err
	}
	layer.SourceRef = use
	source, ok := read.Relation(leaf.Ref.Address)
	if !ok {
		return layer, "", ids.ErrCatalogReplaced
	}
	layer.Source = source
	if leafCheck != nil {
		if err := leafCheck(leaf); err != nil {
			return layer, "", err
		}
	}
	direct := make([]int, len(project.Expressions))
	for i, expression := range project.Expressions {
		direct[i] = -1
		column, ok := stored.ViewDirectColumn(expression)
		if !ok || !stored.SameViewRelation(column.Origin, leaf.Ref) {
			continue
		}
		slot, err := StableViewSlot(source, leaf, column.Slot)
		if err != nil {
			return layer, "", err
		}
		if slot >= len(source.Attributes) || source.Attributes[slot] <= 0 {
			return layer, "", ids.ErrCatalogReplaced
		}
		direct[i] = slot
	}
	layer.Direct = direct
	return layer, "", nil
}

func (layer *updatableLayer) mapTargets(b *analyze.Binding, targets []int, operation string) ([]int, error) {
	for slot, mapped := range layer.Direct {
		if mapped < 0 {
			for _, target := range targets {
				if target == slot {
					return nil, viewComputedWriteError(layer.Relation, operation, slot)
				}
			}
		}
	}
	mapped := make([]int, len(targets))
	for i, target := range targets {
		if target < 0 || target >= len(layer.Direct) {
			return nil, ids.ErrCatalogReplaced
		}
		mapped[i] = layer.Direct[target]
		for j, prior := range mapped[:i] {
			if prior == mapped[i] {
				partial := false
				if b.Update != nil {
					partial = len(b.Update.ArrayTargets) != 0 && b.Update.ArrayTargets[i] != nil && b.Update.ArrayTargets[j] != nil
				} else {
					partial = len(b.ArrayTargets) != 0 && b.ArrayTargets[i] != nil && b.ArrayTargets[j] != nil
				}
				if !partial {
					return nil, sqlstate.New("42601", fmt.Sprintf("multiple assignments to same column %q", layer.Source.Columns[prior].Name))
				}
			}
		}
	}
	return mapped, nil
}
