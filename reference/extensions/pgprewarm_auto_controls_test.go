package reference_test

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

const (
	pwAutoMovedDump = "SELECT pw_moved.autoprewarm_dump_now() AS dumped"
	pwAutoMovedStart = "SELECT pw_moved.autoprewarm_start_worker() AS started"
	pwAutoControlView = "SELECT dumped FROM pw_part.control_dump"
	pwAutoControlRole = "pw_auto_control_actor"
)

func TestReferenceAutoprewarmControls(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{pwAutoControlRole})
	var databases []string
	fixture.DatabaseReferenceCleanup(t, &databases)
	pwScenario(t, true, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		if b.PG {
			fixture.NewAutoprewarmWorker(t, p.Ctx)
		}
		pwCacheInstall(t, p, b, c)
		bcDDL(t, p, b, c, "CREATE SCHEMA pw_moved", "CREATE ROLE "+pwAutoControlRole,
			"GRANT USAGE ON SCHEMA pw_part,pw_moved TO "+pwAutoControlRole,
			"CREATE VIEW pw_part.control_dump AS SELECT pw_part.autoprewarm_dump_now() AS dumped",
			"GRANT SELECT ON pw_part.control_dump TO "+pwAutoControlRole,
			"ALTER EXTENSION pg_prewarm SET SCHEMA pw_moved")
		pwInsert(t, p, b, c, "pw_part.heap", 1)
		bcDDL(t, p, b, c, "CREATE TABLE pw_part.checked(k integer CHECK (CASE WHEN k > 0 THEN pw_moved.autoprewarm_dump_now() >= 0 ELSE false END))")
		pwInsert(t, p, b, c, "pw_part.checked", 1)
		checked := fixture.Select("SELECT k FROM pw_part.checked", []string{"k"}, []string{"INT4"}, [][]any{{int64(1)}})
		warm := pwCount("SELECT pw_moved.pg_prewarm('pw_part.heap','buffer','main',0,0) AS warmed", 1)
		bcRun(t, p, b, c, warm)
		block := []fixture.AutoprewarmBlock{pwAutoBlock(t, p, c, "pw_part.heap", 0)}
		held := pwAutoHeld(t, p, c, pwAutoMovedDump)
		defer held.Statement.Close()
		pwAutoCapture(t, p, b, c, held, pwAutoMovedDump, 1, false, false, block, nil)
		bcDDL(t, p, b, c, "REVOKE EXECUTE ON FUNCTION pw_moved.autoprewarm_dump_now() FROM PUBLIC", "SET ROLE "+pwAutoControlRole)
		bcRun(t, p, b, held, pwAutoDenied(pwAutoMovedDump, pwAutoDumpName))
		pwBodyError(t, p, b, c, pwAutoDenied(pwAutoControlView, pwAutoDumpName))
		bcDDL(t, p, b, c, "RESET ROLE", "GRANT EXECUTE ON FUNCTION pw_moved.autoprewarm_dump_now() TO "+pwAutoControlRole)
		pwAutoControlCatalog(t, p, b, c)
		bcDDL(t, p, b, c, "SET ROLE "+pwAutoControlRole)
		pwAutoCaptures(t, p, b, c, pwAutoControlView, 1, true, block, nil)
		pwAutoCapture(t, p, b, c, held, pwAutoMovedDump, 1, false, false, block, nil)
		bcDDL(t, p, b, c, "RESET ROLE")
		data := fixture.Select("SELECT k FROM pw_part.heap", []string{"k"}, []string{"INT4"}, [][]any{{int64(1)}})
		bcBoth(t, p, b, c, data)
		if b.PG {
			bcBoth(t, p, b, c, checked)
			return
		}

		const peerDatabase = "pw_autocontrol_peer"
		databases = append(databases, peerDatabase)
		bcDDL(t, p, b, c, "CREATE DATABASE "+peerDatabase)
		peerPool, peerControl, peerRecorder := fixture.DatabaseScenarioPool(t, p, false, peerDatabase, "")
		peer, err := peerPool.Conn(p.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer peer.Close()
		pb := fixture.Backend{Name: "autoprewarm_peer", DB: peerPool, Recorder: peerRecorder}
		bcDDL(t, p, pb, peer, "CREATE SCHEMA pw_part", pwAutoInstall, "CREATE TABLE pw_part.heap(k integer)")
		pwCacheInstall(t, p, pb, peer)
		pwInsert(t, p, pb, peer, "pw_part.heap", 1)
		bcRun(t, p, pb, peer, pwCount(pwCall, 1, "pw_part.heap", "buffer", "main", int64(0), int64(0)))
		peerImage := pwCoordinates(t, p, pb, peer, "pw_part.heap")
		if len(peerImage) != 1 || peerImage[[2]int64{0, 0}] == nil {
			t.Fatal("missing controlled peer occupancy", peerImage)
		}
		bcRun(t, p, pb, peer, pwAutoStarted(pwAutoStart, false))
		worker := pwAutoWorkerID(t, p, c, pwAutoMovedStart)
		pwBodyError(t, p, pb, peer, pwAutoAlreadyRunning(pwAutoStart, worker))
		bcRun(t, p, b, held, pwAutoCount(pwAutoMovedDump, 2))
		dump := fixture.ExtensionDump(t, p.Ctx, p.Native)

		// A cursor whose execution already captured both entries outlives
		// Reset, while the next execution can see only the surviving peer.
		owner, err := b.DB.Conn(p.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer owner.Close()
		old, err := owner.QueryContext(p.Ctx, pwAutoMovedDump)
		if err != nil {
			t.Fatal(err)
		}
		defer old.Close()
		bcMetadata(t, old, false, false, []string{"dumped"}, []string{"INT8"})
		if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
			t.Fatal(err)
		}
		bcMetadata(t, old, false, false, []string{"dumped"}, []string{"INT8"})
		var value any
		if !old.Next() {
			t.Fatal("reset retired detached count", old.Err())
		}
		if err := old.Scan(&value); err != nil || value != int64(2) {
			t.Fatal("detached typed count", value, err)
		}
		if old.Next() || old.Err() != nil {
			t.Fatal("detached count tail", old.Err())
		}
		if err := old.Close(); err != nil {
			t.Fatal(err)
		}
		if err := owner.Close(); err != nil {
			t.Fatal(err)
		}
		bcBoth(t, p, b, c, fixture.Select("SELECT count(*) AS n FROM pg_extension WHERE extname='pg_prewarm'", []string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))
		pwSameCoordinates(t, peerImage, pwCoordinates(t, p, pb, peer, "pw_part.heap"))
		bcRun(t, p, pb, peer, pwAutoCount(pwAutoDump, 1))
		bcRun(t, p, pb, peer, pwAutoAlreadyRunning(pwAutoStart, worker))

		if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(dump)); err != nil {
			t.Fatal("restore selected database", err)
		}
		pwAutoControlCatalog(t, p, b, c)
		if rows := pwCoordinates(t, p, b, c, "pw_part.heap"); len(rows) != 0 {
			t.Fatal("restore serialized live source occupancy", rows)
		}
		pwSameCoordinates(t, peerImage, pwCoordinates(t, p, pb, peer, "pw_part.heap"))
		bcDDL(t, p, b, c, "SET ROLE "+pwAutoControlRole)
		bcRun(t, p, b, held, pwAutoCount(pwAutoMovedDump, 1))
		pwAutoCaptures(t, p, b, c, pwAutoControlView, 1, true, nil, nil)
		bcDDL(t, p, b, c, "RESET ROLE")
		bcRun(t, p, b, c, pwAutoAlreadyRunning(pwAutoMovedStart, worker))
		bcRun(t, p, b, c, warm)
		bcBoth(t, p, b, c, data)
		bcRun(t, p, b, held, pwAutoCount(pwAutoMovedDump, 2))

		before := fixture.ExtensionDump(t, p.Ctx, p.Native)
		targetImage := pwCoordinates(t, p, b, c, "pw_part.heap")
		unchanged := func() {
			if got := fixture.ExtensionDump(t, p.Ctx, p.Native); got != before {
				t.Fatal("failed replacement changed the incumbent SQL image")
			}
			pwSameCoordinates(t, targetImage, pwCoordinates(t, p, b, c, "pw_part.heap"))
			pwSameCoordinates(t, peerImage, pwCoordinates(t, p, pb, peer, "pw_part.heap"))
			bcRun(t, p, b, held, pwAutoCount(pwAutoMovedDump, 2))
			bcRun(t, p, b, c, pwAutoAlreadyRunning(pwAutoMovedStart, worker))
		}
		if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(dump+"\nTRUNCATE pw_part.heap;\nINVALID SQL;")); err == nil {
			t.Fatal("malformed restore accepted")
		}
		unchanged()
		ctx, cancel := context.WithCancel(p.Ctx)
		err = stuntgres.Restore(ctx, p.Native, &fixture.CatalogControlCancelReader{Cancel: cancel})
		cancel()
		if !errors.Is(err, context.Canceled) {
			t.Fatal("canceled restore", err)
		}
		unchanged()
		// Stage replay may capture its private image, but must not arm a worker.
		startInStage := `
CREATE TABLE pw_part.stage_start(k integer CHECK (pw_moved.autoprewarm_start_worker() IS NOT NULL));
INSERT INTO pw_part.stage_start VALUES (1);
`
		err = stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(dump+startInStage))
		var diagnostic *stuntgres.Error
		if !errors.As(err, &diagnostic) || diagnostic.Code != "0A000" || diagnostic.Message != "restore cannot stage non-retractable effects" {
			t.Fatal("restore did not reject worker startup during execution", err)
		}
		unchanged()
		defaultInStage := `
CREATE TABLE pw_part.stage_default(
    id integer, count_at_insert bigint DEFAULT pw_moved.autoprewarm_dump_now()
);
INSERT INTO pw_part.stage_default(id) VALUES (1);
`
		if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(dump+defaultInStage)); err != nil {
			t.Fatal("restore did not evaluate the volatile default in the private stage", err)
		}
		pwSameCoordinates(t, peerImage, pwCoordinates(t, p, pb, peer, "pw_part.heap"))
		if len(pwCoordinates(t, p, b, c, "pw_part.heap")) != 0 ||
			len(pwCoordinates(t, p, b, c, "pw_part.stage_default")) != 0 {
			t.Fatal("the private stage published cache coordinates")
		}
		bcRun(t, p, b, held, pwAutoCount(pwAutoMovedDump, 1))
		bcRun(t, p, b, c, pwAutoAlreadyRunning(pwAutoMovedStart, worker))
		// The peer is still warm; the staged table's omitted column must
		// contain the distinctly cold stage count, not the live peer count.
		bcBoth(t, p, b, c, fixture.Select("SELECT id,count_at_insert FROM pw_part.stage_default",
			[]string{"id", "count_at_insert"}, []string{"INT4", "INT8"}, [][]any{{int64(1), int64(0)}}))
		// The ordinary read just warmed the restored table, not its default.
		pwResident(t, p, b, c, "pw_part.stage_default", 0, 0, 0)
		bcRun(t, p, b, held, pwAutoCount(pwAutoMovedDump, 2))
		stageSlot := pwCoordinates(t, p, b, c, "pw_part.stage_default")[[2]int64{0, 0}][0]
		bceExact(t, bceCall(t, p, b, c, false, true, "SELECT * FROM bc_part.pg_buffercache_evict($1::integer)", stageSlot), true, false)
		bcRun(t, p, b, c, warm)
		targetImage = pwCoordinates(t, p, b, c, "pw_part.heap")

		pwAutoIndependentDestination(t, p, dump, data, warm)
		bcRun(t, p, b, held, pwAutoCount(pwAutoMovedDump, 2))
		bcRun(t, p, b, c, pwAutoAlreadyRunning(pwAutoMovedStart, worker))
		if err := errors.Join(peer.Close(), peerPool.Close(), peerControl.Close()); err != nil {
			t.Fatal("close peer database before DROP", err)
		}
		bcDDL(t, p, b, c, "DROP DATABASE "+peerDatabase)
		bcBoth(t, p, b, c, fixture.Select("SELECT count(*) AS n FROM pg_database WHERE datname=$1::text", []string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}, peerDatabase))
		pwSameCoordinates(t, targetImage, pwCoordinates(t, p, b, c, "pw_part.heap"))
		bcRun(t, p, b, held, pwAutoCount(pwAutoMovedDump, 1))
		bcRun(t, p, b, c, pwAutoAlreadyRunning(pwAutoMovedStart, worker))
		bcBoth(t, p, b, c, checked)
		pwAutoDriverIsolation(t, p)
	})
}

