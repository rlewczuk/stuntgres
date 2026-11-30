package reference_test

import (
	"database/sql"
	"encoding/json"
	"math"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

const (
	cubeGiSTQueryTable  = "public.cube_gist_values"
	cubeGiSTQueryIndex  = "cube_gist_values_i"
	cubeGiSTQueryOrigin = "(0,0)"
	cubeGiSTQueryWindow = "(-1,-1),(1,1)"
)

func TestReferenceCubeGiSTQueries(t *testing.T) {
	fixture.SchemaReferenceCleanup(t, "cube_idx")
	cubeScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
		both := func(s fixture.Step) { cubeSpatialBoth(t, p, b, c, s) }
		run(fixture.Exec("CREATE SCHEMA cube_idx", 0))
		run(fixture.Exec("CREATE EXTENSION cube WITH SCHEMA cube_idx", 0))
		run(fixture.Exec("SET search_path TO cube_idx,public", 0))
		run(fixture.Exec("CREATE TABLE "+cubeGiSTQueryTable+"(id integer,v cube_idx.cube)", 0))
		run(fixture.Exec("INSERT INTO "+cubeGiSTQueryTable+` VALUES
			(1,'(2,2),(-1,-1)'),(2,'(3,4)'),(3,'(0,5)'),(4,'(6)'),
			(5,'(8,4),(4,0)'),(6,NULL),(7,'(1,1),(0,0)'),(8,'(0,5)')`, 8))

		// Interval gaps to (0,0) give the three distance tables. Coordinate
		// scores use the signed upper Y endpoint, or zero for the missing axis.
		nullRow := cubeGiSTQueryGroup{ids: []int64{6}}
		euclidean := []cubeGiSTQueryGroup{
			cubeGiSTScore(0, 1, 7), cubeGiSTScore(4, 5), cubeGiSTScore(5, 2, 3, 8), cubeGiSTScore(6, 4), nullRow,
		}
		taxicab := []cubeGiSTQueryGroup{
			cubeGiSTScore(0, 1, 7), cubeGiSTScore(4, 5), cubeGiSTScore(5, 3, 8), cubeGiSTScore(6, 4), cubeGiSTScore(7, 2), nullRow,
		}
		chebyshev := []cubeGiSTQueryGroup{
			cubeGiSTScore(0, 1, 7), cubeGiSTScore(4, 2, 5), cubeGiSTScore(5, 3, 8), cubeGiSTScore(6, 4), nullRow,
		}
		negative := []cubeGiSTQueryGroup{
			cubeGiSTScore(-5, 3, 8), cubeGiSTScore(-4, 2, 5), cubeGiSTScore(-2, 1), cubeGiSTScore(-1, 7), cubeGiSTScore(0, 4), nullRow,
		}
		positive := []cubeGiSTQueryGroup{
			cubeGiSTScore(0, 4), cubeGiSTScore(1, 7), cubeGiSTScore(2, 1), cubeGiSTScore(4, 2, 5), cubeGiSTScore(5, 3, 8), nullRow,
		}
		const ascending = " ORDER BY score ASC NULLS LAST"
		const coordinate = "v ~> $1::integer"
		nearest := cubeGiSTQueryScores(b, "v <-> $1::cube_idx.cube", ascending, cubeGiSTQueryOrigin, euclidean)
		nearestLimit := cubeGiSTQueryScores(b, "v <-> $1::cube_idx.cube", ascending+" LIMIT 3", cubeGiSTQueryOrigin, euclidean[:2])
		negativeOrder := cubeGiSTQueryScores(b, coordinate, ascending, int64(-4), negative)
		positiveOrder := cubeGiSTQueryScores(b, coordinate, ascending, int64(4), positive)
		nullOrder := cubeGiSTQueryScores(b, coordinate, ascending, nil, []cubeGiSTQueryGroup{{ids: []int64{1, 2, 3, 4, 5, 6, 7, 8}}})
		overlap := cubeGiSTQueryIDs("&&", cubeGiSTQueryWindow, 1, 7)
		contained := cubeGiSTQueryIDs("<@", cubeGiSTQueryWindow, 7)
		checkReadCases := func() {
			for _, step := range []fixture.Step{
				nearest, nearestLimit,
				cubeGiSTQueryScores(b, "v <#> $1::cube_idx.cube", ascending, cubeGiSTQueryOrigin, taxicab),
				cubeGiSTQueryScores(b, "v <=> $1::cube_idx.cube", ascending, cubeGiSTQueryOrigin, chebyshev),
				negativeOrder, positiveOrder, nullOrder,
				cubeGiSTQueryScores(b, coordinate, ascending+" LIMIT 4", int64(-4), negative[:2]),
				cubeGiSTQueryScores(b, coordinate, " ORDER BY score DESC NULLS FIRST LIMIT 3", int64(4), []cubeGiSTQueryGroup{nullRow, positive[4]}),
				overlap, cubeGiSTQueryIDs("@>", cubeGiSTQueryWindow, 1), contained,
				cubeGiSTQueryIDs("&&", "(2,2),(3,3)", 1), // touching corners
				cubeGiSTQueryIDs("&&", "(1,5)"),          // inside the union of 2 and 3, but neither row
				cubeGiSTQueryIDs("=", "(0,5)", 3, 8),     // Equal keys are still distinct rows.
				cubeGiSTQueryIDs("&&", nil),
			} {
				both(step)
			}
		}
		checkReadCases()
		run(fixture.Exec("CREATE INDEX "+cubeGiSTQueryIndex+" ON "+cubeGiSTQueryTable+" USING gist(v)", 0))
		checkReadCases()
		cubeGiSTQueryScalarChecks(t, p, b, c)
		if b.PG {
			// Observe actual PostgreSQL mechanisms, not a native plan contract.
			cubeGiSTQueryPhysical(t, p, b, c, nearestLimit, negativeOrder, contained)
		}

		heldNearest := cubeGiSTQueryHold(t, p, c, nearest.Query)
		defer heldNearest.Statement.Close()
		heldOverlap := cubeGiSTQueryHold(t, p, c, overlap.Query)
		defer heldOverlap.Statement.Close()
		heldCoordinate := cubeGiSTQueryHold(t, p, c, negativeOrder.Query)
		defer heldCoordinate.Statement.Close()
		fixture.RunStep(t, p.Ctx, heldNearest, b.Recorder, nearest)
		fixture.RunStep(t, p.Ctx, heldOverlap, b.Recorder, overlap)
		for _, step := range []fixture.Step{negativeOrder, positiveOrder, nullOrder} {
			fixture.RunStep(t, p.Ctx, heldCoordinate, b.Recorder, step)
		}
		badCube := cubeSyntaxDiagnostic(`syntax error at or near ")"`)
		bad := fixture.ErrorDiagnostic(nearest.Query, cubeParameterDiagnostic(badCube, "(1,)", 1), "(1,)")
		bad.SelectRows, bad.ErrorStage = true, "execute"
		fixture.RunStep(t, p.Ctx, heldNearest, b.Recorder, bad)
		fixture.RunStep(t, p.Ctx, heldNearest, b.Recorder, nearest)

		const update = "UPDATE " + cubeGiSTQueryTable + " SET v=$1::cube_idx.cube WHERE id=$2::integer"
		const remove = "DELETE FROM " + cubeGiSTQueryTable + " WHERE id=$1::integer"
		const insert = "INSERT INTO " + cubeGiSTQueryTable + " VALUES ($1::integer,$2::cube_idx.cube)"
		run(fixture.Prepared(fixture.Exec(update, 1, "(0,0)", 2)))
		run(fixture.Prepared(fixture.Exec(remove, 1, 1)))
		run(fixture.Prepared(fixture.Exec(insert, 1, 10, "(1)")))
		after := cubeGiSTQueryScores(b, "v <-> $1::cube_idx.cube", ascending, cubeGiSTQueryOrigin, []cubeGiSTQueryGroup{
			cubeGiSTScore(0, 2, 7), cubeGiSTScore(1, 10), cubeGiSTScore(4, 5), cubeGiSTScore(5, 3, 8), cubeGiSTScore(6, 4), nullRow,
		})
		checkCommitted := func() {
			fixture.RunStep(t, p.Ctx, heldNearest, b.Recorder, after)
			fixture.RunStep(t, p.Ctx, heldOverlap, b.Recorder, cubeGiSTQueryIDs("&&", cubeGiSTQueryWindow, 2, 7, 10))
		}
		checkCommitted()

		tx, err := c.BeginTx(p.Ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		fixture.RunStep(t, p.Ctx, tx, b.Recorder, fixture.Prepared(fixture.Exec(update, 1, "(0,0)", 3)))
		fixture.RunStep(t, p.Ctx, tx, b.Recorder, fixture.Prepared(fixture.Exec(remove, 1, 7)))
		fixture.RunStep(t, p.Ctx, tx, b.Recorder, fixture.Prepared(fixture.Exec(insert, 1, 11, "(0,0)")))
		fixture.RunStep(t, p.Ctx, tx, b.Recorder, cubeGiSTQueryScores(b, "v <-> $1::cube_idx.cube", ascending, cubeGiSTQueryOrigin, []cubeGiSTQueryGroup{
			cubeGiSTScore(0, 2, 3, 11), cubeGiSTScore(1, 10), cubeGiSTScore(4, 5), cubeGiSTScore(5, 8), cubeGiSTScore(6, 4), nullRow,
		}))
		fixture.RunStep(t, p.Ctx, tx, b.Recorder, cubeGiSTQueryIDs("&&", cubeGiSTQueryWindow, 2, 3, 10, 11))
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		checkCommitted()

		badCube.Position = "60" // The second opening quote, measured in characters.
		const badInsert = "/*é*/ INSERT INTO cube_gist_values VALUES (11,'(0,0)'),(12,'(1,)')"
		for _, prepared := range []bool{false, true} {
			cubeError(t, p, b, c, badInsert, prepared, false, true, badCube)
			checkCommitted() // Includes every row, so a partially inserted id 11 cannot hide.
		}
	})
}

