package reference_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"stuntgres/reference/fixture"
)

func TestReferenceDblinkNotifyCancellation(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		if s.b.PG {
			notifyPostgresCancellation(s)
			return
		}
		notifyNativeCancellation(s)
	})
}

func notifyNativeCancellation(s *connectionScenario) {
	const channel, peerChannel = "dbc_notify_cancel", "dbc_notify_cancel_peer"
	name := "cancel_listener"
	entered := make(chan *fixture.ExternalSQLWire, 1)
	var entries atomic.Uint64
	hostError := errors.New("fixture refused to read the live notification wire")
	s.provider.ConfigureFaults(func(f *fixture.ExternalSQLFaults) {
		f.BeforeDrain = func(ctx context.Context, wire *fixture.ExternalSQLWire) error {
			switch entries.Add(1) {
			case 1:
				entered <- wire
				<-ctx.Done()
				return ctx.Err()
			case 4:
				return hostError
			default:
				return nil
			}
		}
	})
	app, pid := s.open(&name)
	s.provider.ConfigureFaults(func(f *fixture.ExternalSQLFaults) { f.BeforeDrain = nil })
	s.remote(&name, pid, "LISTEN "+channel)
	wire := s.wire(pid)
	peer := notifyPeer(s)
	defer peer.db.Close()
	defer peer.c.Close()
	peerPID := notifyListen(peer, &name, peerChannel)
	localPID, peerLocalPID := notifyLocalPID(s), notifyLocalPID(peer)
	if localPID == peerLocalPID {
		s.t.Fatal("independent drain did not pin a second physical owner", localPID)
	}
	notifyQueue(s, &name, pid, channel, "survives cancellation")
	notifyQueue(peer, &name, peerPID, peerChannel, "independent while paused")
	query, closeQuery := notifyQuery(s, notifyNamed)
	defer closeQuery()
	before := wire.Activity()

	ctx, cancel := context.WithCancel(s.p.Ctx)
	cancel()
	if err := notifyQueryFailure(ctx, query, name); !errors.Is(err, context.Canceled) {
		s.t.Fatal("pre-cancel lost its context error", err)
	}
	deadline, expire := context.WithDeadline(s.p.Ctx, time.Time{})
	defer expire()
	if err := notifyQueryFailure(deadline, query, name); !errors.Is(err, context.DeadlineExceeded) {
		s.t.Fatal("expired deadline lost its context error", err)
	}
	if entries.Load() != 0 || wire.Activity() != before {
		s.t.Fatal("pre-admission cancellation entered the provider")
	}

	// Wait for admission to this exact real wire before canceling. Neither
	// the gate nor the cancellation path can dequeue its pending sentinel.
	bound, endWait := context.WithTimeout(s.p.Ctx, fixture.Liveness)
	defer endWait()
	active, cancelActive := context.WithCancel(bound)
	done := make(chan struct{})
	var interrupted error
	go func() {
		defer close(done)
		interrupted = notifyQueryFailure(active, query, name)
	}()
	defer func() {
		cancelActive()
		select {
		case <-done:
		case <-s.p.Ctx.Done():
			s.t.Error("canceled notification worker did not join", s.p.Ctx.Err())
		}
	}()
	select {
	case callbackWire := <-entered:
		if callbackWire != wire {
			s.t.Fatal("callback paused the wrong physical endpoint")
		}
	case <-done:
		s.t.Fatal("drain returned before entering the controlled wire", interrupted)
	case <-bound.Done():
		s.t.Fatal("drain did not enter the controlled wire", bound.Err())
	}
	notifyAwait(peer, notifyNamed, notifyBatch(peerChannel, peerPID, "independent while paused"), name)
	if active.Err() != nil {
		s.t.Fatal("independent owner did not complete before the gate was canceled", active.Err())
	}
	cancelActive()
	select {
	case <-done:
	case <-bound.Done():
		s.t.Fatal("admitted drain did not return after cancellation", bound.Err())
	}
	if !errors.Is(interrupted, context.Canceled) {
		s.t.Fatal("admitted drain lost context.Canceled", interrupted)
	}
	if entries.Load() != 1 || wire.Activity() != before || notifyLocalPID(s) != localPID || s.pid(app) != pid {
		s.t.Fatal("canceled pre-read callback performed I/O, replayed, or retired an owner")
	}

	// Drain the original batch once, then prove typed EOF on the same held
	// route before exercising a separate host error and queued batch.
	rows, err := query(s.p.Ctx, name)
	rows = notifyOpenRows(s, rows, err)
	notifyCheckSingle(s, rows, channel, pid, "survives cancellation")
	rows, err = query(s.p.Ctx, name)
	notifyCheckEmpty(s, notifyOpenRows(s, rows, err))
	if entries.Load() != 3 {
		s.t.Fatal("the queued sentinel was not drained once on the same callback")
	}
	notifyQueue(s, &name, pid, channel, "survives host failure")
	before = wire.Activity()
	if err := notifyQueryFailure(s.p.Ctx, query, name); !errors.Is(err, hostError) {
		s.t.Fatal("ordinary provider error lost identity", err)
	}
	if entries.Load() != 4 || wire.Activity() != before {
		s.t.Fatal("host failure did transport I/O or retried the drain")
	}
	notifyConsumeOne(s, &name, pid, channel, "survives host failure")
	if entries.Load() != 6 {
		s.t.Fatal("unexpected callback count for real delivery and repeated EOF", entries.Load())
	}
	s.disconnect(&name, pid)
	peer.disconnect(&name, peerPID)
}

