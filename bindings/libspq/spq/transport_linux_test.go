//go:build linux

package spq

import (
	"bytes"
	"context"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"stuntgres/internal/engine/session"
	"stuntgres/internal/pgsession"
	"stuntgres/internal/sqlstate"
)

func TestSPQTransportConnect(t *testing.T) {
	host := testHost(t)
	c := openTestAt(t, host)
	if c.DB() != "app" || c.User() != "alice" || c.Host() != host || c.Port() != "5432" || c.Password() != "" || c.Options() != "" {
		t.Error("incorrect connection accessors")
	}
	if c.BackendPID() < 2 || c.ProtocolVersion() != 3 || c.Socket() < 0 || fdIsReadable(c.Socket()) {
		t.Error("incorrect live identity/protocol/idle readiness")
	}
	if c.async != asyncIdle || c.xact != TransIdle || c.ErrorMessage() != "" {
		t.Error("incorrect startup state")
	}
	for _, key := range []string{"server_version", "application_name", "client_encoding"} {
		if _, ok := c.params[key]; !ok {
			t.Errorf("missing parameter %s", key)
		}
	}
	if c.params["client_encoding"] != "UTF8" {
		t.Errorf("encoding=%q", c.params["client_encoding"])
	}
	other := openTestAt(t, host)
	if other.BackendPID() < 2 || other.BackendPID() == c.BackendPID() {
		t.Error("backend identities not distinct")
	}
	secret := Connect("host=" + host + " dbname=app user=alice password=secret connect_timeout=7 sslmode=disable")
	t.Cleanup(secret.Close)
	if secret.Status() != ConnectionOK || secret.Password() != "secret" {
		t.Errorf("password connection: %s", secret.ErrorMessage())
	}
	info := secret.Conninfo()
	if len(info) != 50 {
		t.Fatalf("Conninfo len=%d", len(info))
	}
	wants := map[string]string{"host": host, "port": "5432", "user": "alice", "dbname": "app", "password": "secret", "connect_timeout": "7", "sslmode": "disable", "channel_binding": "disable", "options": "", "sslnegotiation": "postgres", "sslcompression": "0", "sslsni": "1", "gssencmode": "disable", "krbsrvname": "postgres", "gssdelegation": "0", "target_session_attrs": "any", "load_balance_hosts": "disable", "ssl_min_protocol_version": "TLSv1.2"}
	for _, o := range info {
		if want, ok := wants[o.Keyword]; ok {
			if o.Val == nil || *o.Val != want {
				t.Errorf("%s=%v want %q", o.Keyword, o.Val, want)
			}
			delete(wants, o.Keyword)
		}
		if o.Keyword == "service" && o.Val != nil {
			t.Error("absent service acquired value")
		}
	}
	if len(wants) != 0 {
		t.Errorf("missing options %v", wants)
	}
	info[0].Keyword = "mutated"
	if info[0].EnvVar != nil {
		*info[0].EnvVar = "mutated"
	}
	for i := range info {
		if info[i].Keyword == "host" {
			*info[i].Val = "mutated"
		}
		if info[i].Compiled != nil {
			*info[i].Compiled = "mutated"
		}
	}
	again := secret.Conninfo()
	if again[0].Keyword != "service" || again[0].EnvVar == nil || *again[0].EnvVar != "PGSERVICE" || secret.Host() != host {
		t.Error("Conninfo metadata aliases stored options")
	}
	for _, o := range again {
		if o.Keyword == "host" && (o.Val == nil || *o.Val != host) {
			t.Error("Conninfo value aliases stored options")
		}
		if o.Keyword == "port" && (o.Compiled == nil || *o.Compiled != "5432") {
			t.Error("compiled default mutated")
		}
	}
	t.Run("large_startup", func(t *testing.T) {
		host := testHost(t)
		path := strings.Repeat("a", 1048577)
		done := make(chan *Conn, 1)
		joined := make(chan struct{})
		go func() {
			defer close(joined)
			done <- Connect("host=" + host + " dbname=app user=alice options='-c search_path=" + path + "'")
		}()
		var large *Conn
		t.Cleanup(func() {
			if large == nil {
				large = <-done
			}
			<-joined
			large.Close()
		})
		select {
		case large = <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("Connect blocked before first pull")
		}
		if large.Status() != ConnectionOK || large.params["search_path"] != path || large.async != asyncIdle || fdIsReadable(large.Socket()) {
			t.Errorf("large startup incomplete: %s", large.ErrorMessage())
		}
	})
}

