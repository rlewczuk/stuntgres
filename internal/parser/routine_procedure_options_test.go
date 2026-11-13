package parser

import (
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"stuntgres/internal/sqlstate"
)

func TestRoutineProcedureOptionShapes(t *testing.T) {
	position := func(source, token string) Position {
		at := strings.Index(source, token)
		if at < 0 {
			t.Fatalf("missing token %q in %q", token, source)
		}
		return Position{Offset: at, Character: utf8.RuneCountInString(source[:at]) + 1}
	}
	for _, option := range []string{
		"STRICT", "IMMUTABLE", "STABLE", "VOLATILE", "LEAKPROOF", "WINDOW",
		"NOT LEAKPROOF", "CALLED ON NULL INPUT", "RETURNS NULL ON NULL INPUT",
		"COST 1", "COST -1.5", "COST +2e3", "ROWS 1", "ROWS +2", "ROWS -1.5",
		"SUPPORT pc_support", "SUPPORT public.pc_support", `SUPPORT "cost"."support"`,
		"PARALLEL SAFE", "PARALLEL arbitrary", `PARALLEL "strict"`, "PARALLEL integer",
	} {
		for _, form := range []string{
			"%s LANGUAGE SQL AS 'SELECT 1'",
			"LANGUAGE SQL %s AS 'SELECT 1'",
			"LANGUAGE SQL AS 'SELECT 1' %s",
			"AS 'SELECT 1' %s LANGUAGE SQL",
			"AS 'SELECT 1' LANGUAGE SQL %s",
			"%s BEGIN ATOMIC SELECT 1; END",
			"LANGUAGE SQL %s BEGIN ATOMIC SELECT 1; END",
		} {
			clause := strings.Replace(form, "%s", option, 1)
			source := "/* café 雪 */ CREATE OR REPLACE PROCEDURE pc_bad(OUT answer integer) " + clause
			statements, err := Parse(source)
			if err != nil || len(statements) != 1 {
				t.Fatal(source, statements, err)
			}
			d, ok := statements[0].(*CreateFunction)
			if !ok || !d.Procedure || !d.Replace || d.ResultSpecified || len(d.Arguments) != 1 || d.Arguments[0].Mode != GrantRoutineArgumentModeOut || d.Arguments[0].Name.Text != "answer" || d.Language.Text != "sql" {
				t.Fatal("procedure declaration lost", source, d)
			}
			if len(d.Attributes) != 1 || d.Attributes[0].Pos != position(source, option) {
				t.Fatal("complete option introducer position lost", source, d.Attributes)
			}
			if strings.Contains(form, "ATOMIC") {
				if len(d.Standard) != 1 || d.Body != "" {
					t.Fatal("standard body lost", source, d)
				}
			} else if d.Body != "SELECT 1" || d.Standard != nil {
				t.Fatal("quoted body lost", source, d)
			}
		}
	}
	const prefix = "/* café 雪 */ CREATE PROCEDURE pc_bad() LANGUAGE SQL AS 'SELECT 1'"
	for _, tc := range []struct{ suffix, at string }{
		{" nonsense", "nonsense"}, {" 123", "123"},
		{" COST", ""}, {" ROWS", ""}, {" SUPPORT", ""}, {" PARALLEL", ""},
		{" NOT", ""}, {" CALLED ON NULL", ""}, {" RETURNS NULL ON NULL", ""},
		{" COST nope", "nope"}, {" ROWS nope", "nope"},
		{" CALLED NULL INPUT", "NULL"}, {" RETURNS integer", "integer"},
		{" COST 1 nonsense", "nonsense"}, {" STRICT nonsense", "nonsense"},
		{` "strict"`, `"strict"`}, {` "cost" 1`, `"cost"`},
		{` "called" ON NULL INPUT`, `"called"`}, {` NOT "leakproof"`, `"leakproof"`},
		{` CALLED ON NULL "input"`, `"input"`},
	} {
		source := prefix + tc.suffix
		statements, err := Parse(source)
		var diagnostic *sqlstate.Error
		wantPosition := utf8.RuneCountInString(source) + 1
		wantMessage := "syntax error at end of input"
		if tc.at != "" {
			wantPosition = position(source, tc.at).Character
			wantMessage = `syntax error at or near "` + tc.at + `"`
		}
		if len(statements) != 0 || !errors.As(err, &diagnostic) || diagnostic.Code != "42601" || diagnostic.Position != strconv.Itoa(wantPosition) || diagnostic.Message != wantMessage {
			t.Fatal("malformed option must fail the whole parse at its token/EOF", source, statements, err)
		}
	}
	for _, source := range []string{
		prefix + " STRICT; invalid",
		prefix + "; CREATE PROCEDURE other() LANGUAGE SQL AS 'SELECT 1' nonsense",
		prefix + " nonsense; SELECT 1",
	} {
		if statements, err := Parse(source); err == nil || len(statements) != 0 {
			t.Fatal("published a valid prefix", source, statements, err)
		}
	}
	source := "CREATE PROCEDURE p() COST 1 LANGUAGE SQL STRICT AS 'SELECT 1' VOLATILE; CREATE PROCEDURE q() LANGUAGE SQL AS 'SELECT 2'; SELECT called,cost,support,parallel,strict FROM names"
	statements, err := Parse(source)
	if err != nil || len(statements) != 3 {
		t.Fatal("options leaked into later statements or ordinary names", statements, err)
	}
	first := statements[0].(*CreateFunction)
	second := statements[1].(*CreateFunction)
	if len(first.Attributes) != 3 || first.Attributes[0].Pos != position(source, "COST") || len(second.Attributes) != 0 {
		t.Fatal("first complete introducer or per-declaration ownership lost", first, second)
	}
	for _, source := range []string{
		"CREATE FUNCTION f() RETURNS integer STRICT LANGUAGE SQL VOLATILE AS 'SELECT 1'",
		"CREATE FUNCTION f() RETURNS integer AS 'SELECT 1' STRICT LANGUAGE SQL VOLATILE",
		"CREATE FUNCTION f() RETURNS SETOF integer STRICT LANGUAGE SQL VOLATILE BEGIN ATOMIC SELECT 1; END",
	} {
		statements, err := Parse(source)
		if err != nil || len(statements) != 1 {
			t.Fatal(source, statements, err)
		}
		d := statements[0].(*CreateFunction)
		if !hasRoutineAttribute(d, RoutineAttributeKindStrict) || !hasRoutineAttribute(d, RoutineAttributeKindVolatile) || d.Procedure {
			t.Fatal("function attributes changed", d)
		}
	}
}

