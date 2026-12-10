//go:build linux

package spq

import (
	"bytes"
	"fmt"
	"reflect"
	"runtime"
	"testing"
	"time"
)

func rowModeFields(name string) []FieldDesc {
	return []FieldDesc{{Name: name, TableOID: 0, ColumnID: 0, Format: 0, TypeOID: 23, TypeSize: 4, TypeMod: -1}}
}

func rowModeTuple(t *testing.T, r *Result, status ExecStatus, name, tag string, values ...string) {
	t.Helper()
	if r == nil || r.Status() != status || r.NTuples() != len(values) || r.NFields() != 1 {
		t.Fatalf("result=%+v, want status=%v rows=%d fields=1", r, status, len(values))
	}
	if !reflect.DeepEqual(r.Fields(), rowModeFields(name)) || r.Binary() || r.ClientEncoding() != 6 || r.CmdStatus() != tag {
		t.Fatalf("fields=%+v binary=%v encoding=%d tag=%q", r.Fields(), r.Binary(), r.ClientEncoding(), r.CmdStatus())
	}
	for i, want := range values {
		if v, null := r.Value(i, 0); null || string(v) != want {
			t.Fatalf("row %d=%q null=%v, want %q", i, v, null, want)
		}
	}
}

func rowModeNext(t *testing.T, c *Conn) *Result {
	t.Helper()
	for {
		r, wb := c.GetResult()
		if !wb {
			if r == nil {
				t.Fatal("premature terminal nil")
			}
			return r
		}
		waitReadable(t, c)
	}
}

func rowModeSet(t *testing.T, c *Conn, single bool, size int) {
	t.Helper()
	ok := false
	if single {
		ok = c.SetSingleRowMode()
	} else {
		ok = c.SetChunkedRowsMode(size)
	}
	if !ok || !c.partial || c.singleRow != single || c.maxChunk != size {
		t.Fatalf("mode ok=%v partial=%v single=%v size=%d", ok, c.partial, c.singleRow, c.maxChunk)
	}
}

func rowModeOrdinary(t *testing.T, c *Conn) {
	t.Helper()
	q := "select generate_series(1,3)"
	if !c.SendQuery(&q) {
		t.Fatal(c.ErrorMessage())
	}
	rs := collect(t, c)
	if len(rs) != 1 {
		t.Fatalf("ordinary results=%d", len(rs))
	}
	rowModeTuple(t, rs[0], TuplesOK, "generate_series", "SELECT 3", "1", "2", "3")
	extendedIdle(t, c, TransIdle)
}

func TestSPQSingleRowMode(t *testing.T) {
	c := openTest(t)
	q := "select generate_series(1,3)"
	if !c.SendQuery(&q) {
		t.Fatal(c.ErrorMessage())
	}
	rowModeSet(t, c, true, 1)
	first := rowModeNext(t, c)
	value, null := first.Value(0, 0)
	fields := first.Fields()
	rowModeTuple(t, first, SingleTuple, "generate_series", "", "1")
	if null {
		t.Fatal("first value is NULL")
	}
	rs := collect(t, c)
	if len(rs) != 3 {
		t.Fatalf("remaining results=%d", len(rs))
	}
	rowModeTuple(t, rs[0], SingleTuple, "generate_series", "", "2")
	rowModeTuple(t, rs[1], SingleTuple, "generate_series", "", "3")
	rowModeTuple(t, rs[2], TuplesOK, "generate_series", "SELECT 3")
	extendedIdle(t, c, TransIdle)
	rowModeOrdinary(t, c)
	c.Close()
	rowModeTuple(t, first, SingleTuple, "generate_series", "", "1")
	if string(value) != "1" || !reflect.DeepEqual(fields, rowModeFields("generate_series")) {
		t.Fatal("retained accessor slices changed after drain, reuse and Close")
	}

	t.Run("extended_and_prepared", func(t *testing.T) {
		c := openTest(t)
		q, name := "select generate_series(1,$1::int4)", "rowmode_series"
		params := []Param{{Value: []byte("3")}}
		if !c.SendQueryParams(&q, 1, nil, params, 0) {
			t.Fatal(c.ErrorMessage())
		}
		rowModeSet(t, c, true, 1)
		rs := collect(t, c)
		if len(rs) != 4 {
			t.Fatalf("extended results=%d", len(rs))
		}
		rowModeTuple(t, rs[0], SingleTuple, "generate_series", "", "1")
		rowModeTuple(t, rs[1], SingleTuple, "generate_series", "", "2")
		rowModeTuple(t, rs[2], SingleTuple, "generate_series", "", "3")
		rowModeTuple(t, rs[3], TuplesOK, "generate_series", "SELECT 3")
		extendedIdle(t, c, TransIdle)
		r := extendedOne(t, c, c.SendPrepare(&name, &q, 1, nil), CommandOK, TransIdle)
		if r.NTuples() != 0 || r.NFields() != 0 {
			t.Fatal("prepare executed rows")
		}
		if !c.SendQueryPrepared(&name, 1, params, 0) {
			t.Fatal(c.ErrorMessage())
		}
		rowModeSet(t, c, false, 2)
		rs = collect(t, c)
		if len(rs) != 3 {
			t.Fatalf("prepared results=%d", len(rs))
		}
		rowModeTuple(t, rs[0], TuplesChunk, "generate_series", "", "1", "2")
		rowModeTuple(t, rs[1], TuplesChunk, "generate_series", "SELECT 3", "3")
		rowModeTuple(t, rs[2], TuplesOK, "generate_series", "")
		extendedIdle(t, c, TransIdle)
		rowModeOrdinary(t, c)
	})
}

