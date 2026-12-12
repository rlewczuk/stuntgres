package remote

import (
	"context"
	"errors"
	"testing"
	"time"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqlstate"
)

type cursorStatusProbe struct {
	dblinkAsyncProbe
	status func() (byte, bool)
}

func (p *cursorStatusProbe) TransactionStatus() (byte, bool) {
	return p.status()
}

func newCursorTestLink(raw catalog.ExternalSQLConnection) (*Holder, *connection, DblinkQueryLink) {
	domain := new(ids.Domain)
	sess := &session.Session{SessionToken: domain.Session(1), State: session.Live}
	holder := NewHolder(sess)
	conn := &connection{
		holder:     holder,
		raw:        raw,
		dblink:     dblinkNamed,
		dblinkName: "cursor_unit",
	}
	holder.connections = map[*connection]struct{}{conn: {}}
	holder.dblinkNamed = map[string]*connection{"cursor_unit": conn}
	return holder, conn, DblinkQueryLink{connection: conn, generation: holder.dblinkGeneration}
}

func TestExternalSQLTransactionStatusObservation(t *testing.T) {
	ctx := context.Background()
	admit := func() error { return nil }

	// Transport without ExternalSQLTransactionStatus fails before sending SQL.
	called := 0
	plain := &dblinkAsyncProbe{
		execute: func(context.Context, string) ([]catalog.ExternalSQLResult, error) {
			called++
			return nil, nil
		},
	}
	_, _, link := newCursorTestLink(plain)
	var unavail *catalog.ExternalSQLUnavailableError
	if _, err := link.OpenCursor(ctx, "c", "SELECT 1", admit); !errors.As(err, &unavail) || called != 0 {
		t.Fatalf("missing capability open: err=%v called=%d", err, called)
	}
	if _, err := link.CloseCursor(ctx, "c", admit); !errors.As(err, &unavail) || called != 0 {
		t.Fatalf("missing capability close: err=%v called=%d", err, called)
	}

	// Unknown or invalid status byte fails without side effects.
	for _, tc := range []struct {
		status byte
		known  bool
	}{
		{0, false},
		{'I', false},
		{'X', true},
	} {
		called = 0
		probe := &cursorStatusProbe{
			dblinkAsyncProbe: dblinkAsyncProbe{
				execute: func(context.Context, string) ([]catalog.ExternalSQLResult, error) {
					called++
					return nil, nil
				},
			},
			status: func() (byte, bool) { return tc.status, tc.known },
		}
		_, _, l := newCursorTestLink(probe)
		if _, err := l.OpenCursor(ctx, "c", "SELECT 1", admit); !errors.As(err, &unavail) || called != 0 {
			t.Fatalf("status (%q,%t): err=%v called=%d", tc.status, tc.known, err, called)
		}
	}
}

