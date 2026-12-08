package analyze

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func rawNull(raw parser.Expr) bool {
	literal, ok := raw.(parser.LiteralExpr)
	return ok && literal.Value.Kind == parser.NullValue
}

func (b *Binder) nullTest(raw parser.Expr, pos parser.Position, not, whole bool, context ExpressionContext) (expr.Expr, error) {
	child, err := b.Bind(raw, ExpressionPolicy{Context: context, operand: true})
	if err != nil {
		return nil, err
	}
	if p, ok := child.(plan.ParameterExpr); ok && p.Usage.Type == nil {
		b.Params.AnyParameters = append(b.Params.AnyParameters, p)
	}
	info := b.Info(b.Type(sqltype.Bool).Usage(), pos, child.Properties())
	if b.capturesReleaseScalar() {
		root, err := b.releaseUncontextualizedScalar(raw, child)
		if err != nil {
			return nil, err
		}
		if root != nil {
			typ := child.ResultUsage().Type
			kind := int64(0)
			if not {
				kind = 1
			}
			info.ReleaseTree, err = sqltype.NewNodeTreeNode(sqltype.NodeTreeNullTest,
				sqltype.NodeTreeChild(root), sqltype.NodeTreeInt(kind),
				sqltype.NodeTreeBool(!whole && typ != nil && typ.BaseType().IsComposite()), sqltype.NodeTreeLocation())
			if err != nil {
				return nil, err
			}
		}
	}
	return plan.NullTestExpr{Info: info, Child: child, Not: not, Whole: whole}, nil
}

func (b *Binder) bindPredicate(raw parser.PredicateExpr, context ExpressionContext) (expr.Expr, error) {
	switch raw.Kind {
	case parser.IsNull, parser.IsNotNull:
		return b.nullTest(raw.Left, raw.Pos, raw.Kind == parser.IsNotNull, false, context)
	case parser.IsTrue, parser.IsNotTrue, parser.IsFalse, parser.IsNotFalse, parser.IsUnknown, parser.IsNotUnknown:
		names := [...]string{"IS TRUE", "IS NOT TRUE", "IS FALSE", "IS NOT FALSE", "IS UNKNOWN", "IS NOT UNKNOWN"}
		index := int(raw.Kind - parser.IsTrue)
		child, err := b.BindBoolean(raw.Left, context, names[index])
		if err != nil {
			return nil, err
		}
		boolUsage := b.Type(sqltype.Bool).Usage()
		truth := [...]plan.Truth{plan.True, plan.True, plan.False, plan.False, plan.Unknown, plan.Unknown}
		info := b.Info(boolUsage, raw.Pos, child.Properties())
		info.ReleaseTree, err = sqltype.NewNodeTreeNode(sqltype.NodeTreeBooleanTest,
			sqltype.NodeTreeChild(plan.ExpressionNodeTree(child)), sqltype.NodeTreeInt(int64(index)), sqltype.NodeTreeLocation())
		if err != nil {
			return nil, err
		}
		return plan.TruthTestExpr{Info: info, Child: child, Truth: truth[index], Not: index%2 == 1}, nil
	case parser.IsDistinct, parser.IsNotDistinct:
		if left, ok := raw.Left.(parser.RowExpr); ok {
			if right, ok := raw.Right.(parser.RowExpr); ok {
				mode := "IS DISTINCT FROM"
				if raw.Kind == parser.IsNotDistinct {
					mode = "IS NOT DISTINCT FROM"
				}
				operator := parser.OperatorExpr{Name: parser.ObjectName{Parts: []parser.Identifier{{Text: "="}}}, Pos: raw.Pos}
				return b.BindRowPredicate(operator, sqltype.CompareEqual, left, right, mode)
			}
		}
		if rawNull(raw.Left) {
			return b.nullTest(raw.Right, raw.Pos, raw.Kind == parser.IsDistinct, true, context)
		}
		if rawNull(raw.Right) {
			return b.nullTest(raw.Left, raw.Pos, raw.Kind == parser.IsDistinct, true, context)
		}
		// Use the ordinary operator-specific equality binder, preserving its
		// selected formal conversions, occurrence inference and dependencies.
		left, err := b.comparisonOperandPolicy(raw.Left, ExpressionPolicy{Context: context, operand: true})
		if err != nil {
			return nil, err
		}
		right, err := b.comparisonOperandPolicy(raw.Right, ExpressionPolicy{Context: context, operand: true})
		if err != nil {
			return nil, err
		}
		operator := parser.OperatorExpr{Name: parser.ObjectName{Parts: []parser.Identifier{{Text: "="}}}, Args: []parser.Expr{raw.Left, raw.Right}, Pos: raw.Pos}
		bound, err := b.BindComparisonOperands(operator, sqltype.CompareEqual, left, right)
		if err != nil {
			return nil, err
		}
		equality := bound.(plan.ComparisonExpr)
		info := equality.Info
		selected, _ := info.RoutineReference.(*catalog.Procedure)
		input, err := b.ComparisonInfo(equality.Left, equality.Right)
		if err != nil {
			return nil, err
		}
		info.ReleaseTree, err = b.captureSelectedOperator(sqltype.NodeTreeDistinctExpr, info, selected, "=", releaseInputCollation(input), equality.Left, equality.Right)
		if err != nil {
			return nil, err
		}
		if raw.Kind == parser.IsNotDistinct {
			info.ReleaseTree, err = releaseBoolean(2, info.ReleaseTree)
			if err != nil {
				return nil, err
			}
		}
		return plan.DistinctExpr{
			Info:       info,
			RoutineRef: equality.RoutineRef,
			Left:       equality.Left,
			Right:      equality.Right,
			Equality:   equality.Predicate,
			Not:        raw.Kind == parser.IsNotDistinct,
		}, nil
	default:
		return nil, fmt.Errorf("stuntgres: invalid predicate kind")
	}
}