func TestRoutineSecuritySyntax(t *testing.T) {
	for _, head := range []string{
		"CREATE FUNCTION security_shape() RETURNS integer LANGUAGE SQL AS 'SELECT 1' ",
		"CREATE OR REPLACE FUNCTION security_shape() RETURNS integer LANGUAGE SQL AS 'SELECT 1' ",
		"CREATE PROCEDURE security_shape() LANGUAGE SQL AS 'SELECT 1' ",
		"CREATE OR REPLACE PROCEDURE security_shape() LANGUAGE SQL AS 'SELECT 1' ",
		"ALTER FUNCTION security_shape() ",
		"ALTER PROCEDURE security_shape() ",
		"ALTER ROUTINE security_shape() ",
	} {
		for _, clause := range []string{"SECURITY ", "EXTERNAL SECURITY "} {
			base := "/* café 雪 */ " + head
			for _, mode := range []string{"bogus", "current", `"definer"`, `"invoker"`, `"DEFINER"`, "'invoker'", "123", ""} {
				source := base + clause + mode
				statements, err := Parse(source)
				var diagnostic *sqlstate.Error
				want := sqlstate.Error{
					Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42601",
					Message:  `syntax error at or near "` + mode + `"`,
					Position: strconv.Itoa(utf8.RuneCountInString(base+clause) + 1),
				}
				if mode == "" {
					want.Message = "syntax error at end of input"
				}
				if len(statements) != 0 || !errors.As(err, &diagnostic) || !reflect.DeepEqual(*diagnostic, want) {
					t.Fatal("security mode must fail the whole parse at its token/EOF", source, statements, err, want)
				}
				for _, script := range []string{"SELECT 1; " + source, source + "; SELECT 1"} {
					if statements, err := Parse(script); err == nil || len(statements) != 0 {
						t.Fatal("malformed security mode published a script prefix", script, statements, err)
					}
				}
			}
			for _, mode := range []string{"DEFINER", "INVOKER", "dEfInEr", "iNvOkEr"} {
				source := base + clause + mode
				statements, err := Parse(source)
				if err != nil || len(statements) != 1 {
					t.Fatal("valid unquoted mode", source, statements, err)
				}
				var attributes []RoutineAttribute
				switch node := statements[0].(type) {
				case *CreateFunction:
					attributes = node.Attributes
				case *AlterRoutine:
					attributes = node.Attributes
				default:
					t.Fatalf("unexpected routine node %T", node)
				}
				want := RoutineAttribute{
					Kind: RoutineAttributeKindSecurity, Value: strings.ToLower(mode),
					Pos: Position{Offset: len(base), Character: utf8.RuneCountInString(base) + 1},
				}
				if len(attributes) != 1 || attributes[0] != want {
					t.Fatal("normalized security value/introducer position", source, attributes, want)
				}
			}
		}
	}
	for _, source := range []string{
		`SELECT definer,invoker,"definer","invoker" FROM definer`,
		`CREATE TABLE invoker(definer integer, invoker integer)`,
		`CREATE FUNCTION definer(invoker integer) RETURNS integer LANGUAGE SQL AS 'SELECT invoker'`,
		`CREATE PROCEDURE invoker(definer integer) LANGUAGE SQL AS 'SELECT definer'`,
	} {
		if statements, err := Parse(source); err != nil || len(statements) != 1 {
			t.Fatal("security words must remain ordinary identifiers", source, statements, err)
		}
	}
	const duplicate = "ALTER FUNCTION security_shape() SECURITY DEFINER EXTERNAL SECURITY INVOKER"
	statements, err := Parse(duplicate)
	if err != nil || len(statements) != 1 {
		t.Fatal("complete duplicate security clauses belong to utility validation", statements, err)
	}
	attributes := statements[0].(*AlterRoutine).Attributes
	if len(attributes) != 2 || attributes[0].Value != "definer" || attributes[1].Value != "invoker" || attributes[1].Pos.Offset != strings.Index(duplicate, "EXTERNAL") {
		t.Fatal("duplicate security order/introducer position", attributes)
	}
}
