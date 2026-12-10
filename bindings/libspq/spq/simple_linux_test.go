//go:build linux

package spq

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func collect(t *testing.T, c *Conn) []*Result {
	t.Helper()
	var results []*Result
	for {
		r, wb := c.GetResult()
		if wb {
			waitReadable(t, c)
			continue
		}
		if r == nil {
			return results
		}
		results = append(results, r)
	}
}

func exec(t *testing.T, c *Conn, sql string) *Result {
	t.Helper()
	for {
		ready, wb := c.ExecStart()
		if wb {
			waitReadable(t, c)
			continue
		}
		if !ready {
			t.Fatalf("ExecStart: %s", c.ErrorMessage())
		}
		break
	}
	if !c.SendQuery(&sql) {
		t.Fatalf("SendQuery: %s", c.ErrorMessage())
	}
	for {
		r, wb := c.ExecFinish()
		if wb {
			waitReadable(t, c)
			continue
		}
		return r
	}
}

func TestSPQSimpleQuery(t *testing.T) {
	c := openTest(t)
	var retained *Result
	for _, tc := range []struct {
		sql      string
		statuses []ExecStatus
		values   []string
	}{
		{"select 1", []ExecStatus{TuplesOK}, []string{"1"}},
		{"select 1; select 2; create temp table x(a int)", []ExecStatus{TuplesOK, TuplesOK, CommandOK}, []string{"1", "2", ""}},
		{"", []ExecStatus{EmptyQuery}, []string{""}},
		{"select 1; select nope; select 3", []ExecStatus{TuplesOK, FatalError}, []string{"1", ""}},
	} {
		if !c.SendQuery(&tc.sql) {
			t.Fatal(c.ErrorMessage())
		}
		rs := collect(t, c)
		if len(rs) != len(tc.statuses) {
			t.Fatalf("%q: %d results, want %d", tc.sql, len(rs), len(tc.statuses))
		}
		for i, r := range rs {
			if r.Status() != tc.statuses[i] {
				t.Fatalf("%q result %d: %v", tc.sql, i, r.Status())
			}
			if tc.values[i] != "" {
				v, null := r.Value(0, 0)
				if null || string(v) != tc.values[i] || r.NTuples() != 1 {
					t.Fatalf("value %q null=%v rows=%d", v, null, r.NTuples())
				}
			}
			if r.Status() == CommandOK && r.CmdStatus() != "CREATE TABLE" {
				t.Fatalf("tag %q", r.CmdStatus())
			}
			if r.Status() == FatalError {
				code, ok := r.ErrorField('C')
				if !ok || code != "42703" {
					t.Fatalf("SQLSTATE %q %v", code, ok)
				}
			}
		}
		if retained == nil {
			retained = rs[0]
		}
		if c.async != asyncIdle || c.cmdActive {
			t.Fatal("terminal did not leave idle")
		}
		r := exec(t, c, "select 9")
		v, n := r.Value(0, 0)
		if r.Status() != TuplesOK || n || string(v) != "9" {
			t.Fatal("connection not reusable")
		}
	}
	c.Close()
	v, n := retained.Value(0, 0)
	if retained.Status() != TuplesOK || n || string(v) != "1" {
		t.Fatal("retained result mutated")
	}
	t.Run("state branches", func(t *testing.T) {
		c := &Conn{connProto: connProto{status: ConnectionOK, async: asyncBusy}}
		c.in.space = sync.NewCond(&c.in.mu)
		if r, wb := c.GetResult(); r != nil || !wb {
			t.Fatal("busy without input must block")
		}
		first, saved := newResult(TuplesOK, 6), newResult(CommandOK, 6)
		c.async, c.result, c.saved = asyncReady, first, saved
		if r, wb := c.GetResult(); r != first || wb || c.result != saved || c.async != asyncReady {
			t.Fatal("ready saved result")
		}
		if r, wb := c.GetResult(); r != saved || wb || c.async != asyncBusy {
			t.Fatal("ready resumes busy")
		}
		c.async, c.result, c.saved = asyncReadyMore, first, saved
		if r, wb := c.GetResult(); r != first || wb || c.result != saved || c.async != asyncBusy {
			t.Fatal("ready-more resumes busy with saved result")
		}
		for _, tc := range []struct {
			state  asyncStatus
			status ExecStatus
		}{{asyncCopyIn, CopyIn}, {asyncCopyOut, CopyOut}} {
			c := &Conn{connProto: connProto{status: ConnectionOK, async: tc.state, clientEnc: 8}}
			r, wb := c.GetResult()
			if wb || r == nil || r.Status() != tc.status || r.ClientEncoding() != 8 || r.NTuples() != 0 || r.NFields() != 0 {
				t.Fatal("fresh COPY result")
			}
			existing := newResult(tc.status, 6)
			c.result = existing
			if r, wb := c.GetResult(); r != existing || wb {
				t.Fatal("existing COPY result")
			}
			c.status = ConnectionBad
			c.errMsg = []byte("broken\n")
			r, wb = c.GetResult()
			if wb || r.Status() != FatalError || r.ErrorMessage() != "broken\n" || c.async != asyncIdle {
				t.Fatal("bad COPY result")
			}
			if r, wb = c.GetResult(); r != nil || wb {
				t.Fatal("bad COPY terminal")
			}
		}
	})
}

