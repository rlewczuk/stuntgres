package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

// A partial concurrent index has no limits of its own: whatever a plain
// concurrent index and a plain partial index accept is accepted together.

type partialConcurrentSurface struct {
	name  string
	setup []string // runs after the base table t
	table string   // indexed relation, t unless set
	index string   // text after "CREATE [UNIQUE] INDEX CONCURRENTLY ix ON "
	// definition is pg_get_indexdef without the CREATE [UNIQUE] INDEX prefix;
	// empty where the deparsed expression text is not under test.
	definition string
	// A unique case also names a row of t that duplicates a qualifying key.
	unique           bool
	duplicate        string // column list and values inside the predicate
	outside          string // the same key outside the predicate
	detail, conflict string
}

const partialConcurrentMatview = "CREATE MATERIALIZED VIEW m AS SELECT * FROM t"

func partialConcurrentSurfaces() []partialConcurrentSurface {
	return []partialConcurrentSurface{
		{name: "btree", index: "t(a) WHERE c > 5",
			definition: "public.t USING btree (a) WHERE (c > 5)"},
		{name: "descending-include", index: "t(a DESC NULLS LAST) INCLUDE (b) WHERE c > 5",
			definition: "public.t USING btree (a DESC NULLS LAST) INCLUDE (b) WHERE (c > 5)"},
		{name: "computed", index: "t(lower(b)) WHERE c > 5",
			definition: "public.t USING btree (lower(b)) WHERE (c > 5)"},
		{name: "unique", unique: true, index: "t(a) WHERE c > 5",
			definition: "public.t USING btree (a) WHERE (c > 5)",
			duplicate:  "(a,c) VALUES(6,20)", outside: "(a,c) VALUES(6,1)",
			detail: "Key (a)=(6)", conflict: "(a) WHERE c > 5"},
		{name: "unique-two-keys", unique: true, index: "t(a,b) WHERE c > 5 AND b <> ''",
			definition: "public.t USING btree (a, b) WHERE ((c > 5) AND (b <> ''::text))",
			duplicate:  "(a,b,c) VALUES(6,'X6',20)", outside: "(a,b,c) VALUES(6,'X6',1)",
			detail: "Key (a, b)=(6, X6)", conflict: "(a,b) WHERE c > 5 AND b <> ''"},
		{name: "unique-computed", unique: true, index: "t(lower(b)) WHERE c > 5",
			definition: "public.t USING btree (lower(b)) WHERE (c > 5)",
			duplicate:  "(b,c) VALUES('x6',20)", outside: "(b,c) VALUES('x6',1)",
			detail: "Key (lower(b))=(x6)", conflict: "(lower(b)) WHERE c > 5"},
		{name: "unique-computed-include", unique: true, index: "t((a % 100)) INCLUDE (c) WHERE c > 5",
			definition: "public.t USING btree (((a % 100))) INCLUDE (c) WHERE (c > 5)",
			duplicate:  "(a,c) VALUES(106,20)", outside: "(a,c) VALUES(106,1)",
			detail: "Key ((a % 100))=(6)", conflict: "((a % 100)) WHERE c > 5"},
		{name: "unique-nulls-not-distinct", unique: true, index: "t(a) NULLS NOT DISTINCT WHERE c > 5",
			definition: "public.t USING btree (a) NULLS NOT DISTINCT WHERE (c > 5)",
			setup:      []string{"INSERT INTO t(a,c) VALUES(NULL,13),(NULL,1),(NULL,2)"},
			duplicate:  "(a,c) VALUES(NULL,20)", outside: "(a,c) VALUES(NULL,3)",
			detail: "Key (a)=(null)", conflict: "(a) WHERE c > 5"},
		{name: "gin", index: "t USING gin (arr) WHERE c > 5",
			definition: "public.t USING gin (arr) WHERE (c > 5)"},
		{name: "gin-computed", index: "t USING gin (to_tsvector('english', b)) WHERE c > 5"},
		{name: "brin", index: "t USING brin (a) WHERE c > 5",
			definition: "public.t USING brin (a) WHERE (c > 5)"},
		{name: "gist", index: "t USING gist (p) WHERE c > 5",
			definition: "public.t USING gist (p) WHERE (c > 5)"},
		{name: "spgist", index: "t USING spgist (p) WHERE c > 5",
			definition: "public.t USING spgist (p) WHERE (c > 5)"},
		{name: "bloom", setup: []string{"CREATE EXTENSION bloom"}, index: "t USING bloom (a) WHERE c > 5",
			definition: "public.t USING bloom (a) WHERE (c > 5)"},
		{name: "unlogged", table: "u", setup: []string{"CREATE UNLOGGED TABLE u AS SELECT * FROM t"},
			index: "u(a) WHERE c > 5", definition: "public.u USING btree (a) WHERE (c > 5)"},
		{name: "temp", table: "tt", setup: []string{"CREATE TEMP TABLE tt AS SELECT * FROM t"},
			index: "tt(a) WHERE c > 5", definition: "pg_temp.tt USING btree (a) WHERE (c > 5)"},
		{name: "partition-leaf", table: "pt1", setup: []string{
			"CREATE TABLE pt (LIKE t) PARTITION BY RANGE (id)",
			"CREATE TABLE pt1 PARTITION OF pt FOR VALUES FROM (0) TO (1000)",
			"INSERT INTO pt SELECT * FROM t",
		}, index: "pt1 USING brin (a) WHERE c > 5", definition: "public.pt1 USING brin (a) WHERE (c > 5)"},
		{name: "matview", table: "m", setup: []string{partialConcurrentMatview},
			index: "m(a) WHERE c > 5", definition: "public.m USING btree (a) WHERE (c > 5)"},
		{name: "matview-unique-computed", table: "m", setup: []string{partialConcurrentMatview}, unique: true,
			index: "m(a, upper(b)) WHERE c IS NOT NULL", definition: "public.m USING btree (a, upper(b)) WHERE (c IS NOT NULL)"},
		{name: "matview-gin", table: "m", setup: []string{partialConcurrentMatview},
			index: "m USING gin (to_tsvector('simple', b)) WHERE c > 5"},
	}
}

