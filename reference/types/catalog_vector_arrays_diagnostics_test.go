package reference_test

import (
	"database/sql"
	"strings"
	"testing"
	"unicode/utf8"

	"stuntgres/reference/fixture"
)

type catalogVectorCompanionError struct {
	name, typ, raw, input string
	diagnostic            fixture.Diagnostic
}

func catalogVectorCompanionErrors() []catalogVectorCompanionError {
	var cases []catalogVectorCompanionError
	for _, family := range []struct{ typ, raw, overflow, scalar string }{
		{"int2vector[]", "_INT2VECTOR", "32768", "smallint"},
		{"oidvector[]", "_OIDVECTOR", "4294967296", "oid"},
	} {
		cases = append(cases, catalogVectorCompanionError{"overflow", family.typ, family.raw, `{"` + family.overflow + `"}`, catalogVectorDiagnostic("22003", family.scalar, family.overflow)})
		for _, invalid := range []struct{ name, input, detail string }{
			{"ragged", `{{"7"},{"8","9"}}`, "Multidimensional arrays must have sub-arrays with matching dimensions."},
			{"malformed", "{1,,2}", `Unexpected "," character.`},
			{"empty_input", "", `Array value must start with "{" or dimension information.`},
		} {
			d := fixture.ControlsReferenceDiagnostic("22P02", `malformed array literal: "`+invalid.input+`"`)
			d.Detail = invalid.detail
			cases = append(cases, catalogVectorCompanionError{invalid.name, family.typ, family.raw, invalid.input, d})
		}
	}
	return cases
}

func TestReferenceCatalogVectorsCompanionDiagnostics(t *testing.T) {
	for _, tc := range catalogVectorCompanionErrors() {
		t.Run(tc.typ+"/"+tc.name, func(t *testing.T) {
			fixture.ArrayReferenceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
				fixture.ArrayReferenceInputError(t, p, b, c, tc.input, tc.typ, tc.diagnostic)
				for _, prepared := range []bool{false, true} {
					d := tc.diagnostic
					d.Position = "14"
					s := fixture.ErrorDiagnostic("/*é*/ SELECT "+catalogVectorQuote(tc.input)+"::"+tc.typ+" FROM public.one", d)
					s.SelectRows, s.Prepared, s.ErrorStage = true, prepared, "execute"
					if prepared {
						s.ErrorStage = "prepare"
					}
					fixture.RunStep(t, p.Ctx, c, b.Recorder, s)
					d = tc.diagnostic
					d.Context = "unnamed portal parameter $1 = '...'"
					if tc.input == "" {
						d.Context = "unnamed portal parameter $1 = ''"
					}
					s = fixture.ErrorDiagnostic("SELECT $1::"+tc.typ+" FROM public.one", d, []byte(tc.input))
					s.SelectRows, s.Prepared, s.ErrorStage = true, prepared, "execute"
					fixture.RunStep(t, p.Ctx, c, b.Recorder, s)
				}
			})
		})
	}
}

func TestReferenceCatalogVectorsCompanionAtomicity(t *testing.T) {
	for _, tc := range catalogVectorCompanionErrors() {
		t.Run(tc.typ+"/"+tc.name, func(t *testing.T) {
			catalogVectorScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
				conn, err := b.DB.Conn(p.Ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, conn, b.Recorder, s) }
				run(fixture.Exec("CREATE TABLE companion_atomic(id INT,a "+tc.typ+")", 0))
				run(fixture.Exec("INSERT INTO companion_atomic VALUES(99,'{99}')", 1))
				want := [][]any{{int64(99), "{99}"}}
				unchanged := func() {
					catalogVectorCompanionRows(t, p, b, conn, fixture.Select("SELECT id,a FROM companion_atomic ORDER BY id", []string{"id", "a"}, []string{"INT4", tc.raw}, want))
				}
				for _, prepared := range []bool{false, true} {
					for _, prefix := range []string{"", "/*é*/ "} {
						q := prefix + "INSERT INTO companion_atomic VALUES(1,'{7}'),(2," + catalogVectorQuote(tc.input) + ")"
						d := tc.diagnostic
						d.Position = fixture.Position(utf8.RuneCountInString(q[:strings.LastIndex(q, catalogVectorQuote(tc.input))]) + 1)
						s := fixture.ErrorDiagnostic(q, d)
						s.Prepared, s.ErrorStage = prepared, "execute"
						if prepared {
							s.ErrorStage = "prepare"
						}
						run(s)
						unchanged()
					}
					for _, bad := range []any{tc.input, []byte(tc.input)} {
						d := tc.diagnostic
						d.Context = "unnamed portal parameter $2 = '...'"
						if tc.input == "" {
							d.Context = "unnamed portal parameter $2 = ''"
						}
						s := fixture.ErrorDiagnostic("INSERT INTO companion_atomic VALUES(1,$1),(2,$2)", d, "{7}", bad)
						s.Prepared, s.ErrorStage = prepared, "execute"
						run(s)
						unchanged()
					}
					// Ordered TEXT input makes the bad cast depend on the second row,
					// unlike literal analysis or portal import before execution.
					q := "INSERT INTO companion_atomic SELECT id,v::" + tc.typ + " FROM (VALUES(1,'{7}'::text),(2," + catalogVectorQuote(tc.input) + "::text)) AS source(id,v) ORDER BY id"
					s := fixture.ErrorDiagnostic(q, tc.diagnostic)
					s.Prepared, s.ErrorStage = prepared, "execute"
					run(s)
					unchanged()
				}
				q := "INSERT INTO companion_atomic VALUES($1,$2)"
				stmt, err := conn.PrepareContext(p.Ctx, q)
				if err != nil {
					t.Fatal(err)
				}
				defer stmt.Close()
				held := fixture.HeldStatement{Executor: conn, Statement: stmt, SQL: q}
				fixture.RunStep(t, p.Ctx, held, b.Recorder, fixture.Exec(q, 1, int64(100), []byte(`{"7 8",9}`)))
				want = append(want, []any{int64(100), `{"7 8",9}`})
				d := tc.diagnostic
				d.Context = "unnamed portal parameter $2 = '...'"
				if tc.input == "" {
					d.Context = "unnamed portal parameter $2 = ''"
				}
				s := fixture.ErrorDiagnostic(q, d, int64(101), []byte(tc.input))
				s.ErrorStage = "execute"
				fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
				unchanged()
				fixture.RunStep(t, p.Ctx, held, b.Recorder, fixture.Exec(q, 1, int64(102), []byte(`{"2 3 4",5}`)))
				want = append(want, []any{int64(102), `{"2 3 4",5}`})
				unchanged()
			})
		})
	}
}