type cubeGiSTQueryGroup struct {
	score any // float64 or SQL NULL
	ids   []int64
}

func cubeGiSTScore(score float64, ids ...int64) cubeGiSTQueryGroup {
	return cubeGiSTQueryGroup{score, ids}
}

func cubeGiSTQueryScores(b fixture.Backend, expr, order string, arg any, groups []cubeGiSTQueryGroup) fixture.Step {
	var want [][]any
	for _, group := range groups {
		for _, id := range group.ids {
			want = append(want, []any{id, group.score})
		}
	}
	q := "SELECT id," + expr + " AS score FROM " + cubeGiSTQueryTable + order
	s := cubeSpatialSelect(b, q, []string{"id", "score"}, []string{"INT4", "FLOAT8"}, want, arg)
	// Check the score at each position on both fixture streams. The bag
	// comparison then verifies every (id,score) occurrence without imposing a
	// tie order or hiding reordered score groups.
	s.Bag = true
	checkRaw := s.CheckRaw
	s.CheckRaw = func(t *testing.T, col, row int, value any) bool {
		t.Helper()
		checked := checkRaw(t, col, row, value)
		if col == 1 {
			if row >= len(want) {
				t.Fatalf("%s: unexpected score %v at row %d", q, value, row)
			}
			if value != want[row][1] {
				t.Fatalf("%s: score at row %d = %v, want %v", q, row, value, want[row][1])
			}
		}
		return checked
	}
	return s
}

