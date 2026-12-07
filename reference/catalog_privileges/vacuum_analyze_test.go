package reference_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"stuntgres/pgserver"
	"stuntgres/reference/fixture"
)

func TestReferenceVacuumAnalyzeCombined(t *testing.T) {
	fixture.SchemaReferenceCleanup(t, "vacuum_an_other")
	vacuumScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		for _, tc := range []struct {
			name string
			run  func(vacuumAnalyzeCase)
		}{
			{"bare", vacuumAnalyzeBare},
			{"held_columns", vacuumAnalyzeHeldColumns},
			{"phase_order", vacuumAnalyzePhaseOrder},
			{"skip_locked", vacuumAnalyzeSkipLocked},
			{"no_main", vacuumAnalyzeNoMain},
			{"partition", vacuumAnalyzePartition},
		} {
			t.Run(tc.name, func(t *testing.T) {
				tc.run(vacuumAnalyzeCase{t: t, p: p, b: b, c: vacuumConn(t, p, b)})
			})
		}
	})
}

func TestReferenceVacuumAnalyzePhaseVisibility(t *testing.T) {
	vacuumScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		// Each leaf owns a fresh session; the stable default must not leak.
		b.DB.SetMaxIdleConns(0)
		t.Run("intervening_commit", func(t *testing.T) {
			vacuumAnalyzeInterveningCommit(vacuumAnalyzeCase{t: t, p: p, b: b, c: vacuumConn(t, p, b)})
		})
		for _, mode := range []string{"direct", "held"} {
			t.Run("repeatable_read_"+mode, func(t *testing.T) {
				f := vacuumAnalyzeCase{t: t, p: p, b: b, c: vacuumConn(t, p, b)}
				vacuumAnalyzeRepeatableRead(f, "vacuum_an_rr_"+mode, mode == "held")
			})
		}
	})
}

func TestReferenceVacuumAnalyzeNestedSnapshot(t *testing.T) {
	vacuumScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		b.DB.SetMaxIdleConns(0)
		f := vacuumAnalyzeCase{t: t, p: p, b: b, c: vacuumConn(t, p, b)}
		const table, statistics = "vacuum_an_nested", "vacuum_an_nested_stats"
		f.exec("SET default_transaction_isolation = 'repeatable read'", 0)
		f.exec("CREATE TABLE vacuum_an_lookup_parent(id INT,value TEXT) PARTITION BY RANGE (id)", 0)
		f.exec("CREATE TABLE vacuum_an_lookup_leaf PARTITION OF vacuum_an_lookup_parent FOR VALUES FROM (0) TO (10)", 0)
		f.exec("INSERT INTO vacuum_an_lookup_parent VALUES (1,'from_lookup')", 1)
		f.exec(`CREATE FUNCTION public.vacuum_an_lookup() RETURNS TEXT LANGUAGE SQL STABLE
			AS $$ SELECT value FROM public.vacuum_an_lookup_parent $$`, 0)
		f.seed(table)
		f.exec("CREATE STATISTICS "+statistics+" ON (public.vacuum_an_lookup()) FROM "+table, 0)

		// With no column list, ANALYZE evaluates the nested lookup for both rows.
		f.exec("VACUUM ANALYZE "+table, 0)
		f.flush(f.c)
		f.check("public", table, 1, 1, []any{"id", false, float64(0)}, []any{"value", false, float64(.5)})
		f.run(fixture.Select(
			`SELECT inherited,null_frac,n_distinct,most_common_vals::text AS most_common_vals
			FROM pg_catalog.pg_stats_ext_exprs WHERE statistics_schemaname='public' AND statistics_name=$1`,
			[]string{"inherited", "null_frac", "n_distinct", "most_common_vals"}, []string{"BOOL", "FLOAT4", "FLOAT4", "TEXT"},
			[][]any{{false, float64(0), float64(-.5), "{from_lookup}"}}, statistics))
	})
}

