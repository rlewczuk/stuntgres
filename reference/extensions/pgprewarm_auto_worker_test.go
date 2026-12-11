package reference_test

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

const pwAutoStartSignature = "pw_part.autoprewarm_start_worker()"
const pwAutoRunning = "autoprewarm worker is already running under PID "

func TestReferenceAutoprewarmWorker(t *testing.T) {
	t.Run("cleanup_before_readiness", func(t *testing.T) {
		pwScenario(t, true, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			var w *fixture.AutoprewarmWorker
			if b.PG {
				w = fixture.NewAutoprewarmWorker(t, p.Ctx)
				w.Starting()
			}
			bcRun(t, p, b, c, pwAutoStarted(pwAutoStart, b.PG))
			if w != nil {
				// Cleanup must acquire its own process identity: this
				// cohort returns without waiting for the title or a file.
				w.ConfirmStart()
			}
		})
	})
	for _, cohort := range []struct {
		name, query string
		held        bool
	}{
		{"projection", pwAutoStart, false},
		{"scalar_source", "SELECT started FROM pw_part.autoprewarm_start_worker() AS result(started)", true},
	} {
		t.Run(cohort.name, func(t *testing.T) {
			fixture.RoleReferenceCleanup(t, []string{"pw_auto_worker"})
			pwScenario(t, true, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
				pwAutoWorkerCase(t, p, b, c, cohort.query, cohort.held)
			})
		})
	}
}

