package plan

import (
	"slices"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func associationUsage(u sqltype.Usage) bool {
	if !u.Valid() || !u.Type.Concrete() || !u.Type.IsBuiltin() || u.Type.IsDomain() {
		return false
	}
	if u.Collation == (sqltype.CollationRef{}) {
		return true
	}
	return u.Collation.Valid() && slices.Contains([]uint32{100, 950, 951, 811, 6411}, u.Collation.ID)
}

// One closed kernel validates the original tree and copies only changed slots.
// The callback sees original selected calls, never reconstructed authority.
func mapAssociationScalar(e expr.Expr, frame uint32, column func(ColumnExpr) (ColumnExpr, bool), call func(expr.Expr) bool) (expr.Expr, bool, bool) {
	if e == nil {
		return nil, false, true
	}
	p, u := e.Properties(), e.ResultUsage()
	_, demand := e.(expr.ExecutionDemand)
	if demand || !associationUsage(u) || e.CollationIndeterminate() || p.Volatility != expr.Immutable || p.StageDependent || p.DomainDependent || p.RuntimeDomainConversion {
		return e, false, false
	}
	one := func(child expr.Expr) (expr.Expr, bool, bool) {
		return mapAssociationScalar(child, frame, column, call)
	}
	switch n := e.(type) {
	case LiteralExpr:
		return e, false, n.Value.ValidResult(u) && n.UnknownInput == nil && !n.UnknownNull
	case ParameterExpr:
		return e, false, n.Number > 0
	case ColumnExpr:
		if n.Scope != 1 || n.Frame != frame || n.Slot < 0 || n.Virtual != nil || n.VirtualOwner != nil || n.VirtualAttribute != 0 || n.MergeSource || n.RowStart != 0 || n.RowWidth != 0 || n.Origin.Address.SubID < 0 || n.QueryOccurrence < 0 {
			return e, false, false
		}
		mapped, ok := column(n)
		if mapped.Slot == n.Slot {
			return e, false, ok
		}
		return mapped, true, ok
	case ComparisonExpr:
		if n.Left == nil || n.Right == nil || !associationUsage(n.Left.ResultUsage()) || !associationUsage(n.Right.ResultUsage()) || u.Type.ID() != sqltype.Bool || n.Named || n.Namespace != "" && n.Namespace != "pg_catalog" || n.Predicate.SessionDependent() {
			return e, false, false
		}
		op := slices.Index([]string{"=", "<>", "<", "<=", ">", ">="}, n.Operator)
		collation, conflict := n.Predicate.InputCollation()
		if op < 0 || conflict || collation != (sqltype.CollationRef{}) && !associationUsage(sqltype.Usage{Type: n.Left.ResultUsage().Type, Typmod: n.Left.ResultUsage().Typmod, Collation: collation}) {
			return e, false, false
		}
		selected, err := sqltype.BindComparisonPredicate(sqltype.ComparisonOperator(op), n.Left.ResultUsage().Type, n.Right.ResultUsage().Type, u.Type, collation, false)
		if err != nil || !n.Predicate.Equal(selected) || !call(e) {
			return e, false, false
		}
		left, a, ok := one(n.Left)
		right, b, more := one(n.Right)
		if !a && !b {
			return e, false, ok && more
		}
		n.Left, n.Right = left, right
		return n, true, ok && more
	case LogicalExpr:
		if n.QueryRight || u.Type.ID() != sqltype.Bool || n.Left == nil || n.Left.ResultUsage() != u || n.Op > parser.LogicalNot || (n.Op == parser.LogicalNot) != (n.Right == nil) || n.Right != nil && n.Right.ResultUsage() != u {
			return e, false, false
		}
		left, a, ok := one(n.Left)
		right, b, more := one(n.Right)
		if !a && !b {
			return e, false, ok && more
		}
		n.Left, n.Right = left, right
		return n, true, ok && more
	case CoercionExpr:
		if n.Child == nil || n.UnknownInputCast != nil {
			return e, false, false
		}
		from := n.Child.ResultUsage()
		// Only identity and the existing numeric OID representation relabels.
		oid := func(t *sqltype.Descriptor) bool {
			return t != nil && (t.ID() == sqltype.Int4 || t.ID() == sqltype.Oid || sqltype.IsRoutineAlias(t.ID()) || t.ID() == sqltype.Regclass || t.ID() == sqltype.Regtype)
		}
		if !associationUsage(from) || from != u && !(oid(from.Type) && oid(u.Type) && from.Typmod == u.Typmod && from.Collation == u.Collation) || n.Mode > sqltype.Explicit {
			return e, false, false
		}
		selected, err := sqltype.PlanCoercion(from, u, n.Mode)
		if err != nil || !n.Plan.Equal(selected) || n.Plan.ChecksDomain() || n.Plan.EvaluationFunctionCount() != 0 {
			return e, false, false
		}
		child, changed, ok := one(n.Child)
		if !changed {
			return e, false, ok
		}
		n.Child = child
		return n, true, ok
	case CollationExpr:
		if n.Child == nil || u.Collation == (sqltype.CollationRef{}) || n.Child.ResultUsage().Type != u.Type || n.Child.ResultUsage().Typmod != u.Typmod || n.Child.ResultUsage().Collation == (sqltype.CollationRef{}) {
			return e, false, false
		}
		child, changed, ok := one(n.Child)
		if !changed {
			return e, false, ok
		}
		n.Child = child
		return n, true, ok
	case SubscriptExpr:
		if n.Base == nil || n.Slice || n.Handler != ArraySubscripts || len(n.Subscripts) == 0 || len(n.Subscripts) > 6 {
			return e, false, false
		}
		base := n.Base.ResultUsage()
		if !associationUsage(base) || !base.Type.IsArray() || base.Type.Element() != u.Type || base.Typmod != u.Typmod || base.Collation != u.Collation {
			return e, false, false
		}
		for _, bound := range n.Subscripts {
			if bound.Slice || bound.Lower != nil || bound.Upper == nil || bound.Upper.ResultUsage().Type == nil || bound.Upper.ResultUsage().Type.ID() != sqltype.Int4 {
				return e, false, false
			}
		}
		supported := true
		mapped, changed, err := MapSubscript(n, func(child expr.Expr) (expr.Expr, bool, error) {
			out, did, ok := one(child)
			supported = supported && ok
			return out, did, nil
		})
		if !changed {
			return e, false, supported && err == nil
		}
		return mapped, true, supported && err == nil
	}
	return e, false, false
}
