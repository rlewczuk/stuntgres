//go:build linux

package spq

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func noticeTestResult(t *testing.T, r *Result, primary, severity, text string, encoding int) {
	t.Helper()
	if r == nil || r.Status() != NonfatalError {
		t.Fatalf("notice = %#v, want NonfatalError", r)
	}
	if got, ok := r.ErrorField(DiagMessagePrimary); !ok || got != primary {
		t.Fatalf("primary = %q, %v; want %q", got, ok, primary)
	}
	if got, ok := r.ErrorField(DiagSeverity); !ok || got != severity {
		t.Fatalf("severity = %q, %v; want %q", got, ok, severity)
	}
	if r.ErrorMessage() != text || r.ClientEncoding() != encoding {
		t.Fatalf("message/encoding = %q/%d, want %q/%d", r.ErrorMessage(), r.ClientEncoding(), text, encoding)
	}
}

func noticeTestCommand(t *testing.T, c *Conn, sql string) {
	t.Helper()
	r := exec(t, c, sql)
	if r == nil || r.Status() != CommandOK {
		t.Fatalf("%s: result=%#v error=%q", sql, r, c.ErrorMessage())
	}
}

func TestSPQNotices(t *testing.T) {
	t.Run("sql", func(t *testing.T) {
		c := openTest(t)
		noticeTestCommand(t, c, "do $$ begin raise notice 'hello %', 1; end $$")
		n := c.TakeNotices()
		if len(n) != 1 {
			t.Fatalf("notices = %d, want 1", len(n))
		}
		noticeTestResult(t, n[0], "hello 1", "NOTICE", "NOTICE:  hello 1\n", c.clientEnc)
		if c.TakeNotices() != nil {
			t.Fatal("second TakeNotices is not nil")
		}
		noticeTestCommand(t, c, "do $$ begin raise notice 'first'; raise warning 'second'; end $$")
		ordered := c.TakeNotices()
		if len(ordered) != 2 {
			t.Fatalf("ordered notices = %d, want 2", len(ordered))
		}
		noticeTestResult(t, ordered[0], "first", "NOTICE", "NOTICE:  first\n", c.clientEnc)
		noticeTestResult(t, ordered[1], "second", "WARNING", "WARNING:  second\n", c.clientEnc)
		noticeTestResult(t, n[0], "hello 1", "NOTICE", "NOTICE:  hello 1\n", c.clientEnc)
		old := c.SetErrorContextVisibility(ShowContextAlways)
		defer c.SetErrorContextVisibility(old)
		noticeTestCommand(t, c, "create function notice_context() returns void language plpgsql as $$ begin raise notice 'inside'; end $$")
		r := exec(t, c, "select notice_context()")
		if r == nil || r.Status() != TuplesOK {
			t.Fatalf("function call = %#v, error=%q", r, c.ErrorMessage())
		}
		context := c.TakeNotices()
		if len(context) != 1 || !strings.Contains(context[0].ErrorMessage(), "CONTEXT:") {
			t.Fatalf("function notice lacks context: %#v", context)
		}
		c.Close()
		noticeTestResult(t, n[0], "hello 1", "NOTICE", "NOTICE:  hello 1\n", 6)
	})

	t.Run("transfer_without_parse", func(t *testing.T) {
		c := stateTestConn(t)
		c.rbuf = []message{{'N', tError(ErrorField{'S', "NOTICE"}, ErrorField{'M', "hello"})}}
		original := c.rbuf
		if c.TakeNotices() != nil {
			t.Fatal("TakeNotices parsed input")
		}
		stateTestRetained(t, c, original)
		c.parse()
		first := c.TakeNotices()
		if len(first) != 1 || c.notices != nil || c.TakeNotices() != nil {
			t.Fatal("notice queue was not transferred and cleared")
		}
		c.noticeArrived([]ErrorField{{'S', "WARNING"}, {'M', "later"}})
		second := c.TakeNotices()
		if len(second) != 1 || first[0] == second[0] {
			t.Fatal("later notice reused transferred result")
		}
		noticeTestResult(t, first[0], "hello", "NOTICE", "NOTICE:  hello\n", 0)
		noticeTestResult(t, second[0], "later", "WARNING", "WARNING:  later\n", 0)
	})

	t.Run("format_settings", func(t *testing.T) {
		c := stateTestConn(t)
		c.clientEnc = 8
		fields := []ErrorField{{'S', "NOTICE"}, {'C', "00000"}, {'M', "hello"}, {'W', "fixed context"}}
		var retained *Result
		for _, tc := range []struct {
			name string
			v    Verbosity
			cv   ContextVisibility
			want string
		}{
			{"always", ErrorsDefault, ShowContextAlways, "NOTICE:  hello\nCONTEXT:  fixed context\n"},
			{"errors_only", ErrorsDefault, ShowContextErrors, "NOTICE:  hello\n"},
			{"never", ErrorsDefault, ShowContextNever, "NOTICE:  hello\n"},
			{"terse", ErrorsTerse, ShowContextAlways, "NOTICE:  hello\n"},
			{"sqlstate", ErrorsSQLState, ShowContextAlways, "NOTICE:  00000\n"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				c.SetErrorVerbosity(tc.v)
				c.SetErrorContextVisibility(tc.cv)
				c.noticeArrived(fields)
				n := c.TakeNotices()
				if len(n) != 1 {
					t.Fatalf("notices = %d", len(n))
				}
				noticeTestResult(t, n[0], "hello", "NOTICE", tc.want, 8)
				if !reflect.DeepEqual(n[0].ErrorFields(), fields) {
					t.Fatal("diagnostics changed")
				}
				if retained == nil {
					retained = n[0]
				}
			})
		}
		noticeTestResult(t, retained, "hello", "NOTICE", "NOTICE:  hello\nCONTEXT:  fixed context\n", 8)
	})

	t.Run("query_capture", func(t *testing.T) {
		for _, tc := range []struct {
			name, query     string
			position        bool
			wantQuery, want string
		}{
			{"position", "select 1", true, "select 1", "NOTICE:  hello\nLINE 1: select 1\n        ^\n"},
			{"absent", "select 1", false, "", "NOTICE:  hello\n"},
			{"empty_query", "", true, "", "NOTICE:  hello at character 1\n"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				c := stateTestConn(t)
				c.cmdQuery, c.clientEnc = tc.query, 8
				fields := []ErrorField{{'S', "NOTICE"}, {'M', "hello"}}
				if tc.position {
					fields = append(fields, ErrorField{'P', "1"})
				}
				c.noticeArrived(fields)
				n := c.TakeNotices()
				if len(n) != 1 {
					t.Fatalf("notices = %d", len(n))
				}
				noticeTestResult(t, n[0], "hello", "NOTICE", tc.want, 8)
				if n[0].ErrorQuery() != tc.wantQuery || !reflect.DeepEqual(n[0].ErrorFields(), fields) {
					t.Fatal("query or diagnostics changed")
				}
			})
		}
	})
}

