package plan

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// BtreeGiSTProbe retains the original selected comparison and operand order.
// A captured search member must still authenticate its routine and comparator.
type BtreeGiSTProbe struct {
	Comparison        ComparisonExpr
	Column            ColumnExpr
	Value             expr.Expr
	ColumnCoercion    sqltype.CoercionPlan
	HasColumnCoercion bool
	Reversed          bool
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
	colOperand, value := n.Left, n.Right
	column, coercion, hasCoercion, left := unwrapBtreeGiSTColumn(colOperand)
	if !left {
		colOperand, value = n.Right, n.Left
		column, coercion, hasCoercion, ok = unwrapBtreeGiSTColumn(colOperand)
		if !ok {
			return BtreeGiSTProbe{}, false
		}
	}
	if column.Virtual != nil || column.MergeSource || column.Scope != scope || column.Frame != frame ||
		column.Origin.Address.SubID <= 0 || column.Origin.Domain() != ref.Domain() || column.Origin.Epoch != ref.Epoch ||
		column.Origin.Address.ObjectID != ref.Address.ObjectID || column.Origin.Address.ClassID != ref.Address.ClassID {
		return BtreeGiSTProbe{}, false
	}
	if !isBtreeGiSTProbeValue(value) {
		return BtreeGiSTProbe{}, false
	}
	p := value.Properties()
	if value.ResultUsage().Type != colOperand.ResultUsage().Type || p.RowDependent || p.StageDependent || p.DomainDependent ||
		p.RuntimeDomainConversion || p.Volatility != expr.Immutable {
		return BtreeGiSTProbe{}, false
	}
	return BtreeGiSTProbe{
		Comparison:        n,
		Column:            column,
		Value:             value,
		ColumnCoercion:    coercion,
		HasColumnCoercion: hasCoercion,
		Reversed:          !left,
	}, true
}

func unwrapBtreeGiSTColumn(e expr.Expr) (ColumnExpr, sqltype.CoercionPlan, bool, bool) {
	var coercion sqltype.CoercionPlan
	var hasCoercion bool
	for {
		switch node := e.(type) {
		case ColumnExpr:
			return node, coercion, hasCoercion, true
		case CollationExpr:
			e = node.Child
		case CoercionExpr:
			if hasCoercion || node.Mode != sqltype.Implicit {
				return ColumnExpr{}, sqltype.CoercionPlan{}, false, false
			}
			p := node.Properties()
			dst, src := node.ResultUsage().Type, node.Child.ResultUsage().Type
			coercible := dst != nil && src != nil &&
				((dst.ID() == sqltype.Text && src.ID() == sqltype.VarChar) ||
					(dst.ID() == sqltype.Inet && src.ID() == sqltype.Cidr))
			if !coercible ||
				p.StageDependent || p.DomainDependent || p.RuntimeDomainConversion || p.Volatility != expr.Immutable {
				return ColumnExpr{}, sqltype.CoercionPlan{}, false, false
			}
			coercion, hasCoercion, e = node.Plan, true, node.Child
		default:
			return ColumnExpr{}, sqltype.CoercionPlan{}, false, false
		}
	}
}

func isBtreeGiSTProbeValue(e expr.Expr) bool {
	for {
		switch node := e.(type) {
		case LiteralExpr, ParameterExpr:
			return true
		case CollationExpr:
			e = node.Child
		case CoercionExpr:
			p := node.Properties()
			if p.RowDependent || p.StageDependent || p.DomainDependent || p.RuntimeDomainConversion || p.Volatility != expr.Immutable {
				return false
			}
			e = node.Child
		default:
			return false
		}
	}
}