func TestSPQChunkedRowsMode(t *testing.T) {
	for _, tc := range []struct {
		name, query string
		count       int
	}{
		{"full", "select generate_series(1,4)", 3},
		{"short", "select generate_series(1,3)", 3},
		{"empty", "select generate_series(1,0)", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := openTest(t)
			if !c.SendQuery(&tc.query) {
				t.Fatal(c.ErrorMessage())
			}
			rowModeSet(t, c, false, 2)
			first := rowModeNext(t, c)
			value, _ := first.Value(0, 0)
			fields := first.Fields()
			rs := append([]*Result{first}, collect(t, c)...)
			if len(rs) != tc.count {
				t.Fatalf("results=%d want=%d", len(rs), tc.count)
			}
			switch tc.name {
			case "full":
				rowModeTuple(t, rs[0], TuplesChunk, "generate_series", "", "1", "2")
				rowModeTuple(t, rs[1], TuplesChunk, "generate_series", "", "3", "4")
				rowModeTuple(t, rs[2], TuplesOK, "generate_series", "SELECT 4")
			case "short":
				rowModeTuple(t, rs[0], TuplesChunk, "generate_series", "", "1", "2")
				rowModeTuple(t, rs[1], TuplesChunk, "generate_series", "SELECT 3", "3")
				rowModeTuple(t, rs[2], TuplesOK, "generate_series", "")
			case "empty":
				rowModeTuple(t, rs[0], TuplesOK, "generate_series", "SELECT 0")
			}
			extendedIdle(t, c, TransIdle)
			rowModeOrdinary(t, c)
			c.Close()
			if !reflect.DeepEqual(fields, rowModeFields("generate_series")) {
				t.Fatal("retained fields changed")
			}
			if tc.name != "empty" {
				rowModeTuple(t, first, TuplesChunk, "generate_series", "", "1", "2")
				if string(value) != "1" {
					t.Fatal("retained chunk value changed")
				}
			} else {
				rowModeTuple(t, first, TuplesOK, "generate_series", "SELECT 0")
			}
		})
	}
	t.Run("binary_null", func(t *testing.T) {
		c := openTest(t)
		q := "select $1::int4 as n, $2::int4 as z"
		params := []Param{{Binary: true, Value: []byte{0, 0, 0, 42}}, {Null: true}}
		if !c.SendQueryParams(&q, 2, []uint32{23, 23}, params, 1) {
			t.Fatal(c.ErrorMessage())
		}
		rowModeSet(t, c, false, 2)
		first := rowModeNext(t, c)
		value, null := first.Value(0, 0)
		fields := first.Fields()
		rs := append([]*Result{first}, collect(t, c)...)
		if len(rs) != 2 {
			t.Fatalf("binary results=%d", len(rs))
		}
		want := []FieldDesc{
			{Name: "n", TableOID: 0, ColumnID: 0, Format: 1, TypeOID: 23, TypeSize: 4, TypeMod: -1},
			{Name: "z", TableOID: 0, ColumnID: 0, Format: 1, TypeOID: 23, TypeSize: 4, TypeMod: -1},
		}
		for i, r := range rs {
			status, rows, tag := TuplesChunk, 1, "SELECT 1"
			if i == 1 {
				status, rows, tag = TuplesOK, 0, ""
			}
			if r.Status() != status || r.NTuples() != rows || r.NFields() != 2 || !r.Binary() || r.ClientEncoding() != 6 || r.CmdStatus() != tag || !reflect.DeepEqual(r.Fields(), want) {
				t.Fatalf("binary result %d=%+v", i, r)
			}
		}
		if null || !bytes.Equal(value, []byte{0, 0, 0, 42}) {
			t.Fatalf("binary value=%v null=%v", value, null)
		}
		if v, null := first.Value(0, 1); !null || v != nil || len(v) != 0 {
			t.Fatalf("NULL=%v null=%v", v, null)
		}
		extendedIdle(t, c, TransIdle)
		rowModeOrdinary(t, c)
		c.Close()
		if !bytes.Equal(value, []byte{0, 0, 0, 42}) || !reflect.DeepEqual(fields, want) {
			t.Fatal("binary accessor lifetime")
		}
		if v, null := first.Value(0, 0); null || !bytes.Equal(v, []byte{0, 0, 0, 42}) {
			t.Fatal("binary result lifetime")
		}
	})
}