func TestSPQSimpleSendChecks(t *testing.T) {
	c := openTest(t)
	if c.SendQuery(nil) || c.ErrorMessage() != "command string is a null pointer\n" {
		t.Fatalf("null: %q", c.ErrorMessage())
	}
	sql := "select 1"
	if !c.SendQuery(&sql) {
		t.Fatal(c.ErrorMessage())
	}
	c.appendError("prefix")
	if c.SendQuery(nil) || c.ErrorMessage() != "prefix\nanother command is already in progress\n" {
		t.Fatalf("busy: %q", c.ErrorMessage())
	}
	rs := collect(t, c)
	if len(rs) != 1 || rs[0].Status() != TuplesOK {
		t.Fatal("busy failure lost original command")
	}
	c.Close()
	if c.SendQuery(nil) || c.ErrorMessage() != "no connection to the server\n" {
		t.Fatalf("closed: %q", c.ErrorMessage())
	}
	t.Run("precedence and stubs", func(t *testing.T) {
		c := &Conn{connProto: connProto{status: ConnectionBad, async: asyncBusy, cmdActive: true, errMsg: []byte("prefix\n")}}
		if c.SendQuery(nil) || c.ErrorMessage() != "prefix\nno connection to the server\n" {
			t.Fatal("connection must precede busy and null")
		}
		c = &Conn{connProto: connProto{status: ConnectionOK, async: asyncIdle}}
		if c.PutCopyData(nil) != -1 || c.ErrorMessage() != "no COPY in progress\n" {
			t.Fatal("idle PutCopyData")
		}
		if c.PutCopyEnd(nil) != -1 || c.ErrorMessage() != "no COPY in progress\nno COPY in progress\n" {
			t.Fatal("idle PutCopyEnd must append")
		}
		data, n := c.GetCopyData()
		if data != nil || n != -2 || c.ErrorMessage() != "no COPY in progress\nno COPY in progress\nno COPY in progress\n" {
			t.Fatal("idle GetCopyData must append")
		}
		c = &Conn{connProto: connProto{status: ConnectionOK, async: asyncCopyOut}}
		if c.PutCopyData(nil) != -1 || c.ErrorMessage() != "no COPY in progress\n" {
			t.Fatal("COPY OUT rejects input data")
		}
		if c.PutCopyEnd(nil) != -1 || c.ErrorMessage() != "no COPY in progress\nno COPY in progress\n" {
			t.Fatal("COPY OUT rejects input end")
		}
		c = &Conn{connProto: connProto{status: ConnectionOK, async: asyncCopyIn}}
		if data, n = c.GetCopyData(); data != nil || n != -2 || c.ErrorMessage() != "no COPY in progress\n" {
			t.Fatal("COPY IN rejects output reads")
		}

		c = copyOpen(t)
		copyStart(t, c, "copy t from stdin", false, CopyIn)
		if c.PutCopyData(nil) != 1 || c.async != asyncCopyIn || c.ErrorMessage() != "" {
			t.Fatal("empty COPY input must succeed without changing state")
		}
		if c.PutCopyData([]byte("1\tone\n")) != 1 || c.PutCopyEnd(nil) != 1 {
			t.Fatal(c.ErrorMessage())
		}
		copyFinal(t, c, CommandOK, "COPY 1")
		if c.ErrorMessage() != "" {
			t.Fatalf("valid COPY input diagnostic: %q", c.ErrorMessage())
		}
		extendedValues(t, extendedExec(t, c, "select a,b from t order by a", TuplesOK, TransIdle), "1", "one")
		copyStart(t, c, "copy t to stdout", false, CopyOut)
		deadline := time.Now().Add(10 * time.Second)
		received := false
		for {
			if time.Now().After(deadline) {
				t.Fatal("COPY output deadline")
			}
			data, n = c.GetCopyData()
			if n == 0 {
				if data != nil {
					t.Fatal("unavailable COPY row must be nil")
				}
				waitReadable(t, c)
				continue
			}
			if n == -1 {
				if data != nil || !received {
					t.Fatal("COPY output terminal result")
				}
				break
			}
			if received || n != 6 || string(data) != "1\tone\n" {
				t.Fatalf("COPY output data=%q length=%d", data, n)
			}
			received = true
		}
		copyFinal(t, c, CommandOK, "COPY 1")
		if c.ErrorMessage() != "" {
			t.Fatalf("valid COPY output diagnostic: %q", c.ErrorMessage())
		}
	})
}

