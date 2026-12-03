package parser

import (
	"errors"
	"strconv"
	"strings"
	"stuntgres/internal/sqlstate"
	"testing"
	"unicode/utf8"
)

func TestPLpgSQLStaticReturnQueryParser(t *testing.T) {
	t.Run("source_and_destinations", func(t *testing.T) {
		const query = "SELECT /* keep é */ 1"
		const source = "BEGIN /* é中 */ RETURN QUERY\n/* leading */ " + query + " /* trailing 中 */;\n" +
			"RETURN QUERY VALUES (2); RETURN QUERY SELECT 3 INTO ordinary_table; RETURN QUERY CALL p(1); " +
			"RETURN QUERY EXPLAIN SELECT 1; RETURN QUERY COMMIT; CALL p(1); END"
		block, err := ParsePLpgSQL(source, PLReturnPolicy{})
		if err != nil {
			t.Fatal(err)
		}
		if len(block.Statements) != 7 {
			t.Fatal("statement boundary lost", block.Statements)
		}
		position := func(offset int) Position {
			return Position{Offset: offset, Character: utf8.RuneCountInString(source[:offset]) + 1}
		}
		for i, statement := range block.Statements[:6] {
			if q := statement.SQL; statement.Into != nil || statement.Dynamic != nil || statement.Transaction != nil || q == nil || q.Kind != PLReturnQuerySQL || !ValidPLSQLStatement(q, statement.Pos, source) {
				t.Fatalf("statement %d lost static SQL admission: %+v", i, statement)
			}
		}
		first := block.Statements[0]
		q := first.SQL
		start := strings.Index(source, query)
		if first.Pos != position(strings.Index(source, "RETURN")) || q.Start != position(start) || q.End != position(start+len(query)) || q.Delimiter != position(strings.IndexByte(source, ';')) || q.Text != query {
			t.Fatalf("wrong RETURN/query coordinates or token span: RETURN=%+v SQL=%+v", first.Pos, q)
		}
		if got := block.Statements[1].SQL.Text; got != "VALUES (2)" {
			t.Fatalf("wrong VALUES query: %q", got)
		}
		selectInto, ok := block.Statements[2].SQL.Query.(*Select)
		if !ok || LeftmostSelect(selectInto).Into == nil {
			t.Fatal("SQL INTO was stripped or lowered")
		}
		if _, ok := block.Statements[3].SQL.Query.(*Call); !ok || block.Statements[6].SQL.Kind != PLCallSQL {
			t.Fatal("SQL CALL and standalone PL CALL did not stay distinct")
		}
		if _, ok := block.Statements[4].SQL.Query.(*Explain); !ok {
			t.Fatal("EXPLAIN did not use ordinary SQL syntax")
		}
		if command, ok := block.Statements[5].SQL.Query.(*TransactionControl); !ok || command.Kind != KindCommit {
			t.Fatal("COMMIT was not retained as SQL syntax")
		}
	})

	t.Run("contextual_words", func(t *testing.T) {
		block, err := ParsePLpgSQL(`BEGIN RETURN 'query'; RETURN "query"; RETURN NEXT 3; RETURN QUERY /* gap */ ExEcUtE 'SELECT 1'; END`, PLReturnPolicy{ForbidStaticReturnQuery: true})
		if err != nil {
			t.Fatal(err)
		}
		if !block.Statements[0].Return || !block.Statements[1].Return || block.Statements[2].ReturnNext == nil {
			t.Fatal("RETURN value or RETURN NEXT claimed by contextual QUERY")
		}
		if d := block.Statements[3].Dynamic; d == nil || !d.ReturnQuery || block.Statements[3].SQL != nil {
			t.Fatal("EXECUTE did not retain the dynamic grammar")
		}
	})

	for _, tc := range []struct {
		name, source, code, message, marker string
		forbid                              bool
	}{
		{"malformed_unreachable", "BEGIN IF false THEN RETURN QUERY SELECT 1 + ; END IF; END", "42601", "syntax error at end of input", " ;", false},
		{"empty", "BEGIN RETURN QUERY /* none */; END", "42601", `missing SQL statement at or near ";"`, ";", false},
		{"non_set", "BEGIN /* é中 */ RETURN QUERY SELECT 1 + ; END", "42804", "cannot use RETURN QUERY in a non-SETOF function", "RETURN", true},
		{"non_set_quoted_execute", `BEGIN RETURN QUERY "execute" 'SELECT 1'; END`, "42804", "cannot use RETURN QUERY in a non-SETOF function", "RETURN", true},
		{"non_set_bad_head", "BEGIN RETURN QUERY 'unterminated", "42804", "cannot use RETURN QUERY in a non-SETOF function", "RETURN", true},
		{"invalid_suffix", "BEGIN RETURN QUERY SELECT 1; END; SELECT 2", "42601", "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParsePLpgSQL(tc.source, PLReturnPolicy{ForbidStaticReturnQuery: tc.forbid})
			var diagnostic *sqlstate.Error
			if !errors.As(err, &diagnostic) || diagnostic.Code != tc.code {
				t.Fatalf("wanted SQLSTATE %s, got %v", tc.code, err)
			}
			if tc.marker != "" {
				want := strconv.Itoa(utf8.RuneCountInString(tc.source[:strings.Index(tc.source, tc.marker)]) + 1)
				if diagnostic.Message != tc.message || diagnostic.Position != want {
					t.Fatalf("wrong diagnostic (want %q at %s): %+v", tc.message, want, diagnostic)
				}
			}
		})
	}
}
