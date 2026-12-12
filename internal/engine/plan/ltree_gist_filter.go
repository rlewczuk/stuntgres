package plan

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
)

// LtreeArrayGiSTProbe describes one ordinary single-source SelectedOperatorExpr
// predicate over a plain column and a literal or already-coerced parameter.
type LtreeArrayGiSTProbe struct {
	Operator *catalog.Operator
	Provider expr.Expr
	Column   ColumnExpr
	Value    expr.Expr
	Commuted bool
}

// LtreeArrayGiSTFilterProbe extracts one eligible bare operator predicate
// without walking AND/OR/NOT branches or evaluating arbitrary expressions.
func LtreeArrayGiSTFilterProbe(n *FilterNode, ref ids.ObjectRef, scope, frame uint32) (LtreeArrayGiSTProbe, bool) {
	if n == nil {
		return LtreeArrayGiSTProbe{}, false
	}
	selected, ok := n.Predicate.(SelectedOperatorExpr)
	if !ok || selected.Operator == nil || selected.Provider == nil {
		return LtreeArrayGiSTProbe{}, false
	}
	composite, ok := selected.Provider.(expr.Composite)
	if !ok {
		return LtreeArrayGiSTProbe{}, false
	}
	children := composite.Children()
	if len(children) != 2 {
		return LtreeArrayGiSTProbe{}, false
	}
	var column ColumnExpr
	var probe expr.Expr
	var commuted bool
	if col, isCol := children[0].(ColumnExpr); isCol {
		column, probe, commuted = col, children[1], false
	} else if col, isCol := children[1].(ColumnExpr); isCol {
		column, probe, commuted = col, children[0], true
	} else {
		return LtreeArrayGiSTProbe{}, false
	}
	if column.Scope != scope ||
		column.Frame != frame ||
		column.Origin.Domain() != ref.Domain() ||
		column.Origin.Epoch != ref.Epoch ||
		column.Origin.Address.ClassID != ref.Address.ClassID ||
		column.Origin.Address.ObjectID != ref.Address.ObjectID {
		return LtreeArrayGiSTProbe{}, false
	}
	switch probe.(type) {
	case LiteralExpr, ParameterExpr:
	default:
		return LtreeArrayGiSTProbe{}, false
	}
	return LtreeArrayGiSTProbe{
		Operator: selected.Operator,
		Provider: selected.Provider,
		Column:   column,
		Value:    probe,
		Commuted: commuted,
	}, true
}
