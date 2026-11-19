//go:build linux

package spq

import (
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestSPQConnectStartPoll(t *testing.T) {
	for _, params := range []bool{false, true} {
		for _, bad := range []bool{false, true} {
			host := testHost(t)
			info := "host=" + host + " dbname=app user=alice"
			keys, values := []string{"host", "dbname", "user"}, []string{host, "app", "alice"}
			if bad {
				info += " client_encoding=NOPE"
				keys, values = append(keys, "client_encoding"), append(values, "NOPE")
			}
			var c *Conn
			if params {
				c = ConnectStartParams(keys, values, false)
			} else {
				c = ConnectStart(info)
			}
			if c == nil {
				t.Fatal("start returned nil")
			}
			t.Cleanup(c.Close)
			wantStatus, wantPoll := ConnectionOK, PollingOK
			if bad {
				wantStatus, wantPoll = ConnectionBad, PollingFailed
			}
			if c.Status() != wantStatus {
				t.Fatalf("params=%v bad=%v status=%v: %s", params, bad, c.Status(), c.ErrorMessage())
			}
			if !bad && c.Socket() < 0 {
				t.Fatal("completed start has no socket")
			}
			for i := range 3 {
				if c.ConnectPoll() != wantPoll || c.Status() != wantStatus {
					t.Fatalf("params=%v bad=%v poll %d changed completed outcome", params, bad, i)
				}
			}
		}
	}
}

func TestSPQConnectParams(t *testing.T) {
	for _, start := range []bool{false, true} {
		for _, tc := range []struct {
			name                 string
			keys, values         []string
			expand               bool
			user, db, diagnostic string
		}{
			{"literal", []string{"dbname", "user"}, []string{"app", "alice"}, false, "alice", "app", ""},
			{"expanded", []string{"dbname"}, []string{"user=bob dbname=d2"}, true, "bob", "d2", ""},
			{"unknown", []string{"x"}, []string{"y"}, false, "", "", "invalid connection option \"x\"\n"},
		} {
			host := testHost(t)
			keys, values := append([]string{"host"}, tc.keys...), append([]string{host}, tc.values...)
			var c *Conn
			if start {
				c = ConnectStartParams(keys, values, tc.expand)
			} else {
				c = ConnectParams(keys, values, tc.expand)
			}
			if c == nil {
				t.Fatal("parameter connection returned nil")
			}
			t.Cleanup(c.Close)
			if tc.diagnostic != "" {
				if c.Status() != ConnectionBad || c.ErrorMessage() != tc.diagnostic {
					t.Fatalf("start=%v %s: status=%v error=%q", start, tc.name, c.Status(), c.ErrorMessage())
				}
				continue
			}
			if c.Status() != ConnectionOK || c.User() != tc.user || c.DB() != tc.db || c.Host() != host {
				t.Fatalf("start=%v %s: status=%v user=%q db=%q host=%q error=%q", start, tc.name, c.Status(), c.User(), c.DB(), c.Host(), c.ErrorMessage())
			}
		}
	}
}

func TestSPQPing(t *testing.T) {
	host := testHost(t)
	absent := func() {
		t.Helper()
		registry.mu.Lock()
		_, exists := registry.clusters[host+":5432"]
		registry.mu.Unlock()
		if exists {
			t.Fatal("ping created a cluster")
		}
	}
	absent()
	for _, tc := range []struct {
		info string
		want PingStatus
	}{
		{"host=" + host + " dbname=app user=alice", PingOK},
		{"nonsense", PingNoAttempt},
		{"host=" + host + " port=0", PingNoAttempt},
	} {
		if got := Ping(tc.info); got != tc.want {
			t.Errorf("Ping(%q)=%v want %v", tc.info, got, tc.want)
		}
		absent()
	}
	for _, tc := range []struct {
		keys, values []string
		expand       bool
		want         PingStatus
	}{
		{[]string{"host", "dbname", "user"}, []string{host, "app", "alice"}, false, PingOK},
		{[]string{"host", "dbname"}, []string{host, "user=bob dbname=d2"}, true, PingOK},
		{[]string{"host", "x"}, []string{host, "y"}, false, PingNoAttempt},
		{[]string{"host", "port"}, []string{host, "0"}, false, PingNoAttempt},
	} {
		if got := PingParams(tc.keys, tc.values, tc.expand); got != tc.want {
			t.Errorf("PingParams(%v)=%v want %v", tc.keys, got, tc.want)
		}
		absent()
	}
}

// Capture all retained owners before Reset; inspect only after it returns.
func resetWitness(t *testing.T, c *Conn) func() {
	t.Helper()
	old, cl := c.link.Load(), c.cl
	pid := c.BackendPID()
	app, work, cancel := c.Socket(), c.in.workFD, c.CancelFD()
	reader, done := c.cancelR, c.cancelDone
	options := append([]Option(nil), c.options...)
	for i := range options {
		if options[i].Val != nil {
			options[i].Val = new(*options[i].Val)
		}
	}
	target := c.target
	nonblocking, verbosity, context := c.nonblocking, c.verbosity, c.showContext
	return func() {
		t.Helper()
		if c.Status() != ConnectionOK || c.TransactionStatus() != TransIdle || c.BackendPID() < 2 || c.BackendPID() == pid {
			t.Fatalf("reset outcome: status=%v xact=%v pid=%d old=%d error=%q", c.Status(), c.TransactionStatus(), c.BackendPID(), pid, c.ErrorMessage())
		}
		if c.Socket() != app || c.in.workFD != work || c.CancelFD() != cancel || c.cancelR != reader || c.cancelDone != done {
			t.Error("reset replaced descriptors or cancel-reader resources")
		}
		if !reflect.DeepEqual(c.options, options) || !reflect.DeepEqual(c.target, target) || c.nonblocking != nonblocking || c.verbosity != verbosity || c.showContext != context {
			t.Error("reset changed options, target or caller settings")
		}
		if c.link.Load() == nil || c.link.Load() == old || c.cl != cl {
			t.Error("reset did not replace session in original cluster")
		}
		for name, completed := range map[string]<-chan struct{}{"worker": old.workerDone, "watcher": old.watchDone, "native": old.es.Completed} {
			select {
			case <-completed:
			default:
				t.Errorf("old %s still alive after Reset", name)
			}
		}
		if old.slot.Cancel(nil) {
			t.Error("old command slot remains active")
		}
		select {
		case <-done:
			t.Error("Reset retired cancel reader")
		default:
		}
	}
}

func resetValue(t *testing.T, c *Conn, sql, want string) {
	t.Helper()
	r := exec(t, c, sql)
	if r == nil {
		t.Fatalf("%q returned no result", sql)
	}
	v, null := r.Value(0, 0)
	if r.Status() != TuplesOK || r.NTuples() != 1 || r.NFields() != 1 || null || string(v) != want {
		t.Fatalf("%q: status=%v rows=%d fields=%d value=%q null=%v want=%q", sql, r.Status(), r.NTuples(), r.NFields(), v, null, want)
	}
}

func resetIdle(t *testing.T, c *Conn) {
	t.Helper()
	if c.async != asyncIdle || c.cmd != cmdNone || c.cmdActive || c.cmdQuery != "" || c.result != nil || c.saved != nil || c.errorResult || c.partial || c.singleRow || c.maxChunk != 0 || c.xact != TransIdle || len(c.rbuf) != 0 || c.lost || len(c.errMsg) != 0 || c.errReported != 0 || c.notices != nil || c.notifies != nil || c.execStarted || c.execLast != nil {
		t.Fatal("Reset retained stale application command/result/error/notice/exec state")
	}
	if c.sversion != 180000 || c.clientEnc != 6 || !c.stdStrings || c.backendPID < 2 {
		t.Fatalf("startup facts not restored: version=%d encoding=%d strings=%v pid=%d", c.sversion, c.clientEnc, c.stdStrings, c.backendPID)
	}
	if r, wb := c.GetResult(); r != nil || wb {
		t.Fatalf("Reset left old result: %v wouldBlock=%v", r, wb)
	}
}

func TestSPQReset(t *testing.T) {
	t.Run("session", func(t *testing.T) {
		c := openTest(t)
		for _, sql := range []string{"create table reset_kept(a int)", "insert into reset_kept values (7)", "create temp table reset_temp(a int)", "set application_name to x"} {
			r := exec(t, c, sql)
			if r == nil || r.Status() != CommandOK {
				t.Fatalf("%q failed: %v", sql, r)
			}
		}
		resetValue(t, c, "show application_name", "x")
		c.SetNonblocking(true)
		c.SetErrorVerbosity(ErrorsVerbose)
		c.SetErrorContextVisibility(ShowContextAlways)
		witness := resetWitness(t, c)
		c.Reset()
		witness()
		resetIdle(t, c)
		resetValue(t, c, "select a from reset_kept", "7")
		r := exec(t, c, "select * from reset_temp")
		if r == nil || r.Status() != FatalError {
			t.Fatal("temporary table survived Reset")
		}
		if code, ok := r.ErrorField('C'); !ok || code != "42P01" {
			t.Fatalf("temporary table SQLSTATE=%q present=%v", code, ok)
		}
		resetValue(t, c, "select 1", "1")
		resetValue(t, c, "show application_name", "")
	})
	t.Run("stale_fields", func(t *testing.T) {
		c := openTest(t)
		c.SetNonblocking(true)
		c.SetErrorVerbosity(ErrorsVerbose)
		c.SetErrorContextVisibility(ShowContextAlways)
		witness := resetWitness(t, c)
		oldParams := c.params
		oldParams["stale_reset_marker"] = "old"
		c.status, c.async, c.cmd = ConnectionBad, asyncReadyMore, cmdExtended
		c.cmdActive, c.cmdQuery = true, "stale"
		c.result, c.saved = &Result{}, &Result{}
		c.errorResult, c.partial, c.singleRow, c.maxChunk = true, true, true, 19
		c.xact, c.rbuf, c.lost = TransInError, []message{{tag: '?'}}, true
		c.errMsg, c.errReported = []byte("stale error"), 3
		c.sversion, c.clientEnc, c.stdStrings, c.backendPID = -1, -1, false, -1
		c.notices, c.notifies = []*Result{{}}, []*Notification{{}}
		c.execStarted, c.execLast = true, &Result{}
		c.Reset()
		witness()
		resetIdle(t, c)
		if _, ok := c.params["stale_reset_marker"]; ok {
			t.Error("stale parameter survived reset")
		}
		oldParams["post_reset_marker"] = "old map"
		if _, ok := c.params["post_reset_marker"]; ok {
			t.Error("parameter map was reused")
		}
		if c.params["client_encoding"] != "UTF8" || c.params["standard_conforming_strings"] != "on" || c.params["application_name"] != "" {
			t.Fatalf("startup parameters not repopulated: %v", c.params)
		}
		resetValue(t, c, "select 1", "1")
	})
	t.Run("uncollected", func(t *testing.T) {
		c := openTest(t)
		witness := resetWitness(t, c)
		sql := "select 99; select 98"
		if !c.SendQuery(&sql) {
			t.Fatal(c.ErrorMessage())
		}
		waitReadable(t, c)
		c.Reset()
		witness()
		resetIdle(t, c)
		resetValue(t, c, "select 1", "1")
	})
	t.Run("running", func(t *testing.T) {
		c := openTest(t)
		l := c.link.Load()
		witness := resetWitness(t, c)
		sql := "select pg_sleep(30)"
		if !c.SendQuery(&sql) {
			t.Fatal(c.ErrorMessage())
		}
		deadline := time.Now().Add(10 * time.Second)
		buf := make([]byte, 65536)
		for {
			n := runtime.Stack(buf, true)
			if n == len(buf) {
				buf = make([]byte, len(buf)*2)
				continue
			}
			witnessed := false
			for _, stack := range strings.Split(string(buf[:n]), "\n\n") {
				if strings.Contains(stack, "internal/pgsession.(*Session).executeSimple(") && strings.Contains(stack, "internal/pgsession.(*Session).Dispatch(") {
					witnessed = true
				}
			}
			l.es.Mu.Lock()
			active := len(l.es.Operations) > 0
			l.es.Mu.Unlock()
			if witnessed && active {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("no actual active pg_sleep Dispatch witness")
			}
			runtime.Gosched()
		}
		reset := make(chan struct{})
		go func() { c.Reset(); close(reset) }()
		t.Cleanup(func() { transportJoined(t, "Reset", reset) })
		transportJoined(t, "Reset", reset)
		select {
		case <-reset:
		default:
			t.Fatal("Reset exceeded ten-second join bound")
		}
		witness()
		resetIdle(t, c)
		resetValue(t, c, "select 1", "1")
	})
	t.Run("closed", func(t *testing.T) {
		c := openTest(t)
		c.Close()
		diagnostic := c.ErrorMessage()
		c.Reset()
		if c.Status() != ConnectionBad || c.Socket() != -1 || c.CancelFD() != -1 || !c.closed || c.ErrorMessage() != diagnostic || c.link.Load() != nil {
			t.Fatal("Reset changed a closed connection")
		}
	})
	t.Run("parse_failed", func(t *testing.T) {
		c := Connect("nonsense")
		if c == nil {
			t.Fatal("malformed connection returned nil")
		}
		t.Cleanup(c.Close)
		const diagnostic = "missing \"=\" after \"nonsense\" in connection info string\n"
		if c.Status() != ConnectionBad || c.ErrorMessage() != diagnostic {
			t.Fatalf("parse outcome: status=%v error=%q", c.Status(), c.ErrorMessage())
		}
		c.Reset()
		if c.Status() != ConnectionBad || c.ErrorMessage() != diagnostic || c.Socket() != -1 || c.CancelFD() != -1 || c.link.Load() != nil || c.cancelR != nil || c.cancelDone != nil {
			t.Fatal("Reset changed a failed parse or allocated resources")
		}
	})
}
