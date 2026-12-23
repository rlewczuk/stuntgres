package core_test

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/statistics"
)

func btreeLookupEngine(t *testing.T, statements ...string) (*core.Engine, *session.Session) {
	t.Helper()
	e := engine.New()
	s := enginetest.StartSession(t, e, nil)
	statsFunctionExec(t, s, statements...)
	return e, s
}

func TestBtreeLookupCapture(t *testing.T) {
	e, s := btreeLookupEngine(t,
		"CREATE TABLE bl(id int PRIMARY KEY, n int)", "INSERT INTO bl VALUES(1,1),(2,2)",
		"CREATE INDEX bl_n ON bl(n)", "CREATE INDEX bl_hash ON bl USING hash(n)", "CREATE INDEX bl_part ON bl(n) WHERE n > 1",
		"CREATE TABLE other(id int PRIMARY KEY)", "CREATE TABLE parent(id int PRIMARY KEY)", "CREATE TABLE child() INHERITS(parent)",
		"CREATE TABLE secured(id int PRIMARY KEY)", "ALTER TABLE secured ENABLE ROW LEVEL SECURITY")
	for _, tc := range []struct {
		name, table   string
		isolation     string // REPEATABLE READ if empty.
		before, other string // other runs in a second session.
		want          int
	}{
		{name: "plain", table: "bl", want: 2},
		{name: "own rows", table: "bl", before: "INSERT INTO bl VALUES(3,3)", want: 2},
		{name: "own delete", table: "bl", before: "DELETE FROM bl WHERE id = 1", want: 2},
		{name: "own index", table: "bl", before: "CREATE INDEX bl_own ON bl(n, id)", want: 2},
		{name: "own dropped index", table: "bl", before: "DROP INDEX bl_n", want: 1},
		{name: "own table change", table: "bl", before: "ALTER TABLE bl ADD COLUMN more int", want: 0},
		{name: "own truncate", table: "bl", before: "TRUNCATE bl", want: 0},
		{name: "old snapshot", table: "bl", before: "SELECT 1 FROM bl", other: "INSERT INTO bl VALUES(9,9)", want: 0},
		{name: "commit to another table", table: "bl", before: "SELECT 1 FROM bl", other: "INSERT INTO other VALUES(9)", want: 2},
		{name: "new snapshot", table: "bl", isolation: "READ COMMITTED", before: "SELECT 1 FROM bl", other: "INSERT INTO bl VALUES(10,10)", want: 2},
		{name: "inheritance parent", table: "parent", want: 0},
		{name: "row security", table: "secured", want: 0},
		{name: "disabled", table: "bl", before: "SET LOCAL enable_indexscan = off", want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			statsFunctionExec(t, s, "BEGIN ISOLATION LEVEL "+cmp.Or(tc.isolation, "REPEATABLE READ"))
			defer statsFunctionExec(t, s, "ROLLBACK")
			if tc.before != "" {
				statsFunctionExec(t, s, tc.before)
			}
			if tc.other != "" {
				enginetest.Run(t, e, tc.other)
			}
			_, source, release := indexStatsCapture(t, e, s, "SELECT * FROM "+tc.table+" WHERE id = 1")
			defer release()
			if got := len(source.Heap.BtreeLookup.Indexes); got != tc.want {
				t.Fatalf("captured %d indexes, want %d", got, tc.want)
			}
			for _, index := range source.Heap.BtreeLookup.Indexes {
				if index.ReadLease == nil {
					t.Fatal("no read lease for", index.Relation.Name())
				}
			}
			source.Close()
			if len(source.Heap.BtreeLookup.Indexes) != 0 {
				t.Fatal("a closed source keeps its indexes")
			}
		})
	}
}

// Every lookup must propose at least the rows that a scan of the source finds,
// in the same order, whatever the rows of the transaction did to the ordinals.
func TestBtreeLookupProbe(t *testing.T) {
	e, s := btreeLookupEngine(t, "CREATE TABLE bl(id int, a int, b text)",
		"INSERT INTO bl SELECT i, nullif(i % 5, 4), nullif('v' || i % 3, 'v2') FROM generate_series(1, 60) i",
		"DELETE FROM bl WHERE id % 11 = 0", "SET enable_seqscan = off")
	for _, order := range []string{"a, b", "a DESC, b DESC", "a NULLS FIRST, b DESC NULLS LAST", "a DESC NULLS LAST, b NULLS FIRST"} {
		statsFunctionExec(t, s, "DROP INDEX IF EXISTS bl_ab", "CREATE INDEX bl_ab ON bl("+order+")")
		for _, change := range []string{
			"SELECT 1",
			"INSERT INTO bl VALUES(100, 1, 'v1'), (101, NULL, NULL)",
			"UPDATE bl SET id = id + 1000 WHERE id = 6",
			"UPDATE bl SET a = 1 WHERE id IN (2, 30, 31); INSERT INTO bl VALUES(102, 1, 'v1')",
			"DELETE FROM bl WHERE id IN (1, 16)",
			"UPDATE bl SET b = 'v1' WHERE a = 1; DELETE FROM bl WHERE id = 21",
		} {
			t.Run(order+"/"+change, func(t *testing.T) {
				statsFunctionExec(t, s, "BEGIN")
				defer statsFunctionExec(t, s, "ROLLBACK")
				for _, q := range strings.Split(change, ";") {
					statsFunctionExec(t, s, q)
				}
				for _, predicate := range []string{"a = 1", "a = 1 AND b = 'v1'", "a = 3 AND b = 'v0'", "a = 77", "a = NULL"} {
					t.Run(predicate, func(t *testing.T) {
						q, source, release := indexStatsCapture(t, e, s, "SELECT id FROM bl WHERE "+predicate)
						defer release() // An open command would block the ROLLBACK.
						indexed := hashFilterStage(t, q, source, nil)
						got := stageIntegers(t, &indexed)
						if indexed.HashCandidates == nil || indexed.HashCandidates.BtreeRangeName != "bl_ab" {
							t.Fatal("no lookup")
						}
						source.Heap.BtreeLookup = exec.BtreeLookupCapture{}
						scanned := hashFilterStage(t, q, source, nil)
						if want := stageIntegers(t, &scanned); scanned.HashCandidates != nil || !slices.Equal(got, want) {
							t.Fatalf("lookup %v, scan %v", got, want)
						}
					})
				}
			})
		}
	}
}