func notifyPostgresCancellation(s *connectionScenario) {
	const channel = "dbc_notify_cancel_pg"
	name := "cancel_listener"
	pid := notifyListen(s, &name, channel)
	localPID := notifyLocalPID(s)
	notifyQueue(s, &name, pid, channel, "pending on original pin")
	// Block evaluation of the argument on a genuine PostgreSQL lock. A
	// pre-canceled context alone is not a pre-admission witness with lib/pq:
	// it can send the call before its separate CancelRequest reaches the server.
	notifyPostgresCancelBeforeAdmission(s, name, localPID)
	var after int32
	probeErr := s.c.QueryRowContext(s.p.Ctx, "SELECT pg_backend_pid()").Scan(&after)
	if probeErr == nil {
		if after != localPID {
			s.t.Fatal("driver silently changed the pinned PostgreSQL owner", localPID, after)
		}
		query, closeQuery := notifyQuery(s, notifyNamed)
		defer closeQuery()
		rows, err := query(s.p.Ctx, name)
		notifyCheckSingle(s, notifyOpenRows(s, rows, err), channel, pid, "pending on original pin")
		rows, err = query(s.p.Ctx, name)
		notifyCheckEmpty(s, notifyOpenRows(s, rows, err))
		s.disconnect(&name, pid)
		return
	}
	if !errors.Is(probeErr, sql.ErrConnDone) && !errors.Is(probeErr, driver.ErrBadConn) {
		s.t.Fatal("unexpected original-pin liveness error", probeErr)
	}
	s.t.Logf("PostgreSQL driver retired the pin after cancellation before dblink admission (%v); no old queue preservation claimed", probeErr)
	s.closed = true
	connectionGone(s.t, s.p.Ctx, pid)
	fresh := notifyPeer(s)
	defer fresh.db.Close()
	defer fresh.c.Close()
	fresh.notifyError(notifyMissing(notifyNamed, name, name))
	freshPID := notifyListen(fresh, &name, channel)
	notifyQueue(fresh, &name, freshPID, channel, "fresh pin only")
	notifyConsumeOne(fresh, &name, freshPID, channel, "fresh pin only")
	fresh.disconnect(&name, freshPID)
}

