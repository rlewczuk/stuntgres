package reference_test

import (
	"context"
	"database/sql"
	"math"
	"reflect"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceAutoprewarmDisabled(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"pw_disabled_caller"})
	fixture.SchemaReferenceCleanup(t, "pw_disabled")
	p := fixture.NewScenarioWithDriverConfig(t, func(d *stuntgres.Driver) error {
		return d.ConfigurePgPrewarm(stuntgres.PgPrewarmConfig{Preload: true, Disabled: true})
	})
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			pwDisabledCase(t, p, b)
		})
	}
}

func pwDisabledCase(t *testing.T, p *fixture.Pair, b fixture.Backend) {
	t.Helper()
	c, err := b.DB.Conn(p.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var w *fixture.AutoprewarmWorker
	if b.PG {
		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), fixture.Liveness)
			defer cancel()
			for _, query := range []string{"RESET ROLE", "DROP EXTENSION IF EXISTS pg_prewarm"} {
				if _, err := c.ExecContext(ctx, query); err != nil {
					t.Error(query, err)
				}
			}
		}()
		pwDisabledSettings(t, p, b, c)
		w = fixture.NewAutoprewarmWorker(t, p.Ctx)
		w.Starting()
	}
	run := fixture.OwnershipRun(t, p, b, c)
	for _, query := range []string{
		"CREATE SCHEMA pw_disabled",
		"CREATE EXTENSION pg_prewarm SCHEMA pw_disabled VERSION '1.2'",
		"CREATE TABLE pw_disabled.heap(k integer)",
		"ALTER TABLE pw_disabled.heap SET (autovacuum_enabled=false)",
		"CREATE ROLE pw_disabled_caller",
		"GRANT USAGE ON SCHEMA pw_disabled TO pw_disabled_caller",
	} {
		run(fixture.Exec(query, 0))
	}
	const signature = "pw_disabled.autoprewarm_start_worker()"
	const startSQL = "SELECT " + signature + " AS started"
	startStmt, err := c.PrepareContext(p.Ctx, startSQL)
	if err != nil {
		t.Fatal(startSQL, err)
	}
	defer startStmt.Close()
	heldStart := fixture.HeldStatement{Executor: c, Statement: startStmt, SQL: startSQL}
	startError := func(code, message string) {
		s := fixture.ErrorDiagnostic(startSQL, fixture.ControlsReferenceDiagnostic(code, message))
		s.SelectRows, s.ErrorStage = true, "execute"
		run(s)
		run(fixture.Prepared(s))
		fixture.RunStep(t, p.Ctx, heldStart, b.Recorder, s)
	}
	const actor = "SET ROLE pw_disabled_caller"
	run(fixture.Exec(actor, 0))
	startError("55000", "autoprewarm is disabled")
	run(fixture.Exec("RESET ROLE", 0))
	run(fixture.Exec("REVOKE EXECUTE ON FUNCTION "+signature+" FROM PUBLIC", 0))
	run(fixture.Exec(actor, 0))
	startError("42501", "permission denied for function autoprewarm_start_worker")
	run(fixture.Exec("RESET ROLE", 0))
	run(fixture.Exec("GRANT EXECUTE ON FUNCTION "+signature+" TO pw_disabled_caller", 0))
	run(fixture.Exec(actor, 0))
	startError("55000", "autoprewarm is disabled")
	if w != nil {
		w.AssertIdle(t, p.Ctx)
	}

	// Disabling startup and periodic work does not disable the SQL capture.
	const dumpSQL = "SELECT pw_disabled.autoprewarm_dump_now() AS dumped"
	var capacity int64
	if b.PG {
		if err := fixture.Admin.QueryRowContext(p.Ctx, "SELECT setting::bigint FROM pg_settings WHERE name='shared_buffers'").Scan(&capacity); err != nil || capacity <= 0 {
			t.Fatal("oracle buffer capacity", capacity, err)
		}
	}
	dumpStep := func(native int64) fixture.Step {
		s := fixture.Select(dumpSQL, []string{"dumped"}, []string{"INT8"}, [][]any{{native}})
		s.CheckMetadata = pwDisabledMetadata("INT8")
		if b.PG {
			s.CheckScan = func(t *testing.T, _ *sql.Rows, row int) {
				if row != 0 {
					t.Fatal("dump returned more than one row")
				}
				blocks, err := fixture.ReadAutoprewarmDump(p.Ctx)
				if err != nil || len(blocks) == 0 || int64(len(blocks)) > capacity {
					t.Fatal("manual dump file and capacity", len(blocks), capacity, err)
				}
				s.Rows[0][0] = int64(len(blocks))
			}
		}
		return s
	}
	run(dumpStep(0))
	stmt, err := c.PrepareContext(p.Ctx, dumpSQL)
	if err != nil {
		t.Fatal(dumpSQL, err)
	}
	defer stmt.Close()
	run(fixture.Exec("RESET ROLE", 0))
	run(fixture.Exec("INSERT INTO pw_disabled.heap VALUES (1)", 1))
	warm := fixture.Select("SELECT pw_disabled.pg_prewarm('pw_disabled.heap'::regclass,'buffer','main',0,0) AS warmed", []string{"warmed"}, []string{"INT8"}, [][]any{{int64(1)}})
	warm.CheckMetadata = pwDisabledMetadata("INT8")
	run(warm)
	run(fixture.Exec(actor, 0))
	run(fixture.Prepared(dumpStep(1)))
	fixture.RunStep(t, p.Ctx, fixture.HeldStatement{Executor: c, Statement: stmt, SQL: dumpSQL}, b.Recorder, dumpStep(1))
	run(fixture.Exec("RESET ROLE", 0))
}