func TestReferencePartialIndexConcurrentSurface(t *testing.T) {
	for _, tc := range partialConcurrentSurfaces() {
		for _, held := range []bool{false, true} {
			t.Run(tc.name+map[bool]string{false: "/direct", true: "/held"}[held], func(t *testing.T) {
				fixture.ConcurrentIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
					checkPartialConcurrentSurface(t, p, b, tc, held)
				})
			})
		}
	}
}

// partialConcurrentSeed returns a pinned session with twelve rows, of which
// c > 5 admits seven.
func partialConcurrentSeed(t *testing.T, p *fixture.Pair, b fixture.Backend) func(fixture.Step) {
	t.Helper()
	c := fixture.ConcurrentIndexConn(t, p, b)
	run := func(s fixture.Step) {
		t.Helper()
		fixture.RunStep(t, p.Ctx, c, b.Recorder, s)
	}
	run(fixture.Exec("CREATE TABLE t(id INT,a INT,b TEXT,c BIGINT,p POINT,arr INT[])", 0))
	run(fixture.Exec("INSERT INTO t SELECT i,i,'X'||i,i,point(i,i),ARRAY[i] FROM generate_series(1,12) i", 12))
	return run
}

func partialConcurrentSetup(run func(fixture.Step), setup []string) {
	for _, q := range setup {
		s := fixture.Exec(q, 0)
		switch q {
		case "INSERT INTO t(a,c) VALUES(NULL,13),(NULL,1),(NULL,2)":
			s.Affected = 3
		case "INSERT INTO pt SELECT * FROM t", "CREATE UNLOGGED TABLE u AS SELECT * FROM t",
			"CREATE TEMP TABLE tt AS SELECT * FROM t", partialConcurrentMatview:
			s.Affected = 12
		}
		run(s)
	}
}

