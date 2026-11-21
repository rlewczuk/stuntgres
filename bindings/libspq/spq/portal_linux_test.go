//go:build linux

package spq

import (
	"bytes"
	"reflect"
	"strconv"
	"testing"
)

// These thin-client SQL witnesses are explicitly authorized by EXT-01-PORTAL;
// engine identity/lifetime semantics retain their dual-mode reference witnesses.
func portalPrepare(t *testing.T, c *Conn, name, sql string, xact TransactionStatus) {
	t.Helper()
	extendedOne(t, c, c.SendPrepare(&name, &sql, 0, nil), CommandOK, xact)
}

func portalBind(t *testing.T, c *Conn, p, s string, xact TransactionStatus) {
	t.Helper()
	r := extendedOne(t, c, c.SendBindPortal(&p, &s, 0, nil, 0), CommandOK, xact)
	if r.Suspended() {
		t.Fatal("Bind suspended")
	}
}

func portalRows(t *testing.T, r *Result, suspended bool, tag string, values ...string) {
	t.Helper()
	want := []FieldDesc{{Name: "generate_series", TypeOID: 23, TypeSize: 4, TypeMod: -1}}
	if r.Status() != TuplesOK || r.Suspended() != suspended || r.CmdStatus() != tag || r.NTuples() != len(values) || !reflect.DeepEqual(r.Fields(), want) {
		t.Fatalf("rows=%d fields=%+v suspended=%v tag=%q", r.NTuples(), r.Fields(), r.Suspended(), r.CmdStatus())
	}
	for i, want := range values {
		v, null := r.Value(i, 0)
		if null || string(v) != want {
			t.Fatalf("row %d=%q null=%v want=%q", i, v, null, want)
		}
	}
}

func TestSPQPortalSlices(t *testing.T) {
	c := openTest(t)
	extendedExec(t, c, "begin", CommandOK, TransInTrans)
	s, p := "s", "p"
	portalPrepare(t, c, s, "select generate_series(1,5)", TransInTrans)
	portalBind(t, c, p, s, TransInTrans)
	var retained *Result
	var value []byte
	for i, tc := range []struct {
		values    []string
		suspended bool
		tag       string
	}{
		{[]string{"1", "2"}, true, ""}, {[]string{"3", "4"}, true, ""},
		{[]string{"5"}, false, "SELECT 1"}, {nil, false, "SELECT 0"},
	} {
		r := extendedOne(t, c, c.SendExecutePortal(&p, 2), TuplesOK, TransInTrans)
		portalRows(t, r, tc.suspended, tc.tag, tc.values...)
		if i == 0 {
			retained = r
			value, _ = r.Value(0, 0)
		}
	}
	extendedExec(t, c, "commit", CommandOK, TransIdle)
	extendedReuse(t, c)
	c.Close()
	portalRows(t, retained, true, "", "1", "2")
	if string(value) != "1" {
		t.Fatalf("retained value=%q", value)
	}

	for _, limit := range []int{1, 0} {
		t.Run(strconv.Itoa(limit), func(t *testing.T) {
			c := openTest(t)
			extendedExec(t, c, "begin", CommandOK, TransInTrans)
			portalPrepare(t, c, s, "select generate_series(1,3)", TransInTrans)
			portalBind(t, c, p, s, TransInTrans)
			if limit == 0 {
				portalRows(t, extendedOne(t, c, c.SendExecutePortal(&p, 0), TuplesOK, TransInTrans), false, "SELECT 3", "1", "2", "3")
			} else {
				for _, v := range []string{"1", "2", "3"} {
					portalRows(t, extendedOne(t, c, c.SendExecutePortal(&p, 1), TuplesOK, TransInTrans), true, "", v)
				}
			}
			portalRows(t, extendedOne(t, c, c.SendExecutePortal(&p, limit), TuplesOK, TransInTrans), false, "SELECT 0")
			extendedExec(t, c, "rollback", CommandOK, TransIdle)
		})
	}
}

func TestSPQPortalUnknown(t *testing.T) {
	c := openTest(t)
	p := "p"
	r := extendedOne(t, c, c.SendExecutePortal(&p, 2), FatalError, TransIdle)
	extendedError(t, r, "34000", `portal "p" does not exist`)
	if r.Suspended() {
		t.Fatal("error suspended")
	}
	extendedReuse(t, c)
}

