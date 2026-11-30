package reference_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

var btreeGiSTSearchOperators = [...]string{"<", "<=", "=", ">=", ">", "<>"}

type btreeGiSTSearchProbe struct {
	predicate string
	ids       []int64
}

type btreeGiSTSearchCase struct {
	typ, values string
	probe       any
	matches     [len(btreeGiSTSearchOperators)][]int64
	nullID      int64
	boundaries  []btreeGiSTSearchProbe
}

func btreeGiSTIntegerSearch(typ, min, max string) btreeGiSTSearchCase {
	lo, hi := "'"+min+"'::"+typ, "'"+max+"'::"+typ
	return btreeGiSTSearchCase{
		typ: typ, values: lo + ", -1, 0, 0, 1, " + hi + ", NULL", probe: int64(0), nullID: 7,
		matches: [6][]int64{{1, 2}, {1, 2, 3, 4}, {3, 4}, {3, 4, 5, 6}, {5, 6}, {1, 2, 5, 6}},
		boundaries: []btreeGiSTSearchProbe{
			{"v < " + lo, nil}, {"v <= " + lo, []int64{1}},
			{"v > " + hi, nil}, {"v >= " + hi, []int64{6}},
			{"v = 2::" + typ, nil}, {"0::" + typ + " > v", []int64{1, 2}},
		},
	}
}

func btreeGiSTFloatSearch(typ, subnormal string) btreeGiSTSearchCase {
	nan, inf := "'NaN'::"+typ, "'Infinity'::"+typ
	return btreeGiSTSearchCase{
		typ: typ, values: "'-Infinity', -1, '-0', '+0', '" + subnormal + "', 1, 'Infinity', 'NaN', 'NaN', NULL", probe: float64(0), nullID: 10,
		matches: [6][]int64{{1, 2}, {1, 2, 3, 4}, {3, 4}, {3, 4, 5, 6, 7, 8, 9}, {5, 6, 7, 8, 9}, {1, 2, 5, 6, 7, 8, 9}},
		boundaries: []btreeGiSTSearchProbe{
			{"v = " + nan, []int64{8, 9}}, {"v > " + nan, nil},
			{"v > " + inf, []int64{8, 9}}, {"v <> " + nan, []int64{1, 2, 3, 4, 5, 6, 7}},
			{"v = '" + subnormal + "'::" + typ, []int64{5}},
		},
	}
}

