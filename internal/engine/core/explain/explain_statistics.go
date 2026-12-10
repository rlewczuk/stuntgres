package explain

import (
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/table"
)

// Source statistics use only metadata in the admitted catalog window. Hierarchy
// identities follow the same metadata closure as query admission; no source is
// opened, counted, captured or sampled.
// The boolean identifies a retained whole-source inherited population, which a
// foreign provider's local relation size must not replace.
func (r *Renderer) sourceStatistics(tree *Tree, source *plan.SourceNode, relation *catalog.Relation) (float64, bool, error) {
	only := r.scope.targetOnly && relation.Address() == r.scope.policyTarget
	if source.Occurrence >= 0 && source.Occurrence < len(r.scope.leaves) {
		leaf := r.scope.leaves[source.Occurrence]
		if leaf.Ref.Address == source.Ref.Address {
			only = leaf.Only
		}
	}
	read := r.host.PartitionCatalog(r.scope.auth.Catalog)
	var rows float64
	var names []string
	var identities []map[string]any
	var physicals []*catalog.Relation
	visit := func(physical *catalog.Relation) error {
		if r.scope.scanFilter != nil && r.scope.scanFilter.Child == source {
			physicals = append(physicals, physical)
		}
		names = append(names, r.objectName(physical.Namespace(), physical.Name()))
		if r.options.Structured() {
			identity := &Tree{}
			r.relationProperties(identity, physical, physical.Name())
			identities = append(identities, identity.properties)
		}
		estimate := PlannerSourceRows(r.statisticsStorage(physical.Address()))
		if metadata := r.statisticsMetadata(physical.Address()); metadata != nil && metadata.ForeignAnalyze != nil {
			estimate = metadata.ForeignAnalyze.TotalRows
		}
		rows = min(plan.ExplainEstimateLimit, rows+estimate)
		return nil
	}
	var partitionTree func(*catalog.Relation) error
	partitionTree = func(parent *catalog.Relation) error {
		if parent.RelationKind != catalog.PartitionedRelation {
			return visit(parent)
		}
		if only {
			return nil
		}
		for _, address := range parent.Partition.Children {
			child, ok := read.Relation(address)
			if !ok {
				return ids.ErrCatalogReplaced
			}
			if err := partitionTree(child); err != nil {
				return err
			}
		}
		return nil
	}
	var err error
	if relation.RelationKind == catalog.PartitionedRelation {
		err = partitionTree(relation)
	} else if (relation.RelationKind == catalog.TableRelation || relation.Foreign != nil) && !only {
		err = table.InheritanceQueryClosure(read, relation, r.host.Operation().Session.SessionToken, visit)
	} else {
		err = visit(relation)
	}
	if err != nil {
		return 0, false, err
	}
	if len(names) > 1 || relation.RelationKind == catalog.PartitionedRelation {
		tree.details = append(tree.details, "Planned Sources: "+strings.Join(names, ", "))
		r.property(tree, "Planned Sources", identities)
	}
	if err := r.sourcePruningRelock(tree, source, relation, read, physicals, !only && (len(physicals) > 1 || relation.Partition != nil)); err != nil {
		return 0, false, err
	}
	if !only && (relation.Partition != nil || catalog.InheritanceHasChildren(read, relation.Address())) {
		metadata := r.statisticsMetadata(relation.Address())
		if metadata != nil && metadata.InheritedScanned {
			return min(plan.ExplainEstimateLimit, metadata.InheritedTuples), true, nil
		}
	}
	return rows, false, nil
}

