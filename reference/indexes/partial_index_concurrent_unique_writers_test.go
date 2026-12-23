package reference_test

import (
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

// A writer holds a unique partial concurrent build open before its first build
// (first cohort) or before validation (second cohort). Only rows that satisfy
// the predicate take part in uniqueness.
type partialUniqueWriter struct {
	name, write, end string
	second           bool
	fails            bool // the build meets two qualifying rows with k = 7
	taken            bool // a qualifying row still holds k = 7 after the build
}

func TestReferencePartialIndexConcurrentUniqueWriters(t *testing.T) {
	writers := []partialUniqueWriter{
		{name: "first-qualifying", write: "INSERT INTO t VALUES(3,7,TRUE)", end: "COMMIT", fails: true},
		{name: "first-outside", write: "INSERT INTO t VALUES(3,7,FALSE)", end: "COMMIT", taken: true},
		{name: "first-into", write: "UPDATE t SET active=TRUE WHERE id=2", end: "COMMIT", fails: true},
		{name: "first-out-of", write: "UPDATE t SET active=FALSE WHERE id=1", end: "COMMIT"},
		{name: "first-rollback", write: "INSERT INTO t VALUES(3,7,TRUE)", end: "ROLLBACK", taken: true},
		{name: "second-qualifying", write: "INSERT INTO t VALUES(3,7,TRUE)", end: "COMMIT", second: true, fails: true},
		{name: "second-outside", write: "INSERT INTO t VALUES(3,7,FALSE)", end: "COMMIT", second: true, taken: true},
		{name: "second-into", write: "UPDATE t SET active=TRUE WHERE id=2", end: "COMMIT", second: true, fails: true},
		{name: "second-out-of", write: "UPDATE t SET active=FALSE WHERE id=1", end: "COMMIT", second: true},
		{name: "second-rollback", write: "UPDATE t SET active=TRUE WHERE id=2", end: "ROLLBACK", second: true, taken: true},
	}
	for _, key := range []struct{ name, sql, detail string }{
		{"simple", "k", "Key (k)="},
		{"computed", "(k+0)", "Key ((k + 0))="},
	} {
		for _, w := range writers {
			t.Run(key.name+"/"+w.name, func(t *testing.T) {
				fixture.ConcurrentIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
					checkPartialUniqueWriter(t, p, b, w, "ui ON t("+key.sql+") WHERE active", key.detail)
				})
			})
		}
	}
}

func checkPartialUniqueWriter(t *testing.T, p *fixture.Pair, b fixture.Backend, w partialUniqueWriter, index, key string) {
	c := fixture.ConcurrentIndexConn(t, p, b)
	first := fixture.ConcurrentIndexConn(t, p, b)
	second := fixture.ConcurrentIndexConn(t, p, b)
	builder := fixture.ConcurrentIndexConn(t, p, b)
	firstPID := fixture.ConcurrentIndexPID(t, p, b, first)
	secondPID := fixture.ConcurrentIndexPID(t, p, b, second)
	builderPID := fixture.ConcurrentIndexPID(t, p, b, builder)
	exec := func(x fixture.Executor, q string, n int64) {
		t.Helper()
		fixture.ConcurrentIndexExec(t, p, b, x, q, n)
	}
	duplicate := func(x fixture.Executor, q, value string, building bool) {
		t.Helper()
		suffix := " already exists."
		if building {
			suffix = " is duplicated."
		}
		fixture.ConcurrentIndexError(t, p, b, x, q, fixture.ConcurrentIndexUnique("t", "ui", key+value+suffix, building))
	}
	state := func(want stuntgres.IndexState) {
		t.Helper()
		if got, found := fixture.ConcurrentIndexState(t, p, b, "ui"); !found || got != want {
			t.Fatalf("index state %+v found %t, want %+v", got, found, want)
		}
	}
	healthy := stuntgres.IndexState{Ready: true, Valid: true, Live: true}

	exec(c, "CREATE TABLE t(id INT,k INT,active BOOL)", 0)
	exec(c, "INSERT INTO t VALUES(1,7,TRUE),(2,7,FALSE)", 2)
	exec(first, "BEGIN", 0)
	if w.second {
		exec(first, "INSERT INTO t VALUES(9,9,NULL)", 1)
	} else {
		exec(first, w.write, 1)
	}
	build := fixture.ConcurrentIndexStart(t, p, builder, "CREATE UNIQUE INDEX CONCURRENTLY "+index, true)
	fixture.ConcurrentIndexWait(t, p, b, "ui", stuntgres.IndexState{Live: true}, builderPID, firstPID, "waiting for writers before build")
	if w.second {
		exec(second, "BEGIN", 0)
		exec(second, w.write, 1)
		exec(first, "COMMIT", 0)
		fixture.ConcurrentIndexWait(t, p, b, "ui", stuntgres.IndexState{Ready: true, Live: true}, builderPID, secondPID, "waiting for writers before validation")
		// The ready index already enforces, for qualifying rows only.
		exec(c, "INSERT INTO t VALUES(10,7,FALSE)", 1)
		exec(c, "INSERT INTO t VALUES(11,11,FALSE)", 1)
		exec(c, "UPDATE t SET active=TRUE WHERE id=11", 1)
		duplicate(c, "INSERT INTO t VALUES(12,11,TRUE)", "(11)", false)
		exec(second, w.end, 0)
	} else {
		exec(first, w.end, 0)
	}
	err := build.Join(t, p)

	if !w.fails {
		if err != nil {
			t.Fatal(err)
		}
		state(healthy)
		if w.taken {
			duplicate(c, "INSERT INTO t VALUES(20,7,TRUE)", "(7)", false)
		} else {
			exec(c, "INSERT INTO t VALUES(20,7,TRUE)", 1)
		}
		exec(c, "DROP INDEX CONCURRENTLY ui", 0)
		return
	}
	suffix := " is duplicated."
	if w.second {
		suffix = " already exists."
	}
	want := fixture.ConcurrentIndexUnique("t", "ui", key+"(7)"+suffix, !w.second)
	fixture.AssertDiagnostic(t, err, &want)
	failed := stuntgres.IndexState{Ready: w.second, Live: true}
	state(failed)
	exec(c, "CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS "+index, 0)
	state(failed)
	duplicate(c, "REINDEX INDEX ui", "(7)", true)
	state(failed)
	exec(c, "UPDATE t SET active=FALSE WHERE k=7 AND id<>1 AND active", 1)
	exec(c, "REINDEX INDEX CONCURRENTLY ui", 0)
	state(healthy)
	duplicate(c, "INSERT INTO t VALUES(20,7,TRUE)", "(7)", false)
	exec(c, "DROP INDEX CONCURRENTLY ui", 0)
}