func TestSPQPortalOutsideTransaction(t *testing.T) {
	c := openTest(t)
	p, s := "p", "s"
	portalPrepare(t, c, s, "select 1", TransIdle)
	portalBind(t, c, p, s, TransIdle)
	r := extendedOne(t, c, c.SendExecutePortal(&p, 0), FatalError, TransIdle)
	extendedError(t, r, "34000", `portal "p" does not exist`)
	extendedReuse(t, c)
}

func TestSPQPortalNoRows(t *testing.T) {
	c := openTest(t)
	extendedExec(t, c, "create table portal_insert (n int)", CommandOK, TransIdle)
	extendedExec(t, c, "begin", CommandOK, TransInTrans)
	p, s := "p", "s"
	portalPrepare(t, c, s, "insert into portal_insert values (7)", TransInTrans)
	portalBind(t, c, p, s, TransInTrans)
	extendedValues(t, extendedExec(t, c, "select count(*) from portal_insert", TuplesOK, TransInTrans), "0")
	r := extendedOne(t, c, c.SendExecutePortal(&p, 1), CommandOK, TransInTrans)
	if r.Suspended() || r.CmdStatus() != "INSERT 0 1" {
		t.Fatalf("insert suspended=%v tag=%q", r.Suspended(), r.CmdStatus())
	}
	extendedValues(t, extendedExec(t, c, "select count(*) from portal_insert", TuplesOK, TransInTrans), "1")
	r = extendedOne(t, c, c.SendExecutePortal(&p, 1), FatalError, TransInError)
	code, _ := r.ErrorField('C')
	if code != "55000" || r.Suspended() {
		t.Fatalf("replay code=%q suspended=%v", code, r.Suspended())
	}
	extendedExec(t, c, "rollback", CommandOK, TransIdle)
	extendedValues(t, extendedExec(t, c, "select count(*) from portal_insert", TuplesOK, TransIdle), "0")
	extendedExec(t, c, "begin", CommandOK, TransInTrans)
	s = "empty"
	portalPrepare(t, c, s, "", TransInTrans)
	portalBind(t, c, p, s, TransInTrans)
	r = extendedOne(t, c, c.SendExecutePortal(&p, 1), EmptyQuery, TransInTrans)
	if r.Suspended() {
		t.Fatal("empty query suspended")
	}
	extendedExec(t, c, "rollback", CommandOK, TransIdle)
	extendedReuse(t, c)
}

func TestSPQPortalBinaryAndError(t *testing.T) {
	c := openTest(t)
	extendedExec(t, c, "begin", CommandOK, TransInTrans)
	p, s := "p", "s"
	portalPrepare(t, c, s, "select $1::int4 as n, $2::int4 as z", TransInTrans)
	extendedOne(t, c, c.SendBindPortal(&p, &s, 2, []Param{{Value: []byte("42")}, {Null: true}}, 1), CommandOK, TransInTrans)
	r := extendedOne(t, c, c.SendExecutePortal(&p, 0), TuplesOK, TransInTrans)
	want := []FieldDesc{{Name: "n", Format: 1, TypeOID: 23, TypeSize: 4, TypeMod: -1}, {Name: "z", Format: 1, TypeOID: 23, TypeSize: 4, TypeMod: -1}}
	v, null := r.Value(0, 0)
	z, znull := r.Value(0, 1)
	if !r.Binary() || r.Suspended() || !reflect.DeepEqual(r.Fields(), want) || null || !bytes.Equal(v, []byte{0, 0, 0, 42}) || !znull || len(z) != 0 {
		t.Fatalf("binary fields=%+v n=%x z=%x null=%v/%v", r.Fields(), v, z, null, znull)
	}
	s, p = "bad", "bad"
	portalPrepare(t, c, s, "select 1 / (g - 2) from generate_series(1,3) as g", TransInTrans)
	portalBind(t, c, p, s, TransInTrans)
	errResult := extendedOne(t, c, c.SendExecutePortal(&p, 3), FatalError, TransInError)
	extendedError(t, errResult, "22012", "division by zero")
	if errResult.Suspended() {
		t.Fatal("fatal result suspended")
	}
	extendedExec(t, c, "rollback", CommandOK, TransIdle)
	extendedReuse(t, c)
	c.Close()
	if !bytes.Equal(v, []byte{0, 0, 0, 42}) || !reflect.DeepEqual(r.Fields(), want) || r.Suspended() {
		t.Fatal("binary result changed after drain/finish")
	}
}

