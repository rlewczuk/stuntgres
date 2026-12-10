//go:build linux

package spq

import (
	"bytes"
	"os"
	"reflect"
	"strings"
	"testing"

	"stuntgres/internal/pgsession"
)

func extendedIdle(t *testing.T, c *Conn, xact TransactionStatus) {
	t.Helper()
	if c.status != ConnectionOK || c.async != asyncIdle || c.cmdActive || c.TransactionStatus() != xact {
		t.Fatalf("terminal status=%v async=%v active=%v transaction=%v, want %v", c.status, c.async, c.cmdActive, c.TransactionStatus(), xact)
	}
}

func extendedOne(t *testing.T, c *Conn, sent bool, status ExecStatus, xact TransactionStatus) *Result {
	t.Helper()
	if !sent {
		t.Fatalf("send failed: %s", c.ErrorMessage())
	}
	if c.async != asyncBusy || !c.cmdActive {
		t.Fatal("send did not install busy command")
	}
	rs := collect(t, c)
	if len(rs) != 1 {
		t.Fatalf("got %d results, want exactly one", len(rs))
	}
	if rs[0].Status() != status {
		t.Fatalf("status=%v want=%v: %s", rs[0].Status(), status, rs[0].ErrorMessage())
	}
	extendedIdle(t, c, xact)
	return rs[0]
}

func extendedValues(t *testing.T, r *Result, values ...string) {
	t.Helper()
	if r.NTuples() != 1 || r.NFields() != len(values) {
		t.Fatalf("rows=%d fields=%d, want 1/%d", r.NTuples(), r.NFields(), len(values))
	}
	for i, want := range values {
		v, null := r.Value(0, i)
		if null || string(v) != want {
			t.Fatalf("column %d value=%q null=%v want=%q", i, v, null, want)
		}
	}
}

func extendedExec(t *testing.T, c *Conn, sql string, status ExecStatus, xact TransactionStatus) *Result {
	t.Helper()
	r := exec(t, c, sql)
	if r == nil || r.Status() != status {
		t.Fatalf("%q result=%v", sql, r)
	}
	extendedIdle(t, c, xact)
	return r
}

func extendedReuse(t *testing.T, c *Conn) {
	t.Helper()
	extendedValues(t, extendedExec(t, c, "select 9", TuplesOK, TransIdle), "9")
}

func extendedError(t *testing.T, r *Result, code, primary string) {
	t.Helper()
	for key, want := range map[byte]string{'C': code, 'M': primary} {
		got, ok := r.ErrorField(key)
		if !ok || got != want {
			t.Fatalf("error field %c=%q present=%v want=%q", key, got, ok, want)
		}
	}
}

func TestSPQExtendedParams(t *testing.T) {
	c := openTest(t)
	for _, tc := range []struct {
		name, sql string
		types     []uint32
		params    []Param
		rf        int
		values    []string
		oids      []uint32
		null      bool
	}{
		{"inferred", "select $1::int4 + 1", nil, []Param{{Value: []byte("41")}}, 0, []string{"42"}, []uint32{23}, false},
		{"explicit", "select $1::int4 + 1", []uint32{23}, []Param{{Value: []byte("41")}}, 0, []string{"42"}, []uint32{23}, false},
		{"null", "select $1::int4 + 1", nil, []Param{{Null: true}}, 0, nil, []uint32{23}, true},
		{"binary", "select $1::int4 + 1", []uint32{23}, []Param{{Binary: true, Value: []byte{0, 0, 0, 41}}}, 1, []string{"\x00\x00\x00\x2a"}, []uint32{23}, false},
		{"mixed", "select $1::text, $2::int4", []uint32{25, 23}, []Param{{Value: []byte("hello")}, {Binary: true, Value: []byte{0, 0, 0, 7}}}, 0, []string{"hello", "7"}, []uint32{25, 23}, false},
		{"zero", "select 42", nil, nil, 0, []string{"42"}, []uint32{23}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := extendedOne(t, c, c.SendQueryParams(&tc.sql, len(tc.params), tc.types, tc.params, tc.rf), TuplesOK, TransIdle)
			if r.NTuples() != 1 || r.NFields() != len(tc.oids) || r.Binary() != (tc.rf == 1) {
				t.Fatalf("rows=%d fields=%d binary=%v", r.NTuples(), r.NFields(), r.Binary())
			}
			for i, oid := range tc.oids {
				if f := r.Fields()[i]; f.TypeOID != oid || f.Format != tc.rf {
					t.Fatalf("field %d=%+v", i, f)
				}
			}
			if tc.null {
				if v, null := r.Value(0, 0); !null || len(v) != 0 {
					t.Fatalf("NULL value=%q null=%v", v, null)
				}
			} else {
				extendedValues(t, r, tc.values...)
			}
		})
	}
}

