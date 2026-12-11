package reference_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceDblinkExecControls(t *testing.T) {
	t.Run("persistent", func(t *testing.T) { connectionCase(t, false, execControlPersistent) })
	t.Run("live", func(t *testing.T) { connectionCase(t, true, execControlLive) })
}

func execControlPersistent(s *connectionScenario) {
	const original = "SELECT dbc_ext.dblink_exec($1::text,false) AS value"
	const current = "SELECT dbc_moved.saved_exec($1::text,false) AS value"
	const saved = "SELECT value FROM dbc_ext.dbe_saved"
	for _, q := range []string{
		"CREATE ROLE dbc_owner", "CREATE ROLE dbc_reader", "CREATE SCHEMA dbc_moved",
		"GRANT USAGE ON SCHEMA dbc_moved TO dbc_reader",
		"CREATE TABLE dbc_marker(v integer, command text)",
	} {
		s.exec(q)
	}
	fixture.RunStep(s.t, s.p.Ctx, s.c, s.b.Recorder, fixture.Exec("INSERT INTO dbc_marker VALUES(73,NULL)", 1))
	s.exec("CREATE VIEW dbc_ext.dbe_saved AS SELECT dbc_ext.dblink_exec(command,false) AS value FROM dbc_marker")
	identity := func(signature string) [2]int64 {
		s.t.Helper()
		var ids [2]int64
		const q = `SELECT p.oid::bigint,e.oid::bigint FROM pg_proc p JOIN pg_depend d ON d.objid=p.oid
			JOIN pg_extension e ON e.oid=d.refobjid WHERE p.oid=$1::regprocedure
			AND d.classid=1255 AND d.refclassid=3079 AND d.deptype='e' AND e.extname='dblink'`
		if err := s.c.QueryRowContext(s.p.Ctx, q, signature).Scan(&ids[0], &ids[1]); err != nil || ids[0] <= 0 || ids[1] <= 0 {
			s.t.Fatal("installed routine and extension identity", ids, err)
		}
		return ids
	}
	before := identity("dbc_ext.dblink_exec(text,boolean)")
	prior := identity("dbc_ext.dblink_get_connections()")
	var held []*sql.Stmt
	defer func() {
		for _, stmt := range held {
			stmt.Close()
		}
	}()
	hold := func(query string) func(fixture.Step) {
		if !s.prepared {
			return s.run
		}
		stmt, err := s.c.PrepareContext(s.p.Ctx, query)
		if err != nil {
			s.t.Fatal("prepare held dblink_exec witness", err)
		}
		held = append(held, stmt)
		x := fixture.HeldStatement{Executor: s.c, Statement: stmt, SQL: query}
		return func(step fixture.Step) { fixture.RunStep(s.t, s.p.Ctx, x, s.b.Recorder, step) }
	}
	heldOriginal := hold(original)
	heldSaved := hold(saved)
	heldOriginal(connectionText(original, nil, nil))
	for _, q := range []string{
		"ALTER FUNCTION dbc_ext.dblink_exec(text,boolean) RENAME TO saved_exec",
		"ALTER FUNCTION dbc_ext.saved_exec(text,boolean) SET SCHEMA dbc_moved",
		"CREATE FUNCTION dbc_ext.dblink_exec(text,boolean) RETURNS text LANGUAGE SQL AS 'SELECT ''ordinary shadow''::text'",
		"ALTER FUNCTION dbc_moved.saved_exec(text,boolean) OWNER TO dbc_owner",
		"REVOKE EXECUTE ON FUNCTION dbc_moved.saved_exec(text,boolean) FROM PUBLIC",
		"GRANT EXECUTE ON FUNCTION dbc_moved.saved_exec(text,boolean) TO dbc_reader",
		"ALTER FUNCTION dbc_moved.saved_exec(text,boolean) SET application_name='dbe_saved_config'",
	} {
		s.exec(q)
	}
	if got := identity("dbc_moved.saved_exec(text,boolean)"); got != before {
		s.t.Fatal("rename or move substituted the routine", got, before)
	}
	if got := identity("dbc_ext.dblink_get_connections()"); got != prior {
		s.t.Fatal("rename or move substituted an existing member", got, prior)
	}
	heldOriginal(connectionText(original, "ordinary shadow", nil))
	heldCurrent := hold(current)
	currentMissing := connectionError(current, "08003", "connection not available", "unused")
	heldCurrent(currentMissing)

	check := func(x *connectionScenario, savedCall func(fixture.Step)) {
		x.run(fixture.Select("SELECT v FROM dbc_marker", []string{"v"}, []string{"INT4"}, [][]any{{int64(73)}}))
		savedCall(fixture.Select(saved, []string{"value"}, []string{"TEXT"}, [][]any{{nil}}))
		x.run(connectionText(original, "ordinary shadow", nil))
		x.run(currentMissing)
		x.run(fixture.Select(`SELECT r.rolname::text AS owner,p.proconfig[1] AS setting,p.prosrc AS symbol,
				has_function_privilege('dbc_reader',p.oid,'EXECUTE') AS reader,p.prosecdef AS definer
			FROM pg_proc p JOIN pg_roles r ON r.oid=p.proowner
			WHERE p.oid='dbc_moved.saved_exec(text,boolean)'::regprocedure`,
			[]string{"owner", "setting", "symbol", "reader", "definer"}, []string{"TEXT", "TEXT", "TEXT", "BOOL", "BOOL"},
			[][]any{{"dbc_owner", "application_name=dbe_saved_config", "dblink_exec", true, false}}))
		x.run(fixture.Select(`SELECT count(*) AS n FROM pg_proc p CROSS JOIN LATERAL aclexplode(p.proacl) a
			WHERE p.oid='dbc_moved.saved_exec(text,boolean)'::regprocedure AND a.grantee=0`, []string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))
		x.run(fixture.Select(`SELECT count(*) AS n FROM pg_depend d JOIN pg_rewrite rw ON rw.oid=d.objid
			WHERE d.classid=2618 AND d.refclassid=1255 AND rw.ev_class='dbc_ext.dbe_saved'::regclass
			AND d.refobjid='dbc_moved.saved_exec(text,boolean)'::regprocedure`, []string{"n"}, []string{"INT8"}, [][]any{{int64(1)}}))
		// On the source and both replays, exercise the stored binding with a
		// nonnull Var so STRICT folding cannot hide an ordinary shadow.
		fixture.RunStep(x.t, x.p.Ctx, x.c, x.b.Recorder, fixture.Exec("UPDATE dbc_marker SET command='unused'", 1))
		savedCall(connectionError(saved, "08003", "connection not available"))
		fixture.RunStep(x.t, x.p.Ctx, x.c, x.b.Recorder, fixture.Exec("UPDATE dbc_marker SET command=NULL", 1))
		if x.provider.OpenCalls() != 0 {
			x.t.Fatal("persistent definition, NULL or catalog inspection opened a transport")
		}
	}
	check(s, heldSaved)
	if s.b.PG {
		return
	}

	// Native catalog controls replay definitions, not connections. Keep the
	// original source statements held across publication as an additional path.
	dump := fixture.ExtensionDump(s.t, s.p.Ctx, s.p.Native)
	if err := stuntgres.Reset(s.p.Ctx, s.p.Native); err != nil {
		s.t.Fatal(err)
	}
	if err := stuntgres.Restore(s.p.Ctx, s.p.Native, strings.NewReader(dump)); err != nil {
		s.t.Fatal(err)
	}
	check(s, heldSaved)
	heldCurrent(currentMissing)
	raw, target, recorder, provider := connectionDestination(s.t, s.p, fixture.ExternalSQLFixtureVersion, true)
	destination := *s
	destination.c, destination.b.Recorder, destination.provider = target, recorder, provider
	destination.exec("CREATE ROLE dbc_owner")
	destination.exec("CREATE ROLE dbc_reader")
	if err := stuntgres.Restore(s.p.Ctx, raw, strings.NewReader(dump)); err != nil {
		s.t.Fatal(err)
	}
	check(&destination, destination.run)
}