func TestSPQPortalSendChecks(t *testing.T) {
	p, s, empty := "p", "s", ""
	missing := []Param{{Binary: true, LengthMissing: true}}
	checks := []struct {
		name, want string
		send       func(*Conn) bool
	}{
		{"bind portal", "portal name is a null pointer\n", func(c *Conn) bool { return c.SendBindPortal(nil, nil, -1, missing, 0) }},
		{"bind statement", "statement name is a null pointer\n", func(c *Conn) bool { return c.SendBindPortal(&p, nil, -1, missing, 0) }},
		{"bind negative", "number of parameters must be between 0 and 65535\n", func(c *Conn) bool { return c.SendBindPortal(&p, &s, -1, missing, 0) }},
		{"bind overflow", "number of parameters must be between 0 and 65535\n", func(c *Conn) bool { return c.SendBindPortal(&p, &s, 65536, missing, 0) }},
		{"bind length", "length must be given for binary parameter\n", func(c *Conn) bool { return c.SendBindPortal(&p, &s, 1, missing, 0) }},
		{"execute portal", "portal name is a null pointer\n", func(c *Conn) bool { return c.SendExecutePortal(nil, -1) }},
		{"execute negative", "number of rows must not be negative\n", func(c *Conn) bool { return c.SendExecutePortal(&p, -1) }},
	}
	if strconv.IntSize > 32 {
		large := int64(2147483648)
		checks = append(checks, struct {
			name, want string
			send       func(*Conn) bool
		}{"execute overflow", "number of rows must be between 0 and 2147483647\n", func(c *Conn) bool { return c.SendExecutePortal(&p, int(large)) }})
	}
	live := openTest(t)
	for _, tc := range checks {
		t.Run(tc.name, func(t *testing.T) {
			for _, c := range []*Conn{live, extendedFixture(t, ConnectionOK, asyncIdle, false)} {
				before := extendedState(c)
				if tc.send(c) || c.ErrorMessage() != tc.want || extendedState(c) != before {
					t.Fatalf("error=%q want=%q state=%+v before=%+v", c.ErrorMessage(), tc.want, extendedState(c), before)
				}
			}
			extendedReuse(t, live)
		})
	}
	for _, send := range []func(*Conn) bool{
		func(c *Conn) bool { return c.SendBindPortal(nil, nil, -1, missing, 0) },
		func(c *Conn) bool { return c.SendExecutePortal(nil, -1) },
	} {
		for _, status := range []ConnStatus{ConnectionBad, ConnectionOK} {
			c := extendedFixture(t, status, asyncBusy, true)
			before := extendedState(c)
			want := "prior\nanother command is already in progress\n"
			if status == ConnectionBad {
				want = "prior\nno connection to the server\n"
			}
			if send(c) || c.ErrorMessage() != want || extendedState(c) != before {
				t.Fatalf("guard error=%q state=%+v", c.ErrorMessage(), extendedState(c))
			}
		}
	}
	type wire struct {
		tag  byte
		body string
	}
	for _, tc := range []struct {
		name     string
		send     func(*Conn) bool
		class    cmdClass
		messages []wire
	}{
		{"bind", func(c *Conn) bool { return c.SendBindPortal(&p, &s, 0, nil, 0) }, cmdBind, []wire{{'B', "p\x00s\x00\x00\x00\x00\x00\x00\x01\x00\x00"}, {'S', ""}}},
		{"execute", func(c *Conn) bool { return c.SendExecutePortal(&p, 2) }, cmdExtended, []wire{{'D', "Pp\x00"}, {'E', "p\x00\x00\x00\x00\x02"}, {'S', ""}}},
		{"unlimited empty", func(c *Conn) bool { return c.SendExecutePortal(&empty, 0) }, cmdExtended, []wire{{'D', "P\x00"}, {'E', "\x00\x00\x00\x00\x00"}, {'S', ""}}},
		{"max", func(c *Conn) bool { return c.SendExecutePortal(&p, 2147483647) }, cmdExtended, []wire{{'D', "Pp\x00"}, {'E', "p\x00\x7f\xff\xff\xff"}, {'S', ""}}},
		{"empty bind", func(c *Conn) bool { return c.SendBindPortal(&empty, &empty, 0, nil, 0) }, cmdBind, []wire{{'B', "\x00\x00\x00\x00\x00\x00\x00\x01\x00\x00"}, {'S', ""}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := extendedFixture(t, ConnectionOK, asyncIdle, false)
			if !tc.send(c) {
				t.Fatal(c.ErrorMessage())
			}
			if c.async != asyncBusy || !c.cmdActive || c.cmd != tc.class || c.cmdQuery != "" || c.result != nil || c.saved != nil || c.errorResult || c.partial || c.singleRow || c.maxChunk != 0 || c.ErrorMessage() != "" {
				t.Fatalf("send state=%+v", extendedState(c))
			}
			out := c.link.Load().outbox
			for _, want := range tc.messages {
				select {
				case got := <-out:
					if got.Tag != want.tag || !bytes.Equal(got.Body, []byte(want.body)) || (want.tag == 'S' && got.Body != nil) {
						t.Fatalf("wire=%c/%x want=%c/%x", got.Tag, got.Body, want.tag, want.body)
					}
				default:
					t.Fatal("missing message")
				}
			}
			if len(out) != 0 {
				t.Fatal("extra messages")
			}
		})
	}
}