func TestReferenceVacuumAnalyzePhaseEdgeCases(t *testing.T) {
	vacuumScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		t.Run("expression_snapshot", func(t *testing.T) {
			f := vacuumAnalyzeCase{t: t, p: p, b: b, c: vacuumConn(t, p, b)}
			const table, statistics = "vacuum_an_snapshot_expr", "vacuum_an_snapshot_expr_stats"
			f.seed(table)
			f.exec("CREATE STATISTICS "+statistics+" ON (pg_catalog.pg_current_snapshot()::text) FROM "+table, 0)

			// A column list would skip expression statistics.
			f.exec("VACUUM ANALYZE "+table, 0)
			f.flush(f.c)
			f.check("public", table, 1, 1, []any{"id", false, float64(0)}, []any{"value", false, float64(.5)})
			f.run(fixture.Select(
				"SELECT inherited,null_frac,n_distinct FROM pg_catalog.pg_stats_ext_exprs WHERE statistics_schemaname='public' AND statistics_name=$1",
				[]string{"inherited", "null_frac", "n_distinct"}, []string{"BOOL", "FLOAT4", "FLOAT4"},
				[][]any{{false, float64(0), float64(-.5)}}, statistics))
		})
		for _, column := range []string{"id", "missing"} {
			t.Run("childless_"+column, func(t *testing.T) {
				f := vacuumAnalyzeCase{t: t, p: p, b: b, c: vacuumConn(t, p, b)}
				table := "vacuum_an_childless_" + column
				f.exec("CREATE TABLE "+table+"(id INT) PARTITION BY RANGE (id)", 0)
				f.exec("VACUUM (ANALYZE) "+table+"("+column+")", 0)
				f.flush(f.c)
				// Require the zero counter row independently of the empty pg_stats result.
				f.check("public", table, 0, 0)
			})
		}
	})
}

func vacuumAnalyzeInterveningCommit(f vacuumAnalyzeCase) {
	const first, second = "vacuum_an_visibility_a", "vacuum_an_visibility_b"
	f.seed(first)
	f.exec("CREATE TABLE "+second+"(id INT,value TEXT)", 0)
	f.exec("INSERT INTO "+second+" VALUES (1,'one')", 1)

	holder := vacuumConn(f.t, f.p, f.b)
	var waiterPID, holderPID int
	var oid int64
	if f.b.PG {
		waiterPID = fixture.LockPID(f.t, f.p.Ctx, f.c)
		holderPID = fixture.LockPID(f.t, f.p.Ctx, holder)
		oid = fixture.LockOID(f.t, f.p.Ctx, second)
	}
	tx := f.begin(holder)
	vacuumRun(f.t, f.p, f.b, tx, fixture.Exec("LOCK TABLE "+second+" IN SHARE MODE", 0))
	vacuumRun(f.t, f.p, f.b, tx, fixture.Exec("INSERT INTO "+second+" VALUES (3,NULL)", 1))

	const q = "VACUUM (ANALYZE) " + first + "(value), " + second + "(value)"
	finished := make(chan struct{})
	join := fixture.LockOperation(f.t, f.p.Ctx, func(ctx context.Context) fixture.RelationOutcome {
		defer close(finished)
		result, err := f.c.ExecContext(ctx, q)
		return fixture.RelationOutcome{Result: result, Err: err}
	})
	// SHARE permits selection's AccessShare, so the wait is for B's work
	// lock after A's ANALYZE, not for initial target selection.
	fixture.RelationLockPending(f.t, f.p, f.b, waiterPID, holderPID, oid, "ShareUpdateExclusiveLock", finished)
	if err := tx.Commit(); err != nil {
		f.t.Fatal(err)
	}
	out := join()
	if out.Err != nil {
		f.t.Fatal(out.Err)
	}
	if n, err := out.Result.RowsAffected(); err != nil || n != 0 {
		f.t.Fatalf("VACUUM ANALYZE result=%d,%v", n, err)
	}

	f.flush(f.c)
	f.rows(second)
	f.check("public", first, 1, 1, []any{"value", false, float64(.5)})
	f.check("public", second, 1, 1, []any{"value", false, float64(.5)})
}