func TestSPQTransportConnectFailure(t *testing.T) {
	for _, tc := range []struct {
		name, input, want string
		exact             bool
	}{
		{"parse", "nonsense", "missing \"=\" after \"nonsense\" in connection info string\n", true},
		{"resolve", "port=0", "invalid port number: \"0\"\n", true},
		{"encoding", "client_encoding=NOPE", `FATAL:  invalid value for parameter "client_encoding": "NOPE"`, false},
		{"setting", "options='-c nosuchsetting=1'", "unrecognized configuration parameter", false},
		{"option", "options='bogus'", "FATAL:  unsupported startup option", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := testHost(t)
			input := "host=" + host + " " + tc.input
			if tc.name == "parse" || tc.name == "resolve" {
				input = tc.input
			}
			c := Connect(input)
			t.Cleanup(c.Close)
			if c.Status() != ConnectionBad || c.Socket() != -1 || c.CancelFD() != -1 || c.link.Load() != nil || c.cl != nil || c.cancelR != nil || c.cancelDone != nil {
				t.Error("failed connection retained owners")
			}
			transportResourcesRetired(t, c)
			if tc.exact {
				if c.ErrorMessage() != tc.want {
					t.Errorf("error=%q want %q", c.ErrorMessage(), tc.want)
				}
			} else {
				if !strings.Contains(c.ErrorMessage(), tc.want) || !strings.HasPrefix(c.ErrorMessage(), "connection to server at \""+host+"\", port 5432 failed: ") {
					t.Errorf("error=%q", c.ErrorMessage())
				}
			}
			c.Close()
			transportResourcesRetired(t, c)
			c.Close()
			if err := dropCluster(host + ":5432"); err != nil {
				t.Error(err)
			}
			transportResourcesRetired(t, c)
		})
	}
	t.Run("nologin", func(t *testing.T) {
		host := testHost(t)
		cl := clusterTestGet(t, host+":5432")
		if err := cl.bootstrap(context.Background(), "CREATE ROLE transport_nologin NOLOGIN"); err != nil {
			t.Fatal(err)
		}
		es, _, _, err := cl.admit(context.Background(), "transport_nologin", "app", nil)
		if es != nil {
			clusterTestEnd(t, es)
			t.Error("NOLOGIN admitted native session")
		}
		clusterTestDiagnostic(t, err, "FATAL", "28000", `role "transport_nologin" is not permitted to log in`)
		c := Connect("host=" + host + " dbname=app user=transport_nologin")
		t.Cleanup(c.Close)
		want := "connection to server at \"" + host + "\", port 5432 failed: FATAL:  role \"transport_nologin\" is not permitted to log in\n"
		if c.Status() != ConnectionBad || c.ErrorMessage() != want {
			t.Errorf("NOLOGIN=%q want %q", c.ErrorMessage(), want)
		}
		if c.Socket() != -1 || c.CancelFD() != -1 || c.link.Load() != nil || c.cl != nil {
			t.Error("NOLOGIN retained ownership")
		}
		c.Close()
		c.Close()
	})
	for _, cancel := range []bool{false, true} {
		for _, recovering := range []bool{false, true} {
			name := "descriptor_only"
			if cancel {
				name = "cancel_reader_duplicate_writer"
			}
			if recovering {
				name += "_panic"
			}
			t.Run(name, func(t *testing.T) {
				c, fds, done := transportPartial(t, cancel)
				duplicate := -1
				if cancel {
					var err error
					duplicate, err = syscall.Dup(c.cancelW)
					if err != nil {
						t.Fatal(err)
					}
					defer syscall.Close(duplicate)
				}
				if recovering {
					func() { defer c.recoverCall(); panic("partial witness") }()
					if !c.lost || c.Status() != ConnectionBad || c.ErrorMessage() != "libspq: internal error: partial witness\n" {
						t.Errorf("recovery=%q", c.ErrorMessage())
					}
				} else {
					c.Close()
				}
				transportResourcesRetired(t, c)
				if cancel {
					if done == nil {
						t.Error("partial cancellation reader completion absent")
					} else {
						select {
						case <-done:
						default:
							t.Error("partial cancellation reader not completed when retirement returned")
						}
					}
				}
				transportBadFDs(t, fds...)
				c.Close()
				transportResourcesRetired(t, c)
				c.Close()
				transportResourcesRetired(t, c)
			})
		}
	}
	t.Run("preworker_native_end", func(t *testing.T) {
		c, l := transportUnstarted(t)
		cl := c.cl
		cancelDone := c.cancelDone
		fds := []int{c.in.appFD, c.in.workFD, int(c.cancelR.Fd()), c.cancelW}
		l.es.RequestEnd(session.Terminated)
		if err := l.es.WaitEnd(context.Background()); err != nil {
			t.Error(err)
		}
		if err := c.startLink(l, nil); err == nil {
			t.Error("startup accepted ended native session")
		}
		transportJoined(t, "watcher", l.watchDone)
		transportJoined(t, "native", l.es.Completed)
		if c.link.Load() != nil || c.cl != nil || cl.open != 0 {
			t.Error("failed startup ownership retained")
		}
		c.Close()
		c.Close()
		transportJoined(t, "cancel", cancelDone)
		transportBadFDs(t, fds...)
	})
	t.Run("preworker_panic", func(t *testing.T) {
		c, l := transportUnstarted(t)
		cl := c.cl
		done := c.cancelDone
		fds := []int{c.in.appFD, c.in.workFD, int(c.cancelR.Fd()), c.cancelW}
		func() { defer c.recoverCall(); panic("native setup witness") }()
		transportJoined(t, "watcher", l.watchDone)
		transportJoined(t, "native", l.es.Completed)
		transportJoined(t, "cancel", done)
		if c.Status() != ConnectionBad || !c.lost || c.ErrorMessage() != "libspq: internal error: native setup witness\n" || c.link.Load() != nil || c.cl != nil || cl.open != 0 {
			t.Error("native panic recovery retained owners or diagnostic")
		}
		transportBadFDs(t, fds...)
		c.Close()
		c.Close()
	})
}