func notifyPostgresCancelBeforeAdmission(s *connectionScenario, name string, localPID int32) {
	s.t.Helper()
	const waitCall = `SELECT * FROM dbc_ext.dblink_get_notify($1::text ||
	(SELECT ''::text FROM pg_catalog.pg_advisory_xact_lock($2::bigint)))`
	blocker, err := s.p.CopyPostgres.Conn(s.p.Ctx)
	if err != nil {
		s.t.Fatal(err)
	}
	defer blocker.Close()
	tx, err := blocker.BeginTx(s.p.Ctx, nil)
	if err != nil {
		s.t.Fatal(err)
	}
	defer tx.Rollback()
	key := int64(connectionSequence.Add(1))
	if _, err := tx.ExecContext(s.p.Ctx, "SELECT pg_advisory_xact_lock($1::bigint)", key); err != nil {
		s.t.Fatal(err)
	}
	var blockerPID int32
	if err := tx.QueryRowContext(s.p.Ctx, "SELECT pg_backend_pid()").Scan(&blockerPID); err != nil {
		s.t.Fatal(err)
	}
	query, closeQuery := notifyQuery(s, waitCall)
	defer closeQuery()
	bound, endWait := context.WithTimeout(s.p.Ctx, fixture.Liveness)
	defer endWait()
	ctx, cancel := context.WithCancel(bound)
	done := make(chan struct{})
	var interrupted error
	go func() {
		defer close(done)
		interrupted = notifyQueryFailure(ctx, query, name, key)
	}()
	defer func() {
		cancel()
		// Releasing the blocker also unblocks a client on a failed witness.
		_ = tx.Rollback()
		select {
		case <-done:
		case <-s.p.Ctx.Done():
			s.t.Error("PostgreSQL cancellation worker did not join", s.p.Ctx.Err())
		}
	}()
	const blocked = `SELECT EXISTS(SELECT 1 FROM pg_locks WHERE pid=$1 AND locktype='advisory' AND NOT granted)
AND $2=ANY(pg_blocking_pids($1))`
	for {
		select {
		case <-done:
			s.t.Fatal("PostgreSQL returned before blocking ahead of dblink admission", interrupted)
		case <-bound.Done():
			s.t.Fatal("PostgreSQL never blocked on the argument lock", bound.Err())
		default:
		}
		var waiting bool
		if err := fixture.Admin.QueryRowContext(bound, blocked, localPID, blockerPID).Scan(&waiting); err != nil {
			s.t.Fatal(err)
		}
		if waiting {
			break
		}
		runtime.Gosched()
	}
	cancel()
	select {
	case <-done:
	case <-bound.Done():
		s.t.Fatal("PostgreSQL did not finish the canceled query", bound.Err())
	}
	if errors.Is(interrupted, context.Canceled) || errors.Is(interrupted, driver.ErrBadConn) || errors.Is(interrupted, sql.ErrConnDone) {
		return
	}
	fixture.State(s.t, interrupted, "57014")
	fixture.AssertDiagnostic(s.t, interrupted, &fixture.Diagnostic{
		Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "57014", Message: "canceling statement due to user request",
	})
}

func notifyCheckSingle(s *connectionScenario, rows *sql.Rows, channel string, pid int32, payload string) {
	s.t.Helper()
	defer rows.Close()
	notifyMetadata(s.t, s.b.PG, rows, notifyColumns)
	if !rows.Next() {
		s.t.Fatal("expected pending notification", rows.Err())
	}
	got := notifyReadRow(s, rows)
	if _, ok := fixture.CompareRows([][]any{got}, notifyBatch(channel, pid, payload), false); !ok {
		s.t.Fatal("wrong pending notification", got, channel, pid, payload)
	}
	if rows.Next() || rows.Err() != nil {
		s.t.Fatal("pending notification was not returned exactly once", rows.Err())
	}
	if err := rows.Close(); err != nil {
		s.t.Fatal(err)
	}
}

func notifyCheckEmpty(s *connectionScenario, rows *sql.Rows) {
	s.t.Helper()
	defer rows.Close()
	notifyMetadata(s.t, s.b.PG, rows, notifyColumns)
	if rows.Next() || rows.Err() != nil {
		s.t.Fatal("repeated endpoint drain is not typed EOF", rows.Err())
	}
	if err := rows.Close(); err != nil {
		s.t.Fatal(err)
	}
}

// Drive the actual execution even when the adapter returns a cursor before its
// source opens. The worker variant never calls testing.Fatal from a callback.
func notifyQueryFailure(ctx context.Context, query func(context.Context, ...any) (*sql.Rows, error), args ...any) error {
	rows, err := query(ctx, args...)
	if rows == nil {
		return err
	}
	defer rows.Close()
	if err != nil {
		return err
	}
	if rows.Next() {
		return errors.New("notification execution unexpectedly exposed a row")
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return rows.Close()
}

func (s *connectionScenario) notifyError(step fixture.Step) {
	s.t.Helper()
	query, closeQuery := notifyQuery(s, step.Query)
	defer closeQuery()
	notifyExecutionError(s, query, step)
}

func notifyExecutionError(s *connectionScenario, query func(context.Context, ...any) (*sql.Rows, error), step fixture.Step) {
	s.t.Helper()
	err := notifyQueryFailure(s.p.Ctx, query, step.Args...)
	fixture.State(s.t, err, step.State)
	fixture.CheckDiagnostic(s.t, err, step, "execute")
}