func vacuumAnalyzeRepeatableRead(f vacuumAnalyzeCase, table string, held bool) {
	f.seed(table)
	f.exec("SET default_transaction_isolation = 'repeatable read'", 0)
	q := "VACUUM (ANALYZE) " + table + "(value)"
	if held {
		stmt := vacuumHeld(f.t, f.p, f.c, q)
		vacuumRun(f.t, f.p, f.b, stmt, fixture.Exec(q, 0))
	} else {
		f.exec(q, 0)
	}
	f.flush(f.c)
	f.check("public", table, 1, 1, []any{"value", false, float64(.5)})
	f.rows(table)
	f.run(fixture.Select("SHOW default_transaction_isolation", []string{"default_transaction_isolation"},
		[]string{"TEXT"}, [][]any{{"repeatable read"}}))
}

type vacuumAnalyzeCase struct {
	t *testing.T
	p *fixture.Pair
	b fixture.Backend
	c *sql.Conn
}

func (f vacuumAnalyzeCase) run(s fixture.Step) {
	f.t.Helper()
	vacuumRun(f.t, f.p, f.b, f.c, s)
}

func (f vacuumAnalyzeCase) exec(q string, affected int64) {
	f.t.Helper()
	f.run(fixture.Exec(q, affected))
}

func (f vacuumAnalyzeCase) seed(table string) {
	f.t.Helper()
	f.exec("CREATE TABLE "+table+"(id INT,value TEXT)", 0)
	f.exec("INSERT INTO "+table+" VALUES (1,'one'),(3,NULL)", 2)
}

func (f vacuumAnalyzeCase) begin(c *sql.Conn) *sql.Tx {
	f.t.Helper()
	tx, err := c.BeginTx(f.p.Ctx, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() {
		if err := tx.Rollback(); err != nil && err != sql.ErrTxDone {
			f.t.Error(err)
		}
	})
	return tx
}

