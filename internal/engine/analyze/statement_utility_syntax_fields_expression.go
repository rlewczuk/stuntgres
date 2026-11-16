package analyze

import "stuntgres/internal/parser"

// utilityExpressionSyntaxFields projects expressions. parser.Expr holds its
// expression types by value, so each of them has a value case that forwards
// to its pointer case.
func (j *StatementJumble) utilityExpressionSyntaxFields(node any, anchor *int) bool {
	switch n := node.(type) {
	// These parser leaves deliberately retain deferred rejection, not executable
	// operands. Classify them without hashing diagnostics or inventing children;
	// the existing analyzer remains the error authority and failed frames publish
	// no statistics. Unknown executable families still hit the closed-inventory
	// rejection rather than silently receiving this treatment.
	case *parser.IndexSubqueryExpr:
		if utilityNode(j, n, "RejectedIndexSubqueryExpr") {
			j.utilityPosition(n.Pos, anchor)
		}
	case parser.IndexSubqueryExpr:
		return j.utilityExpressionSyntaxFields(&n, anchor)
	case *parser.ForbiddenGenerationExpr:
		if utilityNode(j, n, "RejectedGenerationExpr") {
			j.utilityPosition(n.Pos, anchor)
		}
	case parser.ForbiddenGenerationExpr:
		return j.utilityExpressionSyntaxFields(&n, anchor)
	case *parser.CallExpr:
		if utilityNode(j, n, "CallExpr") {
			j.utilitySyntax(&n.Name, anchor)
			utilitySlice(j, n.Args, anchor)
		}
	case parser.CallExpr:
		return j.utilityExpressionSyntaxFields(&n, anchor)
	case *parser.RegclassExpr:
		if utilityNode(j, n, "RegclassExpr") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(n.Child, anchor)
		}
	case parser.RegclassExpr:
		return j.utilityExpressionSyntaxFields(&n, anchor)
	case *parser.ArrayExpr:
		if utilityNode(j, n, "ArrayExpr") {
			j.utilityPosition(n.Pos, anchor)
			utilitySlice(j, n.Elements, anchor)
		}
	case parser.ArrayExpr:
		return j.utilityExpressionSyntaxFields(&n, anchor)
	case *parser.ArraySubscript:
		if utilityNode(j, n, "ArraySubscript") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(n.Lower, anchor)
			j.utilitySyntax(n.Upper, anchor)
			j.flag(n.Slice)
		}
	case *parser.SubscriptExpr:
		if utilityNode(j, n, "SubscriptExpr") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(n.Base, anchor)
			utilitySlice(j, n.Subscripts, anchor)
		}
	case parser.SubscriptExpr:
		return j.utilityExpressionSyntaxFields(&n, anchor)
	case *parser.TimeZoneExpr:
		if utilityNode(j, n, "TimeZoneExpr") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(n.Value, anchor)
			j.utilitySyntax(n.Zone, anchor)
			j.flag(n.Local)
		}
	case parser.TimeZoneExpr:
		return j.utilityExpressionSyntaxFields(&n, anchor)
	case *parser.CollateExpr:
		if utilityNode(j, n, "CollateExpr") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(n.Child, anchor)
			j.utilitySyntax(&n.Name, anchor)
		}
	case parser.CollateExpr:
		return j.utilityExpressionSyntaxFields(&n, anchor)
	case *parser.LiteralExpr:
		if utilityNode(j, n, "LiteralExpr") {
			j.utilitySyntax(&n.Value, anchor)
		}
	case parser.LiteralExpr:
		return j.utilityExpressionSyntaxFields(&n, anchor)
	case *parser.TypedLiteralExpr:
		if utilityNode(j, n, "TypedLiteralExpr") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.TypeName, anchor)
			j.text(n.Text)
		}
	case parser.TypedLiteralExpr:
		return j.utilityExpressionSyntaxFields(&n, anchor)
	case *parser.ColumnExpr:
		if utilityNode(j, n, "ColumnExpr") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
		}
	case parser.ColumnExpr:
		return j.utilityExpressionSyntaxFields(&n, anchor)
	case *parser.ParameterExpr:
		if utilityNode(j, n, "ParameterExpr") {
			j.utilityPosition(n.Pos, anchor)
			j.number(uint64(n.Number))
		}
	case parser.ParameterExpr:
		return j.utilityExpressionSyntaxFields(&n, anchor)
	case *parser.DefaultExpr:
		if utilityNode(j, n, "DefaultExpr") {
			j.utilityPosition(n.Pos, anchor)
		}
	case parser.DefaultExpr:
		return j.utilityExpressionSyntaxFields(&n, anchor)
	case *parser.StarExpr:
		if utilityNode(j, n, "StarExpr") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Qualifier, anchor)
		}
	case parser.StarExpr:
		return j.utilityExpressionSyntaxFields(&n, anchor)
	case *parser.OperatorExpr:
		if utilityNode(j, n, "OperatorExpr") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			utilitySlice(j, n.Args, anchor)
			j.flag(n.SQLSimilar)
		}
	case parser.OperatorExpr:
		return j.utilityExpressionSyntaxFields(&n, anchor)
	case *parser.InListExpr:
		if utilityNode(j, n, "InListExpr") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(n.Left, anchor)
			utilitySlice(j, n.Items, anchor)
			j.flag(n.Negate)
		}
	case parser.InListExpr:
		return j.utilityExpressionSyntaxFields(&n, anchor)
	case *parser.ArrayComparisonExpr:
		if utilityNode(j, n, "ArrayComparisonExpr") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(n.Left, anchor)
			j.utilitySyntax(n.Right, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.flag(n.All)
		}
	case parser.ArrayComparisonExpr:
		return j.utilityExpressionSyntaxFields(&n, anchor)
	case *parser.LogicalExpr:
		if utilityNode(j, n, "LogicalExpr") {
			j.utilityPosition(n.Pos, anchor)
			j.number(uint64(n.Op))
			j.utilitySyntax(n.Left, anchor)
			j.utilitySyntax(n.Right, anchor)
		}
	case parser.LogicalExpr:
		return j.utilityExpressionSyntaxFields(&n, anchor)
	case *parser.PredicateExpr:
		if utilityNode(j, n, "PredicateExpr") {
			j.utilityPosition(n.Pos, anchor)
			j.number(uint64(n.Kind))
			j.utilitySyntax(n.Left, anchor)
			j.utilitySyntax(n.Right, anchor)
		}
	case parser.PredicateExpr:
		return j.utilityExpressionSyntaxFields(&n, anchor)
	case *parser.IdentityExpr:
		if utilityNode(j, n, "IdentityExpr") {
			j.utilityPosition(n.Pos, anchor)
			j.text(n.Name)
		}
	case parser.IdentityExpr:
		return j.utilityExpressionSyntaxFields(&n, anchor)
	case *parser.CurrentDateTimeExpr:
		if utilityNode(j, n, "CurrentDateTimeExpr") {
			j.utilityPosition(n.Pos, anchor)
			j.number(uint64(n.Kind))
			j.number(uint64(n.Precision))
			j.flag(n.HasPrecision)
		}
	case parser.CurrentDateTimeExpr:
		return j.utilityExpressionSyntaxFields(&n, anchor)
	case *parser.FunctionExpr:
		if utilityNode(j, n, "FunctionExpr") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			utilitySlice(j, n.Args, anchor)
			utilitySlice(j, n.ArgNames, anchor)
			j.flag(n.Variadic)
			j.flag(n.Syntax == parser.SQLFunctionSyntax || n.StringSyntax != parser.OrdinaryStringSyntax)
			j.utilitySyntax(n.Window, anchor)
			j.flag(n.Star)
			j.flag(n.Distinct)
			utilitySlice(j, n.Order, anchor)
			j.utilitySyntax(n.Filter, anchor)
			j.flag(n.Within)
			utilitySlice(j, n.ColumnDefinitions, anchor)
		}
	case parser.FunctionExpr:
		return j.utilityExpressionSyntaxFields(&n, anchor)
	case *parser.AggregateExpr:
		if utilityNode(j, n, "AggregateExpr") {
			j.utilityPosition(n.Pos, anchor)
			j.text(n.Name)
			j.flag(n.Star)
			utilitySlice(j, n.Args, anchor)
			utilitySlice(j, n.Order, anchor)
			j.flag(n.Distinct)
			j.flag(n.Variadic)
			j.flag(n.Within)
			j.utilitySyntax(n.Filter, anchor)
			j.utilitySyntax(n.Schema, anchor)
			j.utilitySyntax(n.Window, anchor)
			j.utilitySyntax(n.JSON, anchor)
		}
	case parser.AggregateExpr:
		return j.utilityExpressionSyntaxFields(&n, anchor)
	case *parser.CastExpr:
		if utilityNode(j, n, "CastExpr") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(n.Child, anchor)
			j.utilitySyntax(&n.TypeName, anchor)
		}
	case parser.CastExpr:
		return j.utilityExpressionSyntaxFields(&n, anchor)
	case *parser.RowExpr:
		if utilityNode(j, n, "RowExpr") {
			j.utilityPosition(n.Pos, anchor)
			utilitySlice(j, n.Fields, anchor)
			j.flag(n.Explicit)
		}
	case parser.RowExpr:
		return j.utilityExpressionSyntaxFields(&n, anchor)
	case *parser.FieldExpr:
		if utilityNode(j, n, "FieldExpr") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(n.Base, anchor)
			j.utilitySyntax(&n.Field, anchor)
			j.flag(n.Expansion)
		}
	case parser.FieldExpr:
		return j.utilityExpressionSyntaxFields(&n, anchor)
	case *parser.SubqueryExpr:
		if utilityNode(j, n, "SubqueryExpr") {
			j.utilityPosition(n.Pos, anchor)
			j.number(uint64(n.Kind))
			j.utilitySyntax(n.Query, anchor)
			j.utilitySyntax(n.Left, anchor)
			j.utilitySyntax(&n.Operator, anchor)
			j.flag(n.Negate)
		}
	case parser.SubqueryExpr:
		return j.utilityExpressionSyntaxFields(&n, anchor)
	case *parser.GroupingExpr:
		if utilityNode(j, n, "GroupingExpr") {
			j.utilityPosition(n.Pos, anchor)
			utilitySlice(j, n.Args, anchor)
		}
	case parser.GroupingExpr:
		return j.utilityExpressionSyntaxFields(&n, anchor)
	case *parser.CaseExpr:
		if utilityNode(j, n, "CaseExpr") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(n.Test, anchor)
			utilitySlice(j, n.Arms, anchor)
			j.utilitySyntax(n.Else, anchor)
		}
	case parser.CaseExpr:
		return j.utilityExpressionSyntaxFields(&n, anchor)
	case *parser.CaseArm:
		if utilityNode(j, n, "CaseArm") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(n.Condition, anchor)
			j.utilitySyntax(n.Result, anchor)
		}
	case *parser.ConditionalExpr:
		if utilityNode(j, n, "ConditionalExpr") {
			j.utilityPosition(n.Pos, anchor)
			j.number(uint64(n.Kind))
			utilitySlice(j, n.Args, anchor)
		}
	case parser.ConditionalExpr:
		return j.utilityExpressionSyntaxFields(&n, anchor)
	case *parser.MergeActionExpr:
		if utilityNode(j, n, "MergeActionExpr") {
			j.utilityPosition(n.Pos, anchor)
		}
	case parser.MergeActionExpr:
		return j.utilityExpressionSyntaxFields(&n, anchor)
	default:
		return false
	}
	return true
}
