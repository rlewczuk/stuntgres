package exec

import (
	"context"
	"database/sql/driver"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func foreignSlot(usage sqltype.Usage, id int) (catalog.ForeignQuerySlot, bool) {
	if usage.Type == nil || !usage.Type.IsBuiltin() || usage.Type.IsDomain() {
		return catalog.ForeignQuerySlot{}, false
	}
	switch usage.Type.ID() {
	case sqltype.Bool, sqltype.Int2, sqltype.Int4, sqltype.Int8, sqltype.Text:
	default:
		return catalog.ForeignQuerySlot{}, false
	}
	return catalog.ForeignQuerySlot{
		ID:           id,
		TypeName:     usage.Type.Name(),
		TypeOID:      uint32(usage.Type.ID()),
		TypeModifier: usage.Typmod,
		CollationOID: usage.Collation.ID,
		Nullable:     true,
	}, true
}

func foreignComparable(e expr.Expr) bool {
	u := e.ResultUsage()
	return u.Type != nil && (u.Type.ID() != sqltype.Text || u.Collation.ID == 950 && u.Collation.Valid())
}

func foreignExpression(
	ctx context.Context,
	input ForeignPlanningInput,
	e expr.Expr,
	width int,
) (catalog.ForeignQueryExpression, bool, error) {
	return translateForeignExpression(ctx, input, e, width, nil)
}

type foreignUpdateExpressionScope struct {
	target    ids.ObjectRef
	relation  *catalog.Relation
	remaining *int
}

// TranslateForeignUpdateExpression borrows the authorized physical target and
// counts exactly the literal and parameter occurrences the stock deparser binds.
// It exports built-in constants, never evaluating the bound expression.
func TranslateForeignUpdateExpression(ctx context.Context, input ForeignPlanningInput, target ids.ObjectRef, relation *catalog.Relation, e expr.Expr, remaining *int) (catalog.ForeignQueryExpression, bool) {
	scope := foreignUpdateExpressionScope{target: target, relation: relation, remaining: remaining}
	out, ok, err := translateForeignExpression(ctx, input, e, len(relation.Columns), &scope)
	// A nonrepresentable constant leaves no direct plan; the rowwise path
	// still owns ordinary evaluation and its errors when a row matches.
	return out, ok && err == nil
}

func (s *foreignUpdateExpressionScope) column(n plan.ColumnExpr) bool {
	origin := n.Origin
	attribute := s.relation.Attributes[n.Slot]
	if n.QueryOccurrence != 0 || attribute <= 0 || origin.Address.SubID != attribute {
		return false
	}
	origin.Address.SubID = 0
	declared := s.relation.Columns[n.Slot].Usage
	return origin == s.target && n.Usage.Type == declared.Type && n.Usage.Typmod == declared.Typmod && n.Usage.Collation.ID == declared.Collation.ID
}

func (s *foreignUpdateExpressionScope) reserveParameter() bool {
	if *s.remaining == 0 {
		return false
	}
	*s.remaining -= 1
	return true
}

func translateForeignExpression(
	ctx context.Context,
	input ForeignPlanningInput,
	e expr.Expr,
	width int,
	direct *foreignUpdateExpressionScope,
) (out catalog.ForeignQueryExpression, eligible bool, failure error) {
	var childError error
	defer func() {
		if childError != nil {
			eligible = false
			failure = childError
		}
	}()
	if e == nil {
		return out, false, nil
	}
	info := expr.InfoOf(e)
	if info.Property.Volatility != expr.Immutable && !(info.Property.Volatility == expr.Stable && info.Property.ParameterDependent) ||
		info.Property.DomainDependent ||
		info.Property.RuntimeDomainConversion ||
		info.CollationConflict ||
		info.RoutineRecipeReference != nil {
		return out, false, nil
	}
	typ, ok := foreignSlot(e.ResultUsage(), 0)
	if !ok || direct != nil && (typ.TypeModifier != -1 || info.Property.StageDependent) {
		return out, false, nil
	}
	out.Type = typ
	out.Position = e.SourcePosition().Character
	child := func(value expr.Expr) bool {
		v, valid, err := translateForeignExpression(ctx, input, value, width, direct)
		if err != nil || !valid {
			childError = err
			return false
		}
		out.Arguments = append(out.Arguments, v)
		return true
	}
	switch n := e.(type) {
	case plan.ColumnExpr:
		if n.Virtual != nil || n.Scope != 1 || n.Frame != input.Frame || n.Slot < 0 || n.Slot >= width || n.MergeSource ||
			direct != nil && !direct.column(n) {
			return out, false, nil
		}
		out.Kind, out.Slot = "slot", n.Slot
	case plan.GroupExpr:
		if direct != nil || n.Frame != input.Frame || n.Slot < 0 || n.Slot >= width {
			return out, false, nil
		}
		out.Kind, out.Slot = "slot", n.Slot
	case plan.CachedOrderExpr:
		if direct != nil || n.Slot < 0 {
			return out, false, nil
		}
		out.Kind, out.Slot = "slot", width+n.Slot
	case plan.LiteralExpr:
		if direct != nil && (!n.Value.ValidResult(n.Usage) || input.ExportValue == nil || !direct.reserveParameter()) {
			return out, false, nil
		}
		cell, err := input.ExportValue(ctx, n.Value, input.Output)
		if err != nil {
			return out, false, err
		}
		out.Kind = "literal"
		if direct != nil {
			if !foreignUpdateLiteral(typ.TypeOID, cell) {
				return out, false, nil
			}
			out.Literal = cell // The direct subset has no mutable driver carriers.
			break
		}
		out.Literal = CopyForeignCells([]driver.Value{cell})[0]
	case plan.ParameterExpr:
		if direct != nil && (n.Number < 1 || n.Number > len(input.Parameters) ||
			!input.Parameters[n.Number-1].ValidResult(n.Usage) || !direct.reserveParameter()) {
			return out, false, nil
		}
		out.Kind, out.Parameter = "parameter", n.Number
	case plan.ComparisonExpr:
		procedure, valid := info.RoutineReference.(*catalog.Procedure)
		if direct != nil && n.Named ||
			n.Namespace != "" && n.Namespace != "pg_catalog" ||
			!valid ||
			procedure.Builtin == nil ||
			procedure.Builtin.Identity.Namespace != 11 ||
			procedure.Builtin.Identity.ID != procedure.Address().ObjectID ||
			procedure.Builtin.Volatility != expr.Immutable ||
			procedure.Volatility != expr.Immutable ||
			!foreignComparable(n.Left) ||
			!foreignComparable(n.Right) {
			return out, false, nil
		}
		switch n.Operator {
		case "=", "<>", "<", ">", "<=", ">=":
		default:
			return out, false, nil
		}
		out.Kind, out.Operator, out.Namespace, out.RoutineOID = "comparison", n.Operator, "pg_catalog", procedure.RoutineOID()
		out.RoutineName = procedure.Builtin.Identity.Name
		if !child(n.Left) || !child(n.Right) {
			return out, false, nil
		}
		if direct != nil && !catalog.PostgresFDWDirectComparison(&out, &out.Arguments[0], &out.Arguments[1]) {
			return out, false, nil
		}
	case plan.LogicalExpr:
		if n.QueryRight {
			return out, false, nil
		}
		switch n.Op {
		case parser.LogicalAnd:
			out.Kind = "and"
		case parser.LogicalOr:
			out.Kind = "or"
		case parser.LogicalNot:
			out.Kind = "not"
		default:
			return out, false, nil
		}
		if !child(n.Left) || n.Right != nil && !child(n.Right) {
			return out, false, nil
		}
	case plan.NullTestExpr:
		out.Kind = "isnull"
		if n.Not {
			out.Kind = "isnotnull"
		}
		if !child(n.Child) {
			return out, false, nil
		}
	case plan.CollationExpr:
		if n.Usage.Collation.ID != 950 || !n.Usage.Collation.Valid() {
			return out, false, nil
		}
		out.Kind = "collate"
		if !child(n.Child) {
			return out, false, nil
		}
	case plan.CoercionExpr:
		a, b := n.Child.ResultUsage().Type.ID(), n.Usage.Type.ID()
		if !(a == b || a == sqltype.Int2 && (b == sqltype.Int4 || b == sqltype.Int8) || a == sqltype.Int4 && b == sqltype.Int8) || !child(n.Child) {
			return out, false, nil
		}
		out.Kind = "cast"
	default:
		return out, false, nil
	}
	return out, true, nil
}

func foreignUpdateLiteral(typeOID uint32, cell driver.Value) bool {
	if cell == nil {
		return true
	}
	switch sqltype.ID(typeOID) {
	case sqltype.Bool:
		_, ok := cell.(bool)
		return ok
	case sqltype.Text:
		_, ok := cell.(string)
		return ok
	case sqltype.Int2, sqltype.Int4, sqltype.Int8:
		id := sqltype.ID(typeOID)
		n, ok := cell.(int64)
		return ok && (id != sqltype.Int2 || int64(int16(n)) == n) && (id != sqltype.Int4 || int64(int32(n)) == n)
	default:
		return false
	}
}

func firstForeignExporter(state *State) ForeignValueExporter {
	if state.Source.Foreign != nil {
		return state.Source.Foreign.ExportValue
	}
	for _, source := range state.Source.Sources {
		if source != nil && source.Foreign != nil {
			return source.Foreign.ExportValue
		}
	}
	return nil
}