// Flush on the connection that wrote the cumulative statistics before reading
// the exact baseline or post-command counters, especially expected zeroes.
func (f vacuumAnalyzeCase) flush(c *sql.Conn) {
	f.t.Helper()
	if f.b.PG {
		if _, err := c.ExecContext(f.p.Ctx, "SELECT pg_stat_force_next_flush()"); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f vacuumAnalyzeCase) check(schema, table string, vacuum, analyze int64, stats ...[]any) {
	f.t.Helper()
	qualified := schema + "." + table
	if vacuum > 0 {
		vacuumCount(f.t, f.p.Ctx, f.c, qualified, vacuum)
	}
	if analyze > 0 {
		vacuumStatistic(f.t, f.p.Ctx, f.c, qualified, "analyze_count", analyze)
	}
	f.run(fixture.Select("SELECT vacuum_count,analyze_count FROM pg_stat_all_tables WHERE relid=$1::regclass",
		[]string{"vacuum_count", "analyze_count"}, []string{"INT8", "INT8"}, [][]any{{vacuum, analyze}}, qualified))
	f.run(fixture.Select("SELECT attname,inherited,null_frac FROM pg_stats WHERE schemaname=$1 AND tablename=$2 ORDER BY attname,inherited",
		[]string{"attname", "inherited", "null_frac"}, []string{"NAME", "BOOL", "FLOAT4"}, stats, schema, table))
}

func (f vacuumAnalyzeCase) rows(table string) {
	f.t.Helper()
	f.run(fixture.Select("SELECT id,value FROM "+table+" ORDER BY id", []string{"id", "value"}, []string{"INT4", "TEXT"},
		[][]any{{int64(1), "one"}, {int64(3), nil}}))
}

func vacuumAnalyzeBare(f vacuumAnalyzeCase) {
	const public, other = "vacuum_an_bare", "vacuum_an_other.vacuum_an_bare"
	f.exec("SET search_path=public", 0)
	f.exec("CREATE SCHEMA vacuum_an_other", 0)
	f.seed(public)
	f.seed(other)
	f.exec("INSERT INTO "+public+" VALUES (2,'two')", 1)
	f.exec("DELETE FROM "+public+" WHERE id=2", 1)
	f.flush(f.c)
	f.check("public", public, 0, 0)
	f.check("vacuum_an_other", public, 0, 0)

	tx := f.begin(f.c)
	vacuumRun(f.t, f.p, f.b, tx, fixture.ErrorDiagnostic("VACUUM ANALYZE",
		fixture.ControlsReferenceDiagnostic("25001", "VACUUM cannot run inside a transaction block")))
	vacuumRun(f.t, f.p, f.b, tx, fixture.ErrorDiagnostic("SELECT 1",
		fixture.ControlsReferenceDiagnostic("25P02", "current transaction is aborted, commands ignored until end of transaction block")))
	if err := tx.Rollback(); err != nil {
		f.t.Fatal(err)
	}
	f.flush(f.c)
	f.check("public", public, 0, 0)
	f.check("vacuum_an_other", public, 0, 0)

	f.exec("VACUUM ANALYZE", 0)
	f.flush(f.c)
	for _, schema := range []string{"public", "vacuum_an_other"} {
		f.check(schema, public, 1, 1, []any{"id", false, float64(0)}, []any{"value", false, float64(.5)})
		f.rows(schema + "." + public)
	}
}

func vacuumAnalyzeHeldColumns(f vacuumAnalyzeCase) {
	const target, control = "vacuum_an_named", "vacuum_an_control"
	f.seed(target)
	f.seed(control)
	f.flush(f.c)
	f.check("public", target, 0, 0)
	f.check("public", control, 0, 0)

	const q = "VACUUM (ANALYZE, BUFFER_USAGE_LIMIT '128kB') vacuum_an_named(value)"
	held := vacuumHeld(f.t, f.p, f.c, q)
	f.flush(f.c)
	f.check("public", target, 0, 0)
	f.check("public", control, 0, 0)
	vacuumRun(f.t, f.p, f.b, held, fixture.Exec(q, 0))
	f.flush(f.c)
	f.check("public", target, 1, 1, []any{"value", false, float64(.5)})
	f.check("public", control, 0, 0)
	f.rows(target)
	f.rows(control)
}

func vacuumAnalyzePhaseOrder(f vacuumAnalyzeCase) {
	const first, second = "vacuum_an_first", "vacuum_an_second"
	f.seed(first)
	f.seed(second)
	f.flush(f.c)
	f.check("public", first, 0, 0)
	f.check("public", second, 0, 0)

	// Selection must finish before the first target's VACUUM is published.
	f.run(fixture.ErrorDiagnostic("VACUUM (ANALYZE) vacuum_an_first, vacuum_an_absent",
		fixture.ControlsReferenceDiagnostic("42P01", `relation "vacuum_an_absent" does not exist`)))
	f.flush(f.c)
	f.check("public", first, 0, 0)
	f.check("public", second, 0, 0)

	// A phase error keeps the completed VACUUM, but never reaches the next target.
	f.run(fixture.ErrorDiagnostic("VACUUM (ANALYZE) vacuum_an_first(missing), vacuum_an_second",
		fixture.ControlsReferenceDiagnostic("42703", `column "missing" of relation "vacuum_an_first" does not exist`)))
	f.flush(f.c)
	f.check("public", first, 1, 0)
	f.check("public", second, 0, 0)
	f.rows(first)
	f.rows(second)
}

func vacuumAnalyzeSkipLocked(f vacuumAnalyzeCase) {
	const locked, available = "vacuum_an_locked", "vacuum_an_available"
	f.seed(locked)
	f.seed(available)
	f.flush(f.c)
	f.check("public", locked, 0, 0)
	f.check("public", available, 0, 0)

	var notices []fixture.Diagnostic
	_, worker, recorder := fixture.NoticeReferencePool(f.t, f.p, f.b.PG, &notices)
	fixture.RunStep(f.t, f.p.Ctx, worker, recorder, fixture.Exec("SET lock_timeout='1s'", 0))
	holder := f.begin(f.c)
	vacuumRun(f.t, f.p, f.b, holder, fixture.Exec("LOCK TABLE vacuum_an_locked IN SHARE MODE", 0))
	fixture.RunStep(f.t, f.p.Ctx, worker, recorder, fixture.Exec("VACUUM (ANALYZE, SKIP_LOCKED) vacuum_an_locked, vacuum_an_available", 0))
	vacuumWarning(f.t, notices, "55P03", `skipping vacuum of "vacuum_an_locked" --- lock not available`)
	if err := holder.Rollback(); err != nil {
		f.t.Fatal(err)
	}
	f.flush(worker)
	f.check("public", locked, 0, 0)
	f.check("public", available, 1, 1, []any{"id", false, float64(0)}, []any{"value", false, float64(.5)})
	f.rows(locked)
	f.rows(available)
}

func vacuumAnalyzeNoMain(f vacuumAnalyzeCase) {
	const table = "vacuum_an_no_main"
	f.seed(table)
	f.flush(f.c)
	f.check("public", table, 0, 0)
	f.exec("VACUUM (ANALYZE, PROCESS_MAIN false, PROCESS_TOAST false) vacuum_an_no_main(value)", 0)
	f.flush(f.c)
	f.check("public", table, 0, 1, []any{"value", false, float64(.5)})
	f.rows(table)
}

func vacuumAnalyzePartition(f vacuumAnalyzeCase) {
	const parent, leaf = "vacuum_an_partition", "vacuum_an_leaf"
	f.exec("CREATE TABLE vacuum_an_partition(id INT,value TEXT) PARTITION BY RANGE(id)", 0)
	f.exec("CREATE TABLE vacuum_an_leaf PARTITION OF vacuum_an_partition FOR VALUES FROM(0) TO(10)", 0)
	f.exec("INSERT INTO vacuum_an_partition VALUES (1,'one'),(3,NULL)", 2)
	f.flush(f.c)
	f.check("public", parent, 0, 0)
	f.check("public", leaf, 0, 0)

	f.exec("VACUUM (ANALYZE) vacuum_an_partition(value)", 0)
	f.flush(f.c)
	f.check("public", parent, 0, 1, []any{"value", true, float64(.5)})
	f.check("public", leaf, 1, 1, []any{"value", false, float64(.5)})
	vacuumRows(f.t, f.p, f.b, f.c, parent, 1, 3)
	f.rows(leaf)
}

func TestReferenceVacuumAnalyzeWireTag(t *testing.T) {
	cfg := pgserver.Config{Accounts: []pgserver.Account{{Username: fixture.ServerUser, Password: fixture.ServerPassword, Databases: []string{fixture.ServerDatabase}}}}
	f := fixture.NewEmbeddedServerFixture(t, cfg, fixture.ServerUser, fixture.ServerPassword, fixture.ServerDatabase)
	for _, backend := range f.Backends() {
		t.Run(backend.Name, func(t *testing.T) {
			cfg, err := pgconn.ParseConfig(backend.DSN)
			if err != nil {
				t.Fatal(err)
			}
			if backend.DialFunc != nil {
				cfg.DialFunc = backend.DialFunc
			}
			c, err := pgconn.ConnectConfig(f.Ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := c.Close(ctx); err != nil {
					t.Error(err)
				}
			})

			for _, q := range []string{"CREATE TABLE vacuum_an_wire(id INT,value TEXT)", "INSERT INTO vacuum_an_wire VALUES (1,'one'),(3,NULL)"} {
				if _, err := c.Exec(f.Ctx, q).ReadAll(); err != nil {
					t.Fatal(q, err)
				}
			}
			check := func(q string, results []*pgconn.Result, err error) {
				t.Helper()
				if err != nil || len(results) != 1 {
					t.Fatalf("%q: want one VACUUM result, got %d: %v", q, len(results), err)
				}
				r := results[0]
				if r.Err != nil || r.CommandTag.String() != "VACUUM" || len(r.Rows) != 0 || len(r.FieldDescriptions) != 0 {
					t.Fatalf("%q: want VACUUM with no rows or fields, got %+v", q, r)
				}
			}
			const direct = "VACUUM ANALYZE"
			results, err := c.Exec(f.Ctx, direct).ReadAll()
			check(direct, results, err)

			const name, held = "vacuum_analyze", "VACUUM (ANALYZE, BUFFER_USAGE_LIMIT '128kB') vacuum_an_wire(value)"
			desc, err := c.Prepare(f.Ctx, name, held, nil)
			if err != nil || desc == nil || len(desc.ParamOIDs) != 0 || len(desc.Fields) != 0 {
				t.Fatalf("%q: want no prepared parameters or fields, got %+v: %v", held, desc, err)
			}
			// Use a multi-result reader for this single named execution so an
			// erroneous second completion cannot be discarded before Sync.
			var batch pgconn.Batch
			batch.ExecPrepared(name, nil, nil, nil)
			results, err = c.ExecBatch(f.Ctx, &batch).ReadAll()
			check(held, results, err)
		})
	}
}