func TestReferenceBtreeGiSTScalarSearch(t *testing.T) {
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		run(fixture.Exec("CREATE EXTENSION btree_gist", 0))
		for _, tc := range []btreeGiSTSearchCase{
			btreeGiSTIntegerSearch("int2", "-32768", "32767"),
			btreeGiSTIntegerSearch("int4", "-2147483648", "2147483647"),
			btreeGiSTIntegerSearch("int8", "-9223372036854775808", "9223372036854775807"),
			btreeGiSTFloatSearch("float4", "1e-45"),
			btreeGiSTFloatSearch("float8", "5e-324"),
			{
				typ: "numeric", values: "'-Infinity', -1.01, 0.0, 0.00, 0.0000000000000000001, 9007199254740993.01, 'Infinity', 'NaN', NULL", probe: "0.000", nullID: 9,
				matches: [6][]int64{{1, 2}, {1, 2, 3, 4}, {3, 4}, {3, 4, 5, 6, 7, 8}, {5, 6, 7, 8}, {1, 2, 5, 6, 7, 8}},
				boundaries: []btreeGiSTSearchProbe{
					{"v = 'NaN'::numeric", []int64{8}}, {"v > 'NaN'::numeric", nil},
					{"v > 'Infinity'::numeric", []int64{8}},
					{"v = 9007199254740993.010", []int64{6}}, {"v = 9007199254740993.0100000000000000001", nil},
					{"v > 9007199254740993.00 AND v < 9007199254740993.02", []int64{6}},
				},
			},
			{
				typ: "bool", values: "false, false, true, NULL", probe: false, nullID: 4,
				matches: [6][]int64{nil, {1, 2}, {1, 2}, {1, 2, 3}, {3}, {3}},
				boundaries: []btreeGiSTSearchProbe{
					{"v < true", []int64{1, 2}}, {"v = true", []int64{3}},
					{"v >= true", []int64{3}}, {"v > true", nil},
				},
			},
		} {
			table := "bg_search_" + tc.typ
			run(fixture.Exec("CREATE TABLE "+table+"(id int4 NOT NULL,v "+tc.typ+")", 0))
			values := strings.Split(tc.values, ", ")
			for i, value := range values {
				values[i] = fmt.Sprintf("(%d,%s)", i+1, value)
			}
			run(fixture.Exec("INSERT INTO "+table+" VALUES "+strings.Join(values, ","), int64(len(values))))
			check := func() {
				for i, op := range btreeGiSTSearchOperators {
					classRoutes(t, p, b, conn, btreeGiSTSearchIDs(b, table, "v "+op+" $1::"+tc.typ, tc.matches[i], tc.probe))
				}
				for _, probe := range tc.boundaries {
					classRoutes(t, p, b, conn, btreeGiSTSearchIDs(b, table, probe.predicate, probe.ids))
				}
				classRoutes(t, p, b, conn, btreeGiSTSearchIDs(b, table, "v = $1::"+tc.typ, nil, nil))
				classRoutes(t, p, b, conn, btreeGiSTSearchIDs(b, table, "v <> NULL::"+tc.typ, nil))
				classRoutes(t, p, b, conn, btreeGiSTSearchIDs(b, table, "v IS NULL", []int64{tc.nullID}))
				if tc.typ == "numeric" {
					classRoutes(t, p, b, conn, btreeGiSTScalarSelect(b, "SELECT id,v FROM "+table+" WHERE v = 0::numeric ORDER BY id", []string{"id", "v"}, []string{"INT4", "NUMERIC"}, [][]any{{int64(3), "0.0"}, {int64(4), "0.00"}}))
				}
			}
			check()
			run(fixture.Exec("CREATE INDEX "+table+"_g ON "+table+" USING gist(v gist_"+tc.typ+"_ops)", 0))
			// Discourage the heap scan without tying the result contract to an EXPLAIN plan.
			run(fixture.Exec("SET enable_seqscan=off", 0))
			check()
			run(fixture.Exec("RESET enable_seqscan", 0))
		}

		const wide = "bg_search_int8"
		run(fixture.Exec("INSERT INTO "+wide+" VALUES (8,9007199254740992),(9,9007199254740993),(10,9007199254740994)", 3))
		wideProbes := []btreeGiSTSearchProbe{
			{"v = 9007199254740992::int8", []int64{8}}, {"v = 9007199254740993::int8", []int64{9}},
			{"v = 9007199254740994::int8", []int64{10}}, {"v >= 9007199254740993::int8", []int64{6, 9, 10}},
		}
		for _, setting := range []string{"SET enable_seqscan=off", "RESET enable_seqscan"} {
			run(fixture.Exec(setting, 0))
			for _, probe := range wideProbes {
				classRoutes(t, p, b, conn, btreeGiSTSearchIDs(b, wide, probe.predicate, probe.ids))
			}
		}
		btreeGiSTSearchChanges(t, p, b, conn, run)
	})
}

func btreeGiSTSearchIDs(b fixture.Backend, table, predicate string, ids []int64, args ...any) fixture.Step {
	rows := make([][]any, 0, len(ids))
	for _, id := range ids {
		rows = append(rows, []any{id})
	}
	return btreeGiSTScalarSelect(b, "SELECT id FROM "+table+" WHERE "+predicate+" ORDER BY id", []string{"id"}, []string{"INT4"}, rows, args...)
}

func btreeGiSTSearchChanges(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn, run func(fixture.Step)) {
	t.Helper()
	const table = "bg_search_int4"
	step := func(arg any, ids ...int64) fixture.Step {
		return btreeGiSTSearchIDs(b, table, "v = $1::int4", ids, arg)
	}
	held := classHeld(t, p, conn, step(nil).Query)
	checkHeld := func(arg any, ids ...int64) { fixture.RunStep(t, p.Ctx, held, b.Recorder, step(arg, ids...)) }
	checkHeld(0, 3, 4)
	checkHeld(nil)

	run(fixture.Exec("INSERT INTO "+table+" VALUES (8,0)", 1))
	run(fixture.Exec("UPDATE "+table+" SET v=2 WHERE id=4", 1))
	run(fixture.Exec("DELETE FROM "+table+" WHERE id=5", 1))
	classRoutes(t, p, b, conn, btreeGiSTSearchIDs(b, table, "v <> 0::int4", []int64{1, 2, 4, 6}))
	checkHeld(0, 3, 8)
	checkHeld(2, 4)

	run(fixture.Exec("BEGIN", 0))
	inTx := true
	defer func() {
		if inTx {
			conn.ExecContext(p.Ctx, "ROLLBACK")
		}
	}()
	run(fixture.Exec("UPDATE "+table+" SET v=-2 WHERE id=3", 1))
	run(fixture.Exec("DELETE FROM "+table+" WHERE id=8", 1))
	run(fixture.Exec("INSERT INTO "+table+" VALUES (9,0)", 1))
	classRoutes(t, p, b, conn, step(0, 9))
	checkHeld(0, 9)
	checkHeld(-2, 3)
	run(fixture.Exec("ROLLBACK", 0))
	inTx = false
	checkHeld(0, 3, 8)
	checkHeld(-2)

	run(fixture.Exec("SET enable_indexscan=off", 0))
	run(fixture.Exec("SET enable_bitmapscan=off", 0))
	classRoutes(t, p, b, conn, step(0, 3, 8))
	checkHeld(0, 3, 8)
	run(fixture.Exec("RESET enable_bitmapscan", 0))
	run(fixture.Exec("RESET enable_indexscan", 0))
	btreeGiSTSearchCancel(t, p, b, conn, table, held)
	checkHeld(0, 3, 8)
}