func partialConcurrentFlags(index string, ready, valid, unique bool) fixture.Step {
	return fixture.Select(`SELECT indisready,indisvalid,indislive,indisunique,indpred IS NOT NULL AS partial
		FROM pg_index WHERE indexrelid=$1::regclass`,
		[]string{"indisready", "indisvalid", "indislive", "indisunique", "partial"},
		[]string{"BOOL", "BOOL", "BOOL", "BOOL", "BOOL"},
		[][]any{{ready, valid, true, unique, true}}, index)
}

func checkPartialConcurrentSurface(t *testing.T, p *fixture.Pair, b fixture.Backend, tc partialConcurrentSurface, held bool) {
	run := partialConcurrentSeed(t, p, b)
	partialConcurrentSetup(run, tc.setup)
	create := "CREATE INDEX "
	if tc.unique {
		create = "CREATE UNIQUE INDEX "
	}
	step := fixture.Exec(create+"CONCURRENTLY ix ON "+tc.index, 0)
	step.Prepared = held
	run(step)
	run(partialConcurrentFlags("ix", true, true, tc.unique))
	definition := func() {
		t.Helper()
		if tc.definition != "" {
			run(fixture.Select("SELECT pg_get_indexdef('ix'::regclass) AS definition",
				[]string{"definition"}, []string{"TEXT"}, [][]any{{create + "ix ON " + tc.definition}}))
		}
	}
	definition()
	// IF NOT EXISTS skips the healthy index.
	run(fixture.Exec(create+"CONCURRENTLY IF NOT EXISTS ix ON "+tc.index, 0))

	enforce := func() {
		t.Helper()
		if tc.duplicate == "" {
			return
		}
		table := "t"
		s := fixture.ErrorDiagnostic("INSERT INTO "+table+tc.duplicate,
			fixture.UniqueReferenceDuplicate(table, "ix", tc.detail+" already exists."))
		s.Prepared, s.ErrorStage = held, "execute"
		run(s)
		run(fixture.Exec("INSERT INTO "+table+tc.outside, 1))
		run(fixture.Exec("INSERT INTO "+table+tc.duplicate+" ON CONFLICT "+tc.conflict+" DO NOTHING", 0))
	}
	enforce()
	run(fixture.Exec("REINDEX INDEX CONCURRENTLY ix", 0))
	run(partialConcurrentFlags("ix", true, true, tc.unique))
	definition()
	enforce()
	run(fixture.Exec("DROP INDEX CONCURRENTLY ix", 0))
	run(fixture.Select("SELECT relname FROM pg_class WHERE relname='ix'", []string{"relname"}, []string{"NAME"}, nil))
}

func TestReferencePartialIndexConcurrentMatviewRefresh(t *testing.T) {
	fixture.ConcurrentIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		run := partialConcurrentSeed(t, p, b)
		partialConcurrentSetup(run, []string{partialConcurrentMatview})
		run(fixture.Exec("CREATE UNIQUE INDEX CONCURRENTLY mu ON m(a) WHERE c > 5", 0))

		// A partial unique index cannot drive REFRESH CONCURRENTLY.
		want := fixture.ControlsReferenceDiagnostic("55000", `cannot refresh materialized view "public.m" concurrently`)
		want.Hint = "Create a unique index with no WHERE clause on one or more columns of the materialized view."
		run(fixture.ErrorDiagnostic("REFRESH MATERIALIZED VIEW CONCURRENTLY m", want))

		run(fixture.Exec("INSERT INTO t(a,c) VALUES(6,1)", 1))
		run(fixture.Exec("REFRESH MATERIALIZED VIEW m", 0))
		run(fixture.Exec("INSERT INTO t(a,c) VALUES(6,20)", 1))
		want = fixture.ControlsReferenceDiagnostic("23505", `could not create unique index "mu"`)
		want.Detail, want.Schema, want.Table, want.Constraint = "Key (a)=(6) is duplicated.", "public", "m", "mu"
		run(fixture.ErrorDiagnostic("REFRESH MATERIALIZED VIEW m", want))
		run(partialConcurrentFlags("mu", true, true, true))
		run(fixture.Select("SELECT count(*) AS n FROM m", []string{"n"}, []string{"INT8"}, [][]any{{int64(13)}}))
	})
}

