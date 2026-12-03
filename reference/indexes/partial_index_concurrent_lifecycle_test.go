package reference_test

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"stuntgres"
	"stuntgres/reference/fixture"
	"testing"
)

const (
	concurrentPartialPredicate = "a='instance' AND b IN ('added','removed')"
	concurrentPartialCreate    = "CREATE INDEX CONCURRENTLY IF NOT EXISTS ix ON t(a,b) WHERE " + concurrentPartialPredicate
)

func TestReferencePartialIndexConcurrentDefinition(t *testing.T) {
	for _, route := range []struct {
		name string
		held bool
	}{{"direct", false}, {"held", true}} {
		t.Run(route.name+"/two-column", func(t *testing.T) {
			fixture.ConcurrentIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
				c := fixture.ConcurrentIndexConn(t, p, b)
				run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
				run(fixture.Exec("CREATE TABLE t(a TEXT,b TEXT)", 0))
				run(fixture.Exec("INSERT INTO t VALUES ('instance','added'),('instance','removed'),('other','added'),('instance','draft'),('instance',NULL)", 5))
				match := func(rows ...[]any) fixture.Step {
					return fixture.Select("SELECT a,b FROM t WHERE "+concurrentPartialPredicate+" ORDER BY a,b", []string{"a", "b"}, []string{"TEXT", "TEXT"}, rows)
				}
				seed := match([]any{"instance", "added"}, []any{"instance", "removed"})
				run(seed)
				concurrentPartialBuildAndSkip(t, p, b, c, route.held, "public.ix", "public.t", concurrentPartialCreate,
					"CREATE INDEX CONCURRENTLY IF NOT EXISTS ix ON t(b) WHERE b='draft'", 2)
				run(seed)

				run(fixture.Exec("UPDATE t SET a='instance' WHERE a='other' AND b='added'", 1))
				run(fixture.Exec("UPDATE t SET b='archived' WHERE a='instance' AND b='removed'", 1))
				run(fixture.Exec("UPDATE t SET b='removed' WHERE a='instance' AND b IS NULL", 1))
				run(match([]any{"instance", "added"}, []any{"instance", "added"}, []any{"instance", "removed"}))
				run(fixture.Exec("DELETE FROM t WHERE a='instance' AND b='removed'", 1))
				run(fixture.Exec("INSERT INTO t VALUES ('instance','removed'),('other','removed')", 2))
				run(match([]any{"instance", "added"}, []any{"instance", "added"}, []any{"instance", "removed"}))
				run(fixture.Select("SELECT a,b FROM t ORDER BY a,b", []string{"a", "b"}, []string{"TEXT", "TEXT"}, [][]any{
					{"instance", "added"}, {"instance", "added"}, {"instance", "archived"}, {"instance", "draft"}, {"instance", "removed"}, {"other", "removed"},
				}))
			})
		})
		t.Run(route.name+"/fields-include", func(t *testing.T) {
			fixture.SchemaReferenceCleanup(t, "eventstore")
			fixture.ConcurrentIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
				c := fixture.ConcurrentIndexConn(t, p, b)
				run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
				run(fixture.Exec("CREATE SCHEMA eventstore", 0))
				run(fixture.Exec("CREATE TABLE eventstore.fields(object_id TEXT,instance_id TEXT,object_type TEXT,field_name TEXT)", 0))
				run(fixture.Exec(`INSERT INTO eventstore.fields VALUES
					('a','i1','instance_domain','domain'),('b','i2','instance_domain','ignored'),
					('c','i3','other','domain'),('d','i4','instance_domain',NULL)`, 4))
				const predicate = "object_type = 'instance_domain' AND field_name = 'domain'"
				match := func(rows ...[]any) fixture.Step {
					return fixture.Select("SELECT object_id,instance_id FROM eventstore.fields WHERE "+predicate+" ORDER BY object_id",
						[]string{"object_id", "instance_id"}, []string{"TEXT", "TEXT"}, rows)
				}
				seed := match([]any{"a", "i1"})
				run(seed)
				concurrentPartialBuildAndSkip(t, p, b, c, route.held, "eventstore.fields_instance_domains_idx", "eventstore.fields",
					"CREATE INDEX CONCURRENTLY IF NOT EXISTS fields_instance_domains_idx ON eventstore.fields (object_id) INCLUDE (instance_id) WHERE "+predicate,
					"CREATE INDEX CONCURRENTLY IF NOT EXISTS fields_instance_domains_idx ON eventstore.fields (field_name) WHERE object_type='other'", 1)
				run(seed)

				run(fixture.Exec("UPDATE eventstore.fields SET instance_id='i9' WHERE object_id='a'", 1))
				run(fixture.Exec("UPDATE eventstore.fields SET field_name='domain' WHERE object_id='b'", 1))
				run(match([]any{"a", "i9"}, []any{"b", "i2"}))
				run(fixture.Exec("DELETE FROM eventstore.fields WHERE object_id='b'", 1))
				run(fixture.Exec("INSERT INTO eventstore.fields VALUES ('e','i5','instance_domain','domain'),('f','i6','other','domain')", 2))
				run(match([]any{"a", "i9"}, []any{"e", "i5"}))
				run(fixture.Select("SELECT object_id,instance_id,object_type,field_name FROM eventstore.fields ORDER BY object_id",
					[]string{"object_id", "instance_id", "object_type", "field_name"}, []string{"TEXT", "TEXT", "TEXT", "TEXT"}, [][]any{
						{"a", "i9", "instance_domain", "domain"}, {"c", "i3", "other", "domain"}, {"d", "i4", "instance_domain", nil},
						{"e", "i5", "instance_domain", "domain"}, {"f", "i6", "other", "domain"},
					}))
			})
		})
	}
}

