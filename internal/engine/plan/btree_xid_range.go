package plan

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// BtreeXIDComparison is the direct comparison shape shared by query and stored
// predicate analysis. The captured B-tree family authenticates its meaning.
type BtreeXIDComparison struct {
	Comparison ComparisonExpr
	Column     ColumnExpr
	Cutoff     sqltype.Value
	Parameter  int // An unresolved canonical invocation parameter, else zero.
	Reversed   bool
}

func BtreeXIDRangeComparison(predicate expr.Expr, ref ids.ObjectRef, scope, frame uint32) (BtreeXIDComparison, bool) {
	n, ok := predicate.(ComparisonExpr)
	if !ok || n.Named || n.RoutineRef != (ids.ObjectRef{}) || n.RoutineReference == nil || n.RoutineRecipeReference != nil ||
		n.Namespace != "" && n.Namespace != "pg_catalog" || n.Properties().Volatility != expr.Immutable {
		return BtreeXIDComparison{}, false
	}
	column, left := n.Left.(ColumnExpr)
	other := n.Right
	if !left {
		column, ok = n.Right.(ColumnExpr)
		if !ok {
			return BtreeXIDComparison{}, false
		}
		other = n.Left
	}
	origin := column.Origin
	attribute := origin.Address.SubID
	origin.Address.SubID = 0
	usage := column.ResultUsage()
	if column.Virtual != nil || column.MergeSource || column.QueryOccurrence != 0 || column.Scope != scope || column.Frame != frame ||
		attribute <= 0 || origin != ref || usage.Type == nil || usage.Type.ID() != sqltype.Xid8 || usage != usage.Type.Usage() {
		return BtreeXIDComparison{}, false
	}
	if other.ResultUsage() != usage {
		return BtreeXIDComparison{}, false
	}
	probe := BtreeXIDComparison{Comparison: n, Column: column, Reversed: !left}
	switch operand := other.(type) {
	case LiteralExpr:
		if operand.Value.IsNull() || operand.Value.Type() != usage.Type || operand.Properties() != (expr.Properties{}) ||
			n.Properties().ParameterDependent {
			return BtreeXIDComparison{}, false
		}
		probe.Cutoff = operand.Value
	case ParameterExpr:
		property := operand.Properties()
		if operand.Number <= 0 || !property.ParameterDependent || property.RowDependent || property.StageDependent ||
			property.DomainDependent || property.RuntimeDomainConversion {
			return BtreeXIDComparison{}, false
		}
		probe.Parameter = operand.Number
	default:
		return BtreeXIDComparison{}, false
	}
	return probe, true
}
