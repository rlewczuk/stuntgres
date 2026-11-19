//go:build linux

package spq

import (
	"bytes"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"stuntgres/internal/engine/session"
	"stuntgres/internal/pgsession"
)

func copyOpen(t *testing.T) *Conn {
	t.Helper()
	c := openTest(t)
	extendedExec(t, c, "create table t(a int, b text)", CommandOK, TransIdle)
	return c
}

func copyStart(t *testing.T, c *Conn, sql string, extended bool, want ExecStatus) *Result {
	t.Helper()
	var ok bool
	if extended {
		ok = c.SendQueryParams(&sql, 0, nil, nil, 0)
	} else {
		ok = c.SendQuery(&sql)
	}
	if !ok {
		t.Fatal(c.ErrorMessage())
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if time.Now().After(deadline) {
			t.Fatal("initial COPY result deadline")
		}
		r, wb := c.GetResult()
		if wb {
			waitReadable(t, c)
			continue
		}
		if r == nil || r.Status() != want {
			t.Fatalf("initial COPY result=%v want=%v", r, want)
		}
		return r
	}
}

func copyFinal(t *testing.T, c *Conn, status ExecStatus, tag string) *Result {
	t.Helper()
	rs := collect(t, c)
	if len(rs) != 1 || rs[0].Status() != status {
		t.Fatalf("final results=%v want one %v", rs, status)
	}
	if rs[0].CmdStatus() != tag {
		t.Fatalf("tag=%q want=%q", rs[0].CmdStatus(), tag)
	}
	extendedIdle(t, c, TransIdle)
	return rs[0]
}

func copyReuse(t *testing.T, c *Conn) {
	t.Helper()
	extendedValues(t, extendedExec(t, c, "select 1", TuplesOK, TransIdle), "1")
}

func copyCount(t *testing.T, c *Conn, table, count string) {
	t.Helper()
	extendedValues(t, extendedExec(t, c, "select count(*) from "+table, TuplesOK, TransIdle), count)
}

func copySynthetic(t *testing.T, state asyncStatus) *Conn {
	t.Helper()
	c := stateTestConn(t)
	c.async = state
	c.in.space = sync.NewCond(&c.in.mu)
	c.in.appFD, c.in.workFD = -1, -1
	return c
}

func copyOutbox(c *Conn, capacity int) *link {
	l := &link{c: c, outbox: make(chan pgsession.Message, capacity), workerDone: make(chan struct{})}
	c.link.Store(l)
	return l
}

