package parser

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestInsertValuesSubqueryIsPredicates(t *testing.T) {
	const left = "(SELECT TRUE)"
	for _, tc := range []struct {
		tail string
		kind PredicateKind
	}{
		{"IS NULL", IsNull},
		{"IS NOT NULL", IsNotNull},
		{"IS TRUE", IsTrue},
		{"IS NOT TRUE", IsNotTrue},
		{"IS FALSE", IsFalse},
		{"IS NOT FALSE", IsNotFalse},
		{"IS UNKNOWN", IsUnknown},
		{"IS NOT UNKNOWN", IsNotUnknown},
		{"IS DISTINCT FROM $3", IsDistinct},
		{"IS NOT DISTINCT FROM $3", IsNotDistinct},
	} {
		t.Run(tc.tail, func(t *testing.T) {
			cell := left + " " + tc.tail
			check := func(t *testing.T, q string, expr Expr, offset int, restricted bool) {
				t.Helper()
				p := assertInsertValuesSubqueryPredicate(t, q, expr, tc.kind, offset, offset+len(left)+1, restricted)
				if tc.kind == IsDistinct || tc.kind == IsNotDistinct {
					assertInsertValuesSubqueryParameter(t, q, p.Right, 3, offset+len(cell)-len("$3"))
				} else if p.Right != nil {
					t.Fatalf("%s: unexpected right operand %#v", tc.tail, p.Right)
				}
			}
			t.Run("values", func(t *testing.T) {
				q := "/*é*/ INSERT INTO t VALUES (" + cell + ")"
				rows := insertValuesSubqueryRows(t, q, 1, 1)
				check(t, q, rows[0][0], strings.Index(q, cell), true)
			})
			for _, prefix := range []string{"", "INSERT INTO t "} {
				name := "select"
				if prefix != "" {
					name = "insert_select"
				}
				t.Run(name, func(t *testing.T) {
					q := prefix + "SELECT /*é*/ " + cell + " WHERE " + cell
					stmt := parseInsertValuesSubqueryStatement(t, q)
					var sel *Select
					if prefix == "" {
						sel, _ = stmt.(*Select)
					} else if insert, ok := stmt.(*Insert); ok && insert.Source != nil {
						sel = insert.Source.Select
					}
					if sel == nil || len(sel.Targets) != 1 {
						t.Fatalf("%s: expected one SELECT target, got %#v", q, stmt)
					}
					check(t, q, sel.Targets[0], strings.Index(q, cell), false)
					check(t, q, sel.Where, strings.LastIndex(q, cell), false)
				})
			}
		})
	}

	t.Run("multiple_rows", func(t *testing.T) {
		q := "/*é*/ INSERT INTO t VALUES ($2, ((SELECT TRUE)) IS NOT DISTINCT FROM 1 = 1, DEFAULT), (DEFAULT, (SELECT TRUE) IS DISTINCT FROM $3, $1)"
		rows := insertValuesSubqueryRows(t, q, 2, 3)
		for i, offset := range []int{strings.Index(q, "DEFAULT"), strings.LastIndex(q, "DEFAULT")} {
			expr := rows[i][2-2*i]
			if def, ok := expr.(DefaultExpr); !ok || def.Pos != insertValuesSubqueryPosition(q, offset) {
				t.Fatalf("row %d: lost positioned DEFAULT: %#v", i, expr)
			}
		}
		assertInsertValuesSubqueryParameter(t, q, rows[0][0], 2, strings.Index(q, "$2"))
		assertInsertValuesSubqueryParameter(t, q, rows[1][2], 1, strings.Index(q, "$1"))

		p := assertInsertValuesSubqueryPredicate(t, q, rows[0][1], IsNotDistinct, strings.Index(q, "((SELECT"), strings.Index(q, "IS NOT DISTINCT"), true)
		rhs := strings.Index(q, "1 = 1")
		op, ok := p.Right.(OperatorExpr)
		if !ok || len(op.Name.Parts) != 1 || op.Name.Parts[0].Text != "=" || len(op.Args) != 2 || op.Pos != insertValuesSubqueryPosition(q, rhs+2) {
			t.Fatalf("DISTINCT right operand must be the positioned comparison: %#v", p.Right)
		}
		for i, arg := range op.Args {
			lit, ok := arg.(LiteralExpr)
			if !ok || lit.Value.Kind != IntegerValue || lit.Value.Integer != 1 || lit.Value.Pos != insertValuesSubqueryPosition(q, rhs+4*i) {
				t.Fatalf("comparison operand %d: %#v", i, arg)
			}
		}
		p = assertInsertValuesSubqueryPredicate(t, q, rows[1][1], IsDistinct, strings.LastIndex(q, left), strings.Index(q, "IS DISTINCT"), true)
		assertInsertValuesSubqueryParameter(t, q, p.Right, 3, strings.Index(q, "$3"))
	})

	t.Run("legacy_grouping", func(t *testing.T) {
		q := "/*é*/ INSERT INTO t VALUES ((SELECT TRUE), ((SELECT TRUE) ISNULL))"
		rows := insertValuesSubqueryRows(t, q, 1, 2)
		assertInsertValuesScalarSubquery(t, q, rows[0][0], strings.Index(q, left))
		p := assertInsertValuesSubqueryPredicate(t, q, rows[0][1], IsNull, strings.LastIndex(q, left), strings.Index(q, "ISNULL"), false)
		if p.Right != nil {
			t.Fatalf("grouped ISNULL has a right operand: %#v", p.Right)
		}
	})
}