func pwAutoControlCatalog(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	const signature = "pw_moved.autoprewarm_dump_now()"
	q := `SELECT p.prosrc AS source,p.probin AS binary,has_function_privilege('pw_auto_control_actor',p.oid,'EXECUTE') AS allowed,
 has_function_privilege('public',p.oid,'EXECUTE') AS public_allowed FROM pg_proc p WHERE p.oid=$1::regprocedure`
	bcBoth(t, p, b, c, fixture.Select(q, []string{"source", "binary", "allowed", "public_allowed"}, []string{"TEXT", "TEXT", "BOOL", "BOOL"}, [][]any{{pwAutoDumpName, "$libdir/pg_prewarm", true, false}}, signature))
	oid := pwAutoRoutineOID(t, p, c, signature)
	pwAutoMember(t, p, b, c, oid, 1)
	pwAutoViewRef(t, p, b, c, "pw_part.control_dump", signature, oid)
}

func pwAutoDriverIsolation(t *testing.T, p *fixture.Pair) {
	t.Helper()
	const first, second = "reference/autoprewarm-preload", "reference/autoprewarm-preload-other"
	open := func(d *stuntgres.Driver, key string) (fixture.Backend, *sql.Conn) {
		t.Helper()
		connector, err := d.OpenConnector(key)
		if err != nil {
			t.Fatal(err)
		}
		pool, recorder := fixture.RecordedNativePool(t, connector)
		c, err := pool.Conn(p.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := c.Close(); err != nil {
				t.Error(err)
			}
		})
		b := fixture.Backend{Name: key, DB: pool, Recorder: recorder}
		bcDDL(t, p, b, c, "CREATE SCHEMA pw_part", pwAutoInstall)
		return b, c
	}
	d := stuntgres.NewDriver()
	if err := d.ConfigurePgPrewarm(stuntgres.PgPrewarmConfig{Preload: true, IntervalSeconds: 0}); err != nil {
		t.Fatal(err)
	}
	left, l := open(d, first)
	right, r := open(d, second)
	lID := pwAutoWorkerID(t, p, l, pwAutoStart)
	rID := pwAutoWorkerID(t, p, r, pwAutoStart)
	if lID == rID {
		t.Fatal("distinct DSNs reused a preloaded worker", lID)
	}
	pwBodyError(t, p, left, l, pwAutoAlreadyRunning(pwAutoStart, lID))
	pwBodyError(t, p, right, r, pwAutoAlreadyRunning(pwAutoStart, rID))
	bcDDL(t, p, left, l, "CREATE TABLE pw_part.heap(k integer)")
	pwInsert(t, p, left, l, "pw_part.heap", 1)
	bcRun(t, p, left, l, pwCount(pwCall, 1, "pw_part.heap", "buffer", "main", int64(0), int64(0)))
	pwRoutes(t, p, left, l, pwAutoCount(pwAutoDump, 1))
	pwRoutes(t, p, right, r, pwAutoCount(pwAutoDump, 0))

	other := stuntgres.NewDriver()
	if err := other.ConfigurePgPrewarm(stuntgres.PgPrewarmConfig{Preload: true, Disabled: true, IntervalSeconds: 0}); err != nil {
		t.Fatal(err)
	}
	separate, sameKey := open(other, first)
	pwBodyError(t, p, separate, sameKey, pwError(pwAutoStart, "55000", "autoprewarm is disabled"))
	pwRoutes(t, p, separate, sameKey, pwAutoCount(pwAutoDump, 0))
	bcRun(t, p, left, l, pwAutoCount(pwAutoDump, 1))
	bcRun(t, p, left, l, pwAutoAlreadyRunning(pwAutoStart, lID))
}

