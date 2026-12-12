package remote

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqlstate"
)

type dblinkAsyncProbe struct {
	execute func(context.Context, string) ([]catalog.ExternalSQLResult, error)
	cancel  func(context.Context) error
	close   func(context.Context) error
}

func (p *dblinkAsyncProbe) Execute(ctx context.Context, sql string) ([]catalog.ExternalSQLResult, error) {
	return p.execute(ctx, sql)
}
func (p *dblinkAsyncProbe) Cancel(ctx context.Context) error {
	if p.cancel != nil {
		return p.cancel(ctx)
	}
	return nil
}
func (p *dblinkAsyncProbe) Close(ctx context.Context) error {
	if p.close != nil {
		return p.close(ctx)
	}
	return nil
}
func (*dblinkAsyncProbe) Info() catalog.ExternalSQLConnectionInfo {
	return catalog.ExternalSQLConnectionInfo{}
}
func (*dblinkAsyncProbe) DrainNotifications(context.Context) ([]catalog.ExternalSQLNotification, error) {
	return nil, nil
}

func newAsyncTestLink(probe *dblinkAsyncProbe) (*Holder, *connection, DblinkQueryLink) {
	domain := new(ids.Domain)
	sess := &session.Session{SessionToken: domain.Session(1), State: session.Live}
	holder := NewHolder(sess)
	conn := &connection{
		holder:     holder,
		raw:        probe,
		dblink:     dblinkNamed,
		dblinkName: "async_unit",
	}
	holder.connections = map[*connection]struct{}{conn: {}}
	holder.dblinkNamed = map[string]*connection{"async_unit": conn}
	return holder, conn, DblinkQueryLink{connection: conn, generation: holder.dblinkGeneration}
}