func TestSPQCopyIn(t *testing.T) {
	t.Run("split records", func(t *testing.T) {
		c := copyOpen(t)
		r := copyStart(t, c, "copy t from stdin", false, CopyIn)
		if r.NFields() != 2 || r.Binary() || r.Fields()[0].Format != 0 || r.Fields()[1].Format != 0 {
			t.Fatalf("COPY metadata=%v binary=%v", r.Fields(), r.Binary())
		}
		r, wb := c.GetResult()
		if wb || r == nil || r.Status() != CopyIn {
			t.Fatal("COPY status did not repeat")
		}
		for _, piece := range []string{"1\tal", "pha\n2\t", "beta\n"} {
			if rc := c.PutCopyData([]byte(piece)); rc != 1 {
				t.Fatalf("data=%d: %s", rc, c.ErrorMessage())
			}
		}
		if c.PutCopyEnd(nil) != 1 {
			t.Fatal(c.ErrorMessage())
		}
		copyFinal(t, c, CommandOK, "COPY 2")
		r = extendedExec(t, c, "select a,b from t order by a", TuplesOK, TransIdle)
		if r.NTuples() != 2 || r.NFields() != 2 {
			t.Fatalf("shape=%d/%d", r.NTuples(), r.NFields())
		}
		for row, values := range [][]string{{"1", "alpha"}, {"2", "beta"}} {
			for col, want := range values {
				got, null := r.Value(row, col)
				if null || string(got) != want {
					t.Fatalf("cell %d/%d=%q null=%v", row, col, got, null)
				}
			}
		}
		copyReuse(t, c)
	})
	t.Run("owned input and empty data", func(t *testing.T) {
		c := copySynthetic(t, asyncCopyIn)
		l := copyOutbox(c, 2)
		data := []byte("1\ta\n")
		if c.PutCopyData(data) != 1 {
			t.Fatal(c.ErrorMessage())
		}
		m := <-l.outbox
		if m.Tag != 'd' || string(m.Body) != "1\ta\n" || &m.Body[0] == &data[0] {
			t.Fatalf("unowned data=%v", m)
		}
		data[0] = '9'
		if string(m.Body) != "1\ta\n" {
			t.Fatal("caller mutation changed queued data")
		}
		if c.PutCopyData(nil) != 1 || c.PutCopyData([]byte{}) != 1 || len(l.outbox) != 0 {
			t.Fatal("empty data sent a frame")
		}
	})
	t.Run("cancel", func(t *testing.T) {
		c := copyOpen(t)
		copyStart(t, c, "copy t from stdin", false, CopyIn)
		if !c.link.Load().slot.Cancel(session.UserCancelCause) {
			t.Fatal("COPY command not registered")
		}
		if c.PutCopyData([]byte("1\ta\n")) != 1 || c.PutCopyEnd(nil) != 1 {
			t.Fatal(c.ErrorMessage())
		}
		r := copyFinal(t, c, FatalError, "")
		extendedError(t, r, "57014", "canceling statement due to user request")
		copyCount(t, c, "t", "0")
		copyReuse(t, c)
	})
	t.Run("close input", func(t *testing.T) {
		c := copyOpen(t)
		copyStart(t, c, "copy t from stdin", false, CopyIn)
		copyClose(t, c)
	})
}

func TestSPQCopyInFail(t *testing.T) {
	c := copyOpen(t)
	copyStart(t, c, "copy t from stdin", false, CopyIn)
	if c.PutCopyData([]byte("1\ta\n")) != 1 {
		t.Fatal(c.ErrorMessage())
	}
	stop := "stop"
	if c.PutCopyEnd(&stop) != 1 {
		t.Fatal(c.ErrorMessage())
	}
	r := copyFinal(t, c, FatalError, "")
	extendedError(t, r, "57014", "COPY from stdin failed: stop")
	copyCount(t, c, "t", "0")
	copyReuse(t, c)
}

func TestSPQCopyInServerError(t *testing.T) {
	c := copyOpen(t)
	copyStart(t, c, "copy t from stdin", false, CopyIn)
	if c.PutCopyData([]byte("bad\tx\n")) != 1 {
		t.Fatal(c.ErrorMessage())
	}
	if c.PutCopyEnd(nil) != 1 {
		t.Fatal(c.ErrorMessage())
	}
	r := copyFinal(t, c, FatalError, "")
	extendedError(t, r, "22P02", `invalid input syntax for type integer: "bad"`)
	// Inject bounded stray frontend frames after the server failure. A subsequent
	// query must pass them, proving the worker drains rather than stalls.
	l := c.link.Load()
	for _, m := range []pgsession.Message{{Tag: 'd', Body: []byte("2\textra\n")}, {Tag: 'c'}} {
		select {
		case l.outbox <- m:
		case <-time.After(10 * time.Second):
			t.Fatal("stray-frame drain deadline")
		}
	}
	copyCount(t, c, "t", "0")
	copyReuse(t, c)
}

