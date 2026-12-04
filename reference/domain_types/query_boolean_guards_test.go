package reference_test

import (
	"fmt"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceQueryBooleanGuards(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, backend := range p.Backends() {
		t.Run(backend.Name, func(t *testing.T) {
			conn, err := backend.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			fixture.RunStep(t, p.Ctx, conn, backend.Recorder, fixture.Exec("CREATE TABLE guarded_rows(s text, gate boolean)", 0))
			fixture.RunStep(t, p.Ctx, conn, backend.Recorder, fixture.Exec("INSERT INTO guarded_rows VALUES ('plain',NULL),('#12',NULL)", 2))

			withHeld := func(t *testing.T, q string, run func(fixture.HeldStatement)) {
				t.Helper()
				stmt, err := conn.PrepareContext(p.Ctx, q)
				if err != nil {
					t.Fatal(err)
				}
				defer stmt.Close()
				run(fixture.HeldStatement{Executor: conn, Statement: stmt, SQL: q})
			}
			t.Run("feature_smoke", func(t *testing.T) {
				for _, tc := range []struct {
					name      string
					sqlFormat string
					columns   []string
					types     []string
					computed  []int
					atZero    [][]any
					atTwelve  [][]any
				}{
					{
						name:      "where",
						sqlFormat: "SELECT s FROM guarded_rows WHERE left(s,1) = '#' AND substr(s,2)::int > %s ORDER BY s",
						columns:   []string{"s"},
						types:     []string{"TEXT"},
						atZero:    [][]any{{"#12"}},
						atTwelve:  [][]any{},
					},
					{
						name:      "or_projection",
						sqlFormat: "SELECT s, s = 'plain' OR substr(s,2)::int > %s AS ok FROM guarded_rows ORDER BY s",
						columns:   []string{"s", "ok"},
						types:     []string{"TEXT", "BOOL"},
						computed:  []int{1},
						atZero:    [][]any{{"#12", true}, {"plain", true}},
						atTwelve:  [][]any{{"#12", false}, {"plain", true}},
					},
					{
						name:      "nested_and_projection",
						sqlFormat: "SELECT s, s IS NULL OR (left(s,1) = '#' AND substr(s,2)::int > %s) AS ok FROM guarded_rows ORDER BY s",
						columns:   []string{"s", "ok"},
						types:     []string{"TEXT", "BOOL"},
						computed:  []int{1},
						atZero:    [][]any{{"#12", true}, {"plain", false}},
						atTwelve:  [][]any{{"#12", false}, {"plain", false}},
					},
				} {
					t.Run(tc.name, func(t *testing.T) {
						t.Run("direct", func(t *testing.T) {
							step := fixture.Select(fmt.Sprintf(tc.sqlFormat, "0"), tc.columns, tc.types, tc.atZero)
							fixture.ScalarRunStep(t, p.Ctx, conn, backend.Recorder, step, tc.computed...)
						})
						t.Run("held", func(t *testing.T) {
							q := fmt.Sprintf(tc.sqlFormat, "$1::integer")
							withHeld(t, q, func(held fixture.HeldStatement) {
								t.Run("threshold_0", func(t *testing.T) {
									step := fixture.Select(q, tc.columns, tc.types, tc.atZero, int64(0))
									fixture.ScalarRunStep(t, p.Ctx, held, backend.Recorder, step, tc.computed...)
								})
								t.Run("threshold_12", func(t *testing.T) {
									step := fixture.Select(q, tc.columns, tc.types, tc.atTwelve, int64(12))
									fixture.ScalarRunStep(t, p.Ctx, held, backend.Recorder, step, tc.computed...)
								})
							})
						})
					})
				}

				t.Run("null_left", func(t *testing.T) {
					const q = `SELECT gate OR (substr(s,2)::int > 0) AS any_true,
       gate AND (substr(s,2)::int > 12) AS any_false,
       gate OR (substr(s,2)::int > 12) AS still_unknown
FROM guarded_rows WHERE s = '#12'`
					step := fixture.Select(q, []string{"any_true", "any_false", "still_unknown"}, []string{"BOOL", "BOOL", "BOOL"}, [][]any{{true, false, nil}})
					t.Run("direct", func(t *testing.T) {
						fixture.ScalarRunStep(t, p.Ctx, conn, backend.Recorder, step, 0, 1, 2)
					})
					t.Run("held", func(t *testing.T) {
						withHeld(t, q, func(held fixture.HeldStatement) {
							fixture.ScalarRunStep(t, p.Ctx, held, backend.Recorder, step, 0, 1, 2)
						})
					})
				})
			})

			t.Run("folded_failure", func(t *testing.T) {
				const q = "SELECT s = 'plain' OR 1/0 > 0 AS ok FROM guarded_rows WHERE s = 'plain'"
				step := fixture.ErrorDiagnostic(q, fixture.ControlsReferenceDiagnostic("22012", "division by zero"))
				step.ErrorStage = "execute"
				t.Run("direct", func(t *testing.T) {
					fixture.RunStep(t, p.Ctx, conn, backend.Recorder, step)
				})
				t.Run("held", func(t *testing.T) {
					withHeld(t, q, func(held fixture.HeldStatement) {
						fixture.RunStep(t, p.Ctx, held, backend.Recorder, step)
					})
				})
			})

			t.Run("dead_arithmetic", func(t *testing.T) {
				for _, tc := range []struct {
					name  string
					query string
					rows  [][]any
				}{
					{
						name:  "decisive_child_on_empty_scan",
						query: "SELECT s = 'plain' AND (TRUE OR 1/0 > 0) AS ok FROM guarded_rows WHERE s = 'absent'",
						rows:  [][]any{},
					},
					{
						name:  "decisive_ancestor",
						query: "SELECT TRUE OR (FALSE OR 1/0 > 0) AS ok FROM guarded_rows WHERE s = 'plain'",
						rows:  [][]any{{true}},
					},
					{
						name:  "left_associated_or",
						query: "SELECT s = 'plain' OR TRUE OR 1/0 > 0 AS ok FROM guarded_rows WHERE s = 'absent'",
						rows:  [][]any{},
					},
					{
						name:  "left_associated_and",
						query: "SELECT s = 'plain' AND FALSE AND 1/0 > 0 AS ok FROM guarded_rows WHERE s = 'absent'",
						rows:  [][]any{},
					},
					{
						name:  "mixed_literal_chain",
						query: "SELECT (s = 'plain' OR (NOT FALSE AND TRUE)) OR 1/0 > 0 AS ok FROM guarded_rows WHERE s = '#12'",
						rows:  [][]any{{true}},
					},
				} {
					t.Run(tc.name, func(t *testing.T) {
						step := fixture.Select(tc.query, []string{"ok"}, []string{"BOOL"}, tc.rows)
						t.Run("direct", func(t *testing.T) {
							fixture.ScalarRunStep(t, p.Ctx, conn, backend.Recorder, step, 0)
						})
						t.Run("held", func(t *testing.T) {
							withHeld(t, tc.query, func(held fixture.HeldStatement) {
								fixture.ScalarRunStep(t, p.Ctx, held, backend.Recorder, step, 0)
							})
						})
					})
				}
			})

			t.Run("right_nested_arithmetic_scope", func(t *testing.T) {
				const links = 64
				prefix := strings.Repeat("TRUE AND (", links)
				suffix := strings.Repeat(")", links)
				const from = " AS ok FROM guarded_rows WHERE s = 'plain'"

				for _, tc := range []struct {
					name, tail string
				}{
					{"no_arithmetic", "TRUE"},
					{"barrier_tail", "XMLPARSE(DOCUMENT '<a/>') IS DOCUMENT"},
				} {
					t.Run(tc.name, func(t *testing.T) {
						q := "SELECT " + prefix + tc.tail + suffix + from
						step := fixture.Select(q, []string{"ok"}, []string{"BOOL"}, [][]any{{true}})
						t.Run("direct", func(t *testing.T) {
							fixture.ScalarRunStep(t, p.Ctx, conn, backend.Recorder, step, 0)
						})
						t.Run("held", func(t *testing.T) {
							withHeld(t, q, func(held fixture.HeldStatement) {
								fixture.ScalarRunStep(t, p.Ctx, held, backend.Recorder, step, 0)
							})
						})
					})
				}
				for _, tc := range []struct {
					name, rhs string
				}{
					{"arithmetic_tail", prefix + "1/0 > 0" + suffix},
					{"arithmetic_beside_barrier", "(" + prefix + "XMLPARSE(DOCUMENT '<a/>') IS DOCUMENT" + suffix + ") AND (1/0 > 0)"},
				} {
					t.Run(tc.name, func(t *testing.T) {
						q := "SELECT s = 'plain' OR (" + tc.rhs + ")" + from
						step := fixture.ErrorDiagnostic(q, fixture.ControlsReferenceDiagnostic("22012", "division by zero"))
						step.ErrorStage = "execute"
						t.Run("direct", func(t *testing.T) {
							fixture.RunStep(t, p.Ctx, conn, backend.Recorder, step)
						})
						t.Run("held", func(t *testing.T) {
							withHeld(t, q, func(held fixture.HeldStatement) {
								fixture.RunStep(t, p.Ctx, held, backend.Recorder, step)
							})
						})
					})
				}
			})
		})
	}
}
