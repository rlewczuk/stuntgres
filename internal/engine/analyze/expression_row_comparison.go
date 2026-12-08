package analyze

import (
	"fmt"
	"strconv"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func (b *Binder) bindRowComparison(raw parser.OperatorExpr, operator sqltype.ComparisonOperator, left, right parser.RowExpr) (expr.Expr, error) {
	return b.BindRowPredicate(raw, operator, left, right, raw.Name.Parts[len(raw.Name.Parts)-1].Text)
}

// Analyze constructors without allocating RECORD values or finalizing unknowns.
func (b *Binder) RowComparisonOperands(raw parser.RowExpr) ([]ComparisonOperand, map[int]plan.CompositeExpansionBinding, error) {
	list, err := b.expandRawList(raw.Fields)
	if err != nil {
		return nil, nil, err
	}
	fields := make([]ComparisonOperand, len(list.raw))
	for i, field := range list.raw {
		if list.nodes != nil && list.nodes[i] != nil {
			fields[i] = ComparisonOperand{Node: list.nodes[i], raw: field}
		} else {
			fields[i], err = b.comparisonOperand(field)
			if err != nil {
				return nil, nil, err
			}
		}
	}
	if len(fields) > 1664 {
		return nil, nil, expr.ErrorAt("54011", "ROW expressions can have at most 1664 entries", raw.Pos)
	}
	return fields, list.expansions, nil
}

// IN recognizes transformed constructors too, but raw fields must retain unknown
// occurrences until field selection. Scalar use materializes these same children.
type inComparisonOperand struct {
	scalar      ComparisonOperand
	fields      []ComparisonOperand
	expansions  map[int]plan.CompositeExpansionBinding
	constructor bool
}

func (b *Binder) inComparisonOperand(raw parser.Expr) (inComparisonOperand, error) {
	if row, ok := raw.(parser.RowExpr); ok {
		fields, expansions, err := b.RowComparisonOperands(row)
		return inComparisonOperand{scalar: ComparisonOperand{raw: raw}, fields: fields, expansions: expansions, constructor: true}, err
	}
	operand, err := b.comparisonOperand(raw)
	result := inComparisonOperand{scalar: operand}
	if row, ok := operand.Node.(plan.RowExpr); ok && row.Raw != nil && !row.Usage.Type.IsDomain() {
		result.constructor, result.expansions = true, row.Expansions
		result.fields = make([]ComparisonOperand, row.Usage.Type.BaseType().CompositeLen())
		for i, field := range row.Fields {
			slot := i
			if row.FieldProjection != nil {
				slot = row.FieldProjection[i].Slot
				if slot < 0 {
					continue
				}
			}
			result.fields[slot] = ComparisonOperand{Node: field}
		}
	}
	return result, err
}

// Raw constructors participate in common-type selection as RECORD, without
// finalizing their unknown fields. This analysis-only node is never executed:
// RECORD cannot enter the scalar-array branch, and residual pairs use fields.
func (b *Binder) inCommonOperand(operand inComparisonOperand) ComparisonOperand {
	if operand.constructor && operand.scalar.Node == nil {
		return ComparisonOperand{
			Node: plan.RowExpr{Info: b.Info(b.Type(2249).Usage(), operand.scalar.raw.SourcePosition(), expr.Properties{})},
			raw:  operand.scalar.raw,
		}
	}
	return operand.scalar
}

func (b *Binder) inScalarOperand(operand *inComparisonOperand) (ComparisonOperand, error) {
	if operand.scalar.Node != nil || !operand.constructor {
		return operand.scalar, nil
	}
	fields := make([]expr.Expr, len(operand.fields))
	members := make([]sqltype.CompositeMember, len(fields))
	properties := expr.Properties{}
	for i, field := range operand.fields {
		target := field.descriptor()
		if target == nil {
			target = b.Type(sqltype.Text)
		}
		node, err := b.finalizeOperand(field, target)
		if err != nil {
			return ComparisonOperand{}, err
		}
		fields[i] = node
		members[i] = sqltype.CompositeMember{Attribute: int32(i + 1), Name: "f" + strconv.Itoa(i+1), Usage: node.ResultUsage()}
		properties = expr.MergeProperties(properties, node.Properties())
	}
	shape, err := sqltype.RecordShape(members)
	if err != nil {
		return ComparisonOperand{}, err
	}
	raw := operand.scalar.raw.(parser.RowExpr)
	operand.scalar.Node = plan.RowExpr{Info: b.Info(shape.Usage(), raw.Pos, properties), Fields: fields, Raw: &raw, Expansions: operand.expansions}
	return operand.scalar, nil
}

func (b *Binder) BindRowPredicate(raw parser.OperatorExpr, operator sqltype.ComparisonOperator, left, right parser.RowExpr, mode string) (expr.Expr, error) {
	lhs, le, err := b.RowComparisonOperands(left)
	if err != nil {
		return nil, err
	}
	rhs, re, err := b.RowComparisonOperands(right)
	if err != nil {
		return nil, err
	}
	return b.bindRowPredicateOperands(raw, operator, lhs, rhs, le, re, mode)
}

func (b *Binder) bindRowPredicateOperands(
	raw parser.OperatorExpr,
	operator sqltype.ComparisonOperator,
	lhs, rhs []ComparisonOperand,
	le, re map[int]plan.CompositeExpansionBinding,
	mode string,
) (expr.Expr, error) {
	if len(lhs) != len(rhs) {
		return nil, expr.ErrorAt("42601", "unequal number of entries in row expressions", raw.Pos)
	}
	e := plan.RowComparisonExpr{
		Info:       b.Info(b.Type(sqltype.Bool).Usage(), raw.Pos, expr.Properties{}),
		Operator:   mode,
		Expansions: [2]map[int]plan.CompositeExpansionBinding{le, re},
	}
	if len(lhs) == 0 && !e.Distinct() {
		return nil, expr.ErrorAt("0A000", "cannot compare rows of zero length", raw.Pos)
	}
	e.Comparisons = make([]plan.ComparisonExpr, len(lhs))
	if operator > sqltype.CompareNotEqual {
		e.Ordering = make([]sqltype.Comparison, len(lhs))
	}
	for i, l := range lhs {
		r := rhs[i]
		node, err := b.BindComparisonOperands(raw, operator, l, r)
		if err != nil {
			return nil, err
		}
		pair, ok := node.(plan.ComparisonExpr)
		if !ok {
			return nil, fmt.Errorf("stuntgres: invalid row comparison pair")
		}
		e.Comparisons[i] = pair
		e.Property = expr.MergeProperties(e.Property, pair.Properties())
		if len(e.Ordering) != 0 {
			ref, conflict := pair.Predicate.InputCollation()
			e.Ordering[i], err = sqltype.BindComparison(pair.Left.ResultUsage().Type, pair.Right.ResultUsage().Type, ref, conflict)
			if err != nil {
				return nil, err
			}
		}
	}
	if !e.Distinct() {
		if err := b.checkRowComparisonInterpretation(raw, e.Comparisons); err != nil {
			return nil, err
		}
	}
	var err error
	e.Info.ReleaseTree, err = b.releaseRowComparison(mode, e.Comparisons)
	if err != nil {
		return nil, err
	}
	return e, nil
}

func rowSubqueryComparison(raw parser.OperatorExpr) (parser.SubqueryExpr, bool) {
	if len(raw.Args) != 2 {
		return parser.SubqueryExpr{}, false
	}
	left, ok := raw.Args[0].(parser.RowExpr)
	if !ok {
		return parser.SubqueryExpr{}, false
	}
	right, ok := raw.Args[1].(parser.SubqueryExpr)
	if !ok || right.Kind != parser.SubqueryScalar {
		return parser.SubqueryExpr{}, false
	}
	right.Kind, right.Left, right.Operator, right.Pos = parser.SubqueryRow, left, raw.Name, raw.Pos
	return right, true
}