func concurrentPartialBuildAndSkip(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, held bool, name, table, create, skip string, keys int64) {
	t.Helper()
	worker := fixture.ConcurrentIndexStart(t, p, c, create, held)
	if err := worker.Join(t, p); err != nil {
		t.Fatal(err)
	}
	want := stuntgres.IndexState{Ready: true, Valid: true, Live: true}
	oid := concurrentPartialMetadata(t, p, c, name, table, "1 2", keys, want)
	var notices []fixture.Diagnostic
	_, skipping, recorder := fixture.NoticeReferencePool(t, p, b.PG, &notices)
	s := fixture.Exec(skip, 0)
	s.Prepared = held
	fixture.RunStep(t, p.Ctx, skipping, recorder, s)
	_, unqualified, _ := strings.Cut(name, ".")
	notice := fixture.Diagnostic{Severity: "NOTICE", SeverityUnlocalized: "NOTICE", Code: "42P07", Message: `relation "` + unqualified + `" already exists, skipping`}
	if len(notices) != 1 || notices[0] != notice {
		t.Fatalf("IF NOT EXISTS notices: got %+v, want %+v", notices, notice)
	}
	if after := concurrentPartialMetadata(t, p, c, name, table, "1 2", keys, want); after != oid {
		t.Fatalf("IF NOT EXISTS replaced %s: oid %d became %d", name, oid, after)
	}
}

// Check the public catalog shape and return identity for skip checks.
func concurrentPartialMetadata(t *testing.T, p *fixture.Pair, c *sql.Conn, name, table, columns string, keys int64, want stuntgres.IndexState) int64 {
	t.Helper()
	var oid, gotKeys, attrs int64
	var gotColumns string
	var unique, partial, expression bool
	var state stuntgres.IndexState
	err := c.QueryRowContext(p.Ctx, `SELECT indexrelid::bigint,indnkeyatts,indnatts,indkey::text,
		indisunique,indpred IS NOT NULL,indexprs IS NOT NULL,indisready,indisvalid,indislive
		FROM pg_catalog.pg_index WHERE indexrelid=$1::regclass AND indrelid=$2::regclass`, name, table).
		Scan(&oid, &gotKeys, &attrs, &gotColumns, &unique, &partial, &expression, &state.Ready, &state.Valid, &state.Live)
	if err != nil {
		t.Fatalf("read %s metadata: %v", name, err)
	}
	if oid <= 0 || gotKeys != keys || attrs != 2 || gotColumns != columns || unique || !partial || expression || state != want {
		t.Fatalf("%s: oid=%d keys=%d attrs=%d indkey=%q unique=%t partial=%t expression=%t state=%+v; want positive oid, %d keys, 2 attrs, indkey %q, nonunique partial without key expressions, state %+v",
			name, oid, gotKeys, attrs, gotColumns, unique, partial, expression, state, keys, columns, want)
	}
	return oid
}