func TestDblinkCursorOwner(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	admit := func() error { return nil }

	// Full helper-owned lifecycle: BEGIN -> DECLARE -> DECLARE -> CLOSE -> CLOSE -> COMMIT.
	txState := byte('I')
	var log []string
	probe := &cursorStatusProbe{
		dblinkAsyncProbe: dblinkAsyncProbe{
			execute: func(_ context.Context, sql string) ([]catalog.ExternalSQLResult, error) {
				log = append(log, sql)
				switch sql {
				case "BEGIN":
					txState = 'T'
					return []catalog.ExternalSQLResult{{CommandTag: "BEGIN"}}, nil
				case "COMMIT", "ROLLBACK":
					txState = 'I'
					return []catalog.ExternalSQLResult{{CommandTag: sql}}, nil
				default:
					return []catalog.ExternalSQLResult{{CommandTag: "OK"}}, nil
				}
			},
		},
		status: func() (byte, bool) { return txState, true },
	}
	holder, conn, link := newCursorTestLink(probe)

	if _, err := link.OpenCursor(ctx, "c1", "SELECT 1", admit); err != nil {
		t.Fatal(err)
	}
	if !conn.cursorOwned || conn.cursorOpenCount != 1 {
		t.Fatalf("after first open: owned=%t count=%d", conn.cursorOwned, conn.cursorOpenCount)
	}
	if _, err := link.OpenCursor(ctx, "c2", "SELECT 2", admit); err != nil {
		t.Fatal(err)
	}
	if !conn.cursorOwned || conn.cursorOpenCount != 2 {
		t.Fatalf("after second open: owned=%t count=%d", conn.cursorOwned, conn.cursorOpenCount)
	}
	if _, err := link.CloseCursor(ctx, "c1", admit); err != nil {
		t.Fatal(err)
	}
	if !conn.cursorOwned || conn.cursorOpenCount != 1 || txState != 'T' {
		t.Fatalf("after first close: owned=%t count=%d tx=%q", conn.cursorOwned, conn.cursorOpenCount, txState)
	}
	if _, err := link.CloseCursor(ctx, "c2", admit); err != nil {
		t.Fatal(err)
	}
	if conn.cursorOwned || conn.cursorOpenCount != 0 || txState != 'I' {
		t.Fatalf("after final close: owned=%t count=%d tx=%q", conn.cursorOwned, conn.cursorOpenCount, txState)
	}
	wantLog := []string{"BEGIN", "DECLARE c1 CURSOR FOR SELECT 1", "DECLARE c2 CURSOR FOR SELECT 2", "CLOSE c1", "CLOSE c2", "COMMIT"}
	if len(log) != len(wantLog) {
		t.Fatalf("commands = %v, want %v", log, wantLog)
	}
	for i := range wantLog {
		if log[i] != wantLog[i] {
			t.Fatalf("command[%d] = %q, want %q", i, log[i], wantLog[i])
		}
	}

	// Caller-owned transaction ('T' before open) never triggers BEGIN or COMMIT.
	log = nil
	txState = 'T'
	if _, err := link.OpenCursor(ctx, "c3", "SELECT 3", admit); err != nil {
		t.Fatal(err)
	}
	if conn.cursorOwned || conn.cursorOpenCount != 0 {
		t.Fatalf("caller-owned open set helper state: owned=%t count=%d", conn.cursorOwned, conn.cursorOpenCount)
	}
	if _, err := link.CloseCursor(ctx, "c3", admit); err != nil {
		t.Fatal(err)
	}
	if txState != 'T' || len(log) != 2 || log[0] != "DECLARE c3 CURSOR FOR SELECT 3" || log[1] != "CLOSE c3" {
		t.Fatalf("caller-owned sequence = %v tx=%q", log, txState)
	}

	// Reconcile idle on managed Execute clears prior helper ownership.
	txState = 'I'
	if _, err := link.OpenCursor(ctx, "c4", "SELECT 4", admit); err != nil {
		t.Fatal(err)
	}
	if _, _, err := link.Execute(ctx, "ROLLBACK", admit); err != nil {
		t.Fatal(err)
	}
	if conn.cursorOwned || conn.cursorOpenCount != 0 {
		t.Fatalf("Execute ROLLBACK did not clear helper ownership: owned=%t count=%d", conn.cursorOwned, conn.cursorOpenCount)
	}

	// Reconcile idle on async SendQuery ROLLBACK clears prior helper ownership.
	txState = 'I'
	if _, err := link.OpenCursor(ctx, "c5", "SELECT 5", admit); err != nil {
		t.Fatal(err)
	}
	if !conn.cursorOwned || conn.cursorOpenCount != 1 {
		t.Fatalf("before async ROLLBACK: owned=%t count=%d", conn.cursorOwned, conn.cursorOpenCount)
	}
	if ok, msg, err := link.SendAsync(ctx, "ROLLBACK", admit); err != nil || !ok || msg != "" {
		t.Fatalf("SendAsync ROLLBACK: ok=%t msg=%q err=%v", ok, msg, err)
	}
	if _, err := link.GetResult(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := link.GetResult(ctx); err != nil {
		t.Fatal(err)
	}
	if conn.cursorOwned || conn.cursorOpenCount != 0 {
		t.Fatalf("async ROLLBACK did not clear helper ownership: owned=%t count=%d", conn.cursorOwned, conn.cursorOpenCount)
	}

	// Pre-dispatch admit failure before DECLARE does not advance cursorOpenCount.
	admitCalls := 0
	admitErr := errors.New("rejected before declare")
	txState = 'I'
	if _, err := link.OpenCursor(ctx, "c6", "SELECT 6", admit); err != nil {
		t.Fatal(err)
	}
	if _, err := link.OpenCursor(ctx, "c7", "SELECT 7", func() error {
		admitCalls++
		if admitCalls == 2 {
			return admitErr
		}
		return nil
	}); !errors.Is(err, admitErr) {
		t.Fatalf("pre-declare admit error = %v, want %v", err, admitErr)
	}
	if !conn.cursorOwned || conn.cursorOpenCount != 1 {
		t.Fatalf("pre-declare admit failure mutated cursorOpenCount: owned=%t count=%d", conn.cursorOwned, conn.cursorOpenCount)
	}
	if _, err := link.CloseCursor(ctx, "c6", admit); err != nil {
		t.Fatal(err)
	}
	if conn.cursorOwned || conn.cursorOpenCount != 0 || txState != 'I' {
		t.Fatalf("closing remaining cursor after pre-declare failure did not commit: owned=%t count=%d tx=%q", conn.cursorOwned, conn.cursorOpenCount, txState)
	}

	// Failed BEGIN returns PhaseBegin without sending DECLARE or setting cursorOwned.
	txState = 'I'
	beginFail := &cursorStatusProbe{
		dblinkAsyncProbe: dblinkAsyncProbe{
			execute: func(_ context.Context, sql string) ([]catalog.ExternalSQLResult, error) {
				if sql != "BEGIN" {
					t.Fatalf("unexpected SQL after failed BEGIN: %q", sql)
				}
				return nil, sqlstate.New("25001", "begin failed")
			},
		},
		status: func() (byte, bool) { return txState, true },
	}
	_, bConn, bLink := newCursorTestLink(beginFail)
	out, err := bLink.OpenCursor(ctx, "c", "SELECT 1", admit)
	if err != nil || out.Phase != DblinkCursorPhaseBegin || out.Terminal == nil || out.Terminal.Code != "25001" || bConn.cursorOwned {
		t.Fatalf("failed begin: out=%+v err=%v owned=%t", out, err, bConn.cursorOwned)
	}

	// Failed CLOSE never decrements count or issues COMMIT.
	closeCalls := 0
	closeFail := &cursorStatusProbe{
		dblinkAsyncProbe: dblinkAsyncProbe{
			execute: func(_ context.Context, sql string) ([]catalog.ExternalSQLResult, error) {
				closeCalls++
				if sql == "COMMIT" {
					t.Fatal("failed CLOSE must not issue COMMIT")
				}
				return nil, sqlstate.New("34000", `cursor "c" does not exist`)
			},
		},
		status: func() (byte, bool) { return 'T', true },
	}
	_, cConn, cLink := newCursorTestLink(closeFail)
	cConn.cursorOwned, cConn.cursorOpenCount = true, 1
	out, err = cLink.CloseCursor(ctx, "c", admit)
	if err != nil || out.Phase != DblinkCursorPhaseCommand || out.Terminal == nil || out.Terminal.Code != "34000" ||
		!cConn.cursorOwned || cConn.cursorOpenCount != 1 || closeCalls != 1 {
		t.Fatalf("failed close: out=%+v err=%v owned=%t count=%d calls=%d", out, err, cConn.cursorOwned, cConn.cursorOpenCount, closeCalls)
	}

	// Caller cancel right after completed BEGIN records cursorOwned and skips DECLARE.
	callCtx, cancelCall := context.WithCancel(ctx)
	cancelAfterBegin := &cursorStatusProbe{
		dblinkAsyncProbe: dblinkAsyncProbe{
			execute: func(_ context.Context, sql string) ([]catalog.ExternalSQLResult, error) {
				if sql == "BEGIN" {
					cancelCall()
					return []catalog.ExternalSQLResult{{CommandTag: "BEGIN"}}, nil
				}
				t.Fatalf("canceled open must not send %q after BEGIN", sql)
				return nil, nil
			},
		},
		status: func() (byte, bool) { return 'I', true },
	}
	_, xConn, xLink := newCursorTestLink(cancelAfterBegin)
	if _, err := xLink.OpenCursor(callCtx, "c", "SELECT 1", admit); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel after BEGIN err=%v, want context.Canceled", err)
	}
	if !xConn.cursorOwned || xConn.cursorOpenCount != 0 {
		t.Fatalf("completed BEGIN ownership lost on cancel: owned=%t count=%d", xConn.cursorOwned, xConn.cursorOpenCount)
	}

	// Active async flight returns 08006 overlap without running SQL.
	conn.mu.Lock()
	conn.async.phase = dblinkAsyncRunning
	conn.mu.Unlock()
	out, err = link.OpenCursor(ctx, "ov", "SELECT 1", admit)
	if err != nil || out.Terminal == nil || out.Terminal.Code != "08006" || out.Terminal.Message != "another command is already in progress" {
		t.Fatalf("async overlap: out=%+v err=%v", out, err)
	}
	conn.mu.Lock()
	conn.async.phase = dblinkAsyncIdle
	conn.mu.Unlock()

	// Stale generation is rejected with ids.ErrCatalogReplaced.
	holder.mu.Lock()
	holder.dblinkGeneration++
	holder.mu.Unlock()
	if _, err := link.FetchCursor(ctx, "c", 1, admit); !errors.Is(err, ids.ErrCatalogReplaced) {
		t.Fatalf("stale generation err=%v, want ErrCatalogReplaced", err)
	}
}