func TestSPQSimpleExec(t *testing.T) {
	c := openTest(t)
	r := exec(t, c, "select 1; select 2; create temp table x(a int)")
	if r == nil || r.Status() != CommandOK || r.CmdStatus() != "CREATE TABLE" || c.execLast != nil {
		t.Fatal("exec must return last result and clear retained result")
	}
	sql := "select 7; select 8"
	if !c.SendQuery(&sql) {
		t.Fatal(c.ErrorMessage())
	}
	r = exec(t, c, "select 3")
	v, n := r.Value(0, 0)
	if r.Status() != TuplesOK || n || string(v) != "3" {
		t.Fatal("pending results not discarded")
	}
	first := exec(t, c, "select first_missing")
	if first.Status() != FatalError || !strings.Contains(first.ErrorMessage(), "first_missing") {
		t.Fatal("first error")
	}
	r = exec(t, c, "select nope")
	code, ok := r.ErrorField('C')
	if r.Status() != FatalError || !ok || code != "42703" || c.ErrorMessage() != r.ErrorMessage() || !strings.Contains(c.ErrorMessage(), "nope") || strings.Contains(c.ErrorMessage(), "first_missing") || c.execLast != nil {
		t.Fatalf("second error: %q", c.ErrorMessage())
	}
	t.Run("start survives would-block", func(t *testing.T) {
		c := &Conn{connProto: connProto{status: ConnectionOK, async: asyncBusy}}
		c.in.space = sync.NewCond(&c.in.mu)
		if ready, wb := c.ExecStart(); ready || !wb || !c.execStarted {
			t.Fatal("start did not retain cycle")
		}
		c.appendError("active error")
		if ready, wb := c.ExecStart(); ready || !wb || c.ErrorMessage() != "active error\n" {
			t.Fatal("repeated start cleared error")
		}
		c.rbuf = []message{{tag: 'Z', body: tReady('I')}}
		if ready, wb := c.ExecStart(); !ready || wb || c.execStarted {
			t.Fatal("start did not finish cycle")
		}
	})
	t.Run("COPY and bad exits", func(t *testing.T) {
		c := &Conn{connProto: connProto{status: ConnectionOK, async: asyncCopyIn}}
		if ready, wb := c.ExecStart(); ready || wb || c.execStarted || c.status != ConnectionBad || !c.lost || c.async != asyncCopyIn || c.ErrorMessage() != "server closed the connection unexpectedly\n\tThis probably means the server terminated abnormally\n\tbefore or while processing the request.\n" {
			t.Fatal("COPY IN start must report failed send")
		}
		r, wb := c.GetResult()
		if wb || r == nil || r.Status() != FatalError || r.ErrorMessage() != "server closed the connection unexpectedly\n\tThis probably means the server terminated abnormally\n\tbefore or while processing the request.\n" || c.async != asyncIdle {
			t.Fatal("failed COPY send must expose fatal result")
		}
		if r, wb = c.GetResult(); r != nil || wb || c.async != asyncIdle {
			t.Fatal("failed COPY send terminal result")
		}

		live := copyOpen(t)
		copyStart(t, live, "copy t from stdin", false, CopyIn)
		if live.PutCopyData([]byte("1\tone\n")) != 1 {
			t.Fatal(live.ErrorMessage())
		}
		deadline := time.Now().Add(10 * time.Second)
		for {
			if time.Now().After(deadline) {
				t.Fatal("COPY ExecStart deadline")
			}
			ready, wb := live.ExecStart()
			if wb {
				waitReadable(t, live)
				continue
			}
			if !ready || live.execStarted {
				t.Fatal("live COPY ExecStart did not complete")
			}
			break
		}
		extendedIdle(t, live, TransIdle)
		if !strings.Contains(live.ErrorMessage(), "COPY from stdin failed: COPY terminated by new PQexec") || strings.Contains(live.ErrorMessage(), "no COPY in progress") {
			t.Fatalf("COPY abort diagnostic before new command: %q", live.ErrorMessage())
		}
		extendedValues(t, extendedExec(t, live, "select 1", TuplesOK, TransIdle), "1")
		copyCount(t, live, "t", "0")
		c = &Conn{connProto: connProto{status: ConnectionOK, async: asyncCopyOut, rbuf: []message{{tag: 'c'}, {tag: 'C', body: tCommandComplete("COPY 0")}, {tag: 'Z', body: tReady('I')}}}}
		if ready, wb := c.ExecStart(); !ready || wb || c.execStarted || c.async != asyncIdle {
			t.Fatal("COPY OUT not drained")
		}
		for _, status := range []ExecStatus{CopyIn, CopyOut, CopyBoth, CommandOK} {
			r := newResult(status, 6)
			c := &Conn{connProto: connProto{status: ConnectionOK, async: asyncReady, result: r}}
			if status == CommandOK {
				c.status = ConnectionBad
			}
			got, wb := c.ExecFinish()
			if got != r || wb || c.execLast != nil {
				t.Fatalf("early finish %v", status)
			}
		}
		c = &Conn{connProto: connProto{status: ConnectionBad, async: asyncReady, result: newResult(FatalError, 6)}}
		if ready, wb := c.ExecStart(); ready || wb || c.execStarted {
			t.Fatal("bad result must fail ExecStart")
		}
		c = &Conn{connProto: connProto{status: ConnectionOK, async: asyncReady, result: newResult(CommandOK, 6)}}
		c.in.space = sync.NewCond(&c.in.mu)
		if r, wb := c.ExecFinish(); r != nil || !wb || c.execLast == nil {
			t.Fatal("finish did not retain last on would-block")
		}
		last := c.execLast
		c.rbuf = []message{{tag: 'Z', body: tReady('I')}}
		if r, wb := c.ExecFinish(); r != last || wb || c.execLast != nil {
			t.Fatal("finish terminal did not clear last")
		}
		if r, wb := c.ExecFinish(); r != nil || wb {
			t.Fatal("stale last result")
		}
	})
}