func TestSPQStateBindComplete(t *testing.T) {
	for _, class := range []cmdClass{cmdBind, cmdSimple, cmdExtended, cmdPrepare, cmdDescribe, cmdClose} {
		for _, pending := range []string{"none", "result", "client error", "server error"} {
			c := stateTestConn(t)
			c.cmd = class
			switch pending {
			case "result":
				c.result = newResult(CommandOK, 0)
				c.result.setCmdStatus("old")
			case "client error":
				c.errorResult = true
				c.errMsg = []byte("old error\n")
			case "server error":
				c.result = newResult(FatalError, 0)
			}
			prior := c.result
			c.rbuf = []message{{'2', nil}, {'Z', []byte{'I'}}}
			c.parse()
			if class != cmdBind {
				if c.result != prior || c.async != asyncIdle {
					t.Fatalf("non-bind class=%v result=%p prior=%p async=%v", class, c.result, prior, c.async)
				}
				continue
			}
			if c.async != asyncReady || len(c.rbuf) != 1 || c.rbuf[0].tag != 'Z' {
				t.Fatal("BindComplete did not stop before ReadyForQuery")
			}
			if pending == "none" {
				if c.result == nil || c.result.Status() != CommandOK || c.result.Suspended() {
					t.Fatal("missing clean Bind result")
				}
			} else if c.result != prior {
				t.Fatal("BindComplete replaced pending state")
			}
			if pending == "client error" && (!c.errorResult || string(c.errMsg) != "old error\n") {
				t.Fatal("client error changed")
			}
		}
	}
}

func TestSPQStateSuspended(t *testing.T) {
	for _, present := range []bool{false, true} {
		c := stateTestConn(t)
		if present {
			c.result = newResult(TuplesOK, 0)
		}
		prior := c.result
		if prior != nil && prior.Suspended() {
			t.Fatal("new result suspended")
		}
		c.rbuf = []message{{'s', nil}, {'Z', []byte{'T'}}}
		c.parse()
		if c.async != asyncReady || c.result != prior || len(c.rbuf) != 1 || c.rbuf[0].tag != 'Z' {
			t.Fatal("suspension transition changed identity or consumed Z")
		}
		if prior != nil && !prior.Suspended() {
			t.Fatal("missing suspension flag")
		}
		if newResult(TuplesOK, 0).Suspended() {
			t.Fatal("suspension leaked to later result")
		}
	}
}