// filterEstimateRelock captures only immutable column metadata. Comparisons are
// detached from Engine.Mu just like collection; no expression is executed.
func (r *Renderer) filterEstimateRelock(
	context plan.Node,
	predicate expr.Expr,
	estimate plan.ExplainEstimate,
	inputRows float64,
) (plan.ExplainEstimate, error) {
	var inputs []plan.ColumnStatisticInput
	imported := false
	plan.WalkExpression(predicate, func(expression expr.Expr) {
		column, ok := expression.(plan.ColumnExpr)
		if !ok || column.Virtual != nil || column.Origin.Address.SubID <= 0 {
			return
		}
		address := column.Origin.Address
		attribute := address.SubID
		address.SubID = 0
		relation, ok := r.scope.auth.Catalog.Relation(address)
		if !ok || column.Origin.Epoch != r.scope.auth.Catalog.Epoch() {
			return
		}
		owner := context
		if frame := r.scope.frames[column.Frame]; frame != nil && !explainContains(frame, context) {
			owner = frame
		}
		source, slot := explainStatisticSource(owner, column.Slot)
		if source == nil || source.Ref.Address != address || slot != relation.IndexForAttribute(attribute) {
			return
		}
		if column.QueryOccurrence != 0 && column.QueryOccurrence != source.Occurrence+1 {
			return
		}
		only := r.scope.targetOnly && address == r.scope.policyTarget
		if source.Occurrence >= 0 && source.Occurrence < len(r.scope.leaves) {
			only = r.scope.leaves[source.Occurrence].Only
		}
		inherited := !only && (relation.Partition != nil || catalog.InheritanceHasChildren(r.scope.auth.Catalog, address))
		metadata := r.statisticsMetadata(address)
		facts := session.ResolveStatistics(r.host.PendingCatalog(), address, metadata, relation, r.scope.auth.Catalog)
		if facts != nil {
			if fact := facts.Columns[storage.StatisticsKey{Attribute: attribute, Inherited: inherited}]; fact != nil {
				imported = imported || fact.Imported != nil
				population := PlannerSourceRows(r.statisticsStorage(address))
				if metadata != nil && metadata.ForeignAnalyze != nil {
					population = metadata.ForeignAnalyze.TotalRows
				}
				if inherited && metadata != nil && metadata.InheritedScanned {
					population = min(plan.ExplainEstimateLimit, metadata.InheritedTuples)
				}
				inputs = append(inputs, plan.ColumnStatisticInput{Column: column, Statistics: fact, SourceRows: population})
			}
		}
	})
	if len(inputs) == 0 {
		return estimate, nil
	}
	var rows float64
	var known bool
	err := r.host.RunOffLockRelock(false, func() error {
		var err error
		rows, known, err = plan.EstimateSelectivityRows(r.host.Context(), predicate, inputs, inputRows)
		return err
	})
	if err == nil && known {
		estimate.Rows = min(plan.ExplainEstimateLimit, max(0, rows))
		// Imported planner facts use PostgreSQL's minimum row estimate for
		// a nonempty input, including an explicitly supplied zero fraction.
		// Wholly measured exact-count estimates retain their existing path.
		if imported && inputRows > 0 {
			estimate.Rows = max(1, estimate.Rows)
		}
	}
	return estimate, err
}

// Existing committed maintenance is nontransactional, even when this statement
// sees a private DDL row projection. New objects have only their private owner.
func (r *Renderer) statisticsStorage(address ids.ObjectAddress) *storage.Relation {
	if store := r.host.EngineStorageLocked().Relations[address]; store != nil {
		return store
	}
	return r.host.PrivateStorageLocked(address)
}

func (r *Renderer) statisticsMetadata(address ids.ObjectAddress) *storage.RelationMetadata {
	return session.ResolveRelationMetadata(r.host.PendingCatalog(), r.host.EngineStorageLocked().RelationMetadata, address)
}

// Ordinary stored-column bindings use frame/slot identity; QueryOccurrence is
// populated only for virtual recipes. Follow actual input coordinates rather
// than choosing an occurrence by relation name (which would mix self-joins).
func explainStatisticSource(root plan.Node, slot int) (*plan.SourceNode, int) {
	if root == nil || slot < 0 || slot >= len(root.Schema()) {
		return nil, 0
	}
	switch node := root.(type) {
	case *plan.SourceNode:
		return node, slot
	case *plan.JoinNode:
		if slot < node.LeftWidth {
			return explainStatisticSource(node.Left, slot)
		}
		if slot < node.LeftWidth+node.RightWidth {
			return explainStatisticSource(node.Right, slot-node.LeftWidth)
		}
	case *plan.FilterNode:
		return explainStatisticSource(node.Child, slot)
	case *plan.SortNode:
		return explainStatisticSource(node.Child, slot)
	case *plan.LimitNode:
		return explainStatisticSource(node.Child, slot)
	case *plan.RowLockNode:
		return explainStatisticSource(node.Child, slot)
	case *plan.EvaluationNode:
		return explainStatisticSource(node.Child, slot)
	}
	return nil, 0
}