func TestInsertValuesSubqueryIsDiagnostics(t *testing.T) {
	const head = "INSERT INTO t VALUES ((SELECT TRUE) "
	for _, tc := range []struct {
		query, token string
		position     int
	}{
		{head + "IS)", ")", 39},
		{head + "IS NOT)", ")", 43},
		{head + "IS DISTINCT)", ")", 48},
		{head + "IS DISTINCT FROM)", ")", 53},
		{head + "IS NOT DISTINCT FROM)", ")", 57},
		{head + "IS FOO)", "FOO", 40},
		{head + "IS NULL); junk", "junk", 47},
	} {
		for _, prefix := range []string{"", "/*é*/ "} {
			q := prefix + tc.query
			t.Run(q, func(t *testing.T) {
				keywordDiagnostic(t, q, "42601", fmt.Sprintf("syntax error at or near %q", tc.token), strconv.Itoa(tc.position+utf8.RuneCountInString(prefix)))
			})
		}
	}

	for _, cell := range []string{
		"TRUE IS TRUE",
		"TRUE IS DISTINCT FROM FALSE",
		"(SELECT TRUE) ISNULL",
		"(SELECT TRUE) NOTNULL",
		"EXISTS(SELECT TRUE) IS NULL",
		"(SELECT 1) IN (SELECT 1)",
		"(SELECT 1) = ANY (SELECT 1)",
		"(SELECT TRUE) IS DISTINCT FROM TRUE IS NULL",
	} {
		t.Run(cell, func(t *testing.T) {
			q := "INSERT INTO t VALUES (" + cell + ")"
			statements, err := Parse(q)
			var state interface{ SQLState() string }
			if statements != nil || !errors.As(err, &state) || state.SQLState() != "42601" {
				t.Fatalf("%s: got %#v, %v; want no statement and SQLSTATE 42601", q, statements, err)
			}
		})
	}
}

func parseInsertValuesSubqueryStatement(t *testing.T, q string) Statement {
	t.Helper()
	statements, err := Parse(q)
	if err != nil || len(statements) != 1 {
		t.Fatalf("%s: expected one statement, got %#v, %v", q, statements, err)
	}
	return statements[0]
}

func insertValuesSubqueryRows(t *testing.T, q string, height, width int) [][]Expr {
	t.Helper()
	stmt := parseInsertValuesSubqueryStatement(t, q)
	insert, ok := stmt.(*Insert)
	if !ok || insert.Source != nil || len(insert.Rows) != height {
		t.Fatalf("%s: expected INSERT with %d VALUES rows, got %#v", q, height, stmt)
	}
	for i, row := range insert.Rows {
		if len(row) != width {
			t.Fatalf("row %d: expected %d cells, got %#v", i, width, row)
		}
	}
	return insert.Rows
}

func assertInsertValuesSubqueryPredicate(t *testing.T, q string, expr Expr, kind PredicateKind, left, operator int, restricted bool) PredicateExpr {
	t.Helper()
	p, ok := expr.(PredicateExpr)
	if !ok || p.Kind != kind || p.Pos != insertValuesSubqueryPosition(q, operator) {
		t.Fatalf("%s: expected predicate kind %v at byte %d, got %#v", q, kind, operator, expr)
	}
	if p.IsRestrictedInsertValuesPredicate() != restricted {
		t.Fatalf("%s: predicate at byte %d has wrong restricted INSERT VALUES provenance: %#v", q, operator, p)
	}
	assertInsertValuesScalarSubquery(t, q, p.Left, left)
	return p
}

func assertInsertValuesScalarSubquery(t *testing.T, q string, expr Expr, offset int) {
	t.Helper()
	sub, ok := expr.(SubqueryExpr)
	if !ok || sub.Kind != SubqueryScalar || sub.Pos != insertValuesSubqueryPosition(q, offset) || sub.Query == nil {
		t.Fatalf("%s: expected scalar subquery at byte %d, got %#v", q, offset, expr)
	}
	selectOffset := offset + strings.Index(q[offset:], "SELECT TRUE")
	if sub.Query.Pos != insertValuesSubqueryPosition(q, selectOffset) || len(sub.Query.Targets) != 1 {
		t.Fatalf("%s: lost positioned SELECT: %#v", q, sub.Query)
	}
	target, ok := sub.Query.Targets[0].(LiteralExpr)
	if !ok || target.Value.Kind != BooleanValue || !target.Value.Boolean || target.Value.Pos != insertValuesSubqueryPosition(q, selectOffset+len("SELECT ")) {
		t.Fatalf("%s: lost SELECT TRUE target: %#v", q, sub.Query.Targets[0])
	}
}

func assertInsertValuesSubqueryParameter(t *testing.T, q string, expr Expr, number, offset int) {
	t.Helper()
	want := ParameterExpr{Number: number, Pos: insertValuesSubqueryPosition(q, offset)}
	if got, ok := expr.(ParameterExpr); !ok || got != want {
		t.Fatalf("%s: expected %#v, got %#v", q, want, expr)
	}
}

func insertValuesSubqueryPosition(q string, offset int) Position {
	return Position{Offset: offset, Character: utf8.RuneCountInString(q[:offset]) + 1}
}