func TestSPQCopyOut(t *testing.T) {
	t.Run("rows", func(t *testing.T) {
		c := copyOpen(t)
		extendedExec(t, c, "insert into t values(1,'a'),(2,'bb'),(3,'ccc')", CommandOK, TransIdle)
		copyStart(t, c, "copy t to stdout", false, CopyOut)
		got := map[string]int{}
		var retained []byte
		for {
			row, rc := c.GetCopyData()
			if rc == 0 {
				waitReadable(t, c)
				continue
			}
			if rc == -1 {
				if row != nil {
					t.Fatal("terminal row")
				}
				break
			}
			if rc <= 0 || rc != len(row) {
				t.Fatalf("row=%q rc=%d", row, rc)
			}
			got[string(row)]++
			if retained == nil {
				retained = row
			}
		}
		if !reflect.DeepEqual(got, map[string]int{"1\ta\n": 1, "2\tbb\n": 1, "3\tccc\n": 1}) {
			t.Fatalf("rows=%v", got)
		}
		copyFinal(t, c, CommandOK, "COPY 3")
		copyReuse(t, c)
		want := string(retained)
		copyClose(t, c)
		if string(retained) != want {
			t.Fatal("retained row changed after reads/Close")
		}
	})
	t.Run("receive table", copyReceiveTable)
	t.Run("malformed", copyMalformed)
	t.Run("empty and dead", func(t *testing.T) {
		c := copySynthetic(t, asyncCopyOut)
		if row, rc := c.GetCopyData(); row != nil || rc != 0 {
			t.Fatalf("empty=%q/%d", row, rc)
		}
		body := []byte("last\n")
		c.in.q = []message{{'d', body}}
		c.in.dead = true
		row, rc := c.GetCopyData()
		if rc != 5 || &row[0] != &body[0] {
			t.Fatalf("queued dead row=%q/%d", row, rc)
		}
		if row, rc = c.GetCopyData(); row != nil || rc != -2 || c.Status() != ConnectionBad {
			t.Fatalf("dead=%q/%d", row, rc)
		}
		text := c.ErrorMessage()
		if text != copyLostText {
			t.Fatalf("loss=%q", text)
		}
		if _, rc = c.GetCopyData(); rc != -2 || c.ErrorMessage() != text {
			t.Fatal("duplicate connection loss")
		}
	})
	t.Run("close blocked producer", func(t *testing.T) {
		c := copyOpen(t)
		extendedExec(t, c, "insert into t select i,repeat('x',65535) from generate_series(1,200) i", CommandOK, TransIdle)
		waiting := make(chan struct{}, 1)
		c.in.mu.Lock()
		c.in.space = sync.NewCond(&inboxWaitLocker{mu: &c.in.mu, waiting: waiting})
		c.in.mu.Unlock()
		copyStart(t, c, "copy t to stdout", false, CopyOut)
		select {
		case <-waiting:
		case <-time.After(10 * time.Second):
			t.Fatal("COPY producer did not block")
		}
		c.in.mu.Lock()
		c.in.mu.Unlock()
		copyClose(t, c)
	})
	t.Run("native termination", func(t *testing.T) {
		host := testHost(t)
		c, killer := openTestAt(t, host), openTestAt(t, host)
		extendedExec(t, c, "create table t(a int,b text)", CommandOK, TransIdle)
		extendedExec(t, c, "insert into t select i,repeat('x',65535) from generate_series(1,200) i", CommandOK, TransIdle)
		copyStart(t, c, "copy t to stdout", false, CopyOut)
		extendedValues(t, extendedExec(t, killer, fmt.Sprintf("select pg_terminate_backend(%d)", c.BackendPID()), TuplesOK, TransIdle), "t")
		for {
			row, rc := c.GetCopyData()
			if rc > 0 {
				if rc != len(row) {
					t.Fatal("row length")
				}
				continue
			}
			if rc == 0 {
				waitReadable(t, c)
				continue
			}
			if row != nil || (rc != -1 && rc != -2) {
				t.Fatalf("termination=%q/%d", row, rc)
			}
			if rc == -2 && c.Status() != ConnectionBad {
				t.Fatalf("COPY failure without connection loss: %s", c.ErrorMessage())
			}
			break
		}
		rs := collect(t, c)
		if len(rs) == 0 {
			t.Fatal("missing termination result")
		}
		found := false
		for _, r := range rs {
			if code, ok := r.ErrorField('C'); ok && code == "57P01" {
				found = true
			}
		}
		if !found || c.Status() != ConnectionBad {
			t.Fatalf("termination results=%v status=%v", rs, c.Status())
		}
	})
}