func TestSPQNotifications(t *testing.T) {
	t.Run("sessions", func(t *testing.T) {
		host := testHost(t)
		a, b := openTestAt(t, host), openTestAt(t, host)
		if a.BackendPID() <= 0 || b.BackendPID() <= 0 || a.BackendPID() == b.BackendPID() {
			t.Fatal("invalid session identities")
		}
		noticeTestCommand(t, a, "listen ch")
		noticeTestCommand(t, b, "notify ch, 'p1'")
		waitReadable(t, a)
		if !a.ConsumeInput() {
			t.Fatal(a.ErrorMessage())
		}
		if fdIsReadable(a.Socket()) {
			t.Fatal("descriptor still readable after input consumption")
		}
		check := func(payload string, pid int) {
			t.Helper()
			n := a.Notifies()
			if n == nil || *n != (Notification{Channel: "ch", Payload: payload, BackendPID: pid}) {
				t.Fatalf("notification = %#v, want ch/%s/%d", n, payload, pid)
			}
			if a.Notifies() != nil {
				t.Fatal("duplicate notification")
			}
		}
		check("p1", b.BackendPID())
		if fdIsReadable(a.Socket()) {
			t.Fatal("descriptor readable after notification drain")
		}
		noticeTestCommand(t, a, "begin")
		noticeTestCommand(t, b, "notify ch, 'p2'")
		if !a.ConsumeInput() {
			t.Fatal(a.ErrorMessage())
		}
		if a.Notifies() != nil {
			t.Fatal("notification visible during listener transaction")
		}
		noticeTestCommand(t, a, "commit")
		check("p2", b.BackendPID())
		noticeTestCommand(t, a, "notify ch, 'self'")
		check("self", a.BackendPID())
	})

	t.Run("buffered_and_inbox", func(t *testing.T) {
		c := openTest(t)
		c.rbuf = []message{{'A', tNotification(42, "events", "buffered")}}
		n := c.Notifies()
		if n == nil || *n != (Notification{"events", 42, "buffered"}) || len(c.rbuf) != 0 {
			t.Fatalf("buffered notification = %#v", n)
		}
		if c.Notifies() != nil {
			t.Fatal("buffered notification duplicated")
		}
		if err := c.in.push('A', tNotification(43, "events", "inbox")); err != nil {
			t.Fatal(err)
		}
		if !fdIsReadable(c.Socket()) {
			t.Fatal("inbox did not signal readiness")
		}
		if c.Notifies() != nil {
			t.Fatal("Notifies pulled inbox")
		}
		if !fdIsReadable(c.Socket()) {
			t.Fatal("Notifies consumed readiness")
		}
		if !c.ConsumeInput() {
			t.Fatal(c.ErrorMessage())
		}
		if fdIsReadable(c.Socket()) {
			t.Fatal("parsed queue incorrectly owns readiness")
		}
		n = c.Notifies()
		if n == nil || *n != (Notification{"events", 43, "inbox"}) {
			t.Fatalf("inbox notification = %#v", n)
		}
		if c.Notifies() != nil {
			t.Fatal("inbox notification duplicated")
		}
	})
}

