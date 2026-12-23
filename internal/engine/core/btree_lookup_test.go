package core_test

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/analyze"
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
		{name: "plain", table: "bl", want: 3},
		{name: "own rows", table: "bl", before: "INSERT INTO bl VALUES(3,3)", want: 3},
		{name: "own delete", table: "bl", before: "DELETE FROM bl WHERE id = 1", want: 3},
		{name: "own index", table: "bl", before: "CREATE INDEX bl_own ON bl(n, id)", want: 3},
		{name: "own dropped index", table: "bl", before: "DROP INDEX bl_n", want: 2},
		{name: "own table change", table: "bl", before: "ALTER TABLE bl ADD COLUMN more int", want: 0},
		{name: "own truncate", table: "bl", before: "TRUNCATE bl", want: 0},
		{name: "old snapshot", table: "bl", before: "SELECT 1 FROM bl", other: "INSERT INTO bl VALUES(9,9)", want: 0},
		{name: "commit to another table", table: "bl", before: "SELECT 1 FROM bl", other: "INSERT INTO other VALUES(9)", want: 3},
		{name: "new snapshot", table: "bl", isolation: "READ COMMITTED", before: "SELECT 1 FROM bl", other: "INSERT INTO bl VALUES(10,10)", want: 3},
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
			release()
			for _, target := range []struct {
				query  string
				lookup bool
			}{
				{"UPDATE " + tc.table + " SET id = 9 WHERE id = 1", true},
				{"DELETE FROM " + tc.table + " WHERE id = 1", true},
				{"UPDATE " + tc.table + " SET id = 9", false},
				{"UPDATE " + tc.table + " SET id = 9 FROM other o WHERE " + tc.table + ".id = 1", false},
				{"DELETE FROM " + tc.table + " USING other o WHERE " + tc.table + ".id = 1", false},
			} {
				want := tc.want
				if !target.lookup {
					want = 0
				}
				if got := targetLookupIndexes(t, e, s, target.query); len(got) != want {
					t.Fatalf("%s captured %v, want %d", target.query, got, want)
				}
			}
		})
	}
}