type rowModeSnapshot struct {
	partial, single bool
	chunk           int
	async           asyncStatus
	cmd             cmdClass
	active          bool
	query           string
	result, saved   *Result
	errorResult     bool
	rbuf            []message
	diagnostic      string
	reported        int
}

func rowModeState(c *Conn) rowModeSnapshot {
	var buffered []message
	if c.rbuf != nil {
		buffered = make([]message, len(c.rbuf))
		for i, m := range c.rbuf {
			buffered[i] = message{tag: m.tag, body: bytes.Clone(m.body)}
		}
	}
	return rowModeSnapshot{c.partial, c.singleRow, c.maxChunk, c.async, c.cmd, c.cmdActive, c.cmdQuery, c.result, c.saved, c.errorResult, buffered, string(c.errMsg), c.errReported}
}

func rowModeReject(t *testing.T, c *Conn, single bool, size int) {
	t.Helper()
	before := rowModeState(c)
	ok := false
	if single {
		ok = c.SetSingleRowMode()
	} else {
		ok = c.SetChunkedRowsMode(size)
	}
	after := rowModeState(c)
	if ok || before.result != after.result || before.saved != after.saved || !reflect.DeepEqual(before, after) {
		t.Fatalf("rejection ok=%v before=%+v after=%+v", ok, before, after)
	}
}