func TestSPQTransportClose(t *testing.T) {
	t.Run("idle", func(t *testing.T) {
		c := openTest(t)
		l := c.link.Load()
		done := c.cancelDone
		fds := []int{c.in.appFD, c.in.workFD, int(c.cancelR.Fd()), c.cancelW}
		c.Close()
		transportResourcesRetired(t, c)
		transportRetired(t, c, l, done)
		transportNoFatal(t, c, l)
		if c.Socket() != -1 || c.CancelFD() != -1 {
			t.Error("closed descriptors exported")
		}
		transportBadFDs(t, fds...)
		c.Close()
		transportResourcesRetired(t, c)
	})
	t.Run("running", func(t *testing.T) {
		c := openTest(t)
		l := c.link.Load()
		done := c.cancelDone
		l.outbox <- pgsession.Message{Tag: 'Q', Body: appendQuery(nil, "select pg_sleep(30)")}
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
		closed := make(chan struct{})
		go func() { c.Close(); close(closed) }()
		t.Cleanup(func() { transportJoined(t, "Close", closed) })
		transportJoined(t, "Close", closed)
		transportRetired(t, c, l, done)
		transportNoFatal(t, c, l)
	})
	for _, engineEnd := range []bool{false, true} {
		name := "close_full_inbox"
		if engineEnd {
			name = "engine_end_full_inbox"
		}
		t.Run(name, func(t *testing.T) {
			c := openTest(t)
			l := c.link.Load()
			cl := c.cl
			done := c.cancelDone
			fds := []int{c.in.appFD, c.in.workFD, int(c.cancelR.Fd()), c.cancelW}
			waiting := make(chan struct{}, 1)
			c.in.mu.Lock()
			c.in.space = sync.NewCond(&inboxWaitLocker{mu: &c.in.mu, waiting: waiting})
			c.in.mu.Unlock()
			t.Cleanup(func() { c.in.setClosing(true); c.Close() })
			l.outbox <- pgsession.Message{Tag: 'Q', Body: appendQuery(nil, "select generate_series(1,200000)")}
			select {
			case <-waiting:
			case <-time.After(10 * time.Second):
				t.Fatal("real result never blocked on inbox capacity")
			}
			c.in.mu.Lock()
			c.in.mu.Unlock()
			select {
			case <-l.workerDone:
				t.Fatal("worker exited before blocked push release")
			default:
			}
			if engineEnd {
				l.es.Mu.Lock()
				l.es.TerminateLocked()
				l.es.Mu.Unlock()
				transportTerminal(t, c, l, "57P01", "terminating connection due to administrator command")
				if !l.sess.FatalAttempted() || cl.open != 1 || l.slot.Cancel(session.UserCancelCause) {
					t.Error("engine end lost fatal latch/attachment/slot completion")
				}
				c.Close()
				if cl.open != 0 {
					t.Error("Close did not detach")
				}
			} else {
				closed := make(chan struct{})
				go func() { c.Close(); close(closed) }()
				t.Cleanup(func() { transportJoined(t, "Close", closed) })
				transportJoined(t, "Close", closed)
				transportNoFatal(t, c, l)
			}
			transportRetired(t, c, l, done)
			transportBadFDs(t, fds...)
		})
	}
	t.Run("autonomous_transport_exit", func(t *testing.T) {
		c := openTest(t)
		l := c.link.Load()
		cl := c.cl
		l.outbox <- pgsession.Message{Tag: '?'}
		transportTerminal(t, c, l, "", "")
		if cl.open != 1 {
			t.Error("worker detached application owner")
		}
		c.Close()
		if cl.open != 0 {
			t.Error("Close did not detach")
		}
	})
	t.Run("dispatch_panic", func(t *testing.T) {
		c, l := transportUnstarted(t)
		p := &transportPanic{transport: transport{l}}
		l.sess = pgsession.New(pgsession.Config{Session: l.es, Context: l.ctx, Transport: p})
		if err := c.startLink(l, nil); err != nil {
			t.Fatal(err)
		}
		l.outbox <- pgsession.Message{Tag: 'Q', Body: appendQuery(nil, "select 1")}
		transportTerminal(t, c, l, "XX000", "libspq: internal error: dispatch witness")
		if !p.fired {
			t.Error("fault never reached actual row-description Send")
		}
		c.Close()
		c.Close()
	})
	t.Run("fatal_attempt_not_retried", func(t *testing.T) {
		c, l := transportUnstarted(t)
		fatal := &sqlstate.Error{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: "57P01", Message: "fatal attempt witness"}
		l.closing.Store(true)
		if err := l.sess.WriteSQLError(l.ctx, "", fatal); err == nil {
			t.Error("closing BeginFatal accepted")
		}
		if !l.sess.FatalAttempted() || l.sess.FatalSent() {
			t.Error("failed fatal attempt not latched")
		}
		l.closing.Store(false)
		l.fatal(fatal)
		moved, _ := c.in.take()
		for _, m := range moved {
			if m.tag == 'E' {
				t.Error("failed fatal output retried")
			}
		}
		c.stopSession()
		transportJoined(t, "watcher", l.watchDone)
		transportJoined(t, "native", l.es.Completed)
	})
}