func targetLookupIndexes(t *testing.T, e *core.Engine, s *session.Session, query string) []string {
	t.Helper()
	op, _, err := s.AcquireCommand(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer op.Done()
	scope, err := e.StartStatement(op)
	if err != nil {
		t.Fatal(err)
	}
	ast := enginetest.Statement(t, query)
	var names []string
	if _, err = scope.Describe(ast); err == nil {
		e.Mu.Lock()
		var auth core.AuthorizationView
		if auth, err = e.AuthorizationLocked(op); err == nil {
			var bound analyze.Binding
			if bound, err = core.Describe(op.Ctx, e.AnalysisHost(op), ast, auth, scope.LockedRef, scope.Input, nil, &scope.QueryLockAdmission); err == nil {
				names, err = core.ScopeTargetLookupIndexes(scope, e, bound)
			}
		}
		e.Mu.Unlock()
	}
	if finish := scope.Finish(err); err != nil || finish != nil {
		t.Fatal(query, err, finish)
	}
	return names
}

// Every lookup must propose at least the rows that a scan of the source finds,
// in the same order, whatever the rows of the transaction did to the ordinals.
func TestBtreeLookupProbe(t *testing.T) {
	e, s := btreeLookupEngine(t, "CREATE TABLE bl(id int, a int, b text)",
		"INSERT INTO bl SELECT i, nullif(i % 5, 4), nullif('v' || i % 3, 'v2') FROM generate_series(1, 60) i",
		"DELETE FROM bl WHERE id % 11 = 0", "SET enable_seqscan = off")
	wide := "1,2" // Too long for one search for each combination with a second list.
	for i := range 600 {
		wide += fmt.Sprint(",", i-590)
	}
	predicates := []string{"a = 1", "a = 1 AND b = 'v1'", "a = 3 AND b = 'v0'", "a = 77", "a = NULL",
		"a IS NULL", "a IS NOT NULL", "a IS NULL AND b IS NULL", "a IS NULL AND b > 'v0'", "a IS NULL AND a = 1",
		"a = 1 AND b IS NOT NULL", "b = 'v1' AND a IS NOT NULL", "a >= 1 AND b = 'v1'"}
	for _, end := range []string{"0", "2", "3", "-1", "9", "99999999999", "-99999999999", "NULL"} {
		for _, operator := range []string{"<", "<=", ">", ">="} {
			predicates = append(predicates, "a "+operator+" "+end, end+" "+operator+" a", "(a, b) "+operator+" ("+end+", 'v0')")
		}
	}
	for _, operator := range []string{"<", "<=", ">", ">="} {
		predicates = append(predicates, "a = 1 AND b "+operator+" 'v0'", "(a, b) "+operator+" (1, NULL)", "(1, 'v0') "+operator+" (a, b)",
			"(a, id) "+operator+" (1, 30)", "a IN (1, 3) AND b "+operator+" 'v0'", "(a, b) "+operator+" (2, 'v0') AND a < 3")
	}
	predicates = append(predicates, "a BETWEEN 1 AND 2", "a > 1 AND a < 2", "a > 2 AND a < 1", "a > 0 AND a > 1 AND a >= 0 AND a <= 3 AND a < 3",
		"a = 1 AND a = 2", "a = 1 AND a > 0 AND a < 5", "a = 1 AND a > 1", "a IN (3, 1, NULL, 1, 77)", "a IN (NULL, NULL)", "a = ANY ('{}')",
		"a = ANY ('{{3,1},{NULL,0}}')", "a = ANY (NULL::int[])", "a IN (99999999999, 1)", "a IN (99999999999, 88888888888)",
		"a IN (1, 2, 3) AND b IN ('v1', 'v0')", "a IN (0, 1, 2) AND a IN (2, 1, 5) AND a <> 2", "a IN (0, 1) AND (a, b) > (0, 'v0')",
		"a = ANY (string_to_array('"+wide+"', ',')::int[]) AND b IN ('v0', 'v1') AND b >= 'v1'",
		"a = ANY ('{1,2}'::int[] || 7) AND b IS NULL", "a IN (1, 2) AND b IS NULL")
	columnA, columnB := regexp.MustCompile(`\ba\b`), regexp.MustCompile(`\bb\b`)
	for _, index := range []struct{ order, a, b, where string }{
		{"a, b", "a", "b", ""}, {"a DESC, b DESC", "a", "b", ""}, {"a NULLS FIRST, b DESC NULLS LAST", "a", "b", ""},
		{"a DESC NULLS LAST, b NULLS FIRST", "a", "b", ""}, {"a DESC, b DESC NULLS LAST", "a", "b", ""},
		{"(a - 7), lower(b)", "a - 7", "lower(b)", ""}, {"(a - 7) DESC, b", "a - 7", "b", ""}, {"a NULLS FIRST, lower(b) DESC", "a", "lower(b)", ""},
		{"a, b", "a", "b", "id > 7"}, {"(a - 7) DESC, lower(b)", "a - 7", "lower(b)", "id > 7 AND b IS NOT NULL"},
	} {
		order, create := index.order, "CREATE INDEX bl_ab ON bl("+index.order+")"
		if index.where != "" {
			order, create = order+" WHERE "+index.where, create+" WHERE "+index.where
		}
		statsFunctionExec(t, s, "DROP INDEX IF EXISTS bl_ab", create)
		for _, change := range []string{
			"SELECT 1",
			"INSERT INTO bl VALUES(100, 1, 'v1'), (101, NULL, NULL)",
			"UPDATE bl SET id = id + 1000 WHERE id = 6",
			"UPDATE bl SET a = 1 WHERE id IN (2, 30, 31); INSERT INTO bl VALUES(102, 1, 'v1')",
			"DELETE FROM bl WHERE id IN (1, 16)",
			"UPDATE bl SET b = 'v1' WHERE a = 1; DELETE FROM bl WHERE id = 21",
			"UPDATE bl SET id = 1 WHERE id IN (16, 31); UPDATE bl SET id = 70 WHERE id = 3; UPDATE bl SET b = NULL WHERE id = 41",
		} {
			t.Run(order+"/"+change, func(t *testing.T) {
				statsFunctionExec(t, s, "BEGIN")
				defer statsFunctionExec(t, s, "ROLLBACK")
				for _, q := range strings.Split(change, ";") {
					statsFunctionExec(t, s, q)
				}
				for _, predicate := range predicates {
					t.Run(predicate, func(t *testing.T) {
						predicate = columnB.ReplaceAllLiteralString(columnA.ReplaceAllLiteralString(predicate, index.a), index.b)
						if index.where != "" {
							predicate += " AND id > 9 AND b >= 'v0'" // Implies both predicates.
						}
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
		{"SELECT id FROM bl WHERE id >= 2", "bl_pkey", 1, 2, 2, 2},
		{"SELECT id FROM bl WHERE id > 1 AND id < 3", "bl_pkey", 1, 1, 1, 1},
		{"SELECT id FROM bl WHERE id > 2 AND id < 2", "bl_pkey", 0, 0, 0, 0}, // Proved empty beforehand.
		{"SELECT id FROM bl WHERE id > 2 AND id < 2 + 0 * length(current_setting('port'))", "bl_pkey", 1, 0, 0, 0},
		{"SELECT id FROM bl WHERE id > 99999999999", "bl_pkey", 1, 0, 0, 0},
		{"SELECT id FROM bl WHERE id > NULL::int", "bl_pkey", 0, 0, 0, 0},
		{"SELECT id FROM bl WHERE id IS NULL", "bl_pkey", 1, 0, 0, 0},
		{"SELECT id FROM bl WHERE id IS NOT NULL", "bl_pkey", 1, 3, 3, 3},
		{"SELECT id FROM bl WHERE id IN (3, 1, 3, NULL, 7)", "bl_pkey", 3, 2, 2, 2},
		{"SELECT id FROM bl WHERE id IN (3, 1) AND b = 1", "bl_pkey", 2, 2, 2, 1},
		{"SELECT id FROM bl WHERE id = ANY ('{}')", "bl_pkey", 0, 0, 0, 0},
		{"SELECT id FROM bl WHERE id = ANY ('{NULL}')", "bl_pkey", 0, 0, 0, 0},
		{"SELECT id FROM bl WHERE id = ANY (NULL::int[])", "bl_pkey", 0, 0, 0, 0},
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

func TestBtreeLookupTarget(t *testing.T) {
	e, s := btreeLookupEngine(t, "CREATE TABLE bl(id int PRIMARY KEY, b bigint)", "INSERT INTO bl VALUES(1,1),(2,2),(3,3)")
	keys := [2]statistics.Key{{Object: enginetest.RoleTableRef(t, e, "bl_pkey")}, {Object: enginetest.RoleTableRef(t, e, "bl")}}
	statsFunctionRetire(t, s)
	for _, tc := range []struct {
		before, query  string
		searches       int64
		count          int64
		reads, fetches int64
		heap           int64 // Reads of the table.
	}{
		{query: "UPDATE bl SET b = 9 WHERE id = 2", searches: 1, count: 1, reads: 1, fetches: 1, heap: 1},
		{query: "UPDATE bl SET b = 9 WHERE id = 7", searches: 1},
		{query: "DELETE FROM bl WHERE id = 2 AND b = 7", searches: 1, reads: 1, fetches: 1, heap: 1},
		// The transaction's own rows are considered, but the index does not hold them.
		{before: "INSERT INTO bl VALUES(4,4),(5,5)", query: "UPDATE bl SET b = 9 WHERE id = 2", searches: 1, count: 1, reads: 1, fetches: 1, heap: 1},
		{before: "INSERT INTO bl VALUES(4,4),(5,5)", query: "DELETE FROM bl WHERE id = 4", searches: 1, count: 1, heap: 1},
		{query: "UPDATE bl SET b = 9 WHERE id IN (1, 3, 8)", searches: 3, count: 2, reads: 2, fetches: 2, heap: 1},
		{query: "DELETE FROM bl WHERE id > 1", searches: 1, count: 2, reads: 2, fetches: 2, heap: 1},
		{query: "UPDATE bl SET b = 9 WHERE id > 2 AND id < 2", searches: 1},
		// Own rows that miss the condition are not read.
		{before: "INSERT INTO bl VALUES(4,4),(5,5)", query: "DELETE FROM bl WHERE id > 5", searches: 1},
	} {
		t.Run(tc.before+"/"+tc.query, func(t *testing.T) {
			s := enginetest.StartSession(t, e, nil)
			statsFunctionExec(t, s, "SET enable_seqscan = off", "BEGIN")
			if tc.before != "" {
				statsFunctionExec(t, s, tc.before)
			}
			index, table := e.Statistics.Read(keys[0]), e.Statistics.Read(keys[1])
			if got := enginetest.SessionSQL(t, s, tc.query).Count; got != tc.count {
				t.Fatal("rows", got)
			}
			statsFunctionExec(t, s, "ROLLBACK")
			statsFunctionRetire(t, s)
			after, heap := e.Statistics.Read(keys[0]), e.Statistics.Read(keys[1])
			got := [5]int64{after.IndexScans - index.IndexScans, after.IndexEntries - index.IndexEntries, after.IndexFetches - index.IndexFetches,
				after.BlocksFetched - index.BlocksFetched, heap.BlocksFetched - table.BlocksFetched}
			if want := [5]int64{tc.searches, tc.reads, tc.fetches, tc.searches, tc.heap}; got != want {
				t.Fatalf("counted %v, want %v", got, want)
			}
			if heap.SeqScans != table.SeqScans || heap.SeqTuples != table.SeqTuples {
				t.Fatal("counted a sequential scan", heap.SeqScans-table.SeqScans)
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
		{"SELECT n FROM bl WHERE id > 4990", false},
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
