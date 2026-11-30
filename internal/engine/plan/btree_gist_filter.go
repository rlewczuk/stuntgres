package plan

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
)

// BtreeGiSTProbe retains the original selected comparison and operand order.
// A captured search member must still authenticate its routine and comparator.
type BtreeGiSTProbe struct {
	Comparison ComparisonExpr
	Column     ColumnExpr
	Value      expr.Expr
	Reversed   bool
}

// BtreeGiSTFilterProbe admits only a direct, strict native comparison shape.
// In particular, unlike bloom, it does not split conjunctions.
func BtreeGiSTFilterProbe(filter *FilterNode, ref ids.ObjectRef, scope, frame uint32) (BtreeGiSTProbe, bool) {
	if filter == nil {
		return BtreeGiSTProbe{}, false
	}
	n, ok := filter.Predicate.(ComparisonExpr)
	if !ok || n.Named || n.RoutineRef != (ids.ObjectRef{}) || n.RoutineReference == nil || n.RoutineRecipeReference != nil ||
		n.Namespace != "" && n.Namespace != "pg_catalog" || n.Properties().Volatility != expr.Immutable {
		return BtreeGiSTProbe{}, false
	}
	column, left := n.Left.(ColumnExpr)
	value := n.Right
	if !left {
		column, ok = n.Right.(ColumnExpr)
		value = n.Left
		if !ok {
			return BtreeGiSTProbe{}, false
		}
	}
	if column.Virtual != nil || column.MergeSource || column.Scope != scope || column.Frame != frame ||
		column.Origin.Address.SubID <= 0 || column.Origin.Domain() != ref.Domain() || column.Origin.Epoch != ref.Epoch ||
		column.Origin.Address.ObjectID != ref.Address.ObjectID || column.Origin.Address.ClassID != ref.Address.ClassID {
		return BtreeGiSTProbe{}, false
	}
	switch value.(type) {
	case LiteralExpr, ParameterExpr:
	default:
		return BtreeGiSTProbe{}, false
	}
	p := value.Properties()
	if value.ResultUsage().Type != column.ResultUsage().Type || p.RowDependent || p.StageDependent || p.DomainDependent ||
		p.RuntimeDomainConversion || p.Volatility != expr.Immutable {
		return BtreeGiSTProbe{}, false
	}
	return BtreeGiSTProbe{Comparison: n, Column: column, Value: value, Reversed: !left}, true
}