func TestSPQExtendedPrepared(t *testing.T) {
	c := openTest(t)
	name, query := "s1", "select $1::text, $2::int4"
	r := extendedOne(t, c, c.SendPrepare(&name, &query, 2, nil), CommandOK, TransIdle)
	if r.NTuples() != 0 || r.NFields() != 0 {
		t.Fatal("prepare executed the query")
	}
	first := extendedOne(t, c, c.SendQueryPrepared(&name, 2, []Param{{Value: []byte("first")}, {Value: []byte("7")}}, 0), TuplesOK, TransIdle)
	extendedValues(t, first, "first", "7")
	r = extendedOne(t, c, c.SendQueryPrepared(&name, 2, []Param{{Value: []byte("second")}, {Value: []byte("8")}}, 0), TuplesOK, TransIdle)
	extendedValues(t, r, "second", "8")
	extendedValues(t, first, "first", "7")
	r = extendedOne(t, c, c.SendDescribePrepared(name), CommandOK, TransIdle)
	if !reflect.DeepEqual(r.ParamTypes(), []uint32{25, 23}) || r.NFields() != 2 || r.NTuples() != 0 {
		t.Fatalf("describe params=%v fields=%v rows=%d", r.ParamTypes(), r.Fields(), r.NTuples())
	}
	if r.Fields()[0].TypeOID != 25 || r.Fields()[1].TypeOID != 23 {
		t.Fatalf("describe OIDs: %v", r.Fields())
	}
	extendedExec(t, c, "create temp table extended_rows(a int4)", CommandOK, TransIdle)
	insert, sql := "s_insert", "insert into extended_rows(a) values ($1::int4)"
	r = extendedOne(t, c, c.SendPrepare(&insert, &sql, 1, []uint32{23}), CommandOK, TransIdle)
	if r.NTuples() != 0 || r.NFields() != 0 {
		t.Fatal("insert prepare returned data")
	}
	r = extendedOne(t, c, c.SendDescribePrepared(insert), CommandOK, TransIdle)
	if !reflect.DeepEqual(r.ParamTypes(), []uint32{23}) || r.NFields() != 0 || r.NTuples() != 0 {
		t.Fatalf("NoData description: params=%v fields=%v rows=%d", r.ParamTypes(), r.Fields(), r.NTuples())
	}
	extendedOne(t, c, c.SendClosePrepared(name), CommandOK, TransIdle)
	r = extendedOne(t, c, c.SendQueryPrepared(&name, 2, []Param{{Value: []byte("third")}, {Value: []byte("9")}}, 0), FatalError, TransIdle)
	extendedError(t, r, "26000", `prepared statement "s1" does not exist`)
	extendedReuse(t, c)
}

func TestSPQExtendedPortal(t *testing.T) {
	c := openTest(t)
	extendedExec(t, c, "begin", CommandOK, TransInTrans)
	extendedExec(t, c, "declare c1 cursor for select 1 as a", CommandOK, TransInTrans)
	r := extendedOne(t, c, c.SendDescribePortal("c1"), CommandOK, TransInTrans)
	if r.NFields() != 1 || r.NTuples() != 0 || r.Fields()[0].Name != "a" || r.Fields()[0].TypeOID != 23 {
		t.Fatalf("portal fields=%v rows=%d", r.Fields(), r.NTuples())
	}
	extendedOne(t, c, c.SendClosePortal("c1"), CommandOK, TransInTrans)
	extendedExec(t, c, "rollback", CommandOK, TransIdle)
}

