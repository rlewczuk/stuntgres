package analyze

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// BindColumnDefault binds a table column's DEFAULT expression. Unlike other
// default consumers, column DEFAULTs capture the statement snapshot and
// element input that runtime regclass sequence providers require.
func (b *Binder) BindColumnDefault(raw parser.Expr, column catalog.Column) (expr.Expr, error) {
	previous := b.Consumer.ColumnDefault
	b.Consumer.ColumnDefault = true
	defer func() { b.Consumer.ColumnDefault = previous }()
	return b.BindDefault(raw, column)
}

func (b *Binder) BindDefault(raw parser.Expr, column catalog.Column) (expr.Expr, error) {
	// Recursive binding carries this consumer policy through Boolean and
	// comparison children, preserving their ordinary diagnostic order.
	previous := b.Consumer.DefaultConsumer
	b.Consumer.DefaultConsumer = true
	defer func() { b.Consumer.DefaultConsumer = previous }()
	inputUsage := column.Usage.Type.Usage()
	if inputUsage.Type.ID() == sqltype.Interval {
		inputUsage = column.Usage
	}
	node, err := b.Bind(raw, ExpressionPolicy{Context: ProjectionContext, Expected: inputUsage})
	if err != nil {
		return nil, err
	}
	if node.Properties().Volatility > expr.Stable &&
		!ClosedSequenceDefault(node) &&
		!ClosedRandomDefault(node) &&
		!ClosedUUIDDefault(node) &&
		!ClosedTransactionTimeDefault(node) &&
		!ClosedPgcryptoDefault(node) &&
		!ClosedSQLRoutineDefault(node) &&
		!ClosedPageinspectDefault(node) &&
		!ClosedPgstattupleDefault(node, b.BindingCatalog()) &&
		!ClosedSSLInfoDefault(node) {
		return nil, expr.ErrorAt("0A000", "unsupported volatile DEFAULT expression", parser.ExpressionStart(raw))
	}
	if node.ResultUsage() != column.Usage {
		input, annotations := DomainCoercionInput(node, column.Usage)
		info, err := StorageCoercionInfo(b.BindingCatalog(), b.Info(column.Usage, parser.Position{}, input.Properties()), input)
		if err != nil {
			return nil, err
		}
		if selected, handled, selectionErr := b.declaredCoercion(input, info.Usage, sqltype.Assignment, raw.SourcePosition(), raw); handled {
			if selectionErr != nil {
				return nil, selectionErr
			}
			return StorageDestination(RestoreDomainCastCollations(annotations, selected), column.Usage, parser.Position{})
		}
		coercionPlan, err := sqltype.PlanCoercion(input.ResultUsage(), info.Usage, sqltype.Assignment)
		if err != nil {
			if diagnostic, ok := err.(*sqlstate.Error); ok && diagnostic.Code == "42804" {
				d := sqlstate.New(
					"42804",
					fmt.Sprintf(
						`column "%s" is of type %s but default expression is of type %s`,
						column.Name,
						column.Usage.Type.DiagnosticName(),
						node.ResultUsage().Type.DiagnosticName(),
					),
				)
				d.Hint = "You will need to rewrite or cast the expression."
				return nil, d
			}
			return nil, err
		}
		info.Property = CoercionProperties(input, coercionPlan)
		info, err = b.releaseCoercion(info, input, coercionPlan, sqltype.Assignment)
		if err != nil {
			return nil, err
		}
		node = RestoreDomainCastCollations(annotations, plan.CoercionExpr{Info: info, Child: input, Plan: coercionPlan, Mode: sqltype.Assignment})
	}
	return StorageDestination(node, column.Usage, parser.Position{})
}

// ClosedRandomDefault admits random recipes, including ordinary fixed nextval
// arguments. Other volatile families keep their own admission rules.
func ClosedRandomDefault(node expr.Expr) bool {
	if node == nil {
		return true
	}
	p := node.Properties()
	if p.RowDependent || p.ParameterDependent || p.StageDependent {
		return false
	}
	switch n := node.(type) {
	case functions.Random:
		if n.Name != "random" {
			return false
		}
		for _, arg := range n.Args {
			if !ClosedRandomDefault(arg) && !ClosedSequenceDefault(arg) {
				return false
			}
		}
		return true
	case functions.Math, plan.CoercionExpr, plan.CollationExpr, plan.RowExpr, plan.FieldExpr,
		plan.ArrayExpr, plan.SubscriptExpr, plan.ComparisonExpr,
		plan.ArithmeticExpr, plan.BitwiseExpr, plan.LikeExpr, plan.NullTestExpr,
		plan.TruthTestExpr, plan.LogicalExpr, plan.DistinctExpr,
		plan.ConditionalExpr, plan.CaseExpr, plan.ScalarArrayComparisonExpr:
	default:
		return p.Volatility <= expr.Stable
	}
	valid := true
	plan.ExpressionChildren(node, func(child expr.Expr) {
		valid = valid && ClosedRandomDefault(child)
	})
	return valid
}