func TestSPQRowModeConditions(t *testing.T) {
	t.Run("eligibility", func(t *testing.T) {
		cases := []struct {
			name                        string
			async                       asyncStatus
			cmd                         cmdClass
			active, result, err, accept bool
		}{
			{"simple", asyncBusy, cmdSimple, true, false, false, true},
			{"extended", asyncBusy, cmdExtended, true, false, false, true},
			{"idle", asyncIdle, cmdSimple, true, false, false, false},
			{"ready", asyncReady, cmdSimple, true, false, false, false},
			{"more", asyncReadyMore, cmdSimple, true, false, false, false},
			{"copyin", asyncCopyIn, cmdSimple, true, false, false, false},
			{"copyout", asyncCopyOut, cmdSimple, true, false, false, false},
			{"inactive", asyncBusy, cmdSimple, false, false, false, false},
			{"none", asyncBusy, cmdNone, true, false, false, false},
			{"startup", asyncBusy, cmdStartup, true, false, false, false},
			{"prepare", asyncBusy, cmdPrepare, true, false, false, false},
			{"describe", asyncBusy, cmdDescribe, true, false, false, false},
			{"close", asyncBusy, cmdClose, true, false, false, false},
			{"result", asyncBusy, cmdSimple, true, true, false, false},
			{"error", asyncBusy, cmdExtended, true, false, true, false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				for _, single := range []bool{true, false} {
					c := &Conn{connProto: connProto{async: tc.async, cmd: tc.cmd, cmdActive: tc.active, partial: true, maxChunk: 7, errorResult: tc.err, errMsg: []byte("unchanged"), cmdQuery: "unchanged"}}
					if tc.result {
						c.result = newResult(TuplesOK, 6)
					}
					if tc.accept {
						rowModeSet(t, c, single, map[bool]int{true: 1, false: 2}[single])
					} else {
						rowModeReject(t, c, single, 2)
					}
				}
			})
		}
	})
	t.Run("buffered_not_parsed", func(t *testing.T) {
		for _, single := range []bool{true, false} {
			c := &Conn{connProto: connProto{status: ConnectionOK, async: asyncBusy, cmd: cmdSimple, cmdActive: true, clientEnc: 6, cmdQuery: "select 1", errMsg: []byte("preserved")}}
			c.rbuf = []message{{'T', tRowDescription(rowModeFields("?column?")...)}, {'D', tDataRow([]byte("1"))}, {'C', tCommandComplete("SELECT 1")}, {'Z', tReady('I')}}
			before := rowModeState(c)
			size, status, tag, finalTag := 1, SingleTuple, "", "SELECT 1"
			if !single {
				size, status, tag, finalTag = 2, TuplesChunk, "SELECT 1", ""
			}
			rowModeSet(t, c, single, size)
			after := rowModeState(c)
			after.partial, after.single, after.chunk = before.partial, before.single, before.chunk
			if before.result != after.result || before.saved != after.saved || !reflect.DeepEqual(before, after) {
				t.Fatal("setter parsed or altered non-mode state")
			}
			rs := collect(t, c)
			if len(rs) != 2 {
				t.Fatalf("buffered results=%d", len(rs))
			}
			rowModeTuple(t, rs[0], status, "?column?", tag, "1")
			rowModeTuple(t, rs[1], TuplesOK, "?column?", finalTag)
			extendedIdle(t, c, TransIdle)
		}
	})
	c := openTest(t)
	rowModeReject(t, c, true, 1)
	rowModeReject(t, c, false, 2)
	q := "select generate_series(1,3)"
	if !c.SendQuery(&q) {
		t.Fatal(c.ErrorMessage())
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if !c.ConsumeInput() {
			t.Fatal(c.ErrorMessage())
		}
		busy := c.IsBusy()
		if time.Now().After(deadline) {
			t.Fatal("pending-result deadline")
		}
		if !busy {
			break
		}
		waitReadable(t, c)
	}
	rowModeReject(t, c, true, 1)
	rowModeReject(t, c, false, 2)
	rs := collect(t, c)
	if len(rs) != 1 {
		t.Fatalf("pending results=%d", len(rs))
	}
	rowModeTuple(t, rs[0], TuplesOK, "generate_series", "SELECT 3", "1", "2", "3")
	extendedIdle(t, c, TransIdle)
	name := "mode_conditions"
	if !c.SendPrepare(&name, &q, 0, nil) {
		t.Fatal(c.ErrorMessage())
	}
	rowModeReject(t, c, true, 1)
	rowModeReject(t, c, false, 2)
	rs = collect(t, c)
	if len(rs) != 1 || rs[0].Status() != CommandOK || rs[0].NTuples() != 0 || rs[0].NFields() != 0 {
		t.Fatal("prepare executed or returned wrong result")
	}
	extendedIdle(t, c, TransIdle)
	for _, single := range []bool{true, false} {
		if !c.SendQuery(&q) {
			t.Fatal(c.ErrorMessage())
		}
		rowModeReject(t, c, false, 0)
		rowModeReject(t, c, false, -1)
		rowModeSet(t, c, true, 1)
		rowModeReject(t, c, false, 0)
		rowModeReject(t, c, false, -1)
		rowModeSet(t, c, false, 2)
		rowModeReject(t, c, false, 0)
		rowModeReject(t, c, false, -1)
		if single {
			rowModeSet(t, c, true, 1)
		}
		rs = collect(t, c)
		if single {
			if len(rs) != 4 {
				t.Fatalf("single results=%d", len(rs))
			}
			rowModeTuple(t, rs[0], SingleTuple, "generate_series", "", "1")
			rowModeTuple(t, rs[1], SingleTuple, "generate_series", "", "2")
			rowModeTuple(t, rs[2], SingleTuple, "generate_series", "", "3")
			rowModeTuple(t, rs[3], TuplesOK, "generate_series", "SELECT 3")
		} else {
			if len(rs) != 3 {
				t.Fatalf("chunk results=%d", len(rs))
			}
			rowModeTuple(t, rs[0], TuplesChunk, "generate_series", "", "1", "2")
			rowModeTuple(t, rs[1], TuplesChunk, "generate_series", "SELECT 3", "3")
			rowModeTuple(t, rs[2], TuplesOK, "generate_series", "")
		}
		extendedIdle(t, c, TransIdle)
		rowModeOrdinary(t, c)
	}
}

