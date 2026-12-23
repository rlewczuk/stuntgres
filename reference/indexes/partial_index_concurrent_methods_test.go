package reference_test

import (
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

// Rows enter and leave the predicate while each phase of a partial concurrent
// build is held open: before the first build, before validation and while the
// builder waits for an older snapshot.
func TestReferencePartialIndexConcurrentMethods(t *testing.T) {
	for _, tc := range []struct{ name, extension, index, check string }{
		{name: "btree-computed", index: "(lower(v),(k+0)) INCLUDE (id)", check: "bt_index_check('ix',true)"},
		{name: "gin", index: "USING gin (arr)", check: "gin_index_check('ix')"},
		{name: "brin", index: "USING brin (k) WITH (pages_per_range=1)"},
		{name: "gist", index: "USING gist (p)"},
		{name: "spgist", index: "USING spgist (p)"},
		{name: "bloom", extension: "bloom", index: "USING bloom (k)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture.ConcurrentIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
				checkPartialMethodWriters(t, p, b, tc.extension, "CREATE INDEX CONCURRENTLY ix ON t "+tc.index+" WHERE active", tc.check)
			})
		})
	}
}

func checkPartialMethodWriters(t *testing.T, p *fixture.Pair, b fixture.Backend, extension, create, check string) {
	c := fixture.ConcurrentIndexConn(t, p, b)
	first := fixture.ConcurrentIndexConn(t, p, b)
	second := fixture.ConcurrentIndexConn(t, p, b)
	reader := fixture.ConcurrentIndexConn(t, p, b)
	builder := fixture.ConcurrentIndexConn(t, p, b)
	firstPID := fixture.ConcurrentIndexPID(t, p, b, first)
	secondPID := fixture.ConcurrentIndexPID(t, p, b, second)
	readerPID := fixture.ConcurrentIndexPID(t, p, b, reader)
	builderPID := fixture.ConcurrentIndexPID(t, p, b, builder)
	exec := func(x fixture.Executor, q string, n int64) {
		t.Helper()
		fixture.ConcurrentIndexExec(t, p, b, x, q, n)
	}
	for _, name := range []string{"amcheck", extension} {
		if name != "" {
			exec(c, "CREATE EXTENSION IF NOT EXISTS "+name, 0)
		}
	}
	exec(c, "CREATE TABLE t(id INT,k INT,v TEXT,arr INT[],p POINT,active BOOL)", 0)
	insert := "INSERT INTO t SELECT i,i,'V'||i,ARRAY[i],point(i,i),i%2=0 FROM generate_series"
	exec(c, insert+"(1,8) i", 8)
	exec(reader, "BEGIN ISOLATION LEVEL REPEATABLE READ", 0)
	fixture.RunStep(t, p.Ctx, reader, b.Recorder, fixture.PartialIndexIDs("SELECT id FROM t WHERE active ORDER BY id", 2, 4, 6, 8))
	exec(first, "BEGIN", 0)
	exec(first, "UPDATE t SET active=NOT active WHERE id IN (1,2)", 2)

	build := fixture.ConcurrentIndexStart(t, p, builder, create, true)
	fixture.ConcurrentIndexWait(t, p, b, "ix", stuntgres.IndexState{Live: true}, builderPID, firstPID, "waiting for writers before build")
	exec(second, "BEGIN", 0)
	exec(second, "UPDATE t SET active=NOT active WHERE id IN (3,4)", 2)
	exec(first, "COMMIT", 0)
	ready := stuntgres.IndexState{Ready: true, Live: true}
	fixture.ConcurrentIndexWait(t, p, b, "ix", ready, builderPID, secondPID, "waiting for writers before validation")
	exec(c, "UPDATE t SET active=NOT active WHERE id IN (5,6)", 2)
	exec(second, "COMMIT", 0)
	fixture.ConcurrentIndexWait(t, p, b, "ix", ready, builderPID, readerPID, "waiting for old snapshots")
	exec(c, "UPDATE t SET active=NOT active WHERE id IN (7,8)", 2)
	exec(c, insert+"(9,10) i", 2)
	exec(reader, "COMMIT", 0)
	if err := build.Join(t, p); err != nil {
		t.Fatal(err)
	}
	fixture.ConcurrentIndexWait(t, p, b, "ix", stuntgres.IndexState{Ready: true, Valid: true, Live: true}, 0, 0, "")
	fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.PartialIndexIDs("SELECT id FROM t WHERE active ORDER BY id", 1, 3, 5, 7, 10))
	amcheck := func() {
		t.Helper()
		if check == "" {
			return
		}
		if _, err := c.ExecContext(p.Ctx, "SELECT "+check); err != nil {
			t.Error("amcheck:", err)
		}
	}
	amcheck()
	exec(c, "REINDEX INDEX CONCURRENTLY ix", 0)
	amcheck()
}

// Native Dump of a partial unique computed index restores an enforcing index,
// and PostgreSQL replays the same stream.
func TestReferencePartialIndexConcurrentReplay(t *testing.T) {
	var stream string
	fixture.ConcurrentIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		c := fixture.ConcurrentIndexConn(t, p, b)
		exec := func(q string, n int64) {
			t.Helper()
			fixture.ConcurrentIndexExec(t, p, b, c, q, n)
		}
		if b.PG {
			if stream == "" {
				t.Fatal("missing actual native Dump")
			}
			exec("DROP SCHEMA public CASCADE", 0)
			exec("CREATE SCHEMA public", 0)
			if _, err := c.ExecContext(p.Ctx, stream); err != nil {
				t.Fatal("real PostgreSQL replay", err)
			}
			exec("RESET ALL", 0)
		} else {
			exec("CREATE TABLE t(v TEXT,active BOOL)", 0)
			exec("INSERT INTO t VALUES('A',TRUE),('a',FALSE)", 2)
			exec("CREATE UNIQUE INDEX CONCURRENTLY ui ON t(lower(v)) WHERE active", 0)
			stream = partialIndexDump(t, p)
			if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(stream)); err != nil {
				t.Fatal("restore", err)
			}
		}
		exec("INSERT INTO public.t VALUES('a',FALSE)", 1)
		fixture.ConcurrentIndexError(t, p, b, c, "INSERT INTO public.t VALUES('a',TRUE)",
			fixture.ConcurrentIndexUnique("t", "ui", "Key (lower(v))=(a) already exists.", false))
		fixture.RunStep(t, p.Ctx, c, b.Recorder, partialConcurrentFlags("public.ui", true, true, true))
	})
}
