package reference_test

import (
	"database/sql"
	"slices"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceXID8Extrema(t *testing.T) {
	createAggregateScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		xid8ExtremaRepair(t, p, b, c)

		const highXID8 = "9223372036854775808"
		const maxXID8 = "18446744073709551615"
		createAggregateRun(t, p, b, c,
			fixture.Exec("INSERT INTO relation_tuple_transaction VALUES ('9223372036854775808'),('18446744073709551615')", 2))
		const grouped = `SELECT pg_catalog.min(xid) AS lo, pg_catalog.max(xid) AS hi,
       pg_typeof(pg_catalog.min(xid))::oid::bigint AS lo_type, pg_typeof(pg_catalog.max(xid))::oid::bigint AS hi_type
FROM relation_tuple_transaction`
		nullRow := [][]any{{nil, nil, int64(5069), int64(5069)}}
		for _, tc := range []struct {
			predicate string
			rows      [][]any
		}{
			{"", [][]any{{"9", maxXID8, int64(5069), int64(5069)}}},
			{" WHERE FALSE", nullRow},
			{" WHERE xid IS NULL", nullRow},
		} {
			createAggregateBoth(t, p, b, c, xid8ExtremaStep(b, grouped+tc.predicate,
				[]string{"lo", "hi", "lo_type", "hi_type"}, []string{"XID8", "XID8", "INT8", "INT8"}, tc.rows))
		}

		createAggregateRun(t, p, b, c,
			fixture.Exec("CREATE TABLE xid8_extrema_window (id integer, xid xid8)", 0),
			fixture.Exec("INSERT INTO xid8_extrema_window VALUES (1,NULL),(2,'18446744073709551615'),(3,'9'),(4,'9223372036854775808'),(5,NULL)", 5))
		const window = `SELECT id, pg_catalog.min(xid) OVER w AS lo, pg_catalog.max(xid) OVER w AS hi
FROM xid8_extrema_window
WINDOW w AS (ORDER BY id ROWS BETWEEN 2 PRECEDING AND 1 PRECEDING)
ORDER BY id`
		createAggregateBoth(t, p, b, c, xid8ExtremaStep(b, window,
			[]string{"id", "lo", "hi"}, []string{"INT4", "XID8", "XID8"}, [][]any{
				{int64(1), nil, nil},
				{int64(2), nil, nil},
				{int64(3), maxXID8, maxXID8},
				{int64(4), "9", maxXID8},
				{int64(5), "9", highXID8},
			}))

		xid8ExtremaCatalog(t, p, b, c)
	})
}

func xid8ExtremaRepair(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	const q = "SELECT max(xid)::text::integer FROM relation_tuple_transaction;"
	repair := func(value int64) fixture.Step {
		return fixture.Select(q, []string{"max"}, []string{"INT4"}, [][]any{{value}})
	}
	createAggregateRun(t, p, b, c,
		fixture.Exec("CREATE TABLE relation_tuple_transaction (xid xid8)", 0),
		fixture.Exec("INSERT INTO relation_tuple_transaction VALUES ('9'),('12345'),(NULL)", 3),
		repair(12345))
	stmt, err := c.PrepareContext(p.Ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close()
	held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: q}
	fixture.RunStep(t, p.Ctx, held, b.Recorder, repair(12345))
	createAggregateRun(t, p, b, c, fixture.Exec("DELETE FROM relation_tuple_transaction WHERE xid='12345'::xid8", 1))
	fixture.RunStep(t, p.Ctx, held, b.Recorder, repair(9))
	createAggregateRun(t, p, b, c, fixture.Exec("INSERT INTO relation_tuple_transaction VALUES ('12345')", 1))
	fixture.RunStep(t, p.Ctx, held, b.Recorder, repair(12345))
}

func xid8ExtremaStep(b fixture.Backend, q string, columns, types []string, want [][]any) fixture.Step {
	s := fixture.Select(q, columns, types, want)
	if b.PG {
		// The pinned lib/pq driver does not name XID8 in ColumnType metadata.
		s.Types = slices.Clone(types)
		for i, typ := range types {
			if typ == "XID8" {
				s.Types[i] = ""
			}
		}
	}
	s.CheckRaw = func(t *testing.T, column, row int, value any) bool {
		if types[column] != "XID8" {
			return false
		}
		if row >= len(want) {
			t.Fatalf("unexpected XID8 result row %d", row)
		}
		expected := want[row][column]
		if value == nil && expected == nil {
			return true
		}
		raw, ok := value.([]byte)
		if !ok || raw == nil || string(raw) != expected {
			t.Fatalf("raw XID8 row %d column %s: got %T %#v, want decimal bytes for %#v or SQL NULL", row, columns[column], value, value, expected)
		}
		return true
	}
	return s
}

func xid8ExtremaCatalog(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	const procedures = `SELECT oid::bigint AS oid, proname, pronamespace::bigint AS pronamespace,
       proargtypes::text AS proargtypes, prorettype::bigint AS prorettype, pronargs,
       prokind::text AS prokind, proisstrict, provolatile::text AS provolatile, proparallel::text AS proparallel, prosrc
FROM pg_catalog.pg_proc
WHERE pronamespace = 11 AND proname IN ('min','max') AND proargtypes::text = '5069'
ORDER BY oid`
	createAggregateBoth(t, p, b, c, fixture.Select(procedures,
		[]string{"oid", "proname", "pronamespace", "proargtypes", "prorettype", "pronargs", "prokind", "proisstrict", "provolatile", "proparallel", "prosrc"},
		[]string{"INT8", "NAME", "INT8", "TEXT", "INT8", "INT2", "TEXT", "BOOL", "TEXT", "TEXT", "TEXT"}, [][]any{
			{int64(5099), "max", int64(11), "5069", int64(5069), int64(1), "a", false, "i", "s", "aggregate_dummy"},
			{int64(5100), "min", int64(11), "5069", int64(5069), int64(1), "a", false, "i", "s", "aggregate_dummy"},
		}))

	const lineage = `SELECT aggfnoid::oid::bigint AS aggfnoid, aggtransfn::oid::bigint AS trans_oid, aggcombinefn::oid::bigint AS combine_oid,
       aggtransfn, aggcombinefn, aggtranstype::bigint AS aggtranstype, aggsortop::bigint AS aggsortop, aggkind, agginitval
FROM pg_catalog.pg_aggregate
WHERE aggfnoid::oid IN (5099,5100)
ORDER BY aggfnoid::oid`
	createAggregateBoth(t, p, b, c, fixture.Select(lineage,
		[]string{"aggfnoid", "trans_oid", "combine_oid", "aggtransfn", "aggcombinefn", "aggtranstype", "aggsortop", "aggkind", "agginitval"},
		[]string{"INT8", "INT8", "INT8", "REGPROC", "REGPROC", "INT8", "INT8", "CHAR", "TEXT"}, [][]any{
			{int64(5099), int64(5097), int64(5097), "xid8_larger", "xid8_larger", int64(5069), int64(5074), "n", nil},
			{int64(5100), int64(5098), int64(5098), "xid8_smaller", "xid8_smaller", int64(5069), int64(5073), "n", nil},
		}))
}