func execControlLive(s *connectionScenario) {
	const named = "dbe_control_named"
	namedApp, namedPID := s.open(new(named))
	defaultApp, defaultPID := s.open(nil)
	execControlEndpointCleanup(s, "DROP TABLE IF EXISTS public.dbe_control_effect")
	execControlCommand(s, nil, "CREATE TABLE public.dbe_control_effect(id integer PRIMARY KEY, pid integer)", "CREATE TABLE")
	execControlCommand(s, nil, "INSERT INTO public.dbe_control_effect VALUES(1,pg_backend_pid())", "INSERT 0 1")
	execControlCommand(s, new(named), "BEGIN", "BEGIN")
	execControlCommand(s, new(named), "INSERT INTO public.dbe_control_effect VALUES(2,pg_backend_pid())", "INSERT 0 1")
	assertRows := func(n, last int, pid int32) {
		s.t.Helper()
		var count, highest int
		var actualPID int32
		if err := fixture.Admin.QueryRowContext(s.p.Ctx, `SELECT count(*),max(id),
			max(CASE WHEN id=$1 THEN pid ELSE NULL END) FROM public.dbe_control_effect`, last).Scan(&count, &highest, &actualPID); err != nil || count != n || highest != last || actualPID != pid {
			s.t.Fatal("committed endpoint rows", count, highest, actualPID, err)
		}
	}
	assertRows(1, 1, defaultPID)
	if s.b.PG {
		s.disconnect(new(named), namedPID)
		s.disconnect(nil, defaultPID)
		assertRows(1, 1, defaultPID)
		return
	}

	// Dump and unsuccessful controls leave both actual source transports and
	// their transaction state alone. Successful controls must join their close.
	before := s.activity()
	dump := fixture.ExtensionDump(s.t, s.p.Ctx, s.p.Native)
	s.unchangedActivity(before)
	if strings.Contains(dump, namedApp) || strings.Contains(dump, defaultApp) {
		s.t.Fatal("Dump serialized a live connection")
	}
	if err := stuntgres.Restore(s.p.Ctx, s.p.Native, strings.NewReader(dump+"\nINVALID SQL;")); err == nil {
		s.t.Fatal("malformed Restore succeeded")
	}
	ctx, cancel := context.WithCancel(s.p.Ctx)
	err := stuntgres.Restore(ctx, s.p.Native, &fixture.CatalogControlCancelReader{Cancel: cancel})
	cancel()
	if !errors.Is(err, context.Canceled) {
		s.t.Fatal("canceled Restore", err)
	}
	s.unchangedActivity(before)
	if s.pid(namedApp) != namedPID || s.pid(defaultApp) != defaultPID {
		s.t.Fatal("Dump or failed Restore replaced a live source PID")
	}
	var state string
	if err := fixture.Admin.QueryRowContext(s.p.Ctx, "SELECT state FROM pg_stat_activity WHERE pid=$1", namedPID).Scan(&state); err != nil || state != "idle in transaction" {
		s.t.Fatal("Dump or failed Restore ended the remote transaction", state, err)
	}
	s.list(named)
	execControlCommand(s, nil, "INSERT INTO public.dbe_control_effect VALUES(3,pg_backend_pid())", "INSERT 0 1")
	assertRows(2, 3, defaultPID)
	opens := s.provider.OpenCalls()
	if err := stuntgres.Restore(s.p.Ctx, s.p.Native, strings.NewReader(dump)); err != nil {
		s.t.Fatal(err)
	}
	s.assertClosed(namedPID)
	s.assertClosed(defaultPID)
	s.list()
	s.run(connectionError("SELECT dbc_ext.dblink_exec('unused') AS value", "08003", "connection not available"))
	assertRows(2, 3, defaultPID)
	if s.provider.OpenCalls() != opens {
		s.t.Fatal("successful Restore reopened endpoint connections")
	}

	_, resetNamed := s.open(new(named))
	_, resetDefault := s.open(nil)
	execControlCommand(s, new(named), "BEGIN", "BEGIN")
	execControlCommand(s, new(named), "INSERT INTO public.dbe_control_effect VALUES(4,pg_backend_pid())", "INSERT 0 1")
	if err := stuntgres.Reset(s.p.Ctx, s.p.Native); err != nil {
		s.t.Fatal(err)
	}
	s.assertClosed(resetNamed)
	s.assertClosed(resetDefault)
	assertRows(2, 3, defaultPID)

	raw, target, recorder, provider := connectionDestination(s.t, s.p, fixture.ExternalSQLFixtureVersion, true)
	if err := stuntgres.Restore(s.p.Ctx, raw, strings.NewReader(dump)); err != nil {
		s.t.Fatal(err)
	}
	destination := *s
	destination.c, destination.b.Recorder, destination.provider = target, recorder, provider
	destination.list()
	destination.run(connectionError("SELECT dbc_ext.dblink_exec('unused') AS value", "08003", "connection not available"))
	if provider.OpenCalls() != 0 {
		s.t.Fatal("fresh destination replay opened a transport")
	}
	_, targetPID := destination.open(new(named))
	execControlCommand(&destination, new(named), "INSERT INTO public.dbe_control_effect VALUES(5,pg_backend_pid())", "INSERT 0 1")
	assertRows(3, 5, targetPID)
	destination.disconnect(new(named), targetPID)
}

