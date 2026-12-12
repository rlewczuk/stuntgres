package reference_test

import (
	"context"
	"database/sql"
	"slices"
	"testing"

	"stuntgres/reference/fixture"
)

func leftExpressionKeyScenario(t *testing.T, setup []fixture.Step, body func(*testing.T, *fixture.Pair, fixture.Backend, *sql.Conn)) {
	t.Helper()
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := c.Close(); err != nil {
					t.Errorf("connection close: %v", err)
				}
			}()
			for _, s := range setup {
				fixture.RunStep(t, p.Ctx, c, b.Recorder, s)
			}
			body(t, p, b, c)
		})
	}
}

func leftExpressionKeySelection(q string, rows [][]any, args ...any) fixture.Step {
	s := fixture.Select(q, []string{"lid", "rid"}, []string{"INT4", "INT4"}, rows, args...)
	s.Bag = true
	return s
}

func leftExpressionKeyBoth(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, s fixture.Step) {
	t.Helper()
	t.Run("direct", func(t *testing.T) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) })
	t.Run("prepared", func(t *testing.T) { fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Prepared(s)) })
}

func TestReferenceQueryJoinsLeftExpressionKeyRows(t *testing.T) {
	setup := []fixture.Step{
		fixture.Exec("CREATE TABLE jl(id INT)", 0),
		fixture.Exec("INSERT INTO jl VALUES (1),(1),(2),(3),(4)", 5),
		fixture.Exec("CREATE TABLE jm(id INT,k INT)", 0),
		fixture.Exec("INSERT INTO jm VALUES (1,10),(2,20),(3,NULL)", 3),
		fixture.Exec("CREATE TABLE jr(id INT,k INT)", 0),
		fixture.Exec("INSERT INTO jr VALUES (11,10),(11,10),(12,30),(13,NULL)", 4),
		fixture.Exec("CREATE TABLE jlcast(id INT,k BIGINT)", 0),
		fixture.Exec("INSERT INTO jlcast VALUES (1,10),(2,20),(3,NULL),(4,10)", 4),
	}
	leftExpressionKeyScenario(t, setup, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		const scalar = "(SELECT m.k FROM jm m WHERE m.id=l.id)"
		match := []any{int64(1), int64(11)}
		matched := [][]any{match, match, match, match}
		leftOnly := [][]any{{int64(2), nil}, {int64(3), nil}, {int64(4), nil}}
		rightOnly := [][]any{{nil, int64(12)}, {nil, int64(13)}}
		for _, join := range []struct {
			kind string
			rows [][]any
		}{
			{"INNER", matched},
			{"LEFT", slices.Concat(matched, leftOnly)},
			{"RIGHT", slices.Concat(matched, rightOnly)},
			{"FULL", slices.Concat(matched, leftOnly, rightOnly)},
		} {
			t.Run(join.kind, func(t *testing.T) {
				for _, order := range []struct{ name, on string }{
					{"scalar-first", scalar + "=r.k"},
					{"right-first", "r.k=" + scalar},
				} {
					t.Run(order.name, func(t *testing.T) {
						q := "SELECT l.id AS lid,r.id AS rid FROM jl l " + join.kind + " JOIN jr r ON " + order.on
						leftExpressionKeyBoth(t, p, b, c, leftExpressionKeySelection(q, join.rows))
					})
				}
			})
		}
		t.Run("compound-cast", func(t *testing.T) {
			q := "SELECT l.id AS lid,r.id AS rid FROM jlcast l LEFT JOIN jr r ON r.k=l.k::int4 AND r.k=" + scalar
			leftExpressionKeyBoth(t, p, b, c, leftExpressionKeySelection(q, slices.Concat(matched[:2], leftOnly)))
		})
	})
}

func TestReferenceQueryJoinsLeftExpressionKeyDemand(t *testing.T) {
	const q = `SELECT l.id AS lid,r.id AS rid
FROM (SELECT id FROM (VALUES (1),(2)) v(id) ORDER BY id) l
LEFT JOIN (SELECT 11 AS id,1 AS k WHERE $1::boolean) r
ON (SELECT l.id FROM (VALUES (1),(2)) m(k) WHERE m.k<=l.id)=r.k`
	setup := []fixture.Step{fixture.Exec("SET enable_hashjoin=on", 0)}
	leftExpressionKeyScenario(t, setup, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		ctx := context.WithValue(p.Ctx, fixture.RecorderKey{}, b.Recorder)
		stmt, err := c.PrepareContext(ctx, q)
		if err != nil {
			t.Fatalf("prepare: %v", err)
		}
		defer func() {
			if err := stmt.Close(); err != nil {
				t.Errorf("statement close: %v", err)
			}
		}()
		empty := leftExpressionKeySelection(q, [][]any{{int64(1), nil}, {int64(2), nil}}, false)
		held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: q}
		for _, route := range []struct {
			name string
			x    fixture.Executor
		}{
			{"direct", c},
			{"held", held},
		} {
			t.Run(route.name, func(t *testing.T) {
				fixture.RunStep(t, p.Ctx, route.x, b.Recorder, empty)
				leftExpressionKeyCardinalityFailure(t, ctx, b, route.x, q)
				fixture.RunStep(t, p.Ctx, route.x, b.Recorder, empty)
			})
		}
	})
}

func leftExpressionKeyCardinalityFailure(t *testing.T, ctx context.Context, b fixture.Backend, x fixture.Executor, q string) {
	t.Helper()
	rows, err := x.QueryContext(ctx, q, true)
	if rows != nil {
		defer func() {
			if err := rows.Close(); err != nil {
				t.Errorf("cursor close: %v", err)
			}
		}()
		// Native query publication is atomic; pq can expose the error on fetch.
		if !b.PG {
			t.Fatal("native failed query exposed a cursor")
		}
		for rows.Next() {
		}
		if err == nil {
			err = rows.Err()
		}
	}
	want := fixture.ControlsReferenceDiagnostic("21000", "more than one row returned by a subquery used as an expression")
	fixture.AssertDiagnostic(t, err, &want)
}

func TestReferenceQueryJoinsLeftExpressionKeyRightCapture(t *testing.T) {
	const q = `SELECT l.id AS lid,r.id AS rid
FROM (VALUES (1),(2)) l(id)
LEFT JOIN (VALUES (10,3,1),(20,3,2)) r(id,k,d)
ON (SELECT (SELECT l.id+r.d))=r.k`
	leftExpressionKeyScenario(t, nil, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		leftExpressionKeyBoth(t, p, b, c, leftExpressionKeySelection(q, [][]any{{int64(1), int64(20)}, {int64(2), int64(10)}}))
	})
}