func TestSPQInternalNotice(t *testing.T) {
	c := &Conn{connProto: connProto{async: asyncIdle, clientEnc: 8, errMsg: []byte("existing error\n"), rbuf: []message{{'C', tCommandComplete("SELECT 1")}}}}
	c.parse()
	n := c.TakeNotices()
	if len(n) != 1 {
		t.Fatalf("notices = %d, want 1", len(n))
	}
	noticeTestResult(t, n[0], "message type 0x43 arrived from server while idle", "NOTICE", "message type 0x43 arrived from server while idle\n", 8)
	want := []ErrorField{{'M', "message type 0x43 arrived from server while idle"}, {'S', "NOTICE"}, {'V', "NOTICE"}}
	if !reflect.DeepEqual(n[0].ErrorFields(), want) || n[0].ErrorQuery() != "" {
		t.Fatal("internal notice diagnostics/query differ")
	}
	if len(c.rbuf) != 0 || c.async != asyncIdle || c.result != nil || string(c.errMsg) != "existing error\n" {
		t.Fatal("internal notice changed command state")
	}
	if c.TakeNotices() != nil {
		t.Fatal("internal notice delivered twice")
	}
}

func TestSPQStateTableHooks(t *testing.T) {
	for _, row := range []string{"row01", "row02"} {
		t.Run(row, func(t *testing.T) {
			for _, state := range []asyncStatus{asyncIdle, asyncBusy, asyncReady, asyncReadyMore, asyncCopyIn, asyncCopyOut} {
				t.Run(fmt.Sprint(state), func(t *testing.T) {
					c := stateTestConn(t)
					c.async, c.clientEnc, c.cmdQuery = state, 8, "select 1"
					c.result, c.saved = newResult(CommandOK, 8), newResult(TuplesOK, 8)
					pending, saved := c.result, c.saved
					c.errMsg = []byte("existing error\n")
					first := []ErrorField{{'S', "NOTICE"}, {'M', "hello"}}
					second := []ErrorField{{'S', "WARNING"}, {'M', "later"}}
					if row == "row01" {
						c.rbuf = []message{{'A', tNotification(42, "events", "one")}, {'A', tNotification(43, "events", "two")}}
					} else {
						c.rbuf = []message{{'N', tError(first...)}, {'N', tError(second...)}}
					}
					c.parse()
					if c.async != state || c.result != pending || c.saved != saved || c.cmd != cmdSimple || !c.cmdActive || c.cmdQuery != "select 1" || string(c.errMsg) != "existing error\n" || c.errorResult || len(c.rbuf) != 0 {
						t.Fatal("hook changed command state or failed to consume input")
					}
					if row == "row01" {
						for _, want := range []Notification{{"events", 42, "one"}, {"events", 43, "two"}} {
							n := c.Notifies()
							if n == nil || *n != want {
								t.Fatalf("notification = %#v, want %#v", n, want)
							}
						}
						if c.Notifies() != nil {
							t.Fatal("extra notification")
						}
					} else {
						n := c.TakeNotices()
						if len(n) != 2 {
							t.Fatalf("notices = %d, want 2", len(n))
						}
						noticeTestResult(t, n[0], "hello", "NOTICE", "NOTICE:  hello\n", 8)
						noticeTestResult(t, n[1], "later", "WARNING", "WARNING:  later\n", 8)
						if !reflect.DeepEqual(n[0].ErrorFields(), first) || !reflect.DeepEqual(n[1].ErrorFields(), second) {
							t.Fatal("original diagnostics not retained")
						}
						if c.TakeNotices() != nil {
							t.Fatal("extra notice")
						}
					}
				})
			}
		})
	}
	t.Run("row04", func(t *testing.T) {
		c := stateTestConn(t)
		c.async, c.clientEnc = asyncIdle, 8
		c.result, c.saved = newResult(CommandOK, 8), newResult(TuplesOK, 8)
		pending, saved := c.result, c.saved
		c.errMsg = []byte("existing error\n")
		fields := []ErrorField{{'S', "ERROR"}, {'C', "XX000"}, {'M', "idle error"}, {'W', "fixed context"}}
		c.rbuf = []message{{'E', tError(fields...)}}
		c.parse()
		n := c.TakeNotices()
		if len(n) != 1 {
			t.Fatalf("notices = %d, want 1", len(n))
		}
		noticeTestResult(t, n[0], "idle error", "ERROR", "ERROR:  idle error\n", 8)
		if !reflect.DeepEqual(n[0].ErrorFields(), fields) || n[0].ErrorQuery() != "" {
			t.Fatal("idle error diagnostics/query changed")
		}
		if c.async != asyncIdle || c.result != pending || c.saved != saved || c.errorResult || string(c.errMsg) != "existing error\n" || len(c.rbuf) != 0 {
			t.Fatal("idle error changed command state")
		}
		if c.TakeNotices() != nil {
			t.Fatal("idle error delivered twice")
		}
	})
}