func TestSPQSimpleStatus(t *testing.T) {
	c := openTest(t)
	if c.TransactionStatus() != TransIdle || c.ServerVersion() != 180000 || c.IsNonblocking() || c.Flush() != 0 {
		t.Fatal("initial accessors")
	}
	if _, ok := c.ParameterStatus("unknown_parameter"); ok {
		t.Fatal("unknown parameter found")
	}
	for _, on := range []bool{true, false} {
		if c.SetNonblocking(on) != 0 || c.IsNonblocking() != on {
			t.Fatal("nonblocking flag")
		}
		if r := exec(t, c, "select 1"); r.Status() != TuplesOK {
			t.Fatal("nonblocking altered execution")
		}
	}
	sql := "select 1"
	if !c.SendQuery(&sql) || c.TransactionStatus() != TransActive {
		t.Fatal("send must be active")
	}
	var r *Result
	for {
		var wb bool
		r, wb = c.GetResult()
		if !wb {
			break
		}
		waitReadable(t, c)
	}
	if r == nil || r.Status() != TuplesOK || c.TransactionStatus() != TransActive {
		t.Fatal("statement result must remain active until terminal")
	}
	if rs := collect(t, c); len(rs) != 0 || c.TransactionStatus() != TransIdle {
		t.Fatal("terminal status")
	}
	for _, tc := range []struct {
		sql    string
		status ExecStatus
		xact   TransactionStatus
	}{{"begin", CommandOK, TransInTrans}, {"select nope", FatalError, TransInError}, {"rollback", CommandOK, TransIdle}} {
		if r := exec(t, c, tc.sql); r.Status() != tc.status || c.TransactionStatus() != tc.xact {
			t.Fatalf("transaction %q", tc.sql)
		}
	}
	if exec(t, c, "set application_name to 'x'").Status() != CommandOK {
		t.Fatal("SET failed")
	}
	if value, ok := c.ParameterStatus("application_name"); !ok || value != "x" {
		t.Fatalf("application_name %q %v", value, ok)
	}
	if c.SetErrorVerbosity(ErrorsTerse) != ErrorsDefault {
		t.Fatal("default verbosity")
	}
	r = exec(t, c, "select nope")
	if !strings.Contains(r.ErrorMessage(), " at character ") || strings.Contains(r.ErrorMessage(), "LINE") {
		t.Fatalf("terse error %q", r.ErrorMessage())
	}
	if c.SetErrorVerbosity(ErrorsVerbose) != ErrorsTerse || c.verbosity != ErrorsVerbose {
		t.Fatal("verbosity previous/store")
	}
	if c.SetErrorContextVisibility(ShowContextNever) != ShowContextErrors || c.showContext != ShowContextNever || c.SetErrorContextVisibility(ShowContextAlways) != ShowContextNever || c.showContext != ShowContextAlways {
		t.Fatal("context previous/store")
	}
	if c.SetNonblocking(true) != 0 || !c.IsNonblocking() {
		t.Fatal("nonblocking before close")
	}
	c.Close()
	if c.TransactionStatus() != TransUnknown || c.ServerVersion() != 0 || c.Flush() != -1 {
		t.Fatal("bad accessors")
	}
	if c.IsNonblocking() || c.SetNonblocking(false) != -1 || !c.nonblocking || c.SetNonblocking(true) != -1 {
		t.Fatal("bad nonblocking")
	}
	bad := &Conn{connProto: connProto{status: ConnectionBad}}
	if bad.SetNonblocking(true) != -1 || bad.nonblocking || bad.IsNonblocking() {
		t.Fatal("bad nonblocking false")
	}
	t.Run("input separation", func(t *testing.T) {
		c := &Conn{connProto: connProto{status: ConnectionOK, async: asyncBusy, params: map[string]string{}}}
		c.in.space = sync.NewCond(&c.in.mu)
		c.in.q = []message{{tag: 'S', body: tParameterStatus("application_name", "queued")}, {tag: 'C', body: tCommandComplete("SELECT 1")}}
		if !c.ConsumeInput() || len(c.rbuf) != 2 || c.result != nil {
			t.Fatal("ConsumeInput parsed")
		}
		if _, ok := c.ParameterStatus("application_name"); ok {
			t.Fatal("ConsumeInput applied parameter")
		}
		if c.IsBusy() || c.result == nil {
			t.Fatal("IsBusy did not parse buffered input")
		}
		if value, ok := c.ParameterStatus("application_name"); !ok || value != "queued" {
			t.Fatal("buffered parameter not parsed")
		}
		c = &Conn{connProto: connProto{status: ConnectionOK, async: asyncBusy}}
		c.in.q = []message{{tag: 'C', body: tCommandComplete("SELECT 1")}}
		if !c.IsBusy() || len(c.in.q) != 1 || len(c.rbuf) != 0 {
			t.Fatal("IsBusy pulled input")
		}
		c.status = ConnectionBad
		if c.IsBusy() {
			t.Fatal("bad connection busy")
		}
		for _, state := range []asyncStatus{asyncBusy, asyncReady, asyncReadyMore, asyncCopyIn, asyncCopyOut} {
			c.async = state
			c.status = ConnectionOK
			if c.TransactionStatus() != TransActive {
				t.Fatal("nonidle transaction status")
			}
		}
	})
}