func TestReferencePartialIndexConcurrentPhases(t *testing.T) {
	fixture.ConcurrentIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		first, second := fixture.ConcurrentIndexConn(t, p, b), fixture.ConcurrentIndexConn(t, p, b)
		reader, other, builder := fixture.ConcurrentIndexConn(t, p, b), fixture.ConcurrentIndexConn(t, p, b), fixture.ConcurrentIndexConn(t, p, b)
		afterSecond := fixture.ConcurrentIndexConn(t, p, b)
		firstPID, secondPID := fixture.ConcurrentIndexPID(t, p, b, first), fixture.ConcurrentIndexPID(t, p, b, second)
		readerPID, builderPID := fixture.ConcurrentIndexPID(t, p, b, reader), fixture.ConcurrentIndexPID(t, p, b, builder)
		exec := func(c *sql.Conn, q string, n int64) { fixture.ConcurrentIndexExec(t, p, b, c, q, n) }
		match := func(c *sql.Conn, ids ...int64) {
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.PartialIndexIDs("SELECT id FROM t WHERE "+concurrentPartialPredicate+" ORDER BY id", ids...))
		}
		// An unexpected writer stall should fail at the step that cannot proceed.
		independent := func(insert, update string) {
			ctx, cancel := context.WithTimeout(p.Ctx, fixture.Liveness)
			defer cancel()
			for _, step := range []fixture.Step{fixture.Exec("BEGIN", 0), fixture.Exec(insert, 1), fixture.Exec(update, 1), fixture.Exec("COMMIT", 0)} {
				fixture.RunStep(t, ctx, other, b.Recorder, step)
			}
		}

		exec(other, "CREATE TABLE t(id INT,a TEXT,b TEXT)", 0)
		exec(other, "INSERT INTO t VALUES (1,'instance','added'),(2,'other','added')", 2)
		exec(reader, "BEGIN ISOLATION LEVEL REPEATABLE READ", 0)
		match(reader, 1)
		exec(first, "BEGIN", 0)
		exec(first, "INSERT INTO t VALUES (3,'instance','removed')", 1)
		worker := fixture.ConcurrentIndexStart(t, p, builder, concurrentPartialCreate, true)
		initial := stuntgres.IndexState{Live: true}
		fixture.ConcurrentIndexWait(t, p, b, "ix", initial, builderPID, firstPID, concurrentIndexWriterPhase)
		oid := concurrentPartialMetadata(t, p, other, "public.ix", "public.t", "2 3", 2, initial)

		// This writer starts after the first cohort was captured. Holding it
		// through readiness makes it the blocker for the second writer wait.
		exec(second, "BEGIN", 0)
		exec(second, "UPDATE t SET a='instance' WHERE id=2", 1)
		independent("INSERT INTO t VALUES (4,'other','draft')", "UPDATE t SET a='instance',b='removed' WHERE id=4")
		match(other, 1, 4)
		exec(first, "COMMIT", 0)
		ready := stuntgres.IndexState{Ready: true, Live: true}
		fixture.ConcurrentIndexWait(t, p, b, "ix", ready, builderPID, secondPID, "waiting for writers before validation")
		if after := concurrentPartialMetadata(t, p, other, "public.ix", "public.t", "2 3", 2, ready); after != oid {
			t.Fatalf("readiness changed index identity: oid %d became %d", oid, after)
		}
		independent("INSERT INTO t VALUES (5,'instance','added')", "UPDATE t SET b='draft' WHERE id=4")
		match(other, 1, 3, 5)
		// Held open after the second cohort was frozen. Validation must
		// reach the old reader without waiting for this writer to commit.
		exec(afterSecond, "BEGIN", 0)
		exec(afterSecond, "INSERT INTO t VALUES (7,'instance','added')", 1)
		exec(second, "COMMIT", 0)

		// The reader's pre-build snapshot survives both descriptor publications,
		// but holds up validity even though the partial index keys are simple.
		fixture.ConcurrentIndexWait(t, p, b, "ix", ready, builderPID, readerPID, "waiting for old snapshots")
		match(reader, 1)
		match(other, 1, 2, 3, 5)
		exec(afterSecond, "COMMIT", 0)
		match(reader, 1)
		match(other, 1, 2, 3, 5, 7)
		fixture.ConcurrentIndexWait(t, p, b, "ix", ready, builderPID, readerPID, "waiting for old snapshots")
		exec(reader, "COMMIT", 0)
		if err := worker.Join(t, p); err != nil {
			t.Fatal(err)
		}
		valid := stuntgres.IndexState{Ready: true, Valid: true, Live: true}
		fixture.ConcurrentIndexWait(t, p, b, "ix", valid, 0, 0, "")
		if after := concurrentPartialMetadata(t, p, other, "public.ix", "public.t", "2 3", 2, valid); after != oid {
			t.Fatalf("validation changed index identity: oid %d became %d", oid, after)
		}
		exec(other, "INSERT INTO t VALUES (6,'instance','removed')", 1)
		exec(other, "DELETE FROM t WHERE id=1", 1)
		match(other, 2, 3, 5, 6, 7)
	})
}

