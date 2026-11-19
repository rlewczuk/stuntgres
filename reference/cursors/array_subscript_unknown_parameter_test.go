package reference_test

import (
	"database/sql"
	"stuntgres/reference/fixture"
	"testing"
)

func TestReferenceArraySubscriptUnknownParameter(t *testing.T) {
	arrayExpressionScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		recoverConnection := func(t *testing.T) {
			t.Helper()
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select(
				"SELECT 1 AS v", []string{"v"}, []string{"INT4"}, [][]any{{int64(1)}},
			))
		}
		for _, tc := range []struct {
			name, query, position string
			args                  []any
			selectRows, prepared  bool
		}{
			{"sql_prepare", "PREPARE p AS SELECT $1[1]", "21", nil, false, false},
			{"direct_parameter", "SELECT $1[1]", "8", []any{`{"a","b"}`}, true, false},
			{"protocol_prepare", "SELECT $1[1]", "8", nil, true, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				want := fixture.ControlsReferenceDiagnostic("42804", "cannot subscript type unknown because it does not support subscripting")
				want.Position = tc.position
				s := fixture.ErrorDiagnostic(tc.query, want, tc.args...)
				s.SelectRows = tc.selectRows
				s.Prepared = tc.prepared
				s.ErrorStage = "execute"
				if tc.prepared {
					s.ErrorStage = "prepare"
				}
				fixture.RunStep(t, p.Ctx, c, b.Recorder, s)
				recoverConnection(t)
			})
		}
		for _, prepared := range []bool{false, true} {
			name := "typed_direct"
			if prepared {
				name = "typed_prepared"
			}
			t.Run(name, func(t *testing.T) {
				s := fixture.Select("SELECT ($1::text[])[1] AS v", []string{"v"}, []string{"TEXT"}, [][]any{{"a"}}, `{"a","b"}`)
				s.Prepared = prepared
				fixture.RunStep(t, p.Ctx, c, b.Recorder, s)
				recoverConnection(t)
			})
		}
	})
}