func pwAutoWorkerCase(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, query string, heldStart bool) {
	t.Helper()
	var w *fixture.AutoprewarmWorker
	if b.PG {
		var preload, interval, unit string
		if err := c.QueryRowContext(p.Ctx, "SELECT current_setting('shared_preload_libraries'), setting, unit FROM pg_settings WHERE name='pg_prewarm.autoprewarm_interval'").Scan(&preload, &interval, &unit); err != nil || interval != "1" || unit != "s" {
			t.Fatal("oracle worker startup interval", interval, unit, err)
		}
		for _, module := range strings.Split(preload, ",") {
			if strings.TrimSpace(module) == "pg_prewarm" {
				t.Fatal("this cohort must start pg_prewarm dynamically", preload)
			}
		}
		w = fixture.NewAutoprewarmWorker(t, p.Ctx)
		w.Starting()
	}
	bcDDL(t, p, b, c, "CREATE ROLE pw_auto_worker", "GRANT USAGE ON SCHEMA pw_part TO pw_auto_worker")

	pool, recorder := pwAutoStarterPool(t, p, b)
	defer pool.Close()
	starter, err := pool.Conn(p.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer starter.Close()
	initiator := fixture.Backend{Name: b.Name, DB: pool, Recorder: recorder, PG: b.PG}
	// PrepareContext parses and describes the query without executing the body.
	prepared, err := starter.PrepareContext(p.Ctx, query)
	if err != nil {
		t.Fatal("prepare without starting a worker", err)
	}
	defer prepared.Close()
	held := fixture.HeldStatement{Executor: starter, Statement: prepared, SQL: query}
	if w != nil {
		w.AssertIdle(t, p.Ctx)
	}

	// Roll back the first revocation to restore the unmodified default PUBLIC
	// grant. A restricted actor with no relation SELECT then starts the worker.
	revoke := "REVOKE EXECUTE ON FUNCTION " + pwAutoStartSignature + " FROM PUBLIC"
	setRole := "SET ROLE pw_auto_worker"
	bcDDL(t, p, initiator, starter, "BEGIN", revoke, setRole)
	bcRun(t, p, initiator, starter, pwAutoDenied(query, pwAutoStartName))
	bcDDL(t, p, initiator, starter, "ROLLBACK", "RESET ROLE")
	if w != nil {
		w.AssertIdle(t, p.Ctx)
	}

	bcDDL(t, p, initiator, starter, setRole)
	bcRun(t, p, initiator, starter, fixture.Select("SELECT current_user::text AS actor, has_table_privilege('pw_part.heap','SELECT') AS can_read", []string{"actor", "can_read"}, []string{"TEXT", "BOOL"}, [][]any{{"pw_auto_worker", false}}))
	var execute fixture.Executor = starter
	if heldStart {
		execute = held
	}
	if !b.PG {
		ctx, cancel := context.WithCancel(p.Ctx)
		cancel()
		rows, err := execute.QueryContext(ctx, query)
		if rows != nil {
			rows.Close()
			t.Fatal("pre-canceled start exposed a cursor")
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatal("pre-canceled start", err)
		}
	}
	bcDDL(t, p, initiator, starter, "BEGIN")
	bcRun(t, p, initiator, execute, pwAutoStarted(query, b.PG))
	var pid int
	if w != nil {
		w.ConfirmStart()
		pid = w.Await(t, p.Ctx, nil)
	}
	bcDDL(t, p, initiator, starter, "ROLLBACK")
	if w == nil {
		pid = pwAutoLogicalPID(t, p, starter, query)
	}

	duplicate := pwAutoDuplicate(query, pid)
	bcBoth(t, p, initiator, starter, duplicate)
	bcRun(t, p, initiator, held, duplicate)
	bcDDL(t, p, b, c, revoke)
	denied := pwAutoDenied(query, pwAutoStartName)
	bcBoth(t, p, initiator, starter, denied)
	bcRun(t, p, initiator, held, denied)
	if err := prepared.Close(); err != nil {
		t.Fatal("close starter statement", err)
	}
	if err := starter.Close(); err != nil {
		t.Fatal("close starter connection", err)
	}
	if err := pool.Close(); err != nil {
		t.Fatal("close starter pool", err)
	}

	// The original starter and its pool are gone. A peer still sees the exact
	// same leader across subsequent provider retirement and reinstallation.
	bcRun(t, p, b, c, duplicate)
	bcDDL(t, p, b, c, "DROP EXTENSION pg_prewarm", pwAutoInstall)
	pwRoutes(t, p, b, c, duplicate)
	if w != nil {
		pwAutoPeriodic(t, p, b, c, w, pid)
	}
}

func pwAutoStarterPool(t *testing.T, p *fixture.Pair, b fixture.Backend) (*sql.DB, *fixture.Recorder) {
	t.Helper()
	if !b.PG {
		return fixture.RecordedNativePool(t, p.NativeConnector)
	}
	pool, err := sql.Open("stuntgres_reference_postgres", fixture.DSN)
	if err != nil {
		t.Fatal(err)
	}
	return pool, &fixture.Recorder{RawBackend: fixture.RawPostgres}
}

func pwAutoPeriodic(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, w *fixture.AutoprewarmWorker, pid int) {
	t.Helper()
	const unlogged = "pw_part.auto_volatile"
	const logged = "pw_part.auto_later"
	pwCacheInstall(t, p, b, c)
	// The initial image predates both relations. Make the unlogged main
	// coordinate resident before creating the logged coordinate that proves a
	// later pass, so that its absence is a genuine permanence witness.
	bcDDL(t, p, b, c, "CREATE UNLOGGED TABLE "+unlogged+"(k integer) WITH (autovacuum_enabled=false)")
	pwInsert(t, p, b, c, unlogged, 1)
	bcRun(t, p, b, c, pwCount(pwCall, 1, unlogged, "buffer", "main", int64(0), int64(0)))
	bcDDL(t, p, b, c, "CREATE TABLE "+logged+"(k integer) WITH (autovacuum_enabled=false)")
	pwInsert(t, p, b, c, logged, 1)
	bcRun(t, p, b, c, pwCount(pwCall, 1, logged, "buffer", "main", int64(0), int64(0)))
	want := pwAutoBlock(t, p, c, logged, 0)
	omit := pwAutoBlock(t, p, c, unlogged, 0)
	if observed := w.Await(t, p.Ctx, func(blocks []fixture.AutoprewarmBlock) bool {
		if !slices.Contains(blocks, want) {
			return false
		}
		if slices.Contains(blocks, omit) {
			t.Fatalf("periodic capture included unlogged main coordinate %+v", omit)
		}
		return true
	}); observed != pid {
		t.Fatal("later periodic publication did not come from the same leader", observed, pid)
	}
	pwResident(t, p, b, c, unlogged, 0, 0, 0)
	pwResident(t, p, b, c, logged, 0, 0, 0)
}

func pwAutoDuplicate(query string, pid int) fixture.Step {
	s := pwError(query, "55000", pwAutoRunning+strconv.Itoa(pid))
	s.ErrorStage = "execute"
	return s
}

// The embedded worker is not a PostgreSQL process. Its synthetic logical ID
// must be one canonical positive integer and remain stable across all later
// calls. The PostgreSQL test instead obtains the ID independently via /proc.
func pwAutoLogicalPID(t *testing.T, p *fixture.Pair, c *sql.Conn, query string) int {
	t.Helper()
	rows, err := c.QueryContext(p.Ctx, query)
	if rows != nil {
		defer rows.Close()
	}
	if err == nil || rows != nil {
		t.Fatal("duplicate start must reject before exposing rows", err)
	}
	diagnostic := fixture.ExtractDiagnostic(t, err)
	suffix, ok := strings.CutPrefix(diagnostic.Message, pwAutoRunning)
	pid, parseErr := strconv.Atoi(suffix)
	if !ok || parseErr != nil || pid <= 0 || strconv.Itoa(pid) != suffix {
		t.Fatalf("invalid logical worker ID: %+v", diagnostic)
	}
	fixture.AssertDiagnostic(t, err, pwAutoDuplicate(query, pid).Diagnostic)
	return pid
}