func execControlCommand(s *connectionScenario, name *string, command, tag string) {
	s.t.Helper()
	if name == nil {
		s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text) AS value", tag, command))
	} else {
		s.run(connectionText("SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", tag, *name, command))
	}
}

func execControlEndpointCleanup(s *connectionScenario, q string) {
	s.t.Helper()
	s.t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), fixture.Liveness)
		defer cancel()
		if _, err := fixture.Admin.ExecContext(ctx, q); err != nil {
			s.t.Error("endpoint cleanup", err)
		}
	})
}

func TestReferenceDblinkExecCleanup(t *testing.T) {
	t.Run("one-shot", func(t *testing.T) { connectionCase(t, true, execCleanupOneShot) })
	t.Run("native-controls", func(t *testing.T) {
		connectionCase(t, true, func(s *connectionScenario) {
			if s.b.PG {
				// Restore and provider hooks are native host controls, not SQL.
				return
			}
			execCleanupRaces(s)
		})
	})
}

func TestReferenceDblinkExecOneShotCancel(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		if s.b.PG {
			s.t.Skip("Restore and provider cancellation are native host controls")
		}
		execCleanupActiveOneShot(s)
	})
}

func execCleanupActiveOneShot(s *connectionScenario) {
	s.t.Helper()
	const relation = "public.dbe_oneshot_cancel"
	const insert = "INSERT INTO " + relation + " VALUES(1)"
	execControlEndpointCleanup(s, "DROP TABLE IF EXISTS "+relation)
	_, setup := s.open(nil)
	execControlCommand(s, nil, "CREATE TABLE "+relation+"(id integer PRIMARY KEY)", "CREATE TABLE")
	s.disconnect(nil, setup)
	dump := fixture.ExtensionDump(s.t, s.p.Ctx, s.p.Native)

	blocker, err := fixture.Admin.Conn(s.p.Ctx)
	if err != nil {
		s.t.Fatal(err)
	}
	defer blocker.Close()
	holderPID := fixture.LockPID(s.t, s.p.Ctx, blocker)
	tx, err := blocker.BeginTx(s.p.Ctx, nil)
	if err != nil {
		s.t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(s.p.Ctx, "LOCK TABLE "+relation+" IN ACCESS EXCLUSIVE MODE"); err != nil {
		s.t.Fatal(err)
	}

	started := make(chan *fixture.ExternalSQLWire, 1)
	s.provider.ConfigureFaults(func(f *fixture.ExternalSQLFaults) {
		f.IgnoreExecuteCancellation = func(wire *fixture.ExternalSQLWire, command string) bool {
			if command != insert {
				return false
			}
			started <- wire
			return true
		}
	})
	defer s.provider.ConfigureFaults(func(f *fixture.ExternalSQLFaults) { f.IgnoreExecuteCancellation = nil })
	app := fmt.Sprintf("dbe_cancel_%d", connectionSequence.Add(1))
	query := execCleanupQuery(s, "SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", s.conninfo(app, false), insert)
	queryDone, joinQuery := execCleanupStart(s, query)
	var joinRestore func() error
	defer func() {
		_ = tx.Rollback()
		_ = joinQuery()
		if joinRestore != nil {
			_ = joinRestore()
		}
	}()
	var wire *fixture.ExternalSQLWire
	select {
	case wire = <-started:
	case <-queryDone:
		s.t.Fatal("one-shot ended before provider Execute", joinQuery())
	case <-s.p.Ctx.Done():
		s.t.Fatal(s.p.Ctx.Err())
	}
	pid := wire.Info().BackendPID
	if got := s.pid(app); got != pid {
		s.t.Fatal("one-shot endpoint PID", got, "want", pid)
	}
	// The hook proves which Execute ignores context cancellation; the lock
	// queue proves this same command reached the real endpoint before Restore.
	fixture.LockWaitBehind(s.t, s.p.Ctx, int(pid), holderPID, fixture.LockOID(s.t, s.p.Ctx, relation), "RowExclusiveLock")
	restoreDone, joinRestore := execCleanupStart(s, func(ctx context.Context) error {
		return execCleanupRestore(ctx, s.p.Native, dump, wire)
	})
	const guard = 3 * time.Second
	select {
	case <-restoreDone:
		if err := joinRestore(); err != nil {
			s.t.Fatal(err)
		}
	case <-time.After(guard):
		// Recovery is independent of the adapter's Cancel and only runs on
		// failure. Keep the lock held while the backend processes the cancel.
		s.t.Error("Restore did not cancel the active one-shot command")
		ctx, cancel := context.WithTimeout(context.Background(), guard)
		defer cancel()
		var signaled bool
		if err := fixture.Admin.QueryRowContext(ctx, "SELECT pg_cancel_backend($1)", pid).Scan(&signaled); err != nil || !signaled {
			s.t.Error("independent one-shot cancellation failed", pid, signaled, err)
		} else {
			select {
			case <-queryDone:
			case <-ctx.Done():
				s.t.Error("one-shot did not exit after independent cancellation", ctx.Err())
			}
		}
		return
	}
	if got := wire.Activity().Cancellations; got != 1 {
		s.t.Fatal("one-shot transport Cancel count", got, "want 1")
	}
	if err := joinQuery(); err == nil || errors.Is(err, context.DeadlineExceeded) {
		s.t.Fatal("active one-shot did not fail on detachment", err)
	}
	s.assertClosed(pid)
	if err := tx.Rollback(); err != nil {
		s.t.Fatal(err)
	}
	var count int
	if err := fixture.Admin.QueryRowContext(s.p.Ctx, "SELECT count(*) FROM "+relation).Scan(&count); err != nil || count != 0 {
		s.t.Fatal("detached one-shot wrote after cancellation", count, err)
	}
	s.list()
}

func execCleanupOneShot(s *connectionScenario) {
	execControlEndpointCleanup(s, "DROP TABLE IF EXISTS public.dbe_cleanup_effect; DROP SEQUENCE IF EXISTS public.dbe_cleanup_pid")
	_, setup := s.open(nil)
	execControlCommand(s, nil, "CREATE SEQUENCE public.dbe_cleanup_pid", "CREATE SEQUENCE")
	execControlCommand(s, nil, "CREATE TABLE public.dbe_cleanup_effect(id integer PRIMARY KEY)", "CREATE TABLE")
	s.disconnect(nil, setup)
	const q = "SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value"
	// setval survives even a remote transaction failure, so an independent
	// observer can identify the exact retiring backend on every exit path.
	const savePID = "SELECT setval('public.dbe_cleanup_pid',pg_backend_pid()); "
	var previousPID int32
	for _, test := range []struct{ command, tag, code, message string }{
		{savePID + "INSERT INTO public.dbe_cleanup_effect VALUES(1)", "INSERT 0 1", "", ""},
		{savePID + "SELECT 1/0", "", "22012", "division by zero"},
		{savePID + "SELECT 1", "", "2F003", "statement returning results not allowed"},
		{"BEGIN; " + savePID + "INSERT INTO public.dbe_cleanup_effect VALUES(2)", "INSERT 0 1", "", ""},
		{savePID + "INSERT INTO public.dbe_cleanup_effect VALUES(2)", "INSERT 0 1", "", ""},
	} {
		app := fmt.Sprintf("dbe_oneshot_%d", connectionSequence.Add(1))
		conninfo := s.conninfo(app, false)
		notices := len(*s.notices)
		if test.code == "" {
			s.run(connectionText(q, test.tag, conninfo, test.command))
		} else {
			step := connectionError(q, test.code, test.message, conninfo, test.command)
			if test.code == "22012" {
				step.Diagnostic.Context = "while executing command on unnamed dblink connection"
			}
			s.run(step)
		}
		if len(*s.notices) != notices {
			s.t.Fatal("unexpected notice from one-shot command")
		}
		var pid int32
		if err := fixture.Admin.QueryRowContext(s.p.Ctx, "SELECT last_value FROM public.dbe_cleanup_pid").Scan(&pid); err != nil || pid <= 1 || pid == previousPID {
			s.t.Fatal("new one-shot backend did not execute its PID witness", pid, previousPID, err)
		}
		previousPID = pid
		if s.b.PG {
			connectionGone(s.t, s.p.Ctx, pid)
		} else {
			s.assertClosed(pid)
		}
		var count int
		if err := fixture.Admin.QueryRowContext(s.p.Ctx, "SELECT count(*) FROM pg_stat_activity WHERE application_name=$1", app).Scan(&count); err != nil || count != 0 {
			s.t.Fatal("one-shot application retained a transport", count, err)
		}
		s.list()
		if strings.HasPrefix(test.command, "BEGIN;") {
			if err := fixture.Admin.QueryRowContext(s.p.Ctx, "SELECT count(*) FROM public.dbe_cleanup_effect WHERE id=2").Scan(&count); err != nil || count != 0 {
				s.t.Fatal("one-shot disconnection did not roll back uncommitted insert", count, err)
			}
		}
	}
	var count int
	if err := fixture.Admin.QueryRowContext(s.p.Ctx, "SELECT count(*) FROM public.dbe_cleanup_effect").Scan(&count); err != nil || count != 2 {
		s.t.Fatal("separate one-shot transactions did not commit independently", count, err)
	}
	s.run(connectionError("SELECT dbc_ext.dblink_exec('unused') AS value", "08003", "connection not available"))
}

func execCleanupRaces(s *connectionScenario) {
	const named = "dbe_race"
	const call = "SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value"
	const insert = "INSERT INTO public.dbe_race_effect VALUES(1)"
	execControlEndpointCleanup(s, "DROP TABLE IF EXISTS public.dbe_race_effect")
	_, setup := s.open(nil)
	execControlCommand(s, nil, "CREATE TABLE public.dbe_race_effect(id integer PRIMARY KEY)", "CREATE TABLE")
	s.disconnect(nil, setup)
	dump := fixture.ExtensionDump(s.t, s.p.Ctx, s.p.Native)
	restore := func(ctx context.Context) error { return stuntgres.Restore(ctx, s.p.Native, strings.NewReader(dump)) }

	// Hold the genuinely opened transport before Open returns it. Cancellation
	// alone is insufficient: Restore must wait to retire the late-returned wire.
	opened, release := make(chan int32, 1), make(chan struct{})
	canceled := make(chan error, 1)
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	s.provider.ConfigureFaults(func(f *fixture.ExternalSQLFaults) {
		f.AfterOpen = func(ctx context.Context, wire *fixture.ExternalSQLWire) error {
			opened <- wire.Info().BackendPID
			select {
			case <-ctx.Done():
				canceled <- ctx.Err()
				<-release
			case <-release:
			}
			return nil
		}
	})
	defer s.provider.ConfigureFaults(func(f *fixture.ExternalSQLFaults) { f.AfterOpen = nil })
	app := fmt.Sprintf("dbe_late_%d", connectionSequence.Add(1))
	query := execCleanupQuery(s, call, s.conninfo(app, false), insert)
	queryDone, joinQuery := execCleanupStart(s, query)
	defer joinQuery()
	defer unblock()
	var pendingPID int32
	select {
	case pendingPID = <-opened:
	case <-queryDone:
		s.t.Fatal("one-shot completed before genuine Open", joinQuery())
	case <-s.p.Ctx.Done():
		s.t.Fatal(s.p.Ctx.Err())
	}
	if s.pid(app) != pendingPID {
		s.t.Fatal("unexpected backend during pending one-shot")
	}
	ctx, cancel := context.WithCancel(s.p.Ctx)
	err := stuntgres.Restore(ctx, s.p.Native, &fixture.CatalogControlCancelReader{Cancel: cancel})
	cancel()
	if !errors.Is(err, context.Canceled) {
		s.t.Fatal("canceled prepublication Restore", err)
	}
	select {
	case <-canceled:
		s.t.Fatal("failed Restore canceled pending one-shot")
	default:
	}
	restoreDone, joinRestore := execCleanupStart(s, restore)
	defer func() { unblock(); joinRestore() }()
	select {
	case err := <-canceled:
		if !errors.Is(err, context.Canceled) {
			s.t.Fatal("pending Open was not canceled by Restore", err)
		}
	case <-restoreDone:
		s.t.Fatal("Restore did not cancel pending Open", joinRestore())
	case <-s.p.Ctx.Done():
		s.t.Fatal(s.p.Ctx.Err())
	}
	select {
	case <-restoreDone:
		s.t.Fatal("Restore returned before late transport cleanup", joinRestore())
	default:
	}
	// Control can publish, but cannot keep its catalog locks while waiting
	// for the host's Open to return.
	probe, stopProbe := context.WithTimeout(s.p.Ctx, fixture.Liveness)
	defer stopProbe()
	var installed int
	if err := s.b.DB.QueryRowContext(probe, "SELECT count(*) FROM pg_extension WHERE extname='dblink'").Scan(&installed); err != nil || installed != 1 {
		s.t.Fatal("catalog read while Restore awaited transport cleanup", installed, err)
	}
	unblock()
	if err := joinRestore(); err != nil {
		s.t.Fatal(err)
	}
	if got := s.wire(pendingPID).Activity().Executions; got != 1 {
		s.t.Fatal("late Open executed the caller command after detachment", got)
	}
	s.assertClosed(pendingPID)
	if err := joinQuery(); err == nil {
		s.t.Fatal("detached one-shot returned stale success")
	}
	s.list()
	s.provider.ConfigureFaults(func(f *fixture.ExternalSQLFaults) { f.AfterOpen = nil })

	// This time an already-established handle is executing, not opening.
	// The endpoint's lock queue proves the INSERT reached the real backend.
	_, activePID := s.open(new(named))
	blocker, err := fixture.Admin.Conn(s.p.Ctx)
	if err != nil {
		s.t.Fatal(err)
	}
	defer blocker.Close()
	holderPID := fixture.LockPID(s.t, s.p.Ctx, blocker)
	tx, err := blocker.BeginTx(s.p.Ctx, nil)
	if err != nil {
		s.t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(s.p.Ctx, "LOCK TABLE public.dbe_race_effect IN ACCESS EXCLUSIVE MODE"); err != nil {
		s.t.Fatal(err)
	}
	active := execCleanupQuery(s, call, named, insert)
	_, joinActive := execCleanupStart(s, active)
	defer func() { tx.Rollback(); joinActive() }()
	fixture.LockWaitBehind(s.t, s.p.Ctx, int(activePID), holderPID, fixture.LockOID(s.t, s.p.Ctx, "public.dbe_race_effect"), "RowExclusiveLock")
	activeWire := s.wire(activePID)
	_, joinActiveRestore := execCleanupStart(s, func(ctx context.Context) error {
		return execCleanupRestore(ctx, s.p.Native, dump, activeWire)
	})
	defer func() { tx.Rollback(); joinActiveRestore() }()
	if err := joinActiveRestore(); err != nil {
		s.t.Fatal(err)
	}
	s.assertClosed(activePID)
	if err := joinActive(); err == nil || errors.Is(err, context.DeadlineExceeded) {
		s.t.Fatal("active command did not fail on detachment", err)
	}
	if err := tx.Rollback(); err != nil {
		s.t.Fatal(err)
	}
	var count int
	if err := fixture.Admin.QueryRowContext(s.p.Ctx, "SELECT count(*) FROM public.dbe_race_effect").Scan(&count); err != nil || count != 0 {
		s.t.Fatal("detached command wrote after cancellation", count, err)
	}
	s.list()

	// An ordinary Open error remains primary and is not notice-converted even
	// when a Close of the genuinely returned wire also reports failure.
	primary, closeErr := errors.New("late provider failure"), errors.New("transport cleanup failure")
	s.provider.ConfigureFaults(func(f *fixture.ExternalSQLFaults) {
		f.AfterOpen = func(context.Context, *fixture.ExternalSQLWire) error { return primary }
		f.CloseError = closeErr
	})
	defer s.provider.ConfigureFaults(func(f *fixture.ExternalSQLFaults) { *f = fixture.ExternalSQLFaults{} })
	before, notices := len(s.provider.Snapshot()), len(*s.notices)
	failed := execCleanupQuery(s, "SELECT dbc_ext.dblink_exec($1::text,$2::text,false) AS value", s.conninfo("dbe_failed_open", false), insert)
	err = failed(s.p.Ctx)
	var sqlState interface{ SQLState() string }
	if !errors.Is(err, primary) || errors.Is(err, closeErr) || errors.As(err, &sqlState) || len(*s.notices) != notices {
		s.t.Fatal("one-shot primary error precedence", err)
	}
	wires := s.provider.Snapshot()
	if len(wires) != before+1 {
		s.t.Fatal("failed Open did not return exactly one genuine wire", len(wires)-before)
	}
	s.assertClosed(wires[before].Info().BackendPID)
	s.list()
}

func execCleanupRestore(ctx context.Context, db *sql.DB, dump string, wire *fixture.ExternalSQLWire) error {
	if err := stuntgres.Restore(ctx, db, strings.NewReader(dump)); err != nil {
		return err
	}
	select {
	case <-wire.CleanupDone():
		return nil
	default:
		return fmt.Errorf("Restore returned before pgconn CleanupDone for endpoint PID %d", wire.Info().BackendPID)
	}
}

func execCleanupQuery(s *connectionScenario, q string, args ...any) func(context.Context) error {
	s.t.Helper()
	return func(ctx context.Context) error {
		var tag string
		if !s.prepared {
			return s.c.QueryRowContext(ctx, q, args...).Scan(&tag)
		}
		stmt, err := s.c.PrepareContext(ctx, q)
		if err != nil {
			return err
		}
		defer stmt.Close()
		return stmt.QueryRowContext(ctx, args...).Scan(&tag)
	}
}

func execCleanupStart(s *connectionScenario, operation func(context.Context) error) (<-chan struct{}, func() error) {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(s.p.Ctx, fixture.Liveness)
	done := make(chan struct{})
	var err error
	go func() {
		defer close(done)
		defer cancel()
		err = operation(ctx)
	}()
	return done, func() error {
		s.t.Helper()
		select {
		case <-done:
			return err
		case <-s.p.Ctx.Done():
			s.t.Fatal("dblink_exec worker did not join", s.p.Ctx.Err())
			return s.p.Ctx.Err()
		}
	}
}
