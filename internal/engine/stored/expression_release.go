package stored

import (
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
)

// The type-aware path carries release metadata through the existing retag
// rebuild. Owner-row and reference-only copies have no provider retagging;
// attach only the immutable metadata, keeping the original concrete node.
func (m *ViewQueryRemapper) setRemappedRelease(node expr.Expr) (expr.Expr, error) {
	original := plan.ExpressionNodeTree(node)
	if original == nil {
		return node, nil
	}
	root, err := m.remapRelease(original)
	if err != nil || root == original {
		return node, err
	}
	if composite, ok := node.(expr.Composite); ok {
		info := expr.InfoOf(node)
		info.ReleaseTree = root
		return expr.Substitute(composite, info, composite.Children())
	}
	switch n := node.(type) {
	case plan.ParameterExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.ColumnExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.SystemAttributeExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.ReturningColumnExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.ReturningWholeRowExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.LiteralExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.AssignmentValueExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.RowExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.FieldExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.ArrayExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.SubscriptExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.SubqueryExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.UpdateOutputExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.DomainValueExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.MergeActionExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.GroupExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.AggregateExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.GroupingExpr:
		n.ReleaseTree = root
		return n, nil
	case *plan.WindowExpr:
		copy := *n
		copy.ReleaseTree = root
		return &copy, nil
	case plan.CachedOrderExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.CollationExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.CoercionExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.BitwiseExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.ArithmeticExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.SelectedOperatorExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.UnnestExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.LikeExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.RowComparisonExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.ScalarArrayComparisonExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.ComparisonExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.NullTestExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.TruthTestExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.DistinctExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.LogicalExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.ConditionalExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.CaseExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.HstoreComparisonExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.CitextComparisonExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.CitextPatternExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.CubeComparisonExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.EarthCheckExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.ExtensionPathsExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.InstalledPageinspectExpr:
		n.ReleaseTree = root
		return n, nil
	case plan.InstalledTextExpr:
		n.ReleaseTree = root
		return n, nil
	default:
		return nil, fmt.Errorf("stuntgres: unsupported node-tree metadata carrier %T", node)
	}
}