func TestSPQSimpleConnectionLoss(t *testing.T) {
	for _, busy := range []bool{true, false} {
		t.Run(fmt.Sprintf("busy=%v", busy), func(t *testing.T) {
			host := testHost(t)
			victim, killer := openTestAt(t, host), openTestAt(t, host)
			if busy {
				sql := "select pg_sleep(30)"
				if !victim.SendQuery(&sql) {
					t.Fatal(victim.ErrorMessage())
				}
			}
			r := exec(t, killer, fmt.Sprintf("select pg_terminate_backend(%d)", victim.BackendPID()))
			value, null := r.Value(0, 0)
			if r.Status() != TuplesOK || null || string(value) != "t" {
				t.Fatalf("terminate result %q", value)
			}
			var retained []struct {
				result  *Result
				message string
				fields  []ErrorField
			}
			if busy {
				rs := collect(t, victim)
				if len(rs) != 2 || rs[0].Status() != FatalError || rs[1].Status() != FatalError {
					t.Fatalf("loss results %d", len(rs))
				}
				code, ok := rs[0].ErrorField('C')
				if !ok || code != "57P01" {
					t.Fatalf("termination SQLSTATE %q", code)
				}
				if len(rs[1].ErrorFields()) != 0 || !strings.HasPrefix(rs[1].ErrorMessage(), "server closed the connection unexpectedly") {
					t.Fatalf("synthetic loss %q", rs[1].ErrorMessage())
				}
				text := victim.ErrorMessage()
				if text != rs[0].ErrorMessage()+rs[1].ErrorMessage() {
					t.Fatalf("loss text order %q", text)
				}
				for _, result := range rs {
					retained = append(retained, struct {
						result  *Result
						message string
						fields  []ErrorField
					}{result, result.ErrorMessage(), append([]ErrorField(nil), result.ErrorFields()...)})
				}
			} else {
				waitReadable(t, victim)
				if !victim.ConsumeInput() || len(victim.rbuf) == 0 {
					t.Fatal("first consume must move fatal without parsing")
				}
				if victim.IsBusy() || len(victim.rbuf) != 0 {
					t.Fatal("idle fatal must be parsed as notice")
				}
				waitReadable(t, victim)
				if victim.ConsumeInput() {
					t.Fatal("dead idle connection remained live")
				}
			}
			if victim.Status() != ConnectionBad {
				t.Fatal("loss status")
			}
			if r, wb := victim.GetResult(); r != nil || wb {
				t.Fatal("loss terminal")
			}
			if victim.SendQuery(nil) || victim.ErrorMessage() != "no connection to the server\n" {
				t.Fatalf("dead send %q", victim.ErrorMessage())
			}
			for i, saved := range retained {
				if saved.result.Status() != FatalError || saved.result.ErrorMessage() != saved.message {
					t.Fatalf("retained result %d changed: %q", i, saved.result.ErrorMessage())
				}
				fields := saved.result.ErrorFields()
				if len(fields) != len(saved.fields) {
					t.Fatalf("retained result %d field count changed: %d", i, len(fields))
				}
				for j, field := range fields {
					if field != saved.fields[j] {
						t.Fatalf("retained result %d field %d changed: %+v", i, j, field)
					}
				}
			}
		})
	}
}