func TestReferencePartialIndexConcurrentFailedBuild(t *testing.T) {
	for _, tc := range []struct {
		name, setup, create string
		unique              bool
		want                fixture.Diagnostic
	}{
		{
			name:   "duplicate",
			setup:  "INSERT INTO t(a,c) VALUES(6,20)",
			create: "CREATE UNIQUE INDEX CONCURRENTLY f ON t(a) WHERE c > 5",
			unique: true,
			want: func() fixture.Diagnostic {
				d := fixture.ControlsReferenceDiagnostic("23505", `could not create unique index "f"`)
				d.Detail, d.Schema, d.Table, d.Constraint = "Key (a)=(6) is duplicated.", "public", "t", "f"
				return d
			}(),
		},
		{
			name:   "predicate-error",
			create: "CREATE INDEX CONCURRENTLY f ON t(a) WHERE 1/(c-7) > 0",
			want:   fixture.ControlsReferenceDiagnostic("22012", "division by zero"),
		},
	} {
		for _, held := range []bool{false, true} {
			t.Run(tc.name+map[bool]string{false: "/direct", true: "/held"}[held], func(t *testing.T) {
				fixture.ConcurrentIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
					run := partialConcurrentSeed(t, p, b)
					if tc.setup != "" {
						run(fixture.Exec(tc.setup, 1))
					}
					fail := func(q string) {
						s := fixture.ErrorDiagnostic(q, tc.want)
						s.Prepared, s.ErrorStage = held, "execute"
						run(s)
					}
					fail(tc.create)
					run(partialConcurrentFlags("f", false, false, tc.unique))
					ifNotExists := "CREATE INDEX CONCURRENTLY IF NOT EXISTS f ON t(a) WHERE c > 5"
					run(fixture.Exec(ifNotExists, 0))
					run(partialConcurrentFlags("f", false, false, tc.unique))
					fail("REINDEX INDEX f")
					run(partialConcurrentFlags("f", false, false, tc.unique))
					run(fixture.Exec("DELETE FROM t WHERE c IN (7,20)", map[bool]int64{true: 2, false: 1}[tc.setup != ""]))
					run(fixture.Exec("REINDEX INDEX f", 0))
					run(partialConcurrentFlags("f", true, true, tc.unique))
					run(fixture.Exec("DROP INDEX CONCURRENTLY f", 0))
				})
			})
		}
	}
}

func TestReferencePartialIndexConcurrentPartitionedParent(t *testing.T) {
	for _, held := range []bool{false, true} {
		t.Run(map[bool]string{false: "direct", true: "held"}[held], func(t *testing.T) {
			fixture.ConcurrentIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
				run := partialConcurrentSeed(t, p, b)
				run(fixture.Exec("CREATE TABLE pt(a INT,c INT) PARTITION BY RANGE (a)", 0))
				run(fixture.Exec("CREATE TABLE pt1 PARTITION OF pt FOR VALUES FROM (0) TO (100)", 0))
				for _, q := range []string{
					"CREATE UNIQUE INDEX CONCURRENTLY ptx ON pt(a)",
					"CREATE UNIQUE INDEX CONCURRENTLY ptx ON pt(a) WHERE c > 5",
					"CREATE INDEX CONCURRENTLY ptx ON pt(a) WHERE c > 5",
					"CREATE INDEX CONCURRENTLY ptx ON pt USING brin (a) WHERE c > 5",
				} {
					s := fixture.ErrorDiagnostic(q, fixture.ControlsReferenceDiagnostic("0A000",
						`cannot create index on partitioned table "pt" concurrently`))
					s.Prepared, s.ErrorStage = held, "execute"
					run(s)
				}
				run(fixture.Select("SELECT relname FROM pg_class WHERE relname LIKE 'ptx%' OR relname LIKE 'pt1\\_%'",
					[]string{"relname"}, []string{"NAME"}, nil))
			})
		})
	}
}