func pwAutoIndependentDestination(t *testing.T, p *fixture.Pair, dump string, data, warm fixture.Step) {
	t.Helper()
	driver := stuntgres.NewDriver()
	const key = "reference/autoprewarm-control-destination"
	connector, err := driver.OpenConnector(key)
	if err != nil {
		t.Fatal(err)
	}
	raw := sql.OpenDB(connector)
	defer raw.Close()
	pool, recorder := fixture.RecordedNativePool(t, connector)
	c, err := pool.Conn(p.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	b := fixture.Backend{Name: "autoprewarm_destination", DB: pool, Recorder: recorder}
	bcDDL(t, p, b, c, "CREATE ROLE "+pwAutoControlRole)
	if err := stuntgres.Restore(p.Ctx, raw, strings.NewReader(dump)); err != nil {
		t.Fatal("restore independent destination", err)
	}
	pwAutoControlCatalog(t, p, b, c)
	if rows := pwCoordinates(t, p, b, c, "pw_part.heap"); len(rows) != 0 {
		t.Fatal("independent restore was not cold", rows)
	}
	bcDDL(t, p, b, c, "SET ROLE "+pwAutoControlRole)
	pwAutoCaptures(t, p, b, c, pwAutoControlView, 0, true, nil, nil)
	bcDDL(t, p, b, c, "RESET ROLE")
	// Success in a distinct Driver proves the controls did not copy the
	// source's running worker. Reopening the same key must keep this one.
	bcRun(t, p, b, c, pwAutoStarted(pwAutoMovedStart, false))
	worker := pwAutoWorkerID(t, p, c, pwAutoMovedStart)
	bcBoth(t, p, b, c, data)
	bcRun(t, p, b, c, warm)
	bcRun(t, p, b, c, pwAutoCount(pwAutoMovedDump, 1))
	if err := errors.Join(c.Close(), pool.Close(), raw.Close()); err != nil {
		t.Fatal("close destination pools before reopening the DSN", err)
	}
	connector, err = driver.OpenConnector(key)
	if err != nil {
		t.Fatal(err)
	}
	pool, recorder = fixture.RecordedNativePool(t, connector)
	reopened, err := pool.Conn(p.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	b.DB, b.Recorder = pool, recorder
	bcRun(t, p, b, reopened, pwAutoAlreadyRunning(pwAutoMovedStart, worker))
	bcRun(t, p, b, reopened, pwAutoCount(pwAutoMovedDump, 1))
}

const pwAutoWorkerPrefix = "autoprewarm worker is already running under PID "

func pwAutoAlreadyRunning(query string, worker int64) fixture.Step {
	s := pwError(query, "55000", pwAutoWorkerPrefix+strconv.FormatInt(worker, 10))
	s.ErrorStage = "execute"
	return s
}

func pwAutoWorkerID(t *testing.T, p *fixture.Pair, c *sql.Conn, query string) int64 {
	t.Helper()
	rows, err := c.QueryContext(p.Ctx, query)
	if rows != nil {
		rows.Close()
		t.Fatal("duplicate worker start exposed a cursor")
	}
	fixture.State(t, err, "55000")
	got := fixture.ExtractDiagnostic(t, err)
	id, ok := strings.CutPrefix(got.Message, pwAutoWorkerPrefix)
	worker, parseErr := strconv.ParseInt(id, 10, 64)
	if !ok || parseErr != nil || worker <= 0 {
		t.Fatal("duplicate diagnostic lacks the positive worker identity", got)
	}
	fixture.AssertDiagnostic(t, err, pwAutoAlreadyRunning(query, worker).Diagnostic)
	return worker
}