// Only caller-owned command fields are snapshotted; Conn itself contains atomics.
type extendedSnapshot struct {
	async                           asyncStatus
	cmd                             cmdClass
	active                          bool
	query                           string
	result, saved                   *Result
	errorResult, partial, singleRow bool
	maxChunk, queued                int
}

func extendedState(c *Conn) extendedSnapshot {
	return extendedSnapshot{c.async, c.cmd, c.cmdActive, c.cmdQuery, c.result, c.saved, c.errorResult, c.partial, c.singleRow, c.maxChunk, len(c.link.Load().outbox)}
}

func extendedFixture(t *testing.T, status ConnStatus, async asyncStatus, active bool) *Conn {
	t.Helper()
	c := &Conn{connProto: connProto{status: status, async: async, cmd: cmdSimple, cmdActive: active, cmdQuery: "old query", result: &Result{}, saved: &Result{}, errorResult: true, partial: true, singleRow: true, maxChunk: 7, errMsg: []byte("prior\n")}}
	r, w, err := cancelSocketpair()
	if err != nil {
		t.Fatal(err)
	}
	c.cancelR, c.cancelW = os.NewFile(uintptr(r), "libspq-cancel-fixture"), w
	t.Cleanup(func() {
		_ = c.cancelR.Close()
		closeFD(w)
	})
	c.link.Store(&link{outbox: make(chan pgsession.Message, 5)})
	return c
}