func TestReferencePartialIndexConcurrentCancellation(t *testing.T) {
	fixture.ConcurrentIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		reader, c, builder := fixture.ConcurrentIndexConn(t, p, b), fixture.ConcurrentIndexConn(t, p, b), fixture.ConcurrentIndexConn(t, p, b)
		readerPID, builderPID := fixture.ConcurrentIndexPID(t, p, b, reader), fixture.ConcurrentIndexPID(t, p, b, builder)
		fixture.ConcurrentIndexExec(t, p, b, c, "CREATE TABLE t(a TEXT,b TEXT)", 0)
		fixture.ConcurrentIndexExec(t, p, b, c, "INSERT INTO t VALUES ('instance','removed'),('other','added')", 2)
		fixture.ConcurrentIndexExec(t, p, b, reader, "BEGIN ISOLATION LEVEL REPEATABLE READ", 0)
		fixture.RunStep(t, p.Ctx, reader, b.Recorder, fixture.Select("SELECT a,b FROM t WHERE "+concurrentPartialPredicate,
			[]string{"a", "b"}, []string{"TEXT", "TEXT"}, [][]any{{"instance", "removed"}}))
		worker := fixture.ConcurrentIndexStart(t, p, builder, concurrentPartialCreate, true)
		invalid := stuntgres.IndexState{Ready: true, Live: true}
		fixture.ConcurrentIndexWait(t, p, b, "ix", invalid, builderPID, readerPID, "waiting for old snapshots")
		cancelPartialConcurrentBuild(t, p, b, builderPID, worker.Cancel, worker.Join)
		fixture.ConcurrentIndexWait(t, p, b, "ix", invalid, 0, 0, "")
		if !b.PG {
			fixture.ConcurrentIndexDumpInvalid(t, p, "ix")
		}
		oid := concurrentPartialMetadata(t, p, c, "public.ix", "public.t", "1 2", 2, invalid)
		fixture.ConcurrentIndexExec(t, p, b, reader, "COMMIT", 0)
		fixture.ConcurrentIndexExec(t, p, b, c, concurrentPartialCreate, 0)
		if after := concurrentPartialMetadata(t, p, c, "public.ix", "public.t", "1 2", 2, invalid); after != oid {
			t.Fatalf("IF NOT EXISTS replaced canceled index: oid %d became %d", oid, after)
		}
		fixture.ConcurrentIndexExec(t, p, b, c, "DROP INDEX ix", 0)
		fixture.ConcurrentIndexExec(t, p, b, c, concurrentPartialCreate, 0)
		concurrentPartialMetadata(t, p, c, "public.ix", "public.t", "1 2", 2, stuntgres.IndexState{Ready: true, Valid: true, Live: true})
	})
}

func TestReferencePartialIndexConcurrentInvalidQuery(t *testing.T) {
	fixture.ConcurrentIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		first, later := fixture.ConcurrentIndexConn(t, p, b), fixture.ConcurrentIndexConn(t, p, b)
		c, builder := fixture.ConcurrentIndexConn(t, p, b), fixture.ConcurrentIndexConn(t, p, b)
		fp, lp, bp := fixture.ConcurrentIndexPID(t, p, b, first), fixture.ConcurrentIndexPID(t, p, b, later), fixture.ConcurrentIndexPID(t, p, b, builder)
		exec := func(c *sql.Conn, q string, n int64) { fixture.ConcurrentIndexExec(t, p, b, c, q, n) }
		exec(c, "CREATE TABLE t(id INT,active BOOL)", 0)
		exec(c, "INSERT INTO t VALUES (1,TRUE),(3,FALSE)", 2)
		exec(first, "BEGIN", 0)
		exec(first, "INSERT INTO t VALUES (2,TRUE)", 1)
		build := fixture.ConcurrentIndexStart(t, p, builder, "CREATE INDEX CONCURRENTLY ix ON t(id) WHERE active", true)
		fixture.ConcurrentIndexWait(t, p, b, "ix", stuntgres.IndexState{Live: true}, bp, fp, concurrentIndexWriterPhase)
		exec(later, "BEGIN", 0)
		exec(later, "INSERT INTO t VALUES (4,TRUE),(5,FALSE)", 2)
		exec(first, "COMMIT", 0)
		invalid := stuntgres.IndexState{Ready: true, Live: true}
		fixture.ConcurrentIndexWait(t, p, b, "ix", invalid, bp, lp, "waiting for writers before validation")
		cancelPartialConcurrentBuild(t, p, b, bp, build.Cancel, build.Join)
		fixture.ConcurrentIndexWait(t, p, b, "ix", invalid, 0, 0, "")

		query := "SELECT id FROM t WHERE active ORDER BY id"
		stmt, err := c.PrepareContext(p.Ctx, query)
		if err != nil {
			t.Fatal(err)
		}
		defer stmt.Close()
		held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: query}
		fixture.RunStep(t, p.Ctx, held, b.Recorder, fixture.PartialIndexIDs(query, 1, 2))
		// This successful pre-Ready writer need not maintain the incomplete
		// root. Neither a fresh nor a held query may lose its qualifying row.
		exec(later, "COMMIT", 0)
		fixture.ConcurrentIndexWait(t, p, b, "ix", invalid, 0, 0, "")
		want := fixture.PartialIndexIDs(query, 1, 2, 4)
		fixture.RunStep(t, p.Ctx, c, b.Recorder, want)
		fixture.RunStep(t, p.Ctx, held, b.Recorder, want)
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.PartialIndexIDs("SELECT id FROM t ORDER BY id", 1, 2, 3, 4, 5))
	})
}