func copyReceiveTable(t *testing.T) {
	c := copySynthetic(t, asyncCopyOut)
	body := []byte("owned\n")
	c.rbuf = []message{
		{'A', tNotification(42, "events", "payload")},
		{'N', tError(ErrorField{'S', "NOTICE"}, ErrorField{'C', "00000"}, ErrorField{'M', "first"})},
		{'N', tError(ErrorField{'S', "NOTICE"}, ErrorField{'C', "00000"}, ErrorField{'M', "second"})},
		{'S', tParameterStatus("client_encoding", "LATIN1")},
		{'S', tParameterStatus("standard_conforming_strings", "off")},
		{'d', nil}, {'d', body}, {'c', nil}, {'C', tCommandComplete("COPY 1")}, {'Z', tReady('I')},
	}
	row, rc := c.GetCopyData()
	if rc != 6 || string(row) != "owned\n" || &row[0] != &body[0] {
		t.Fatalf("row=%q/%d", row, rc)
	}
	if len(c.notifies) != 1 || *c.notifies[0] != (Notification{Channel: "events", BackendPID: 42, Payload: "payload"}) {
		t.Fatalf("notifications=%v", c.notifies)
	}
	notices := c.TakeNotices()
	if len(notices) != 2 {
		t.Fatalf("notices=%v", notices)
	}
	for i, want := range []string{"first", "second"} {
		extendedError(t, notices[i], "00000", want)
	}
	if c.params["client_encoding"] != "LATIN1" || c.clientEnc != 8 || staticEncoding.Load() != 8 || c.params["standard_conforming_strings"] != "off" || c.stdStrings || staticStdStrings.Load() {
		t.Fatal("parameter side effects")
	}
	if data, n := c.GetCopyData(); data != nil || n != -1 || c.async != asyncBusy {
		t.Fatalf("done=%q/%d", data, n)
	}
	if len(c.rbuf) != 2 || c.rbuf[0].tag != 'C' || c.rbuf[1].tag != 'Z' {
		t.Fatalf("final messages=%v", c.rbuf)
	}
	copyFinal(t, c, CommandOK, "COPY 1")
	if string(row) != "owned\n" {
		t.Fatal("row changed during final reads")
	}
	t.Run("unexpected error retained", func(t *testing.T) {
		c := copySynthetic(t, asyncCopyOut)
		c.rbuf = []message{{'E', tError(ErrorField{'S', "ERROR"}, ErrorField{'C', "22000"}, ErrorField{'M', "literal failure"})}, {'Z', tReady('I')}}
		body := c.rbuf[0].body
		if row, rc := c.GetCopyData(); row != nil || rc != -1 || len(c.rbuf) != 2 || &c.rbuf[0].body[0] != &body[0] {
			t.Fatal("unexpected E consumed")
		}
		extendedError(t, copyFinal(t, c, FatalError, ""), "22000", "literal failure")
	})
}