func TestSPQRowModeError(t *testing.T) {
	for _, single := range []bool{true, false} {
		name := "chunk"
		if single {
			name = "single"
		}
		t.Run(name, func(t *testing.T) {
			c := openTest(t)
			q := "select 1/(3-g) from generate_series(1,5) g"
			if !c.SendQuery(&q) {
				t.Fatal(c.ErrorMessage())
			}
			size := 3
			if single {
				size = 1
			}
			rowModeSet(t, c, single, size)
			rs := collect(t, c)
			if single {
				if len(rs) != 3 {
					t.Fatalf("single error results=%d", len(rs))
				}
				rowModeTuple(t, rs[0], SingleTuple, "?column?", "", "0")
				rowModeTuple(t, rs[1], SingleTuple, "?column?", "", "1")
			} else if len(rs) != 1 {
				t.Fatalf("incomplete chunk not discarded: %d results", len(rs))
			}
			r := rs[len(rs)-1]
			if r.Status() != FatalError {
				t.Fatalf("error status=%v", r.Status())
			}
			extendedError(t, r, "22012", "division by zero")
			extendedIdle(t, c, TransIdle)
			cancelOne(t, exec(t, c, "select 1"))
			extendedIdle(t, c, TransIdle)
		})
	}
	t.Run("extended_cancel", func(t *testing.T) {
		host := testHost(t)
		c, observer := openTestAt(t, host), openTestAt(t, host)
		q := "select pg_sleep(30)"
		if !c.SendQueryParams(&q, 0, nil, nil, 0) {
			t.Fatal(c.ErrorMessage())
		}
		rowModeSet(t, c, true, 1)
		probe := fmt.Sprintf("select exists (select 1 from pg_stat_activity where pid = %d and state = 'active' and wait_event_type = 'Timeout' and wait_event = 'PgSleep')", c.BackendPID())
		deadline := time.Now().Add(10 * time.Second)
		for {
			if r, wb := c.GetResult(); r != nil || !wb {
				if r != nil {
					code, codePresent := r.ErrorField('C')
					primary, primaryPresent := r.ErrorField('M')
					t.Fatalf("target before sleep: status=%v message=%q C=%q present=%v M=%q present=%v connection=%q", r.Status(), r.ErrorMessage(), code, codePresent, primary, primaryPresent, c.ErrorMessage())
				}
				t.Fatalf("target completed before sleep: result=nil wouldBlock=%v connection=%q", wb, c.ErrorMessage())
			}
			r := exec(t, observer, probe)
			if r == nil || r.Status() != TuplesOK || r.NTuples() != 1 || r.NFields() != 1 {
				t.Fatalf("PgSleep observer=%+v", r)
			}
			v, null := r.Value(0, 0)
			if null || (string(v) != "t" && string(v) != "f") {
				t.Fatalf("PgSleep value=%q null=%v", v, null)
			}
			if time.Now().After(deadline) {
				t.Fatal("PgSleep admission deadline")
			}
			if string(v) == "t" {
				break
			}
			runtime.Gosched()
		}
		started := time.Now()
		if !c.RequestCancel() {
			t.Fatal("RequestCancel failed")
		}
		cancelCollect(t, c, started)
		extendedIdle(t, c, TransIdle)
		cancelOne(t, exec(t, c, "select 1"))
		extendedIdle(t, c, TransIdle)
	})
}

func TestSPQRowModeMultiStatement(t *testing.T) {
	c := openTest(t)
	q := "select 1; select 2"
	if !c.SendQuery(&q) {
		t.Fatal(c.ErrorMessage())
	}
	rowModeSet(t, c, true, 1)
	rs := collect(t, c)
	if len(rs) != 4 {
		t.Fatalf("multi-statement results=%d", len(rs))
	}
	rowModeTuple(t, rs[0], SingleTuple, "?column?", "", "1")
	rowModeTuple(t, rs[1], TuplesOK, "?column?", "SELECT 1")
	rowModeTuple(t, rs[2], SingleTuple, "?column?", "", "2")
	rowModeTuple(t, rs[3], TuplesOK, "?column?", "SELECT 1")
	extendedIdle(t, c, TransIdle)
	rowModeOrdinary(t, c)
}