func TestSPQTransportRawQuery(t *testing.T) {
	c := openTest(t)
	c.link.Load().outbox <- pgsession.Message{Tag: 'Q', Body: appendQuery(nil, "select 1")}
	ready := false
	for !ready {
		waitReadable(t, c)
		c.pull()
		for _, m := range c.rbuf {
			if m.tag == 'Z' {
				ready = true
			}
		}
	}
	var tags []byte
	for _, m := range c.rbuf {
		tags = append(tags, m.tag)
	}
	if string(tags) != "TDCZ" {
		t.Fatalf("tags=%q", tags)
	}
	fields, err := decodeRowDescription(c.rbuf[0].body)
	if err != nil || len(fields) != 1 || fields[0].TypeOID != 23 || fields[0].TypeSize != 4 || fields[0].Format != 0 {
		t.Fatalf("row description=%+v, %v", fields, err)
	}
	if err := checkDataRow(c.rbuf[1].body, 1); err != nil {
		t.Error(err)
	}
	if !bytes.Equal(c.rbuf[1].body, tDataRow([]byte("1"))) {
		t.Errorf("row=%x", c.rbuf[1].body)
	}
	command, err := decodeString(c.rbuf[2].body)
	if err != nil || command != "SELECT 1" {
		t.Errorf("command=%q %v", command, err)
	}
	status, err := decodeReadyForQuery(c.rbuf[3].body)
	if err != nil || status != TransIdle {
		t.Errorf("ready=%v %v", status, err)
	}
}

