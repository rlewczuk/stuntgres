package parser

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// TestVisitExprChildrenWrittenOrder parses each expression and checks the kinds of the visited
// children and that their source offsets follow the written order.
func TestVisitExprChildrenWrittenOrder(t *testing.T) {
	for _, tc := range []struct {
		expression string
		parent     string
		children   string
	}{
		{"a + b", "OperatorExpr", "ColumnExpr ColumnExpr"},
		{"a IN (1, b)", "InListExpr", "ColumnExpr LiteralExpr ColumnExpr"},
		{"a = ANY(ARRAY[1, 2])", "ArrayComparisonExpr", "ColumnExpr ArrayExpr"},
		{"CASE WHEN a THEN 1 END", "CaseExpr", "ColumnExpr LiteralExpr"},
		{"CASE a WHEN 1 THEN 2 ELSE 3 END", "CaseExpr", "ColumnExpr LiteralExpr LiteralExpr LiteralExpr"},
		{"a[1:2][3]", "SubscriptExpr", "ColumnExpr LiteralExpr LiteralExpr LiteralExpr"},
		{"a AT LOCAL", "TimeZoneExpr", "ColumnExpr"},
		{"a AT TIME ZONE b", "TimeZoneExpr", "ColumnExpr ColumnExpr"},
		{"NOT a", "LogicalExpr", "ColumnExpr"},
		{"a AND b", "LogicalExpr", "ColumnExpr ColumnExpr"},
		{"a IS DISTINCT FROM NULL", "PredicateExpr", "ColumnExpr LiteralExpr"},
		{"a IS NULL", "PredicateExpr", "ColumnExpr"},
		{"(a).f", "FieldExpr", "ColumnExpr"},
		{"ROW(a, 1)", "RowExpr", "ColumnExpr LiteralExpr"},
		{"COALESCE(a, 1)", "ConditionalExpr", "ColumnExpr LiteralExpr"},
		{"a::integer", "CastExpr", "ColumnExpr"},
		{"f(a, b)", "FunctionExpr", "ColumnExpr ColumnExpr"},
		{"string_agg(a, b ORDER BY c) FILTER (WHERE d)", "", "ColumnExpr ColumnExpr ColumnExpr ColumnExpr"},
		{"sum(a) OVER (PARTITION BY b ORDER BY c ROWS BETWEEN d PRECEDING AND e FOLLOWING)", "",
			"ColumnExpr ColumnExpr ColumnExpr ColumnExpr ColumnExpr"},
		{"EXISTS (SELECT a FROM t)", "SubqueryExpr", ""},
		{"a IN (SELECT b FROM t)", "SubqueryExpr", "ColumnExpr"},
		{"XMLELEMENT(NAME x, XMLATTRIBUTES(a AS b), c)", "XMLConstructExpr", "ColumnExpr ColumnExpr"},
		{"a", "ColumnExpr", ""},
		{"1", "LiteralExpr", ""},
	} {
		statements, err := Parse("SELECT " + tc.expression + " FROM t")
		if err != nil {
			t.Fatal(tc.expression, err)
		}
		root := statements[0].(*Select).Targets[0]
		if parent := strings.TrimPrefix(fmt.Sprintf("%T", root), "parser."); tc.parent != "" && parent != tc.parent {
			t.Fatalf("%s: parsed as %s", tc.expression, parent)
		}
		var kinds []string
		previous := -1
		if err := VisitExprChildren(root, func(child Expr) error {
			kinds = append(kinds, strings.TrimPrefix(fmt.Sprintf("%T", child), "parser."))
			offset := child.SourcePosition().Offset
			if offset <= previous {
				return fmt.Errorf("child at offset %d after offset %d", offset, previous)
			}
			previous = offset
			return nil
		}); err != nil {
			t.Fatal(tc.expression, err)
		}
		if got := strings.Join(kinds, " "); got != tc.children {
			t.Fatalf("%s: children %q, want %q", tc.expression, got, tc.children)
		}
	}
}

func TestVisitExprChildrenStopsAtError(t *testing.T) {
	statements, err := Parse("SELECT f(a, b, c) FROM t")
	if err != nil {
		t.Fatal(err)
	}
	stop := errors.New("stop")
	visited := 0
	err = VisitExprChildren(statements[0].(*Select).Targets[0], func(Expr) error {
		visited++
		return stop
	})
	if err != stop || visited != 1 {
		t.Fatal(err, visited)
	}
}

func TestVisitExprChildrenNormalizedArgumentOrder(t *testing.T) {
	statements, err := Parse("SELECT POSITION($1 IN $2) FROM t")
	if err != nil {
		t.Fatal(err)
	}
	var parameters []int
	err = VisitExprChildren(statements[0].(*Select).Targets[0], func(child Expr) error {
		parameter, ok := child.(ParameterExpr)
		if !ok {
			return fmt.Errorf("expected a parameter, got %T", child)
		}
		parameters = append(parameters, parameter.Number)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(parameters) != 2 || parameters[0] != 2 || parameters[1] != 1 {
		t.Fatalf("visited parameters %v, want [2 1]", parameters)
	}
}