func TestSPQSimpleBackpressure(t *testing.T) {
	c := openTest(t)
	sql := "select repeat(chr(120), 1000) from generate_series(1, 20000)"
	if !c.SendQuery(&sql) {
		t.Fatal(c.ErrorMessage())
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		c.in.mu.Lock()
		size := c.in.size
		c.in.mu.Unlock()
		if size >= inboxLimit {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("inbox never filled: %d", size)
		}
		runtime.Gosched()
	}
	for range 1000 {
		c.in.mu.Lock()
		size := c.in.size
		c.in.mu.Unlock()
		if size >= inboxLimit+4096 {
			t.Fatalf("unbounded inbox: %d", size)
		}
		runtime.Gosched()
	}
	rs := collect(t, c)
	if len(rs) != 1 || rs[0].Status() != TuplesOK || rs[0].NTuples() != 20000 || rs[0].NFields() != 1 {
		t.Fatal("large result shape/loss")
	}
	for row := range 20000 {
		v, null := rs[0].Value(row, 0)
		if null || len(v) != 1000 {
			t.Fatalf("row %d length %d null=%v", row, len(v), null)
		}
		for _, b := range v {
			if b != 'x' {
				t.Fatalf("row %d corrupt", row)
			}
		}
	}
	if c.async != asyncIdle || c.cmdActive {
		t.Fatal("large result terminal")
	}
}
