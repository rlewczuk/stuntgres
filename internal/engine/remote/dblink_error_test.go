package remote

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqlstate"
)

func TestDblinkErrorFormat(t *testing.T) {
	t.Run("severity-fallbacks-and-verbose-exclusion", func(t *testing.T) {
		got := formatDblinkError(&sqlstate.Error{
			Severity:   "ERROR",
			Code:       "22012",
			Message:    "division by zero",
			Schema:     "public",
			Table:      "t",
			Column:     "c",
			DataType:   "int4",
			Constraint: "t_c_check",
			File:       "int.c",
			Line:       "42",
			Routine:    "int4div",
		}, "SELECT 1/0")
		if want := "ERROR:  division by zero\n"; got != want {
			t.Fatalf("got %q, want %q", got, want)
		}

		got = formatDblinkError(&sqlstate.Error{SeverityUnlocalized: "FATAL", Message: "bye"}, "")
		if want := "FATAL:  bye\n"; got != want {
			t.Fatalf("got %q, want %q", got, want)
		}

		got = formatDblinkError(&sqlstate.Error{Message: "plain"}, "")
		if want := "ERROR:  plain\n"; got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("position-single-multiline-newlines-and-tabs", func(t *testing.T) {
		got := formatDblinkError(&sqlstate.Error{
			Severity: "ERROR",
			Message:  `syntax error at or near "FROM"`,
			Position: "8",
		}, "SELECT FROM")
		want := "ERROR:  syntax error at or near \"FROM\"\nLINE 1: SELECT FROM\n               ^\n"
		if got != want {
			t.Fatalf("single line:\ngot:  %q\nwant: %q", got, want)
		}

		// Multiline with \r\n, \r, and tab replacement.
		query := "SELECT 1\r\n\tSELECT\rFROM"
		// Index (1-based): "SELECT 1" = 1..8, \r=9, \n=10, \t=11, "SELECT"=12..17, \r=18, "FROM"=19..22
		got = formatDblinkError(&sqlstate.Error{
			Severity: "ERROR",
			Message:  `syntax error at or near "SELECT"`,
			Position: "12",
		}, query)
		want = "ERROR:  syntax error at or near \"SELECT\"\nLINE 2:  SELECT\n         ^\n"
		if got != want {
			t.Fatalf("multiline with tab:\ngot:  %q\nwant: %q", got, want)
		}

		// Position on line 3 after lone \r.
		got = formatDblinkError(&sqlstate.Error{
			Severity: "ERROR",
			Message:  `syntax error at or near "FROM"`,
			Position: "19",
		}, query)
		want = "ERROR:  syntax error at or near \"FROM\"\nLINE 3: FROM\n        ^\n"
		if got != want {
			t.Fatalf("line 3 after CR:\ngot:  %q\nwant: %q", got, want)
		}

		// Position at end of input (len(runes)+1).
		got = formatDblinkError(&sqlstate.Error{
			Severity: "ERROR",
			Message:  "syntax error at end of input",
			Position: "7",
		}, "SELECT")
		want = "ERROR:  syntax error at end of input\nLINE 1: SELECT\n              ^\n"
		if got != want {
			t.Fatalf("end of input:\ngot:  %q\nwant: %q", got, want)
		}
	})

	t.Run("truncation-60-cols-and-wide-utf8", func(t *testing.T) {
		// 80-char line, error near start -> right truncation only.
		long := "SELECT " + strings.Repeat("a", 73)
		got := formatDblinkError(&sqlstate.Error{
			Severity: "ERROR",
			Message:  "bad",
			Position: "8",
		}, long)
		want := "ERROR:  bad\nLINE 1: " + long[:60] + "...\n               ^\n"
		if got != want {
			t.Fatalf("right truncation:\ngot:  %q\nwant: %q", got, want)
		}

		// 80-char line, error at col 66 (0-based 65) -> left and right truncation.
		got = formatDblinkError(&sqlstate.Error{
			Severity: "ERROR",
			Message:  "bad",
			Position: "66",
		}, long)
		want = "ERROR:  bad\nLINE 1: ..." + long[15:75] + "...\n" + strings.Repeat(" ", len("LINE 1: ...")+50) + "^\n"
		if got != want {
			t.Fatalf("both truncation:\ngot:  %q\nwant: %q", got, want)
		}

		// 80-char line, error at col 76 (0-based 75) -> left truncation only.
		got = formatDblinkError(&sqlstate.Error{
			Severity: "ERROR",
			Message:  "bad",
			Position: "76",
		}, long)
		want = "ERROR:  bad\nLINE 1: ..." + long[20:] + "\n" + strings.Repeat(" ", len("LINE 1: ...")+55) + "^\n"
		if got != want {
			t.Fatalf("left truncation:\ngot:  %q\nwant: %q", got, want)
		}

		// Wide CJK runes (width 2 each) shift caret by 2 columns per rune.
		wide := "SELECT '漢字' FROM"
		// Runes: S(0)E(1)L(2)E(3)C(4)T(5) (6)'(7)漢(8)字(9)'(10) (11)F(12)
		// Width before F: 8 + 2 + 2 + 2 = 14
		got = formatDblinkError(&sqlstate.Error{
			Severity: "ERROR",
			Message:  "bad",
			Position: "13",
		}, wide)
		want = "ERROR:  bad\nLINE 1: SELECT '漢字' FROM\n                      ^\n"
		if got != want {
			t.Fatalf("wide utf8:\ngot:  %q\nwant: %q", got, want)
		}
	})

	t.Run("fallbacks-internal-query-and-field-order", func(t *testing.T) {
		// Position without query -> " at character N".
		got := formatDblinkError(&sqlstate.Error{
			Severity: "ERROR",
			Message:  "bad",
			Position: "12",
		}, "")
		if want := "ERROR:  bad at character 12\n"; got != want {
			t.Fatalf("position fallback:\ngot:  %q\nwant: %q", got, want)
		}

		// InternalPosition without InternalQuery -> " at character N".
		got = formatDblinkError(&sqlstate.Error{
			Severity:         "ERROR",
			Message:          "bad",
			InternalPosition: "5",
		}, "SELECT fn()")
		if want := "ERROR:  bad at character 5\n"; got != want {
			t.Fatalf("internal pos fallback:\ngot:  %q\nwant: %q", got, want)
		}

		// InternalPosition with InternalQuery + DETAIL/HINT/QUERY/CONTEXT order.
		got = formatDblinkError(&sqlstate.Error{
			Severity:         "ERROR",
			Message:          "inner fail",
			InternalPosition: "8",
			InternalQuery:    "SELECT broken",
			Detail:           "detail text",
			Hint:             "hint text",
			Context:          "PL/pgSQL function f() line 2",
		}, "SELECT f()")
		want := "ERROR:  inner fail\nLINE 1: SELECT broken\n               ^\nDETAIL:  detail text\nHINT:  hint text\nQUERY:  SELECT broken\nCONTEXT:  PL/pgSQL function f() line 2\n"
		if got != want {
			t.Fatalf("full diagnostic order:\ngot:  %q\nwant: %q", got, want)
		}
	})

	t.Run("chomp", func(t *testing.T) {
		if got := chompDblinkError(""); got != "OK" {
			t.Fatalf("empty chomp=%q, want OK", got)
		}
		if got := chompDblinkError("ERROR:  x\n\n"); got != "ERROR:  x" {
			t.Fatalf("trailing newlines chomp=%q", got)
		}
		if got := chompDblinkError("ERROR:  x\nDETAIL:  y \n"); got != "ERROR:  x\nDETAIL:  y " {
			t.Fatalf("interior newline and trailing space chomp=%q", got)
		}
	})
}

func TestDblinkErrorLifecycle(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	t.Run("sync-error-clear-idempotent-isolated-and-lost", func(t *testing.T) {
		var mode string
		probe1 := &dblinkAsyncProbe{
			execute: func(_ context.Context, sql string) ([]catalog.ExternalSQLResult, error) {
				switch mode {
				case "div0":
					return nil, &sqlstate.Error{Severity: "ERROR", Code: "22012", Message: "division by zero"}
				case "fatal":
					return nil, &sqlstate.Error{Severity: "FATAL", Code: "57P01", Message: "terminating connection due to administrator command"}
				default:
					return []catalog.ExternalSQLResult{{CommandTag: "SELECT 1"}}, nil
				}
			},
		}
		probe2 := &dblinkAsyncProbe{
			execute: func(_ context.Context, _ string) ([]catalog.ExternalSQLResult, error) {
				return []catalog.ExternalSQLResult{{CommandTag: "SELECT 1"}}, nil
			},
		}
		_, conn1, link1 := newAsyncTestLink(probe1)
		_, _, link2 := newAsyncTestLink(probe2)

		// Fresh handle returns OK.
		if msg, err := link1.ErrorMessage(ctx); err != nil || msg != "OK" {
			t.Fatalf("fresh ErrorMessage=(%q,%v), want (OK,nil)", msg, err)
		}

		// Sync failure populates lastError and is idempotent; link2 stays isolated.
		mode = "div0"
		_, term, err := conn1.execute(ctx, "SELECT 1/0", func() error { return nil })
		if err != nil || term == nil || term.Code != "22012" {
			t.Fatalf("sync div0=(%v,%v)", term, err)
		}
		for range 2 {
			if msg, err := link1.ErrorMessage(ctx); err != nil || msg != "ERROR:  division by zero" {
				t.Fatalf("after div0 ErrorMessage=(%q,%v)", msg, err)
			}
		}
		if msg, err := link2.ErrorMessage(ctx); err != nil || msg != "OK" {
			t.Fatalf("isolated link2 ErrorMessage=(%q,%v), want OK", msg, err)
		}

		// DrainNotifications and CancelAsync do not clear lastError.
		if _, err := conn1.DrainNotifications(ctx); err != nil {
			t.Fatal("DrainNotifications:", err)
		}
		if status, err := link1.CancelAsync(ctx); err != nil || status != "OK" {
			t.Fatalf("CancelAsync=(%q,%v)", status, err)
		}
		if msg, err := link1.ErrorMessage(ctx); err != nil || msg != "ERROR:  division by zero" {
			t.Fatalf("after notify/cancel ErrorMessage=(%q,%v)", msg, err)
		}

		// Sync success clears lastError back to OK.
		mode = "ok"
		if _, term, err := conn1.execute(ctx, "SELECT 1", func() error { return nil }); err != nil || term != nil {
			t.Fatalf("sync ok=(%v,%v)", term, err)
		}
		if msg, err := link1.ErrorMessage(ctx); err != nil || msg != "OK" {
			t.Fatalf("after ok ErrorMessage=(%q,%v), want OK", msg, err)
		}

		// FATAL marks handle lost, records FATAL message + libpq EOF suffix; subsequent sync send sets no connection to the server.
		mode = "fatal"
		_, term, err = conn1.execute(ctx, "SELECT pg_terminate_backend(pg_backend_pid())", func() error { return nil })
		if err != nil || term == nil || term.Code != "57P01" {
			t.Fatalf("sync fatal=(%v,%v)", term, err)
		}
		wantFatal := "FATAL:  terminating connection due to administrator command\n" + strings.TrimRight(dblinkLostSessionSuffix, "\n")
		if msg, err := link1.ErrorMessage(ctx); err != nil || msg != wantFatal {
			t.Fatalf("after fatal ErrorMessage=(%q,%v), want %q", msg, err, wantFatal)
		}
		_, _, err = conn1.execute(ctx, "SELECT 1", func() error { return nil })
		var se *sqlstate.Error
		if !errors.As(err, &se) || se.Code != "XX000" {
			t.Fatalf("lost sync err=%v, want XX000", err)
		}
		if msg, err := link1.ErrorMessage(ctx); err != nil || msg != "no connection to the server" {
			t.Fatalf("after lost sync ErrorMessage=(%q,%v)", msg, err)
		}
	})

	t.Run("async-pending-gate-multi-command-overlap-and-closed", func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		probe := &dblinkAsyncProbe{
			execute: func(_ context.Context, sql string) ([]catalog.ExternalSQLResult, error) {
				switch sql {
				case "BLOCK_FAIL":
					close(started)
					<-release
					return nil, &sqlstate.Error{Severity: "ERROR", Code: "22012", Message: "division by zero"}
				case "MULTI_FAIL":
					return []catalog.ExternalSQLResult{{CommandTag: "SELECT 1"}},
						&sqlstate.Error{Severity: "ERROR", Code: "22012", Message: "division by zero"}
				default:
					return []catalog.ExternalSQLResult{{CommandTag: "SELECT 1"}}, nil
				}
			},
		}
		holder, conn, link := newAsyncTestLink(probe)

		// Seed a prior error; SendAsync clears it immediately.
		conn.mu.Lock()
		conn.lastError = "ERROR:  stale\n"
		conn.mu.Unlock()
		if sent, notice, err := link.SendAsync(ctx, "BLOCK_FAIL", nil); err != nil || !sent || notice != "" {
			t.Fatalf("SendAsync=(%t,%q,%v)", sent, notice, err)
		}
		<-started
		if msg, err := link.ErrorMessage(ctx); err != nil || msg != "OK" {
			t.Fatalf("while running ErrorMessage=(%q,%v), want OK", msg, err)
		}

		// Finish worker without calling IsBusy or GetResult yet: pendingError stays hidden.
		conn.mu.Lock()
		done := conn.async.done
		conn.mu.Unlock()
		close(release)
		select {
		case <-done:
		case <-ctx.Done():
			t.Fatal("async worker did not finish:", ctx.Err())
		}
		if msg, err := link.ErrorMessage(ctx); err != nil || msg != "OK" {
			t.Fatalf("before IsBusy/GetResult ErrorMessage=(%q,%v), want OK", msg, err)
		}

		// IsBusy observes not-busy with len(results)==0 and publishes pendingError.
		if busy, err := link.IsBusy(ctx); err != nil || busy {
			t.Fatalf("IsBusy=(%t,%v), want (false,nil)", busy, err)
		}
		if msg, err := link.ErrorMessage(ctx); err != nil || msg != "ERROR:  division by zero" {
			t.Fatalf("after IsBusy ErrorMessage=(%q,%v)", msg, err)
		}

		// Overlapping SendAsync appends to lastError and returns unified notice.
		sent, notice, err := link.SendAsync(ctx, "SELECT 1", nil)
		wantNotice := "could not send query: ERROR:  division by zero\nanother command is already in progress"
		if err != nil || sent || notice != wantNotice {
			t.Fatalf("overlap SendAsync=(%t,%q,%v), want %q", sent, notice, err, wantNotice)
		}
		if msg, err := link.ErrorMessage(ctx); err != nil || msg != "ERROR:  division by zero\nanother command is already in progress" {
			t.Fatalf("after overlap ErrorMessage=(%q,%v)", msg, err)
		}

		// GetResult drains terminal + sentinel without clearing lastError.
		res, err := link.GetResult(ctx)
		if err != nil || res.Terminal == nil || res.Terminal.Code != "22012" {
			t.Fatalf("GetResult terminal=(%+v,%v)", res, err)
		}
		res, err = link.GetResult(ctx)
		if err != nil || !res.Empty {
			t.Fatalf("GetResult sentinel=(%+v,%v)", res, err)
		}
		if msg, err := link.ErrorMessage(ctx); err != nil || msg != "ERROR:  division by zero\nanother command is already in progress" {
			t.Fatalf("after sentinel ErrorMessage=(%q,%v)", msg, err)
		}

		// Multi-command async: IsBusy does not publish while a preceding result is still queued.
		if sent, _, err := link.SendAsync(ctx, "MULTI_FAIL", nil); err != nil || !sent {
			t.Fatalf("SendAsync MULTI_FAIL=(%t,%v)", sent, err)
		}
		conn.mu.Lock()
		multiDone := conn.async.done
		conn.mu.Unlock()
		select {
		case <-multiDone:
		case <-ctx.Done():
			t.Fatal("multi async worker did not finish:", ctx.Err())
		}
		if busy, err := link.IsBusy(ctx); err != nil || busy {
			t.Fatalf("multi IsBusy=(%t,%v), want (false,nil)", busy, err)
		}
		if msg, err := link.ErrorMessage(ctx); err != nil || msg != "OK" {
			t.Fatalf("multi-command before first result ErrorMessage=(%q,%v), want OK", msg, err)
		}
		if res, err := link.GetResult(ctx); err != nil || res.Result.CommandTag != "SELECT 1" {
			t.Fatalf("first multi result=(%+v,%v)", res, err)
		}
		if res, err := link.GetResult(ctx); err != nil || res.Terminal == nil {
			t.Fatalf("second multi result=(%+v,%v)", res, err)
		}
		if msg, err := link.ErrorMessage(ctx); err != nil || msg != "ERROR:  division by zero" {
			t.Fatalf("after second multi result ErrorMessage=(%q,%v)", msg, err)
		}
		if res, err := link.GetResult(ctx); err != nil || !res.Empty {
			t.Fatalf("multi sentinel=(%+v,%v)", res, err)
		}

		// Stale generation returns ErrCatalogReplaced.
		holder.mu.Lock()
		holder.dblinkGeneration++
		holder.mu.Unlock()
		if _, err := link.ErrorMessage(ctx); !errors.Is(err, ids.ErrCatalogReplaced) {
			t.Fatalf("stale generation err=%v, want ErrCatalogReplaced", err)
		}

		// Closed (non-lost) connection returns closed error.
		holder.mu.Lock()
		holder.dblinkGeneration--
		holder.mu.Unlock()
		conn.mu.Lock()
		conn.closing = true
		conn.mu.Unlock()
		if _, err := link.ErrorMessage(ctx); err == nil {
			t.Fatal("closed ErrorMessage succeeded, want error")
		}
	})
}
