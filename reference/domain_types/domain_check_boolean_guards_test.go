package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceDomainCheckBooleanGuards(t *testing.T) {
	domainReferenceScenario(t, func(t *testing.T, p *fixture.Pair, _ fixture.Backend, conn *sql.Conn, recorder *fixture.Recorder, _ *[]fixture.Diagnostic) {
		fixture.RunStep(t, p.Ctx, conn, recorder, fixture.Exec(`
CREATE DOMAIN domain_s.guarded_text AS text CONSTRAINT guarded_text_check CHECK (
  VALUE = 'sentinel'
  OR (left(VALUE, 1) = '#' AND substr(VALUE, 2)::integer IS NOT NULL)
  OR VALUE = 'plain'
)`, 0))

		t.Run("feature_smoke", func(t *testing.T) {
			badCast := fixture.ControlsReferenceDiagnostic("22P02", `invalid input syntax for type integer: "bad"`)
			rejected := domainCheckDiagnostic("guarded_text", "guarded_text_check")
			cases := []struct {
				name       string
				literal    string
				value      any
				diagnostic *fixture.Diagnostic
			}{
				{"plain", "'plain'", "plain", nil},
				{"sentinel", "'sentinel'", "sentinel", nil},
				{"numeric", "'#12'", "#12", nil},
				{"bad_cast", "'#bad'", "#bad", &badCast},
				{"rejected", "'other'", "other", &rejected},
				{"null", "NULL::text", nil, nil},
			}
			run := func(t *testing.T, db fixture.Executor, q string, value any, diagnostic *fixture.Diagnostic, args ...any) {
				t.Helper()
				if diagnostic != nil {
					// Use Exec to observe the diagnostic without depending on cursor timing.
					step := fixture.ErrorDiagnostic(q, *diagnostic, args...)
					step.ErrorStage = "execute"
					fixture.RunStep(t, p.Ctx, db, recorder, step)
					return
				}
				fixture.ScalarRunStep(t, p.Ctx, db, recorder, fixture.Select(q, []string{"v"}, []string{"TEXT"}, [][]any{{value}}, args...), 0)
			}

			t.Run("direct", func(t *testing.T) {
				for _, tc := range cases {
					t.Run(tc.name, func(t *testing.T) {
						run(t, conn, "SELECT "+tc.literal+"::domain_s.guarded_text::text AS v", tc.value, tc.diagnostic)
					})
				}
			})
			t.Run("held", func(t *testing.T) {
				const q = "SELECT $1::text::domain_s.guarded_text::text AS v"
				stmt, err := conn.PrepareContext(p.Ctx, q)
				if err != nil {
					t.Fatal(err)
				}
				defer stmt.Close()
				held := fixture.HeldStatement{Executor: conn, Statement: stmt, SQL: q}
				for _, tc := range cases {
					t.Run(tc.name, func(t *testing.T) {
						run(t, held, q, tc.value, tc.diagnostic, tc.value)
					})
				}
				t.Run("recovery", func(t *testing.T) {
					run(t, held, q, "#12", nil, "#12")
				})
			})
		})
	})
}