func stageIntegers(t *testing.T, stage *exec.Stage) []int64 {
	t.Helper()
	if err := stage.Drain(context.Background()); err != nil {
		t.Fatal(err)
	}
	var out []int64
	for i := range stage.Count() {
		n, err := stage.Source.Row(stage.Index(i))[0].Integer()
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, n)
	}
	return out
}

func TestBtreeLookupFilter(t *testing.T) {
	e, s := btreeLookupEngine(t, "CREATE TABLE bl(id int PRIMARY KEY, b bigint)", "INSERT INTO bl VALUES(1,1),(2,2),(3,3)",
		"CREATE TABLE void(id int PRIMARY KEY)", "SET enable_seqscan = off")
	for _, tc := range []struct {
		query, index  string
		scans, reads  int64
		fetches, rows int64
	}{
		{"SELECT id FROM bl WHERE id = 2", "bl_pkey", 1, 1, 1, 1},
		{"SELECT id FROM bl WHERE id = 2 AND b = 9", "bl_pkey", 1, 1, 1, 0},
		{"SELECT id FROM bl WHERE id = 7", "bl_pkey", 1, 0, 0, 0},
		{"SELECT id FROM bl WHERE id = NULL::int", "bl_pkey", 0, 0, 0, 0},
		{"SELECT id FROM bl WHERE id = 99999999999", "bl_pkey", 1, 0, 0, 0},
		{"SELECT id FROM void WHERE id = 1", "void_pkey", 1, 0, 0, 0},
	} {
		t.Run(tc.query, func(t *testing.T) {
			key := statistics.Key{Object: enginetest.RoleTableRef(t, e, tc.index)}
			statsFunctionRetire(t, s)
			before := e.Statistics.Read(key)
			s2 := enginetest.StartSession(t, e, nil)
			statsFunctionExec(t, s2, "SET enable_seqscan = off")
			if got := enginetest.SessionSQL(t, s2, tc.query).Count; got != tc.rows {
				t.Fatal("rows", got)
			}
			statsFunctionRetire(t, s2)
			f := e.Statistics.Read(key)
			got := [3]int64{f.IndexScans - before.IndexScans, f.IndexEntries - before.IndexEntries, f.IndexFetches - before.IndexFetches}
			if got != [3]int64{tc.scans, tc.reads, tc.fetches} {
				t.Fatal("index counts", got)
			}
			if blocks := f.BlocksFetched - before.BlocksFetched; blocks != tc.scans {
				t.Fatal("index block accesses", blocks)
			}
		})
	}
}

func TestBtreeLookupParallel(t *testing.T) {
	e, s := btreeLookupEngine(t, "CREATE TABLE bl(id int PRIMARY KEY, n int)",
		"INSERT INTO bl SELECT i, i FROM generate_series(1, 5000) i", "ANALYZE bl",
		"CREATE AGGREGATE total(int) (sfunc = int4pl, stype = int, initcond = '0', combinefunc = int4pl, parallel = safe)")
	statsFunctionRetire(t, s)
	launched := func() int64 {
		observer := enginetest.StartSession(t, e, nil)
		defer statsFunctionRetire(t, observer)
		return parallelTestIDs(t, enginetest.SessionSQL(t, observer,
			"SELECT parallel_workers_launched FROM pg_stat_database WHERE datname = current_database()").Rows)[0]
	}
	for _, tc := range []struct {
		query    string
		parallel bool
	}{
		{"SELECT n FROM bl WHERE id = 7", false},
		{"SELECT total(n) FROM bl WHERE id = 7", false},
		{"SELECT n FROM bl WHERE n = 7", true},
		{"SELECT total(n) FROM bl WHERE n > 7", true},
	} {
		t.Run(tc.query, func(t *testing.T) {
			before := launched()
			reader := enginetest.StartSession(t, e, nil)
			statsFunctionExec(t, reader, "SET parallel_setup_cost = 0", "SET parallel_tuple_cost = 0", "SET min_parallel_table_scan_size = 0",
				"SET max_parallel_workers_per_gather = 2")
			enginetest.PlannerCostCommand(t, reader, tc.query)
			statsFunctionRetire(t, reader)
			if got := launched() != before; got != tc.parallel {
				t.Fatal("ran in parallel", got)
			}
		})
	}
}
