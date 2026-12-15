package reference_test

import (
	"database/sql"
	"slices"
	"testing"

	"stuntgres/reference/fixture"
)

// tsSetup builds the 100-row table used by the built-in TABLESAMPLE scenarios.
func tsSetup(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	srRun(t, p, b, c, fixture.Exec("CREATE TABLE ts_demo(id integer NOT NULL)", 0))
	srRun(t, p, b, c, fixture.Exec("INSERT INTO ts_demo SELECT generate_series(1,100)", 100))
}

func tsScanIDs(t *testing.T, rows *sql.Rows) []int64 {
	t.Helper()
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return ids
}

func tsIDs(t *testing.T, p *fixture.Pair, c *sql.Conn, query string) []int64 {
	t.Helper()
	rows, err := c.QueryContext(p.Ctx, query)
	if err != nil {
		t.Fatal(query, err)
	}
	return tsScanIDs(t, rows)
}

func tsArgIDs(t *testing.T, p *fixture.Pair, c *sql.Conn, query string, args ...any) []int64 {
	t.Helper()
	rows, err := c.QueryContext(p.Ctx, query, args...)
	if err != nil {
		t.Fatal(query, err)
	}
	return tsScanIDs(t, rows)
}

func tsPreparedArgIDs(t *testing.T, p *fixture.Pair, c *sql.Conn, query string, args ...any) []int64 {
	t.Helper()
	statement, err := c.PrepareContext(p.Ctx, query)
	if err != nil {
		t.Fatal(query, err)
	}
	rows, err := statement.QueryContext(p.Ctx, args...)
	if err != nil {
		_ = statement.Close()
		t.Fatal(query, err)
	}
	ids := tsScanIDs(t, rows)
	if err := statement.Close(); err != nil {
		t.Error(err)
	}
	return ids
}

func tsPreparedIDs(t *testing.T, p *fixture.Pair, c *sql.Conn, query string) []int64 {
	t.Helper()
	statement, err := c.PrepareContext(p.Ctx, query)
	if err != nil {
		t.Fatal(query, err)
	}
	rows, err := statement.QueryContext(p.Ctx)
	if err != nil {
		_ = statement.Close()
		t.Fatal(query, err)
	}
	ids := tsScanIDs(t, rows)
	if err := statement.Close(); err != nil {
		t.Error(err)
	}
	return ids
}

// tsBernoulliSeed7 is PostgreSQL 18.6's BERNOULLI(50) REPEATABLE (7) sample of
// the ordered 100-row ts_demo: hash_any over the single block's tuple offsets
// with the hashfloat8 seed. The reference scenario asserts it on both backends.
var tsBernoulliSeed7 = []int64{1, 4, 11, 16, 17, 19, 20, 25, 26, 28, 30, 31, 32, 39, 40, 42, 43, 46, 47, 48, 49, 52, 53, 54, 55, 59, 62, 63, 67, 70, 72, 73, 75, 76, 80, 82, 83, 91, 94, 95, 98}

// tsOracleRows asserts the exact rows PostgreSQL 18.6 selects for a fixed seed.
func tsOracleRows(t *testing.T, got, want []int64) {
	t.Helper()
	tsSubset(t, got)
	if !slices.Equal(got, want) {
		t.Fatalf("sample %v, PostgreSQL 18.6 selects %v", got, want)
	}
}

// tsSubset proves a sample is a valid without-replacement subset of ts_demo.
func tsSubset(t *testing.T, ids []int64) {
	t.Helper()
	seen := make(map[int64]bool, len(ids))
	for _, id := range ids {
		if id < 1 || id > 100 || seen[id] {
			t.Fatalf("invalid sampled id %d in %v", id, ids)
		}
		seen[id] = true
	}
}

func tsStable(t *testing.T, first, second []int64) {
	t.Helper()
	if !slices.Equal(first, second) {
		t.Fatalf("same REPEATABLE seed selected different rows: %v / %v", first, second)
	}
	tsSubset(t, first)
}
