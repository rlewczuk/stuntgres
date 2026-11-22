package reference_test

import (
	"context"
	"stuntgres/reference/fixture"
	"testing"
	"time"
)

func TestReferencePGSequencesProviderLifetime(t *testing.T) {
	const query = `SELECT s.sequencename,s.start_value,s.last_value
FROM pg_catalog.pg_sequences s
JOIN pg_catalog.pg_namespace n ON n.nspname=s.schemaname
WHERE n.nspname='public' AND s.sequencename='sequence_provider_lifetime'`
	const declare = "DECLARE sequence_provider_cursor NO SCROLL CURSOR WITHOUT HOLD FOR " + query
	const fetch = "FETCH ALL FROM sequence_provider_cursor"
	want := fixture.Select(query, []string{"sequencename", "start_value", "last_value"},
		[]string{"NAME", "INT8", "INT8"}, [][]any{{"sequence_provider_lifetime", int64(11), nil}})
	usable := fixture.Select("SELECT 1 AS usable", []string{"usable"}, []string{"INT4"}, [][]any{{int64(1)}})
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				defer func() {
					if err := c.Close(); err != nil {
						t.Errorf("connection close: %v", err)
					}
				}()
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				fixture.RunStep(t, ctx, c, b.Recorder, fixture.Exec("ROLLBACK", 0))
			})
			prepare := func(t *testing.T, q string) fixture.HeldStatement {
				t.Helper()
				stmt, err := c.PrepareContext(p.Ctx, q)
				if stmt != nil {
					t.Cleanup(func() {
						if err := stmt.Close(); err != nil {
							t.Errorf("statement close: %v", err)
						}
					})
				}
				if err != nil {
					t.Fatal(err)
				}
				return fixture.HeldStatement{Executor: c, Statement: stmt, SQL: q}
			}
			sqlCursorStep(t, p, b, c, fixture.Exec("CREATE SEQUENCE public.sequence_provider_lifetime START WITH 11", 0))
			for _, route := range []string{"direct", "fresh", "held"} {
				t.Run("select_"+route, func(t *testing.T) {
					var executor fixture.Executor = c
					step := want
					if route == "fresh" {
						step = fixture.Prepared(step)
					} else if route == "held" {
						executor = prepare(t, query)
					}
					for range 2 {
						sqlCursorStep(t, p, b, executor, step)
					}
				})
			}
			for _, route := range []string{"direct", "fresh", "held"} {
				t.Run("cursor_"+route, func(t *testing.T) {
					t.Cleanup(func() {
						ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
						defer cancel()
						fixture.RunStep(t, ctx, c, b.Recorder, fixture.Exec("ROLLBACK", 0))
						fixture.RunStep(t, ctx, c, b.Recorder, usable)
					})
					sqlCursorStep(t, p, b, c, fixture.Exec("BEGIN", 0))
					declaration := fixture.Exec(declare, 0)
					batch := want
					batch.Query = fetch
					var declarationExecutor, fetchExecutor fixture.Executor = c, c
					if route == "fresh" {
						declaration = fixture.Prepared(declaration)
						batch = fixture.Prepared(batch)
					} else if route == "held" {
						declarationExecutor = prepare(t, declare)
					}
					sqlCursorStep(t, p, b, declarationExecutor, declaration)
					if route == "held" {
						fetchExecutor = prepare(t, fetch)
					}
					sqlCursorStep(t, p, b, fetchExecutor, batch)
					batch.Rows = [][]any{}
					sqlCursorStep(t, p, b, fetchExecutor, batch)
					sqlCursorStep(t, p, b, c, fixture.Exec("CLOSE sequence_provider_cursor", 0))
					sqlCursorStep(t, p, b, c, fixture.Exec("ROLLBACK", 0))
					sqlCursorStep(t, p, b, c, usable)
				})
			}
		})
	}
}