// Cancel a real admitted execution, not a fast query racing a pre-canceled
// PostgreSQL transport. The owner must still be able to use the held statement.
func btreeGiSTSearchCancel(t *testing.T, p *fixture.Pair, b fixture.Backend, owner *sql.Conn, table string, held fixture.HeldStatement) {
	t.Helper()
	locker, _ := classConn(t, p, b)
	var holder, waiter int
	var oid int64
	if b.PG {
		holder = fixture.LockPID(t, p.Ctx, locker)
		waiter = fixture.LockPID(t, p.Ctx, owner)
		oid = fixture.LockOID(t, p.Ctx, table)
	}
	tx, err := locker.BeginTx(p.Ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tx.Rollback() })
	fixture.LockExec(t, p.Ctx, tx, "LOCK TABLE "+table+" IN ACCESS EXCLUSIVE MODE", 0)

	ctx, cancel := context.WithCancel(p.Ctx)
	defer cancel()
	finished := make(chan struct{})
	join := fixture.LockOperation(t, ctx, func(ctx context.Context) fixture.RelationOutcome {
		defer close(finished)
		result, err := held.Statement.ExecContext(ctx, 0)
		return fixture.RelationOutcome{Result: result, Err: err}
	})
	fixture.RelationLockPending(t, p, b, waiter, holder, oid, "AccessShareLock", finished)
	if b.PG {
		var signaled bool
		if err := fixture.Admin.QueryRowContext(p.Ctx, "SELECT pg_cancel_backend($1)", waiter).Scan(&signaled); err != nil || !signaled {
			t.Fatal("cancel admitted search", signaled, err)
		}
	} else {
		cancel()
	}
	out := join()
	if out.Result != nil {
		t.Fatalf("canceled search exposed result: %v", out.Result)
	}
	if b.PG {
		want := fixture.ControlsReferenceDiagnostic("57014", "canceling statement due to user request")
		fixture.AssertDiagnostic(t, out.Err, &want)
	} else if !errors.Is(out.Err, context.Canceled) {
		t.Fatalf("canceled search: %v", out.Err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
}

// In these scenarios id is a stored NOT NULL column and v a stored nullable
// column. Distance projections are computed, regardless of the input metadata.
func btreeGiSTScalarSelect(b fixture.Backend, q string, names, types []string, want [][]any, args ...any) fixture.Step {
	s := fixture.Select(q, names, types, want, args...)
	s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
		t.Helper()
		columns, err := rows.ColumnTypes()
		if err != nil {
			t.Fatal(err)
		}
		fixture.ScalarAssertMetadata(t, b.PG, columns)
		for i, c := range columns {
			known := !b.PG && (names[i] == "id" || names[i] == "v")
			if n, k := c.Nullable(); k != known || n != (known && names[i] == "v") {
				t.Fatalf("%s Nullable=%t/%t, want %t/%t", c.Name(), n, k, known && names[i] == "v", known)
			}
			var scan reflect.Type
			switch types[i] {
			case "FLOAT4", "FLOAT8":
				scan = reflect.TypeFor[float64]()
				if b.PG && types[i] == "FLOAT4" {
					scan = reflect.TypeFor[float32]()
				}
			case "NUMERIC":
				scan = reflect.TypeFor[string]()
				if b.PG {
					scan = reflect.TypeFor[any]()
				}
			}
			if scan != nil && c.ScanType() != scan {
				t.Fatalf("%s ScanType=%v, want %v", c.Name(), c.ScanType(), scan)
			}
		}
	}
	s.CheckRaw = func(t *testing.T, col, row int, v any) bool {
		t.Helper()
		if row < len(want) {
			if target, ok := want[row][col].(float64); ok {
				got, ok := v.(float64)
				if !ok || math.Float64bits(got) != math.Float64bits(target) {
					t.Fatalf("%s row %d: raw %T %v, want bits %x", names[col], row, v, v, math.Float64bits(target))
				}
				return true
			}
		}
		return false
	}
	return s
}
