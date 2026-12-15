package reference_test

import (
	"fmt"
	"strconv"
	"strings"
	"stuntgres/reference/fixture"
	"testing"
	"unicode/utf8"
)

func uuidSendDiagnostic(q, code, message, hint, at string, last bool) fixture.Diagnostic {
	d := fixture.Diagnostic{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: code, Message: message, Hint: hint}
	if at != "" {
		i := strings.Index(q, at)
		if last {
			i = strings.LastIndex(q, at)
		}
		d.Position = strconv.Itoa(utf8.RuneCountInString(q[:i]) + 1)
	}
	return d
}

func TestReferenceUUIDSendDiagnostics(t *testing.T) {
	uuidSendScenario(t, func(p *fixture.Pair, b fixture.Backend) {
		fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec("CREATE TABLE uuid_send_errors(v uuid,t text,n integer)", 0))
		const hint = "No function matches the given name and argument types. You might need to add explicit type casts."
		type diagnosticCase struct {
			q, code, message, hint, at string
			last                       bool
		}
		const f = "uuid_send"
		cases := []diagnosticCase{}
		for _, arg := range []struct{ sql, typ string }{
			{"1", "integer"}, {"TRUE", "boolean"}, {"t", "text"}, {"", ""},
			{"v,v", "uuid, uuid"}, {"uuid => v", "uuid => uuid"}, {"x => '" + uuidSendV7 + "'", "x => unknown"},
		} {
			cases = append(cases, diagnosticCase{"SELECT " + f + "(" + arg.sql + ") FROM uuid_send_errors", "42883", "function " + f + "(" + arg.typ + ") does not exist", hint, f, false})
		}
		cases = append(cases,
			diagnosticCase{"SELECT " + f + "(VARIADIC ARRAY[v]) FROM uuid_send_errors", "42883", "function " + f + "(uuid[]) does not exist", hint, f, false},
			diagnosticCase{"SELECT public." + f + "(v) FROM uuid_send_errors", "42883", "function public." + f + "(uuid) does not exist", hint, "public", false},
			diagnosticCase{`SELECT "` + strings.ToUpper(f) + `"(v) FROM uuid_send_errors`, "42883", "function " + strings.ToUpper(f) + "(uuid) does not exist", hint, `"` + strings.ToUpper(f) + `"`, false},
			diagnosticCase{"SELECT " + f + "(x => v,x => v) FROM uuid_send_errors", "42601", `argument name "x" used more than once`, "", "x =>", true},
			diagnosticCase{"SELECT " + f + "(x => v,v) FROM uuid_send_errors", "42601", "positional argument cannot follow named argument", "", "v)", false},
			diagnosticCase{"SELECT " + f + "(" + strings.TrimSuffix(strings.Repeat("v,", 101), ",") + ") FROM uuid_send_errors", "54023", "cannot pass more than 100 arguments to a function", "", f, false},
		)
		for _, decoration := range []struct{ args, suffix, label, kind string }{
			{"DISTINCT v", "", "DISTINCT", "an aggregate function"},
			{"v ORDER BY 1", "", "ORDER BY", "an aggregate function"},
			{"v", " FILTER (WHERE true)", "FILTER", "an aggregate function"},
			{"v", " OVER ()", "OVER", "a window function nor an aggregate function"},
		} {
			cases = append(cases, diagnosticCase{"SELECT " + f + "(" + decoration.args + ")" + decoration.suffix + " FROM uuid_send_errors", "42809", decoration.label + " specified, but " + f + " is not " + decoration.kind, "", f, false})
		}
		for _, prefix := range []string{"", "/*é*/ "} {
			cases = append(cases, diagnosticCase{prefix + "SELECT " + f + "('bad') FROM uuid_send_errors", "22P02", `invalid input syntax for type uuid: "bad"`, "", "'bad'", false})
		}
		for _, args := range []string{"missing", "missing,v", "x => missing,x => v"} {
			cases = append(cases, diagnosticCase{"SELECT " + f + "(" + args + ") FILTER (WHERE missing_filter) FROM uuid_send_errors", "42703", `column "missing" does not exist`, "", "missing", false})
		}
		for _, args := range []string{"v", "1", "", "x => v", strings.TrimSuffix(strings.Repeat("v,", 101), ",")} {
			cases = append(cases, diagnosticCase{"SELECT " + f + "(" + args + ") FILTER (WHERE missing_filter) FROM uuid_send_errors", "42703", `column "missing_filter" does not exist`, "", "missing_filter", false})
		}
		cases = append(cases,
			diagnosticCase{"SELECT " + f + "(v) FILTER (WHERE n) FROM uuid_send_errors", "42804", "argument of FILTER must be type boolean, not type integer", "", "n)", false},
			diagnosticCase{"SELECT " + f + "(1) FILTER (WHERE true)", "42883", "function " + f + "(integer) does not exist", hint, f, false},
		)
		for i, tc := range cases {
			for _, prepared := range []bool{false, true} {
				t.Run(fmt.Sprintf("%d_%v", i, prepared), func(t *testing.T) {
					s := fixture.ErrorDiagnostic(tc.q, uuidSendDiagnostic(tc.q, tc.code, tc.message, tc.hint, tc.at, tc.last))
					s.SelectRows, s.Prepared, s.ErrorStage = true, prepared, "execute"
					if prepared {
						s.ErrorStage = "prepare"
					}
					fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s)
				})
			}
		}
		for _, other := range []string{
			"SELECT uuid_hash('" + uuidSendV7 + "'::uuid) IS NOT NULL AS v",
			"SELECT uuid_hash_extended('" + uuidSendV7 + "'::uuid,0::bigint) IS NOT NULL AS v",
		} {
			if b.PG {
				for _, prepared := range []bool{false, true} {
					s := fixture.Select(other, []string{"v"}, []string{"BOOL"}, [][]any{{true}})
					s.Prepared = prepared
					fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s)
				}
			} else {
				want := fixture.Diagnostic{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "0A000", Message: "functions are unsupported", Position: strconv.Itoa(utf8.RuneCountInString(other[:strings.Index(other, "uuid_hash")]) + 1)}
				for _, prepared := range []bool{false, true} {
					s := fixture.ErrorDiagnostic(other, want)
					s.SelectRows, s.Prepared, s.ErrorStage = true, prepared, "execute"
					if prepared {
						s.ErrorStage = "prepare"
					}
					fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s)
				}
			}
		}
	})
}