func copyMalformed(t *testing.T) {
	for _, tc := range []struct {
		tag  byte
		body []byte
	}{{'A', []byte{0}}, {'N', []byte{'M'}}, {'S', []byte{'n', 0}}} {
		t.Run(string(tc.tag), func(t *testing.T) {
			c := copySynthetic(t, asyncCopyOut)
			c.rbuf = []message{{tc.tag, tc.body}, {'d', []byte("untouched")}}
			want := fmt.Sprintf("message contents do not agree with length in message type %q\n", string(tc.tag))
			if row, rc := c.GetCopyData(); row != nil || rc != -2 {
				t.Fatalf("malformed=%q/%d", row, rc)
			}
			if c.ErrorMessage() != want || c.async != asyncReady || !c.errorResult || len(c.rbuf) != 1 || c.rbuf[0].tag != 'd' || string(c.rbuf[0].body) != "untouched" {
				t.Fatalf("malformed state async=%v error=%q remaining=%v", c.async, c.ErrorMessage(), c.rbuf)
			}
			if len(c.notifies) != 0 || len(c.notices) != 0 || len(c.params) != 0 {
				t.Fatal("partial decoder side effect")
			}
			r, wb := c.GetResult()
			if wb || r == nil || r.Status() != FatalError || r.ErrorMessage() != want {
				t.Fatalf("lost fatal result=%v wb=%v", r, wb)
			}
		})
	}
}

func TestSPQCopyExtended(t *testing.T) {
	t.Run("engine sync", func(t *testing.T) {
		c := copyOpen(t)
		copyStart(t, c, "copy t from stdin", true, CopyIn)
		if c.PutCopyData([]byte("1\tone\n")) != 1 || c.PutCopyEnd(nil) != 1 {
			t.Fatal(c.ErrorMessage())
		}
		copyFinal(t, c, CommandOK, "COPY 1")
		if notices := c.TakeNotices(); notices != nil {
			t.Fatalf("extra Sync notices=%v", notices)
		}
		copyReuse(t, c)
	})
	t.Run("literal end frames", func(t *testing.T) {
		stop, empty := "stop", ""
		for _, class := range []cmdClass{cmdNone, cmdStartup, cmdSimple, cmdExtended, cmdPrepare, cmdDescribe, cmdClose} {
			for _, tc := range []struct {
				name string
				text *string
				tag  byte
				body string
			}{{"done", nil, 'c', ""}, {"fail", &stop, 'f', "stop\x00"}, {"empty fail", &empty, 'f', "\x00"}} {
				t.Run(fmt.Sprintf("%d/%s", class, tc.name), func(t *testing.T) {
					c := copySynthetic(t, asyncCopyIn)
					c.cmd = class
					l := copyOutbox(c, 2)
					if c.PutCopyEnd(tc.text) != 1 || c.async != asyncBusy {
						t.Fatal("end transition")
					}
					m := <-l.outbox
					if m.Tag != tc.tag || string(m.Body) != tc.body {
						t.Fatalf("end frame=%v", m)
					}
					if class != cmdSimple {
						m = <-l.outbox
						if m.Tag != 'S' || len(m.Body) != 0 {
							t.Fatalf("Sync=%v", m)
						}
					}
					if len(l.outbox) != 0 {
						t.Fatal("extra frame")
					}
				})
			}
		}
	})
}

func TestSPQCopyExecStart(t *testing.T) {
	for _, output := range []bool{false, true} {
		t.Run(fmt.Sprintf("output=%v", output), func(t *testing.T) {
			c := copyOpen(t)
			if output {
				extendedExec(t, c, "insert into t values(1,'a'),(2,'b')", CommandOK, TransIdle)
				copyStart(t, c, "copy t to stdout", false, CopyOut)
			} else {
				copyStart(t, c, "copy t from stdin", false, CopyIn)
			}
			extendedValues(t, extendedExec(t, c, "select 1", TuplesOK, TransIdle), "1")
			copyReuse(t, c)
		})
	}
}