func cubeGiSTQueryIDs(operator string, rhs any, ids ...int64) fixture.Step {
	var want [][]any
	for _, id := range ids {
		want = append(want, []any{id})
	}
	q := "SELECT id FROM " + cubeGiSTQueryTable + " WHERE v " + operator + " $1::cube_idx.cube"
	s := fixture.Select(q, []string{"id"}, []string{"INT4"}, want, rhs)
	s.Bag = true
	return s
}

func cubeGiSTQueryScalarChecks(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	const scalar = "SELECT id,v <-> $1::cube_idx.cube AS score,v && $1::cube_idx.cube AS matches FROM " + cubeGiSTQueryTable + " WHERE id=$2::integer"
	for _, tc := range []struct {
		id   int64
		rhs  any
		want [][]any
	}{
		{1, cubeGiSTQueryWindow, [][]any{{int64(1), float64(0), true}}},
		{1, nil, [][]any{{int64(1), nil, nil}}},
		{6, cubeGiSTQueryWindow, [][]any{{int64(6), nil, nil}}},
		{99, cubeGiSTQueryWindow, nil},
	} {
		cubeSpatialBoth(t, p, b, c, cubeSpatialSelect(b, scalar, []string{"id", "score", "matches"}, []string{"INT4", "FLOAT8", "BOOL"}, tc.want, tc.rhs, tc.id))
	}
	const coordinate = "SELECT id,v ~> $1::integer AS score FROM " + cubeGiSTQueryTable + " WHERE id=6"
	cubeSpatialBoth(t, p, b, c, cubeSpatialSelect(b, coordinate, []string{"id", "score"}, []string{"INT4", "FLOAT8"}, [][]any{{int64(6), nil}}, int64(0)))
	const unequal = "SELECT $1::cube_idx.cube @> $2::cube_idx.cube AS contains,$1::cube_idx.cube && $2::cube_idx.cube AS overlap"
	cubeSpatialBoth(t, p, b, c, cubeSpatialSelect(b, unequal, []string{"contains", "overlap"}, []string{"BOOL", "BOOL"}, [][]any{{true, false}}, "(0,5),(1,6)", "(0.5)"))

	// Both drivers preserve zero signs on scalar FLOAT8 output. SQL sorting
	// regards both signs as the same numeric key; check the bits separately.
	for _, n := range []int64{-4, 4} {
		want := math.Copysign(0, float64(n))
		q := "SELECT v ~> $1::integer AS v FROM " + cubeGiSTQueryTable + " WHERE id=4"
		s := cubeCoordinateScalar(b, q, want, n)
		s.CheckScan = func(t *testing.T, rows *sql.Rows, _ int) {
			var got sql.NullFloat64
			if err := rows.Scan(&got); err != nil {
				t.Fatal(err)
			}
			if !got.Valid || math.Float64bits(got.Float64) != math.Float64bits(want) {
				t.Fatalf("selector %d: scanned %v/bits %016x, want %016x", n, got.Valid, math.Float64bits(got.Float64), math.Float64bits(want))
			}
		}
		cubeSpatialBoth(t, p, b, c, s)
	}
}