func TestSPQExtendedSendChecks(t *testing.T) {
	query, name := "select $1::int4", "s1"
	missing := []Param{{Binary: true, LengthMissing: true}}
	rangeError := "number of parameters must be between 0 and 65535\n"
	lengthError := "length must be given for binary parameter\n"
	checks := []struct {
		name, want string
		send       func(*Conn) bool
	}{
		{"params null query", "command string is a null pointer\n", func(c *Conn) bool { return c.SendQueryParams(nil, -1, nil, missing, 0) }},
		{"params negative", rangeError, func(c *Conn) bool { return c.SendQueryParams(&query, -1, nil, missing, 0) }},
		{"params overflow", rangeError, func(c *Conn) bool { return c.SendQueryParams(&query, 65536, nil, missing, 0) }},
		{"params missing length", lengthError, func(c *Conn) bool { return c.SendQueryParams(&query, 1, nil, missing, 0) }},
		{"prepare null name", "statement name is a null pointer\n", func(c *Conn) bool { return c.SendPrepare(nil, nil, -1, nil) }},
		{"prepare null query", "command string is a null pointer\n", func(c *Conn) bool { return c.SendPrepare(&name, nil, -1, nil) }},
		{"prepare negative", rangeError, func(c *Conn) bool { return c.SendPrepare(&name, &query, -1, nil) }},
		{"prepare overflow", rangeError, func(c *Conn) bool { return c.SendPrepare(&name, &query, 65536, nil) }},
		{"prepared null name", "statement name is a null pointer\n", func(c *Conn) bool { return c.SendQueryPrepared(nil, -1, missing, 0) }},
		{"prepared negative", rangeError, func(c *Conn) bool { return c.SendQueryPrepared(&name, -1, missing, 0) }},
		{"prepared overflow", rangeError, func(c *Conn) bool { return c.SendQueryPrepared(&name, 65536, missing, 0) }},
		{"prepared missing length", lengthError, func(c *Conn) bool { return c.SendQueryPrepared(&name, 1, missing, 0) }},
		{"params second missing", lengthError, func(c *Conn) bool {
			return c.SendQueryParams(&query, 2, nil, []Param{{Value: []byte("1")}, {Binary: true, LengthMissing: true}}, 0)
		}},
		{"prepared second missing", lengthError, func(c *Conn) bool {
			return c.SendQueryPrepared(&name, 2, []Param{{Value: []byte("1")}, {Binary: true, LengthMissing: true}}, 0)
		}},
	}
	live := openTest(t)
	for _, tc := range checks {
		t.Run(tc.name, func(t *testing.T) {
			before := extendedState(live)
			if tc.send(live) || live.ErrorMessage() != tc.want || extendedState(live) != before {
				t.Fatalf("live failure error=%q want=%q state=%+v before=%+v", live.ErrorMessage(), tc.want, extendedState(live), before)
			}
			extendedIdle(t, live, TransIdle)
			extendedReuse(t, live)
			c := extendedFixture(t, ConnectionOK, asyncIdle, false)
			before = extendedState(c)
			if tc.send(c) || c.ErrorMessage() != tc.want || extendedState(c) != before {
				t.Fatalf("fixture failure error=%q state=%+v before=%+v", c.ErrorMessage(), extendedState(c), before)
			}
		})
	}
	public := []struct {
		name string
		send func(*Conn) bool
	}{
		{"params", func(c *Conn) bool { return c.SendQueryParams(nil, -1, nil, missing, 0) }},
		{"prepare", func(c *Conn) bool { return c.SendPrepare(nil, nil, -1, nil) }},
		{"prepared", func(c *Conn) bool { return c.SendQueryPrepared(nil, -1, missing, 0) }},
		{"describe statement", func(c *Conn) bool { return c.SendDescribePrepared("s1") }},
		{"describe portal", func(c *Conn) bool { return c.SendDescribePortal("c1") }},
		{"close statement", func(c *Conn) bool { return c.SendClosePrepared("s1") }},
		{"close portal", func(c *Conn) bool { return c.SendClosePortal("c1") }},
	}
	for _, tc := range public {
		for _, status := range []ConnStatus{ConnectionBad, ConnectionOK} {
			t.Run(tc.name+" common "+string(rune('0'+status)), func(t *testing.T) {
				c := extendedFixture(t, status, asyncBusy, true)
				before := extendedState(c)
				want := "prior\nanother command is already in progress\n"
				if status == ConnectionBad {
					want = "prior\nno connection to the server\n"
				}
				if tc.send(c) || c.ErrorMessage() != want || extendedState(c) != before {
					t.Fatalf("common error=%q want=%q state=%+v before=%+v", c.ErrorMessage(), want, extendedState(c), before)
				}
			})
		}
	}
	q := "select 42"
	if !live.SendQueryParams(&q, 0, nil, nil, 0) {
		t.Fatal(live.ErrorMessage())
	}
	if live.SendPrepare(nil, nil, -1, nil) || live.ErrorMessage() != "another command is already in progress\n" {
		t.Fatalf("in-flight rejection: %q", live.ErrorMessage())
	}
	rs := collect(t, live)
	if len(rs) != 1 || rs[0].Status() != TuplesOK {
		t.Fatal("busy failure lost original result")
	}
	extendedValues(t, rs[0], "42")
	extendedIdle(t, live, TransIdle)
	extendedReuse(t, live)

	// Message bodies below are protocol literals, independent of Append* builders.
	type wire struct {
		tag  byte
		body string
	}
	parse := "\x00select $1::int4\x00\x00\x01\x00\x00\x00\x17"
	bind := "\x00\x00\x00\x00\x00\x01\x00\x00\x00\x0241\x00\x01\x00\x00"
	tail := []wire{{'D', "P\x00"}, {'E', "\x00\x00\x00\x00\x00"}, {'S', ""}}
	fixtures := []struct {
		name     string
		send     func(*Conn) bool
		class    cmdClass
		query    string
		messages []wire
	}{
		{"params wire", func(c *Conn) bool {
			return c.SendQueryParams(&query, 1, []uint32{23}, []Param{{Value: []byte("41")}}, 0)
		}, cmdExtended, query, append([]wire{{'P', parse}, {'B', bind}}, tail...)},
		{"inferred wire", func(c *Conn) bool { return c.SendQueryParams(&query, 1, nil, []Param{{Value: []byte("41")}}, 0) }, cmdExtended, query, append([]wire{{'P', "\x00select $1::int4\x00\x00\x00"}, {'B', bind}}, tail...)},
		{"binary wire", func(c *Conn) bool {
			return c.SendQueryParams(&query, 1, []uint32{23}, []Param{{Binary: true, Value: []byte{0, 0, 0, 41}}}, 1)
		}, cmdExtended, query, append([]wire{{'P', parse}, {'B', "\x00\x00\x00\x01\x00\x01\x00\x01\x00\x00\x00\x04\x00\x00\x00\x29\x00\x01\x00\x01"}}, tail...)},
		{"prepare wire", func(c *Conn) bool { return c.SendPrepare(&name, &query, 1, []uint32{23}) }, cmdPrepare, query, []wire{{'P', "s1\x00select $1::int4\x00\x00\x01\x00\x00\x00\x17"}, {'S', ""}}},
		{"prepared wire", func(c *Conn) bool { return c.SendQueryPrepared(&name, 1, []Param{{Value: []byte("41")}}, 0) }, cmdExtended, "", append([]wire{{'B', "\x00s1\x00\x00\x00\x00\x01\x00\x00\x00\x0241\x00\x01\x00\x00"}}, tail...)},
		{"describe statement wire", func(c *Conn) bool { return c.SendDescribePrepared("s1") }, cmdDescribe, "", []wire{{'D', "Ss1\x00"}, {'S', ""}}},
		{"describe portal wire", func(c *Conn) bool { return c.SendDescribePortal("c1") }, cmdDescribe, "", []wire{{'D', "Pc1\x00"}, {'S', ""}}},
		{"close statement wire", func(c *Conn) bool { return c.SendClosePrepared("s1") }, cmdClose, "", []wire{{'C', "Ss1\x00"}, {'S', ""}}},
		{"close portal wire", func(c *Conn) bool { return c.SendClosePortal("c1") }, cmdClose, "", []wire{{'C', "Pc1\x00"}, {'S', ""}}},
	}
	for _, tc := range fixtures {
		t.Run(tc.name, func(t *testing.T) {
			c := extendedFixture(t, ConnectionOK, asyncIdle, false)
			if !tc.send(c) {
				t.Fatal(c.ErrorMessage())
			}
			if c.async != asyncBusy || !c.cmdActive || c.cmd != tc.class || c.cmdQuery != tc.query || c.result != nil || c.saved != nil || c.errorResult || c.partial || c.singleRow || c.maxChunk != 0 || c.ErrorMessage() != "" {
				t.Fatalf("successful state=%+v error=%q", extendedState(c), c.ErrorMessage())
			}
			out := c.link.Load().outbox
			for i, want := range tc.messages {
				select {
				case got := <-out:
					if got.Tag != want.tag || !bytes.Equal(got.Body, []byte(want.body)) || (want.tag == 'S' && got.Body != nil) {
						t.Fatalf("message %d tag=%c body=%x want=%c/%x", i, got.Tag, got.Body, want.tag, want.body)
					}
				default:
					t.Fatalf("missing message %d", i)
				}
			}
			select {
			case got := <-out:
				t.Fatalf("extra message: %+v", got)
			default:
			}
		})
	}
}