func TestSPQCopyWrongState(t *testing.T) {
	for _, method := range []string{"data", "end", "get"} {
		t.Run(method, func(t *testing.T) {
			c := copyOpen(t)
			switch method {
			case "data":
				if c.PutCopyData([]byte("x")) != -1 {
					t.Fatal("data return")
				}
			case "end":
				if c.PutCopyEnd(nil) != -1 {
					t.Fatal("end return")
				}
			case "get":
				if row, rc := c.GetCopyData(); row != nil || rc != -2 {
					t.Fatal("get return")
				}
			}
			if c.ErrorMessage() != "no COPY in progress\n" {
				t.Fatalf("diagnostic=%q", c.ErrorMessage())
			}
		})
	}
	t.Run("send death", func(t *testing.T) {
		for _, full := range []bool{false, true} {
			for _, end := range []bool{false, true} {
				t.Run(fmt.Sprintf("full=%v/end=%v", full, end), func(t *testing.T) {
					c := copySynthetic(t, asyncCopyIn)
					if full {
						l := copyOutbox(c, 1)
						l.outbox <- pgsession.Message{Tag: 'd'}
						close(l.workerDone)
					}
					call := func() int {
						if end {
							return c.PutCopyEnd(nil)
						}
						return c.PutCopyData([]byte("x"))
					}
					if call() != -1 || c.Status() != ConnectionBad || c.ErrorMessage() != copyLostText {
						t.Fatalf("death=%q", c.ErrorMessage())
					}
					if call() != -1 || c.ErrorMessage() != copyLostText {
						t.Fatal("connection loss appended twice")
					}
					r, wb := c.GetResult()
					if wb || r == nil || r.Status() != FatalError || r.ErrorMessage() != copyLostText {
						t.Fatalf("loss result=%v wb=%v", r, wb)
					}
				})
			}
		}
	})
}

const copyLostText = "server closed the connection unexpectedly\n\tThis probably means the server terminated abnormally\n\tbefore or while processing the request.\n"

func TestSPQCopyBackpressure(t *testing.T) {
	t.Run("engine", func(t *testing.T) {
		c := copyOpen(t)
		extendedExec(t, c, "create table pieces(v text)", CommandOK, TransIdle)
		copyStart(t, c, "copy pieces from stdin", false, CopyIn)
		piece := append(bytes.Repeat([]byte{'7'}, 65535), '\n')
		for i := range 200 {
			if c.PutCopyData(piece) != 1 {
				t.Fatalf("piece %d: %s", i, c.ErrorMessage())
			}
		}
		if c.PutCopyEnd(nil) != 1 {
			t.Fatal(c.ErrorMessage())
		}
		copyFinal(t, c, CommandOK, "COPY 200")
		copyCount(t, c, "pieces", "200")
		copyReuse(t, c)
	})
	t.Run("full channel release", func(t *testing.T) {
		c := copySynthetic(t, asyncCopyIn)
		l := copyOutbox(c, 1)
		l.outbox <- pgsession.Message{Tag: 'd', Body: []byte("first")}
		started, done := make(chan struct{}), make(chan int, 1)
		go func() { close(started); done <- c.PutCopyData([]byte("second")) }()
		<-started
		select {
		case rc := <-done:
			t.Fatalf("full send returned %d", rc)
		default:
		}
		m := <-l.outbox
		if string(m.Body) != "first" {
			t.Fatal("first frame overwritten")
		}
		select {
		case rc := <-done:
			if rc != 1 {
				t.Fatalf("released send=%d", rc)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("send did not resume")
		}
		m = <-l.outbox
		if m.Tag != 'd' || string(m.Body) != "second" {
			t.Fatalf("released frame=%v", m)
		}
	})
}

func copyClose(t *testing.T, c *Conn) {
	t.Helper()
	l := c.link.Load()
	cancelDone := c.cancelDone
	fds := []int{c.in.appFD, c.in.workFD, c.CancelFD(), int(c.cancelR.Fd())}
	c.Close()
	for name, done := range map[string]<-chan struct{}{"worker": l.workerDone, "watcher": l.watchDone, "native": l.es.Completed, "cancel": cancelDone} {
		transportJoined(t, name, done)
	}
	transportRetired(t, c, l, cancelDone)
	transportResourcesRetired(t, c)
	transportBadFDs(t, fds...)
	if strings.Contains(c.ErrorMessage(), "internal error") {
		t.Fatalf("Close panic: %s", c.ErrorMessage())
	}
}