func cubeGiSTQueryHold(t *testing.T, p *fixture.Pair, c *sql.Conn, q string) fixture.HeldStatement {
	t.Helper()
	s, err := c.PrepareContext(p.Ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	return fixture.HeldStatement{Executor: c, Statement: s, SQL: q}
}

func cubeGiSTQueryPhysical(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, nearest, signed, contained fixture.Step) {
	t.Helper()
	tx, err := c.BeginTx(p.Ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	fixture.RunStep(t, p.Ctx, tx, b.Recorder, fixture.Exec("SET LOCAL enable_seqscan=off", 0))

	type planNode struct {
		NodeType  string     `json:"Node Type"`
		IndexName string     `json:"Index Name"`
		OrderBy   string     `json:"Order By"`
		IndexCond string     `json:"Index Cond"`
		Plans     []planNode `json:"Plans"`
	}
	for _, tc := range []struct {
		step     fixture.Step
		literal  string
		operator string
		ordered  bool
	}{
		{nearest, cubeLiteral(cubeGiSTQueryOrigin), "<->", true},
		{signed, "(-4)", "~>", true},
		{contained, cubeLiteral(cubeGiSTQueryWindow), "<@", false},
	} {
		step := tc.step
		step.Query = strings.ReplaceAll(step.Query, "$1", tc.literal)
		step.Args = nil
		var raw []byte
		if err := tx.QueryRowContext(p.Ctx, "EXPLAIN (FORMAT JSON,COSTS OFF) "+step.Query).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var document []struct{ Plan planNode }
		if err := json.Unmarshal(raw, &document); err != nil || len(document) != 1 {
			t.Fatalf("%s: invalid EXPLAIN document: %s (%v)", step.Query, raw, err)
		}
		var seen, matching int
		var visit func(planNode)
		visit = func(node planNode) {
			if node.IndexName == cubeGiSTQueryIndex {
				seen++
				clause := node.IndexCond
				if tc.ordered {
					clause = node.OrderBy
				}
				if (node.NodeType == "Index Scan" || node.NodeType == "Index Only Scan") && strings.Contains(clause, "v "+tc.operator+" ") {
					matching++
				}
			}
			for _, child := range node.Plans {
				visit(child)
			}
		}
		visit(document[0].Plan)
		if seen != 1 || matching != 1 {
			t.Fatalf("%s: expected one %s scan with %s, got %s", step.Query, cubeGiSTQueryIndex, tc.operator, raw)
		}
		fixture.RunStep(t, p.Ctx, tx, b.Recorder, step)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
}