func TestDblinkAsyncLifecycle(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	t.Run("state-transitions-overlap-and-local-cancel", func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		probe := &dblinkAsyncProbe{
			execute: func(_ context.Context, sql string) ([]catalog.ExternalSQLResult, error) {
				if sql == "BLOCK" {
					close(started)
					<-release
					return []catalog.ExternalSQLResult{
						{
							Tuple:      true,
							Columns:    []catalog.ExternalSQLColumn{{Name: "n", TypeOID: 23, TypeModifier: -1}},
							RowCount:   1,
							Cells:      []catalog.ExternalSQLCell{{Text: "42"}},
							CommandTag: "SELECT 1",
						},
						{CommandTag: "INSERT 0 1", RowsAffected: 1},
					}, nil
				}
				return []catalog.ExternalSQLResult{{CommandTag: "SELECT 0"}}, nil
			},
		}
		_, _, link := newAsyncTestLink(probe)

		// Idle checks.
		if busy, err := link.IsBusy(ctx); err != nil || busy {
			t.Fatalf("idle IsBusy=(%t,%v), want (false,nil)", busy, err)
		}
		if res, err := link.GetResult(ctx); err != nil || !res.Empty {
			t.Fatalf("idle GetResult=(%+v,%v), want empty", res, err)
		}
		if status, err := link.CancelAsync(ctx); err != nil || status != "OK" {
			t.Fatalf("idle CancelAsync=(%q,%v), want (OK,nil)", status, err)
		}

		// Launch async flight.
		sent, notice, err := link.SendAsync(ctx, "BLOCK", nil)
		if err != nil || !sent || notice != "" {
			t.Fatalf("SendAsync=(%t,%q,%v), want (true,'',nil)", sent, notice, err)
		}
		<-started
		if busy, err := link.IsBusy(ctx); err != nil || !busy {
			t.Fatalf("running IsBusy=(%t,%v), want (true,nil)", busy, err)
		}

		// Overlapping SendAsync and sync Execute reject immediately without disturbing flight.
		sent, notice, err = link.SendAsync(ctx, "SELECT 1", nil)
		if err != nil || sent || notice != "could not send query: another command is already in progress" {
			t.Fatalf("overlap SendAsync=(%t,%q,%v)", sent, notice, err)
		}
		_, _, syncErr := link.Execute(ctx, "SELECT 1", func() error { return nil })
		var se *sqlstate.Error
		const wantSyncOverlap = "could not send query: another command is already in progress\nanother command is already in progress"
		if !errors.As(syncErr, &se) || se.Code != "XX000" || se.Message != wantSyncOverlap {
			t.Fatalf("overlap sync Execute=%v, want XX000 %q", syncErr, wantSyncOverlap)
		}

		// Local GetResult ctx cancel aborts only the local wait, leaving remote flight intact.
		localCtx, localCancel := context.WithCancel(ctx)
		localCancel()
		if _, err := link.GetResult(localCtx); !errors.Is(err, context.Canceled) {
			t.Fatalf("local cancel GetResult=%v, want context.Canceled", err)
		}
		if busy, err := link.IsBusy(ctx); err != nil || !busy {
			t.Fatalf("after local cancel IsBusy=(%t,%v), want (true,nil)", busy, err)
		}

		// Release worker and drain both results + required final empty sentinel.
		close(release)
		res1, err := link.GetResult(ctx)
		if err != nil || res1.Empty || !res1.Result.Tuple || res1.Result.RowCount != 1 {
			t.Fatalf("result 1=(%+v,%v)", res1, err)
		}
		// Still undrained: overlap must still reject and append to conn errorMessage.
		sent, notice, err = link.SendAsync(ctx, "SELECT 1", nil)
		const wantUndrainedOverlap = "could not send query: another command is already in progress\nanother command is already in progress\nanother command is already in progress"
		if err != nil || sent || notice != wantUndrainedOverlap {
			t.Fatalf("undrained SendAsync=(%t,%q,%v)", sent, notice, err)
		}
		res2, err := link.GetResult(ctx)
		if err != nil || res2.Empty || res2.Result.Tuple || res2.Result.CommandTag != "INSERT 0 1" {
			t.Fatalf("result 2=(%+v,%v)", res2, err)
		}
		// Sentinel not yet drained: overlap must still reject and append to conn errorMessage.
		sent, notice, err = link.SendAsync(ctx, "SELECT 1", nil)
		const wantPreSentinelOverlap = "could not send query: another command is already in progress\nanother command is already in progress\nanother command is already in progress\nanother command is already in progress"
		if err != nil || sent || notice != wantPreSentinelOverlap {
			t.Fatalf("pre-sentinel SendAsync=(%t,%q,%v)", sent, notice, err)
		}
		res3, err := link.GetResult(ctx)
		if err != nil || !res3.Empty {
			t.Fatalf("sentinel=(%+v,%v), want empty", res3, err)
		}

		// Handle is now idle and reusable.
		sent, notice, err = link.SendAsync(ctx, "REUSE", nil)
		if err != nil || !sent || notice != "" {
			t.Fatalf("reuse SendAsync=(%t,%q,%v)", sent, notice, err)
		}
		if res, err := link.GetResult(ctx); err != nil || res.Result.CommandTag != "SELECT 0" {
			t.Fatalf("reuse result=(%+v,%v)", res, err)
		}
		if res, err := link.GetResult(ctx); err != nil || !res.Empty {
			t.Fatalf("reuse sentinel=(%+v,%v)", res, err)
		}
	})

	t.Run("interrupted-partial-tuple-drop-and-fatal-lost", func(t *testing.T) {
		var closeCount atomic.Int32
		probe := &dblinkAsyncProbe{
			execute: func(_ context.Context, sql string) ([]catalog.ExternalSQLResult, error) {
				if sql == "MID_ERROR" {
					return []catalog.ExternalSQLResult{
						{
							Tuple:    true,
							Columns:  []catalog.ExternalSQLColumn{{Name: "n", TypeOID: 23, TypeModifier: -1}},
							RowCount: 1,
							Cells:    []catalog.ExternalSQLCell{{Text: "7"}},
						},
					}, sqlstate.New("22012", "division by zero")
				}
				return nil, &sqlstate.Error{
					Severity:            "FATAL",
					SeverityUnlocalized: "FATAL",
					Code:                "57P01",
					Message:             "terminating connection due to administrator command",
				}
			},
			close: func(context.Context) error {
				closeCount.Add(1)
				return nil
			},
		}
		_, conn, link := newAsyncTestLink(probe)

		if sent, _, err := link.SendAsync(ctx, "MID_ERROR", nil); err != nil || !sent {
			t.Fatalf("SendAsync MID_ERROR=(%t,%v)", sent, err)
		}
		res, err := link.GetResult(ctx)
		if err != nil || res.Empty || res.Terminal == nil || res.Terminal.Code != "22012" {
			t.Fatalf("expected dropped partial tuple and direct 22012, got (%+v,%v)", res, err)
		}
		if res, err := link.GetResult(ctx); err != nil || !res.Empty {
			t.Fatalf("sentinel after 22012=(%+v,%v)", res, err)
		}

		// FATAL 57P01 delivers 57P01 first, then follow-up LostSession, then empty sentinel,
		// closes wire, and marks connection lost.
		if sent, _, err := link.SendAsync(ctx, "TERMINATE", nil); err != nil || !sent {
			t.Fatalf("SendAsync TERMINATE=(%t,%v)", sent, err)
		}
		// Before draining the lost flight, synchronous Execute must report the lost
		// connection ("no connection to the server"), not "another command is already in progress".
		conn.mu.Lock()
		wait := conn.async.done
		conn.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			t.Fatal("TERMINATE worker did not finish", ctx.Err())
		}
		_, _, lostSyncErr := link.Execute(ctx, "SELECT 1", func() error { return nil })
		var lostSE *sqlstate.Error
		if !errors.As(lostSyncErr, &lostSE) || lostSE.Code != "XX000" || lostSE.Message != "could not send query: no connection to the server" {
			t.Fatalf("sync Execute on undrained lost handle=%v, want XX000 no connection to the server", lostSyncErr)
		}
		res, err = link.GetResult(ctx)
		if err != nil || res.Empty || res.Terminal == nil || res.Terminal.Code != "57P01" {
			t.Fatalf("expected 57P01 terminal, got (%+v,%v)", res, err)
		}
		res, err = link.GetResult(ctx)
		if err != nil || res.Empty || res.LostSession == nil || res.LostSession.Code != "57P01" {
			t.Fatalf("expected follow-up LostSession, got (%+v,%v)", res, err)
		}
		if res, err := link.GetResult(ctx); err != nil || !res.Empty {
			t.Fatalf("sentinel after 57P01=(%+v,%v)", res, err)
		}
		if status, err := link.CancelAsync(ctx); err != nil || status != "connection not open" {
			t.Fatalf("lost CancelAsync=(%q,%v), want connection not open", status, err)
		}
		if sent, notice, err := link.SendAsync(ctx, "SELECT 1", nil); err != nil || sent || notice != "could not send query: no connection to the server" {
			t.Fatalf("lost SendAsync=(%t,%q,%v)", sent, notice, err)
		}
		if closeCount.Load() != 1 {
			t.Fatalf("wire closeCount=%d, want 1", closeCount.Load())
		}
	})

	t.Run("cancel-timeout-and-error", func(t *testing.T) {
		probe := &dblinkAsyncProbe{
			execute: func(context.Context, string) ([]catalog.ExternalSQLResult, error) { return nil, nil },
			cancel: func(context.Context) error {
				return context.DeadlineExceeded
			},
		}
		_, _, link := newAsyncTestLink(probe)
		if status, err := link.CancelAsync(ctx); err != nil || status != "cancel request timed out" {
			t.Fatalf("timeout CancelAsync=(%q,%v)", status, err)
		}
		probe.cancel = func(context.Context) error { return errors.New("backend unreachable\n") }
		if status, err := link.CancelAsync(ctx); err != nil || status != "backend unreachable" {
			t.Fatalf("error CancelAsync=(%q,%v)", status, err)
		}
	})

	t.Run("close-joins-worker-before-raw-close", func(t *testing.T) {
		started := make(chan struct{})
		var workerExited atomic.Bool
		var closedAfterExit atomic.Bool
		probe := &dblinkAsyncProbe{
			execute: func(wire context.Context, _ string) ([]catalog.ExternalSQLResult, error) {
				close(started)
				<-wire.Done()
				workerExited.Store(true)
				return nil, wire.Err()
			},
			close: func(context.Context) error {
				closedAfterExit.Store(workerExited.Load())
				return nil
			},
		}
		_, conn, link := newAsyncTestLink(probe)

		if sent, _, err := link.SendAsync(ctx, "BLOCK", nil); err != nil || !sent {
			t.Fatalf("SendAsync=(%t,%v)", sent, err)
		}
		<-started
		if err := conn.Close(ctx); err != nil {
			t.Fatalf("Close=%v", err)
		}
		if !workerExited.Load() || !closedAfterExit.Load() {
			t.Fatalf("raw.Close ran before async worker exited: exited=%t closedAfterExit=%t", workerExited.Load(), closedAfterExit.Load())
		}
	})
}