func TestSPQExtendedError(t *testing.T) {
	c := openTest(t)
	for _, tc := range []struct {
		name, query, code, primary string
		transaction                bool
	}{
		{"undefined", "select nope", "42703", `column "nope" does not exist`, false},
		{"multiple", "select 1; select 2", "42601", "cannot insert multiple commands into a prepared statement", false},
		{"transaction", "select nope", "42703", `column "nope" does not exist`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			xact := TransIdle
			if tc.transaction {
				extendedExec(t, c, "begin", CommandOK, TransInTrans)
				xact = TransInError
			}
			r := extendedOne(t, c, c.SendQueryParams(&tc.query, 0, nil, nil, 0), FatalError, xact)
			extendedError(t, r, tc.code, tc.primary)
			if !strings.HasPrefix(r.ErrorMessage(), "ERROR:  "+tc.primary+"\n") || !strings.HasSuffix(r.ErrorMessage(), "\n") {
				t.Fatalf("formatted error=%q", r.ErrorMessage())
			}
			if tc.code == "42703" {
				if position, ok := r.ErrorField('P'); !ok || position == "" || r.ErrorQuery() != tc.query {
					t.Fatalf("position=%q present=%v ErrorQuery=%q", position, ok, r.ErrorQuery())
				}
			}
			if tc.transaction {
				extendedExec(t, c, "rollback", CommandOK, TransIdle)
			}
			extendedReuse(t, c)
		})
	}
}