func TestSPQConnEscape(t *testing.T) {
	oldEncoding, oldStrings := staticEncoding.Load(), staticStdStrings.Load()
	t.Cleanup(func() { staticEncoding.Store(oldEncoding); staticStdStrings.Store(oldStrings) })
	c := openTest(t)
	if got, ok := c.EscapeLiteral([]byte("a'b")); !ok || string(got) != "'a''b'" {
		t.Errorf("literal=%q,%v", got, ok)
	}
	if got, ok := c.EscapeIdentifier([]byte("a\"b")); !ok || string(got) != "\"a\"\"b\"" {
		t.Errorf("identifier=%q,%v", got, ok)
	}
	for _, tc := range []struct {
		input []byte
		want  string
	}{{[]byte{0xff}, "invalid multibyte character\n"}, {[]byte{0xe2, 0x82}, "incomplete multibyte character\n"}, {[]byte{0xc2, 0xa2, 0xe2, 0x82}, "invalid multibyte character\n"}} {
		got, ok := c.EscapeLiteral(tc.input)
		if ok || got != nil || c.ErrorMessage() != tc.want {
			t.Errorf("invalid literal=%x,%v,%q", got, ok, c.ErrorMessage())
		}
		if _, ok := c.EscapeLiteral([]byte("ok")); !ok || c.ErrorMessage() != "" {
			t.Error("successful escape did not clear error")
		}
	}
	got, ok := c.EscapeStringConn([]byte{0xff, 0x27})
	if ok || !bytes.Equal(got, []byte{0xc0, 0x20, 0x27, 0x27}) || c.ErrorMessage() != "invalid multibyte character\n" {
		t.Errorf("string invalid=%x,%v,%q", got, ok, c.ErrorMessage())
	}
	if got, ok := c.EscapeStringConn([]byte("a'b\\c")); !ok || string(got) != "a''b\\c" || c.ErrorMessage() != "" {
		t.Errorf("string=%q,%v", got, ok)
	}
	if got := c.EscapeByteaConn([]byte{0, 0x27, 0x5c, 0xff}); string(got) != `\x00275cff` {
		t.Errorf("bytea=%q", got)
	}
	off := Connect("host=" + testHost(t) + " dbname=app user=alice options='-c standard_conforming_strings=off'")
	t.Cleanup(off.Close)
	if off.Status() != ConnectionOK {
		t.Fatal(off.ErrorMessage())
	}
	if got := off.EscapeByteaConn([]byte{0, 0x27, 0x5c, 0xff}); string(got) != `\\x00275cff` {
		t.Errorf("off bytea=%q", got)
	}
	if got, ok := off.EscapeStringConn([]byte("a'b\\c")); !ok || string(got) != "a''b\\\\c" {
		t.Errorf("off string=%q,%v", got, ok)
	}
	latin := Connect("host=" + testHost(t) + " dbname=app user=alice client_encoding=LATIN1")
	t.Cleanup(latin.Close)
	if latin.Status() != ConnectionOK {
		t.Fatal(latin.ErrorMessage())
	}
	if got, ok := latin.EscapeLiteral([]byte{0xff}); !ok || !bytes.Equal(got, []byte{0x27, 0xff, 0x27}) {
		t.Errorf("LATIN1=%x,%v", got, ok)
	}
	c.errMsg = []byte("preserved\n")
	c.cmdActive = true
	if _, ok := c.EscapeLiteral([]byte("ok")); !ok || c.ErrorMessage() != "preserved\n" {
		t.Error("active command error cleared")
	}
	c.cmdActive = false
	for _, std := range []bool{true, false} {
		staticEncoding.Store(6)
		staticStdStrings.Store(std)
		if got := EscapeStringStatic([]byte{0xff, 0x27}); !bytes.Equal(got, []byte{0xc0, 0x20, 0x27, 0x27}) {
			t.Errorf("static marker=%x", got)
		}
		want := "a''b\\c"
		zero, slash := `\000`, `\\`
		if !std {
			want = "a''b\\\\c"
			zero, slash = `\\000`, `\\\\`
		}
		if got := EscapeStringStatic([]byte("a'b\\c")); string(got) != want {
			t.Errorf("static string=%q want %q", got, want)
		}
		if got := EscapeByteaStatic([]byte{0}); string(got) != zero {
			t.Errorf("static zero=%q want %q", got, zero)
		}
		if got := EscapeByteaStatic([]byte{0x5c}); string(got) != slash {
			t.Errorf("static slash=%q want %q", got, slash)
		}
		staticEncoding.Store(8)
		if got := EscapeStringStatic([]byte{0xff}); !bytes.Equal(got, []byte{0xff}) {
			t.Errorf("static LATIN1=%x", got)
		}
	}
}