func cancelPartialConcurrentBuild(t *testing.T, p *fixture.Pair, b fixture.Backend, pid int, cancel context.CancelFunc, join func(*testing.T, *fixture.Pair) error) {
	t.Helper()
	if b.PG {
		var canceled bool
		if err := fixture.Admin.QueryRowContext(p.Ctx, "SELECT pg_cancel_backend($1)", pid).Scan(&canceled); err != nil || !canceled {
			t.Fatalf("cancel: %v %v", canceled, err)
		}
	} else {
		cancel()
	}
	err := join(t, p)
	if b.PG {
		want := fixture.ControlsReferenceDiagnostic("57014", "canceling statement due to user request")
		fixture.AssertDiagnostic(t, err, &want)
	} else if !errors.Is(err, context.Canceled) {
		t.Fatalf("caller cancellation: %v", err)
	}
}

func TestReferencePartialIndexConcurrentRestrictions(t *testing.T) {
	for _, held := range []bool{false, true} {
		t.Run(fmtConcurrentCase(held, false, false), func(t *testing.T) {
			fixture.ConcurrentIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
				c := fixture.ConcurrentIndexConn(t, p, b)
				fixture.ConcurrentIndexExec(t, p, b, c, "CREATE TABLE t(a TEXT,b TEXT)", 0)
				absent := func() {
					fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Select("SELECT relname FROM pg_class WHERE relname='ix'", []string{"relname"}, []string{"NAME"}, nil))
				}
				var exec fixture.Executor = c
				if held {
					stmt, err := c.PrepareContext(p.Ctx, concurrentPartialCreate)
					if err != nil {
						t.Fatal(err)
					}
					defer stmt.Close()
					exec = fixture.HeldStatement{Executor: c, Statement: stmt, SQL: concurrentPartialCreate}
					absent()
				}
				fixture.ConcurrentIndexExec(t, p, b, c, "BEGIN", 0)
				want := fixture.ControlsReferenceDiagnostic("25001", "CREATE INDEX CONCURRENTLY cannot run inside a transaction block")
				fixture.RunStep(t, p.Ctx, exec, b.Recorder, fixture.ErrorDiagnostic(concurrentPartialCreate, want))
				absent()
				fixture.ConcurrentIndexError(t, p, b, c, "SELECT 1", fixture.ControlsReferenceDiagnostic("25P02", "current transaction is aborted, commands ignored until end of transaction block"))
				fixture.ConcurrentIndexExec(t, p, b, c, "ROLLBACK", 0)

				const prefix = "CREATE INDEX CONCURRENTLY ix ON t(a,b) WHERE "
				volatile := fixture.ControlsReferenceDiagnostic("42P17", "functions in index predicate must be marked IMMUTABLE")
				subquery := fixture.ControlsReferenceDiagnostic("0A000", "cannot use subquery in index predicate")
				subquery.Position = strconv.Itoa(len(prefix) + 1)
				for _, step := range []fixture.Step{
					fixture.ErrorDiagnostic(prefix+"random()>0", volatile),
					fixture.ErrorDiagnostic(prefix+"(SELECT TRUE)", subquery),
				} {
					step.Prepared, step.ErrorStage = held, "execute"
					fixture.RunStep(t, p.Ctx, c, b.Recorder, step)
					absent()
				}
				fixture.RunStep(t, p.Ctx, exec, b.Recorder, fixture.Exec(concurrentPartialCreate, 0))
				concurrentPartialMetadata(t, p, c, "public.ix", "public.t", "1 2", 2, stuntgres.IndexState{Ready: true, Valid: true, Live: true})
			})
		})
	}
}