func pwDisabledSettings(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	var preload string
	if err := c.QueryRowContext(p.Ctx, "SHOW shared_preload_libraries").Scan(&preload); err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, module := range strings.Split(preload, ",") {
		if strings.TrimSpace(module) == "pg_prewarm" {
			found++
		}
	}
	if found != 1 {
		t.Fatal("expected one pg_prewarm preload token", preload)
	}
	s := fixture.Select(`SELECT name,setting,unit,context,vartype,boot_val,min_val,max_val
FROM pg_settings WHERE name IN ('pg_prewarm.autoprewarm','pg_prewarm.autoprewarm_interval') ORDER BY name`,
		[]string{"name", "setting", "unit", "context", "vartype", "boot_val", "min_val", "max_val"},
		[]string{"TEXT", "TEXT", "TEXT", "TEXT", "TEXT", "TEXT", "TEXT", "TEXT"},
		[][]any{{"pg_prewarm.autoprewarm", "off", nil, "postmaster", "bool", "on", nil, nil},
			{"pg_prewarm.autoprewarm_interval", "0", "s", "sighup", "integer", "300", "0", "2147483"}})
	s.CheckMetadata = pwDisabledMetadata("TEXT")
	fixture.RunStep(t, p.Ctx, c, b.Recorder, s)
	fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Prepared(s))
}

func pwDisabledMetadata(typ string) func(*testing.T, *sql.Rows) {
	return func(t *testing.T, rows *sql.Rows) {
		t.Helper()
		cols, err := rows.ColumnTypes()
		if err != nil {
			t.Fatal(err)
		}
		scan, wantLength, wantKnown := reflect.TypeFor[int64](), int64(0), false
		if typ == "TEXT" {
			scan, wantLength, wantKnown = reflect.TypeFor[string](), math.MaxInt64, true
		}
		for _, col := range cols {
			if col.ScanType() != scan {
				t.Fatal("ScanType", col.Name(), col.ScanType(), scan)
			}
			if n, known := col.Nullable(); n || known {
				t.Fatal("unexpected nullability", col.Name(), n, known)
			}
			if n, known := col.Length(); n != wantLength || known != wantKnown {
				t.Fatal("length", col.Name(), n, known, wantLength, wantKnown)
			}
			if precision, scale, known := col.DecimalSize(); precision != 0 || scale != 0 || known {
				t.Fatal("unexpected decimal metadata", col.Name(), precision, scale, known)
			}
		}
	}
}
