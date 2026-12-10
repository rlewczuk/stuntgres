package spq

import (
	"bytes"
	"fmt"
	"reflect"
	"testing"
)

func stateTestConn(t *testing.T) *Conn {
	t.Helper()
	encoding, standard := staticEncoding.Load(), staticStdStrings.Load()
	t.Cleanup(func() { staticEncoding.Store(encoding); staticStdStrings.Store(standard) })
	return &Conn{connProto: connProto{status: ConnectionOK, async: asyncBusy, cmd: cmdSimple, cmdActive: true, params: map[string]string{}}, verbosity: ErrorsDefault, showContext: ShowContextErrors}
}

type stateTestWant struct {
	async          asyncStatus
	result         bool
	status         ExecStatus
	fields         []FieldDesc
	tag            string
	encoding, rows int
	binary         bool
	err            string
	errorResult    bool
	saved          *Result
	left           []message
}

func stateTestCheck(t *testing.T, c *Conn, w stateTestWant) {
	t.Helper()
	if c.async != w.async || string(c.errMsg) != w.err || c.errorResult != w.errorResult || c.saved != w.saved {
		t.Fatalf("state: async=%v error=%q errorResult=%v saved=%p; want async=%v error=%q errorResult=%v saved=%p", c.async, c.errMsg, c.errorResult, c.saved, w.async, w.err, w.errorResult, w.saved)
	}
	if !reflect.DeepEqual(c.rbuf, w.left) {
		t.Fatalf("remaining messages=%#v, want %#v", c.rbuf, w.left)
	}
	if (c.result != nil) != w.result {
		t.Fatalf("result=%#v, want present=%v", c.result, w.result)
	}
	if r := c.result; r != nil {
		if r.Status() != w.status || !reflect.DeepEqual(r.Fields(), w.fields) || r.CmdStatus() != w.tag || r.ClientEncoding() != w.encoding || r.NTuples() != w.rows || r.Binary() != w.binary {
			t.Fatalf("result: status=%v fields=%#v tag=%q encoding=%d rows=%d binary=%v; want status=%v fields=%#v tag=%q encoding=%d rows=%d binary=%v", r.Status(), r.Fields(), r.CmdStatus(), r.ClientEncoding(), r.NTuples(), r.Binary(), w.status, w.fields, w.tag, w.encoding, w.rows, w.binary)
		}
	}
}

func stateTestRetained(t *testing.T, c *Conn, original []message) {
	t.Helper()
	if len(c.rbuf) != len(original) || len(original) == 0 || &c.rbuf[0] != &original[0] {
		t.Fatal("stop did not retain the original unhandled message slice")
	}
	for i := range original {
		if len(original[i].body) > 0 && &c.rbuf[i].body[0] != &original[i].body[0] {
			t.Fatal("stop copied a retained message body")
		}
	}
}

func TestSPQStateTable(t *testing.T) {
	t.Run("row01", func(t *testing.T) {
		for _, state := range []asyncStatus{asyncBusy, asyncReady, asyncCopyIn, asyncCopyOut} {
			t.Run(fmt.Sprint(state), func(t *testing.T) {
				c := stateTestConn(t)
				c.async = state
				c.result = newResult(CommandOK, 8)
				prior := c.result
				c.rbuf = []message{{'A', tNotification(42, "events", "payload")}}
				c.parse()
				stateTestCheck(t, c, stateTestWant{async: state, result: true, status: CommandOK, encoding: 8})
				if c.result != prior || c.cmd != cmdSimple || !c.cmdActive {
					t.Fatal("notification changed command or result")
				}
			})
		}
	})
	t.Run("row02", func(t *testing.T) {
		for _, state := range []asyncStatus{asyncBusy, asyncReady} {
			t.Run(fmt.Sprint(state), func(t *testing.T) {
				c := stateTestConn(t)
				c.async = state
				c.result = newResult(CommandOK, 8)
				prior := c.result
				c.rbuf = []message{{'N', tError(ErrorField{'S', "NOTICE"}, ErrorField{'M', "hello"})}}
				c.parse()
				stateTestCheck(t, c, stateTestWant{async: state, result: true, status: CommandOK, encoding: 8})
				if c.result != prior {
					t.Fatal("notice replaced pending result")
				}
			})
		}
	})
	t.Run("row03", func(t *testing.T) {
		for _, state := range []asyncStatus{asyncReady, asyncReadyMore, asyncCopyIn, asyncCopyOut} {
			for _, tag := range []byte{'C', 'S'} {
				t.Run(fmt.Sprintf("%d/%c", state, tag), func(t *testing.T) {
					c := stateTestConn(t)
					c.async = state
					c.result = newResult(CommandOK, 8)
					prior := c.result
					body := tCommandComplete("SELECT 3")
					if tag == 'S' {
						body = tParameterStatus("application_name", "changed")
					}
					c.rbuf = []message{{tag, body}, {'Z', tReady('I')}}
					original := c.rbuf
					want := []message{{tag, bytes.Clone(body)}, {'Z', []byte{'I'}}}
					c.parse()
					stateTestCheck(t, c, stateTestWant{async: state, result: true, status: CommandOK, encoding: 8, left: want})
					stateTestRetained(t, c, original)
					if c.result != prior || len(c.params) != 0 || !c.cmdActive || c.cmd != cmdSimple {
						t.Fatal("stopped parser changed command, result or parameters")
					}
				})
			}
		}
	})
	t.Run("row04", func(t *testing.T) {
		c := stateTestConn(t)
		c.async = asyncIdle
		c.rbuf = []message{{'E', tError(ErrorField{'S', "ERROR"}, ErrorField{'C', "XX000"}, ErrorField{'M', "idle error"})}}
		c.parse()
		stateTestCheck(t, c, stateTestWant{async: asyncIdle})
	})
	t.Run("row05", func(t *testing.T) {
		c := stateTestConn(t)
		c.async = asyncIdle
		c.rbuf = []message{{'S', tParameterStatus("application_name", "idle")}}
		c.parse()
		stateTestCheck(t, c, stateTestWant{async: asyncIdle})
		if !reflect.DeepEqual(c.params, map[string]string{"application_name": "idle"}) {
			t.Fatalf("parameters=%v", c.params)
		}
	})
	t.Run("row06", func(t *testing.T) {
		for _, tag := range []byte{'?', 'Z'} {
			t.Run(string(tag), func(t *testing.T) {
				c := stateTestConn(t)
				c.async, c.xact = asyncIdle, TransInTrans
				c.rbuf = []message{{tag, tReady('I')}}
				c.parse()
				stateTestCheck(t, c, stateTestWant{async: asyncIdle})
				if c.xact != TransInTrans {
					t.Fatal("idle duplicate Ready changed transaction state")
				}
			})
		}
	})
	t.Run("row07", func(t *testing.T) {
		for _, tt := range []struct {
			name        string
			prior       bool
			errorResult bool
			tag, want   string
		}{
			{"new", false, false, "SELECT 3", "SELECT 3"},
			{"tuples", true, false, "SELECT 3", "SELECT 3"},
			{"error", false, true, "SELECT 3", ""},
			{"long-tag", false, false, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-extra", "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-"},
		} {
			t.Run(tt.name, func(t *testing.T) {
				c := stateTestConn(t)
				c.clientEnc, c.errorResult = 8, tt.errorResult
				want := stateTestWant{async: asyncReady, result: !tt.errorResult, status: CommandOK, encoding: 8, tag: tt.want, errorResult: tt.errorResult, left: []message{{'Z', []byte{'I'}}}}
				if tt.prior {
					c.result = newResult(TuplesOK, 8)
					c.result.setFields([]FieldDesc{{Name: "v", TypeOID: 23, TypeSize: 4, TypeMod: -1}})
					want.status = TuplesOK
					want.fields = []FieldDesc{{Name: "v", TypeOID: 23, TypeSize: 4, TypeMod: -1}}
				}
				prior := c.result
				c.rbuf = []message{{'C', tCommandComplete(tt.tag)}, {'Z', tReady('I')}}
				c.parse()
				stateTestCheck(t, c, want)
				if tt.prior && c.result != prior {
					t.Fatal("CommandComplete replaced tuples")
				}
			})
		}
	})
	t.Run("row08", func(t *testing.T) {
		for _, tt := range []struct {
			name, query, position    string
			v                        Verbosity
			cv                       ContextVisibility
			context, want, wantQuery string
		}{
			{"no-position", "SELECT x", "", ErrorsDefault, ShowContextErrors, "", "ERROR:  boom\n", ""},
			{"no-query", "", "8", ErrorsDefault, ShowContextErrors, "", "ERROR:  boom at character 8\n", ""},
			{"neither", "", "", ErrorsDefault, ShowContextErrors, "", "ERROR:  boom\n", ""},
			{"position", "SELECT x", "8", ErrorsDefault, ShowContextErrors, "", "ERROR:  boom\nLINE 1: SELECT x\n               ^\n", "SELECT x"},
			{"terse", "SELECT x", "8", ErrorsTerse, ShowContextAlways, "inside f", "ERROR:  boom at character 8\n", "SELECT x"},
			{"sqlstate", "SELECT x", "8", ErrorsSQLState, ShowContextAlways, "inside f", "ERROR:  XX000\n", "SELECT x"},
			{"context-errors", "", "", ErrorsDefault, ShowContextErrors, "inside f", "ERROR:  boom\nCONTEXT:  inside f\n", ""},
			{"context-never", "", "", ErrorsDefault, ShowContextNever, "inside f", "ERROR:  boom\n", ""},
			{"context-always", "", "", ErrorsDefault, ShowContextAlways, "inside f", "ERROR:  boom\nCONTEXT:  inside f\n", ""},
		} {
			t.Run(tt.name, func(t *testing.T) {
				c := stateTestConn(t)
				c.clientEnc, c.cmdQuery, c.verbosity, c.showContext = 8, tt.query, tt.v, tt.cv
				c.result, c.saved, c.errorResult = newResult(TuplesChunk, 8), newResult(TuplesOK, 8), true
				c.errMsg = []byte("earlier\n")
				fields := []ErrorField{{'S', "ERROR"}, {'C', "XX000"}, {'M', "boom"}}
				if tt.position != "" {
					fields = append(fields, ErrorField{'P', tt.position})
				}
				if tt.context != "" {
					fields = append(fields, ErrorField{'W', tt.context})
				}
				wantFields := []ErrorField{{'S', "ERROR"}, {'C', "XX000"}, {'M', "boom"}}
				if tt.position != "" {
					wantFields = append(wantFields, ErrorField{'P', tt.position})
				}
				if tt.context != "" {
					wantFields = append(wantFields, ErrorField{'W', tt.context})
				}
				body := tError(fields...)
				c.rbuf = []message{{'E', body}, {'Z', tReady('I')}}
				c.parse()
				stateTestCheck(t, c, stateTestWant{async: asyncReady, result: true, status: FatalError, encoding: 8, err: "earlier\n" + tt.want, left: []message{{'Z', []byte{'I'}}}})
				if !reflect.DeepEqual(c.result.ErrorFields(), wantFields) || c.result.ErrorMessage() != tt.want || c.result.ErrorQuery() != tt.wantQuery {
					t.Fatalf("error fields=%#v message=%q query=%q", c.result.ErrorFields(), c.result.ErrorMessage(), c.result.ErrorQuery())
				}
				for i := range body {
					body[i] = 'x'
				}
				c.errMsg = []byte("replacement\n")
				if !reflect.DeepEqual(c.result.ErrorFields(), wantFields) || c.result.ErrorMessage() != tt.want || c.result.ErrorQuery() != tt.wantQuery {
					t.Fatal("error result borrowed consumed body or connection buffer")
				}
			})
		}
	})
	t.Run("row09", func(t *testing.T) {
		c := stateTestConn(t)
		c.cmdQuery = "BEGIN"
		c.rbuf = []message{{'Z', tReady('T')}}
		c.parse()
		stateTestCheck(t, c, stateTestWant{async: asyncIdle})
		if c.xact != TransInTrans || c.cmdActive || c.cmd != cmdNone || c.cmdQuery != "" {
			t.Fatalf("Ready state: xact=%v active=%v cmd=%v query=%q", c.xact, c.cmdActive, c.cmd, c.cmdQuery)
		}
	})
	t.Run("row10", func(t *testing.T) {
		for _, prior := range []bool{false, true} {
			t.Run(fmt.Sprint(prior), func(t *testing.T) {
				c := stateTestConn(t)
				c.clientEnc = 8
				want := stateTestWant{async: asyncReady, result: true, status: EmptyQuery, encoding: 8}
				if prior {
					c.result = newResult(CommandOK, 8)
					c.result.setCmdStatus("old")
					want.status, want.tag = CommandOK, "old"
				}
				old := c.result
				c.rbuf = []message{{'I', nil}}
				c.parse()
				stateTestCheck(t, c, want)
				if prior && c.result != old {
					t.Fatal("EmptyQuery replaced pending result")
				}
			})
		}
	})
	classRow := func(t *testing.T, tag byte, matching cmdClass) {
		for _, tt := range []struct {
			name   string
			cmd    cmdClass
			prior  bool
			async  asyncStatus
			result bool
		}{
			{"matching", matching, false, asyncReady, true},
			{"nonmatching", cmdSimple, false, asyncBusy, false},
			{"matching-pending", matching, true, asyncReady, true},
			{"nonmatching-pending", cmdSimple, true, asyncBusy, true},
		} {
			t.Run(tt.name, func(t *testing.T) {
				c := stateTestConn(t)
				c.cmd, c.clientEnc = tt.cmd, 8
				want := stateTestWant{async: tt.async, result: tt.result, status: CommandOK, encoding: 8}
				if tt.prior {
					c.result = newResult(CommandOK, 8)
					c.result.setCmdStatus("old")
					want.tag = "old"
				}
				old := c.result
				c.rbuf = []message{{tag, nil}}
				c.parse()
				stateTestCheck(t, c, want)
				if tt.prior && c.result != old {
					t.Fatal("completion replaced pending result")
				}
			})
		}
	}
	t.Run("row11", func(t *testing.T) { classRow(t, '1', cmdPrepare) })
	t.Run("row12", func(t *testing.T) {
		c := stateTestConn(t)
		c.result = newResult(CommandOK, 8)
		prior := c.result
		c.rbuf = []message{{'2', nil}}
		c.parse()
		stateTestCheck(t, c, stateTestWant{async: asyncBusy, result: true, status: CommandOK, encoding: 8})
		if c.result != prior {
			t.Fatal("BindComplete replaced result")
		}
	})
	t.Run("row13", func(t *testing.T) { classRow(t, '3', cmdClose) })
	t.Run("row14", func(t *testing.T) {
		c := stateTestConn(t)
		c.rbuf = []message{{'S', tParameterStatus("client_encoding", "LATIN1")}}
		c.parse()
		stateTestCheck(t, c, stateTestWant{async: asyncBusy})
		if c.params["client_encoding"] != "LATIN1" || c.clientEnc != 8 || staticEncoding.Load() != 8 {
			t.Fatal("busy ParameterStatus lost encoding side effects")
		}
	})
	t.Run("row15", func(t *testing.T) {
		for _, tt := range []struct {
			name               string
			errorResult, fatal bool
		}{{"error-result", true, false}, {"fatal", false, true}} {
			t.Run(tt.name, func(t *testing.T) {
				c := stateTestConn(t)
				c.errorResult = tt.errorResult
				want := stateTestWant{async: asyncBusy, errorResult: tt.errorResult}
				if tt.fatal {
					c.result = newResult(FatalError, 8)
					want.result, want.status, want.encoding = true, FatalError, 8
				}
				prior := c.result
				c.rbuf = []message{{'T', []byte{0}}}
				c.parse()
				stateTestCheck(t, c, want)
				if c.result != prior {
					t.Fatal("ignored RowDescription changed error result")
				}
			})
		}
		for _, tt := range []struct {
			name         string
			fields, want []FieldDesc
			binary       bool
		}{
			{"text", []FieldDesc{{Name: "v", TypeOID: 23, TypeSize: 4, TypeMod: -1}}, []FieldDesc{{Name: "v", TypeOID: 23, TypeSize: 4, TypeMod: -1}}, false},
			{"binary", []FieldDesc{{Name: "v", TypeOID: 23, TypeSize: 4, TypeMod: -1, Format: 1}}, []FieldDesc{{Name: "v", TypeOID: 23, TypeSize: 4, TypeMod: -1, Format: 1}}, true},
			{"mixed", []FieldDesc{{Name: "a", Format: 1}, {Name: "b"}}, []FieldDesc{{Name: "a", Format: 1}, {Name: "b"}}, false},
			{"empty", nil, []FieldDesc{}, false},
		} {
			for _, mode := range []string{"normal", "describe-new", "describe-existing"} {
				t.Run(tt.name+"/"+mode, func(t *testing.T) {
					c := stateTestConn(t)
					c.clientEnc = 8
					want := stateTestWant{async: asyncBusy, result: true, status: TuplesOK, encoding: 8, fields: tt.want, binary: tt.binary}
					if mode != "normal" {
						c.cmd = cmdDescribe
						want.async, want.status = asyncReady, CommandOK
					}
					if mode == "describe-existing" {
						c.result = newResult(CommandOK, 8)
						c.result.setCmdStatus("old")
						c.result.setParamTypes([]uint32{23})
						want.tag = "old"
					}
					prior := c.result
					c.rbuf = []message{{'T', tRowDescription(tt.fields...)}}
					c.parse()
					stateTestCheck(t, c, want)
					if prior != nil && (c.result != prior || !reflect.DeepEqual(c.result.ParamTypes(), []uint32{23})) {
						t.Fatal("describe replaced existing result or parameter types")
					}
				})
			}
		}
		t.Run("pending-stop", func(t *testing.T) {
			c := stateTestConn(t)
			c.result = newResult(CommandOK, 8)
			prior := c.result
			c.rbuf = []message{{'T', tRowDescription(FieldDesc{Name: "v", TypeOID: 23, TypeSize: 4, TypeMod: -1})}, {'D', tDataRow([]byte("1"))}}
			original := c.rbuf
			want := []message{{'T', tRowDescription(FieldDesc{Name: "v", TypeOID: 23, TypeSize: 4, TypeMod: -1})}, {'D', []byte{0, 1, 0, 0, 0, 1, '1'}}}
			c.parse()
			stateTestCheck(t, c, stateTestWant{async: asyncReady, result: true, status: CommandOK, encoding: 8, left: want})
			stateTestRetained(t, c, original)
			if c.result != prior {
				t.Fatal("pending-stop replaced result")
			}
		})
	})
	t.Run("row16", func(t *testing.T) { classRow(t, 'n', cmdDescribe) })
	t.Run("row17", func(t *testing.T) {
		c := stateTestConn(t)
		c.clientEnc = 8
		c.result = newResult(TuplesOK, 6)
		prior := c.result
		c.rbuf = []message{{'t', tParameterDescription(23, 25)}}
		c.parse()
		stateTestCheck(t, c, stateTestWant{async: asyncBusy, result: true, status: CommandOK, encoding: 8})
		if c.result == prior || !reflect.DeepEqual(c.result.ParamTypes(), []uint32{23, 25}) {
			t.Fatalf("parameter types=%v, prior reused=%v", c.result.ParamTypes(), c.result == prior)
		}
	})
	t.Run("row18", func(t *testing.T) {
		for _, status := range []ExecStatus{TuplesOK, TuplesChunk} {
			t.Run(fmt.Sprint(status), func(t *testing.T) {
				c := stateTestConn(t)
				c.result = newResult(status, 8)
				c.result.setFields([]FieldDesc{{Name: "v", TypeOID: 23, TypeSize: 4, TypeMod: -1}})
				c.rbuf = []message{{'D', tDataRow([]byte("1"))}}
				c.parse()
				stateTestCheck(t, c, stateTestWant{async: asyncBusy, result: true, status: status, encoding: 8, rows: 1, fields: []FieldDesc{{Name: "v", TypeOID: 23, TypeSize: 4, TypeMod: -1}}})
				if value, null := c.result.Value(0, 0); null || string(value) != "1" {
					t.Fatalf("row value=%q null=%v", value, null)
				}
			})
		}
		for _, tt := range []struct {
			name  string
			fatal bool
		}{{"error-result", false}, {"fatal", true}} {
			t.Run(tt.name, func(t *testing.T) {
				c := stateTestConn(t)
				want := stateTestWant{async: asyncBusy, errorResult: !tt.fatal}
				c.errorResult = !tt.fatal
				if tt.fatal {
					c.result = newResult(FatalError, 8)
					want.result, want.status, want.encoding = true, FatalError, 8
				}
				prior := c.result
				c.rbuf = []message{{'D', []byte{0}}}
				c.parse()
				stateTestCheck(t, c, want)
				if c.result != prior {
					t.Fatal("ignored DataRow replaced error")
				}
			})
		}
		for _, prior := range []bool{false, true} {
			t.Run(fmt.Sprintf("without-description/%v", prior), func(t *testing.T) {
				c := stateTestConn(t)
				if prior {
					c.result = newResult(CommandOK, 8)
				}
				c.saved = newResult(TuplesOK, 8)
				c.rbuf = []message{{'D', tDataRow([]byte("1"))}}
				c.parse()
				stateTestCheck(t, c, stateTestWant{async: asyncBusy, errorResult: true, err: "server sent data (\"D\" message) without prior row description (\"T\" message)\n"})
			})
		}
	})
	copyRow := func(t *testing.T, tag byte, status ExecStatus, state asyncStatus) {
		for _, tt := range []struct {
			name    string
			overall bool
			formats []int16
			fields  []FieldDesc
		}{
			{"overall-binary-mixed", true, []int16{0, 1}, []FieldDesc{{Format: 0}, {Format: 1}}},
			{"overall-text-all-binary", false, []int16{1, 1}, []FieldDesc{{Format: 1}, {Format: 1}}},
		} {
			t.Run(tt.name, func(t *testing.T) {
				c := stateTestConn(t)
				c.clientEnc = 8
				c.rbuf = []message{{tag, tCopyResponse(tt.overall, tt.formats...)}, {'d', []byte("copy data")}}
				c.parse()
				stateTestCheck(t, c, stateTestWant{async: state, result: true, status: status, encoding: 8, fields: tt.fields, binary: tt.overall, left: []message{{'d', []byte("copy data")}}})
			})
		}
	}
	t.Run("row19", func(t *testing.T) { copyRow(t, 'G', CopyIn, asyncCopyIn) })
	t.Run("row20", func(t *testing.T) { copyRow(t, 'H', CopyOut, asyncCopyOut) })
	t.Run("row21", func(t *testing.T) {
		for _, tag := range []byte{'d', 'c'} {
			t.Run(string(tag), func(t *testing.T) {
				c := stateTestConn(t)
				c.result = newResult(CommandOK, 8)
				prior := c.result
				c.rbuf = []message{{tag, []byte("ignored")}}
				c.parse()
				stateTestCheck(t, c, stateTestWant{async: asyncBusy, result: true, status: CommandOK, encoding: 8})
				if c.result != prior {
					t.Fatal("skipped COPY data replaced result")
				}
			})
		}
	})
	t.Run("row22", func(t *testing.T) {
		c := stateTestConn(t)
		c.result, c.saved = newResult(TuplesChunk, 8), newResult(TuplesOK, 8)
		c.rbuf = []message{{'?', nil}, {'Z', tReady('I')}}
		c.parse()
		stateTestCheck(t, c, stateTestWant{async: asyncReady, errorResult: true, err: "unexpected response from server; first received character was \"?\"\n", left: []message{{'Z', []byte{'I'}}}})
	})
	t.Run("decoder-error", func(t *testing.T) {
		for _, tt := range []struct {
			tag  byte
			body []byte
			want string
		}{
			{'T', []byte{0, 1}, "message contents do not agree with length in message type \"T\"\n"},
			{'A', []byte{0}, "message contents do not agree with length in message type \"A\"\n"},
			{'N', []byte{'M'}, "message contents do not agree with length in message type \"N\"\n"},
			{'E', []byte{'M'}, "message contents do not agree with length in message type \"E\"\n"},
			{'S', []byte{'n', 0}, "message contents do not agree with length in message type \"S\"\n"},
			{'Z', nil, "message contents do not agree with length in message type \"Z\"\n"},
			{'C', []byte{'x'}, "message contents do not agree with length in message type \"C\"\n"},
			{'t', []byte{0, 1}, "message contents do not agree with length in message type \"t\"\n"},
			{'G', []byte{0}, "message contents do not agree with length in message type \"G\"\n"},
			{'H', []byte{0}, "message contents do not agree with length in message type \"H\"\n"},
		} {
			t.Run(string(tt.tag), func(t *testing.T) {
				c := stateTestConn(t)
				c.errMsg = []byte("earlier\n")
				c.saved = newResult(TuplesOK, 8)
				if tt.tag != 'T' {
					c.result = newResult(CommandOK, 8)
				}
				c.rbuf = []message{{tt.tag, tt.body}, {'C', tCommandComplete("SELECT 3")}}
				original := c.rbuf[1:]
				c.parse()
				stateTestCheck(t, c, stateTestWant{async: asyncReady, errorResult: true, err: "earlier\n" + tt.want, left: []message{{'C', []byte("SELECT 3\x00")}}})
				stateTestRetained(t, c, original)
			})
		}
	})
}

func TestSPQStateParameterStatus(t *testing.T) {
	for _, tt := range []struct {
		name, value string
		encoding    int
		standard    bool
		version     int
	}{
		{"client_encoding", "LATIN1", 8, true, 123},
		{"client_encoding", "not_an_encoding", 0, true, 123},
		{"standard_conforming_strings", "on", 6, true, 123},
		{"standard_conforming_strings", "off", 6, false, 123},
		{"standard_conforming_strings", "ON", 6, false, 123},
		{"server_version", "18.0", 6, true, 180000},
		{"server_version", "9.6.3", 6, true, 90603},
		{"server_version", "17", 6, true, 170000},
		{"server_version", "9.6", 6, true, 90600},
		{"server_version", "devel", 6, true, 0},
		{"server_version", "18.2devel", 6, true, 180002},
		{"server_version", "9.6.3beta1", 6, true, 90603},
		{"server_version", "17beta1", 6, true, 170000},
		{"application_name", "state test", 6, true, 123},
	} {
		t.Run(tt.name+"/"+tt.value, func(t *testing.T) {
			c := stateTestConn(t)
			c.clientEnc, c.stdStrings, c.sversion = 6, true, 123
			staticEncoding.Store(6)
			staticStdStrings.Store(true)
			if tt.name == "standard_conforming_strings" && tt.value == "on" {
				c.stdStrings = false
				staticStdStrings.Store(false)
			}
			c.params["existing"] = "kept"
			c.rbuf = []message{{'S', tParameterStatus(tt.name, tt.value)}}
			c.parse()
			stateTestCheck(t, c, stateTestWant{async: asyncBusy})
			if !reflect.DeepEqual(c.params, map[string]string{"existing": "kept", tt.name: tt.value}) || c.clientEnc != tt.encoding || staticEncoding.Load() != int32(tt.encoding) || c.stdStrings != tt.standard || staticStdStrings.Load() != tt.standard || c.sversion != tt.version {
				t.Fatalf("params=%v encoding=%d/%d standard=%v/%v version=%d; want encoding=%d standard=%v version=%d", c.params, c.clientEnc, staticEncoding.Load(), c.stdStrings, staticStdStrings.Load(), c.sversion, tt.encoding, tt.standard, tt.version)
			}
		})
	}
}

func TestSPQStateReady(t *testing.T) {
	for _, tt := range []struct {
		tag  byte
		want TransactionStatus
	}{{'T', TransInTrans}, {'I', TransIdle}, {'E', TransInError}} {
		t.Run(string(tt.tag), func(t *testing.T) {
			c := stateTestConn(t)
			c.cmdQuery = "SELECT x"
			c.rbuf = []message{{'Z', tReady(tt.tag)}, {'S', tParameterStatus("application_name", "after ready")}, {'E', tError(ErrorField{'S', "ERROR"}, ErrorField{'M', "idle error"})}, {'?', nil}, {'Z', tReady('I')}}
			c.parse()
			stateTestCheck(t, c, stateTestWant{async: asyncIdle})
			if c.xact != tt.want || c.cmdActive || c.cmd != cmdNone || c.cmdQuery != "" || !reflect.DeepEqual(c.params, map[string]string{"application_name": "after ready"}) {
				t.Fatalf("Ready state: xact=%v active=%v cmd=%v query=%q params=%v", c.xact, c.cmdActive, c.cmd, c.cmdQuery, c.params)
			}
		})
	}
	t.Run("startup-status-bad", func(t *testing.T) {
		c := stateTestConn(t)
		c.status, c.cmd, c.cmdQuery = ConnectionBad, cmdStartup, "startup"
		c.rbuf = []message{{'S', tParameterStatus("client_encoding", "LATIN1")}, {'S', tParameterStatus("server_version", "18.0")}, {'Z', tReady('I')}}
		c.parse()
		stateTestCheck(t, c, stateTestWant{async: asyncIdle})
		if c.status != ConnectionBad || c.cmdActive || c.cmd != cmdNone || c.cmdQuery != "" || c.xact != TransIdle || c.clientEnc != 8 || staticEncoding.Load() != 8 || c.sversion != 180000 || !reflect.DeepEqual(c.params, map[string]string{"client_encoding": "LATIN1", "server_version": "18.0"}) {
			t.Fatalf("startup status=%v cmd=%v active=%v query=%q xact=%v encoding=%d/%d version=%d params=%v", c.status, c.cmd, c.cmdActive, c.cmdQuery, c.xact, c.clientEnc, staticEncoding.Load(), c.sversion, c.params)
		}
	})
	t.Run("command-complete-stops-before-ready", func(t *testing.T) {
		c := stateTestConn(t)
		c.cmdQuery, c.clientEnc, c.xact = "SELECT 3", 8, TransInTrans
		c.rbuf = []message{{'C', tCommandComplete("SELECT 3")}, {'Z', tReady('I')}}
		original := c.rbuf[1:]
		c.parse()
		stateTestCheck(t, c, stateTestWant{async: asyncReady, result: true, status: CommandOK, encoding: 8, tag: "SELECT 3", left: []message{{'Z', []byte{'I'}}}})
		stateTestRetained(t, c, original)
		if !c.cmdActive || c.cmd != cmdSimple || c.cmdQuery != "SELECT 3" || c.xact != TransInTrans {
			t.Fatal("CommandComplete ended command before ReadyForQuery")
		}
		retained := c.result
		c.result, c.async = nil, asyncBusy
		c.parse()
		stateTestCheck(t, c, stateTestWant{async: asyncIdle})
		if c.cmdActive || c.cmd != cmdNone || c.cmdQuery != "" || c.xact != TransIdle || retained.CmdStatus() != "SELECT 3" {
			t.Fatal("ReadyForQuery did not finish command or mutated collected result")
		}
	})
	t.Run("asynchronous-before-stop", func(t *testing.T) {
		c := stateTestConn(t)
		c.async = asyncReady
		c.result = newResult(CommandOK, 8)
		prior := c.result
		c.rbuf = []message{{'A', tNotification(42, "events", "payload")}, {'N', tError(ErrorField{'S', "NOTICE"}, ErrorField{'M', "hello"})}, {'S', tParameterStatus("application_name", "not yet")}, {'Z', tReady('I')}}
		original := c.rbuf[2:]
		c.parse()
		stateTestCheck(t, c, stateTestWant{async: asyncReady, result: true, status: CommandOK, encoding: 8, left: []message{{'S', []byte("application_name\x00not yet\x00")}, {'Z', []byte{'I'}}}})
		stateTestRetained(t, c, original)
		if c.result != prior || len(c.params) != 0 {
			t.Fatal("asynchronous messages changed pending result or crossed stop")
		}
	})
}

func TestSPQStateResults(t *testing.T) {
	t.Run("pending-and-drop", func(t *testing.T) {
		for _, present := range []bool{false, true} {
			for _, failed := range []bool{false, true} {
				c := stateTestConn(t)
				if present {
					c.result = newResult(CommandOK, 8)
				}
				c.errorResult = failed
				c.saved = newResult(TuplesOK, 8)
				c.errMsg = []byte("kept\n")
				if c.pending() != (present || failed) {
					t.Fatal("pending")
				}
				c.dropResult()
				if c.pending() || c.saved != nil || string(c.errMsg) != "kept\n" || c.async != asyncBusy {
					t.Fatal("dropResult changed unrelated state")
				}
				c.result, c.saved = newResult(CommandOK, 8), newResult(TuplesOK, 8)
				c.saveErrorResult()
				if c.result != nil || c.saved != nil || !c.errorResult || string(c.errMsg) != "kept\n" {
					t.Fatal("saveErrorResult")
				}
			}
		}
	})
	t.Run("prepare-identities", func(t *testing.T) {
		c := stateTestConn(t)
		normal, base := newResult(TuplesChunk, 8), newResult(TuplesOK, 8)
		c.result, c.saved, c.errorResult = normal, base, true
		c.errMsg, c.errReported, c.async = []byte("first\nsecond\n"), 6, asyncReady
		if c.prepareResult() != normal || c.result != base || c.saved != nil || c.errorResult || c.errReported != 6 || c.async != asyncReady {
			t.Fatal("normal collection")
		}
		fatal := newResult(FatalError, 8)
		c.result = fatal
		if c.prepareResult() != fatal || c.errReported != 13 || c.result != nil || c.async != asyncReady {
			t.Fatal("fatal collection")
		}
	})
	t.Run("synthetic-errors", func(t *testing.T) {
		for _, tc := range []struct {
			name, text string
			offset     int
			failed     bool
			want       string
		}{
			{"suffix", "first\nsecond\n", 6, true, "second\n"},
			{"negative", "first\nsecond\n", -1, true, "first\nsecond\n"},
			{"beyond", "first\nsecond\n", 14, true, "first\nsecond\n"},
			{"empty", "", 0, true, ""},
			{"fallback", "", 0, false, "no error text available\n"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				c := stateTestConn(t)
				c.clientEnc, c.errMsg, c.errReported, c.errorResult = 8, []byte(tc.text), tc.offset, tc.failed
				r := c.prepareResult()
				if r.Status() != FatalError || r.ClientEncoding() != 8 || r.ErrorMessage() != tc.want || len(r.ErrorFields()) != 0 || r.ErrorQuery() != "" || c.errReported != len(c.errMsg) || c.errorResult || c.async != asyncBusy {
					t.Fatalf("synthetic error: %#v / %q", r, c.errMsg)
				}
				for i := range c.errMsg {
					c.errMsg[i] = 'x'
				}
				c.errMsg = append(c.errMsg[:0], "replacement"...)
				if r.ErrorMessage() != tc.want {
					t.Fatal("synthetic result aliases connection error buffer")
				}
			})
		}
	})
	t.Run("server-errors-owned-and-accumulated", func(t *testing.T) {
		c := stateTestConn(t)
		c.clientEnc, c.cmdQuery = 8, "SELECT x"
		body := tError(ErrorField{'S', "ERROR"}, ErrorField{'C', "XX000"}, ErrorField{'M', "first"}, ErrorField{'P', "8"})
		c.rbuf = []message{{tag: 'E', body: body}, {tag: 'E', body: tError(ErrorField{'S', "ERROR"}, ErrorField{'M', "second"})}}
		c.parse()
		first := c.prepareResult()
		if first.ErrorMessage() != "ERROR:  first\nLINE 1: SELECT x\n               ^\n" || first.ErrorQuery() != "SELECT x" || c.errReported != len(c.errMsg) || len(c.rbuf) != 1 {
			t.Fatal("first error")
		}
		for i := range body {
			body[i] = 'x'
		}
		c.async = asyncBusy
		c.parse()
		second := c.prepareResult()
		if second.ErrorMessage() != "ERROR:  second\n" || string(c.errMsg) != "ERROR:  first\nLINE 1: SELECT x\n               ^\nERROR:  second\n" || c.errReported != len(c.errMsg) {
			t.Fatalf("accumulation: %q", c.errMsg)
		}
		c.dropResult()
		for i := range c.errMsg {
			c.errMsg[i] = 'x'
		}
		c.errMsg = []byte("new\n")
		if v, ok := first.ErrorField('M'); !ok || v != "first" {
			t.Fatal("error fields alias body")
		}
		if first.ErrorMessage() != "ERROR:  first\nLINE 1: SELECT x\n               ^\n" || first.ErrorQuery() != "SELECT x" || second.ErrorMessage() != "ERROR:  second\n" {
			t.Fatal("delivered errors changed")
		}
	})
	t.Run("connection-loss-once", func(t *testing.T) {
		c := stateTestConn(t)
		c.errMsg = []byte("prior\n")
		c.connectionLost()
		c.connectionLost()
		if c.status != ConnectionBad || !c.lost || string(c.errMsg) != "prior\nserver closed the connection unexpectedly\n\tThis probably means the server terminated abnormally\n\tbefore or while processing the request.\n" {
			t.Fatalf("loss: %q", c.errMsg)
		}
	})
}

func TestSPQStateRows(t *testing.T) {
	fields := []FieldDesc{{Name: "v", TypeOID: 23, TypeSize: 4, TypeMod: -1}}
	check := func(t *testing.T, r *Result, status ExecStatus, values []string, tag string) {
		t.Helper()
		if r == nil || r.Status() != status || r.NTuples() != len(values) || !reflect.DeepEqual(r.Fields(), fields) || r.ClientEncoding() != 8 || r.Binary() || r.CmdStatus() != tag || r.ErrorMessage() != "" {
			t.Fatalf("row result: %#v", r)
		}
		for i, want := range values {
			v, null := r.Value(i, 0)
			if null || string(v) != want {
				t.Fatalf("row %d=%q null=%v, want %q", i, v, null, want)
			}
		}
	}
	stream := func(count int) []message {
		m := []message{{tag: 'T', body: tRowDescription(fields...)}}
		for _, v := range []string{"1", "2", "3", "4"}[:count] {
			m = append(m, message{tag: 'D', body: tDataRow([]byte(v))})
		}
		return append(m, message{tag: 'C', body: tCommandComplete(fmt.Sprintf("SELECT %d", count))}, message{tag: 'Z', body: tReady('I')})
	}
	t.Run("normal", func(t *testing.T) {
		c := stateTestConn(t)
		c.clientEnc, c.rbuf = 8, stream(3)
		c.parse()
		if c.async != asyncReady || len(c.rbuf) != 1 || c.rbuf[0].tag != 'Z' {
			t.Fatal("normal stop")
		}
		r := c.prepareResult()
		check(t, r, TuplesOK, []string{"1", "2", "3"}, "SELECT 3")
		c.async = asyncBusy
		c.parse()
		if c.async != asyncIdle || c.rbuf != nil || c.result != nil || c.cmdActive {
			t.Fatal("ready completion")
		}
		check(t, r, TuplesOK, []string{"1", "2", "3"}, "SELECT 3")
	})
	for _, tc := range []struct {
		name        string
		single      bool
		size, count int
		status      ExecStatus
		chunks      [][]string
		final       string
	}{
		{"single", true, 1, 3, SingleTuple, [][]string{{"1"}, {"2"}, {"3"}}, "SELECT 3"},
		{"full-chunks", false, 2, 4, TuplesChunk, [][]string{{"1", "2"}, {"3", "4"}}, "SELECT 4"},
		{"short-chunk", false, 2, 3, TuplesChunk, [][]string{{"1", "2"}}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := stateTestConn(t)
			c.clientEnc, c.partial, c.singleRow, c.maxChunk, c.rbuf = 8, true, tc.single, tc.size, stream(tc.count)
			var delivered []*Result
			for _, values := range tc.chunks {
				c.parse()
				if c.async != asyncReadyMore || c.saved == nil || c.saved.Status() != TuplesOK || c.saved.NTuples() != 0 {
					t.Fatal("full chunk boundary")
				}
				base := c.saved
				r := c.prepareResult()
				check(t, r, tc.status, values, "")
				if c.result != base || c.saved != nil || c.async != asyncReadyMore {
					t.Fatal("base not restored")
				}
				delivered = append(delivered, r)
				c.async = asyncBusy
			}
			c.parse()
			if c.async != asyncReady || len(c.rbuf) != 1 || c.rbuf[0].tag != 'Z' {
				t.Fatal("command boundary")
			}
			if tc.name == "short-chunk" {
				base := c.saved
				check(t, c.prepareResult(), TuplesChunk, []string{"3"}, "SELECT 3")
				if base == nil || c.result != base || c.async != asyncReady {
					t.Fatal("short chunk base")
				}
			}
			check(t, c.prepareResult(), TuplesOK, nil, tc.final)
			if c.result != nil || c.saved != nil || c.async != asyncReady {
				t.Fatal("final collection")
			}
			for i, r := range delivered {
				check(t, r, tc.status, tc.chunks[i], "")
			}
			c.async = asyncBusy
			c.parse()
			if c.async != asyncIdle || c.rbuf != nil {
				t.Fatal("end of stream")
			}
		})
	}
	t.Run("errors-discard-undelivered", func(t *testing.T) {
		for _, partialRow := range []bool{false, true} {
			c := stateTestConn(t)
			c.clientEnc, c.partial, c.maxChunk = 8, true, 2
			c.rbuf = []message{{tag: 'T', body: tRowDescription(fields...)}, {tag: 'D', body: tDataRow([]byte("1"))}, {tag: 'D', body: tDataRow([]byte("2"))}}
			c.parse()
			first := c.prepareResult()
			check(t, first, TuplesChunk, []string{"1", "2"}, "")
			c.async = asyncBusy
			if partialRow {
				c.rbuf = append(c.rbuf, message{tag: 'D', body: tDataRow([]byte("3"))})
			}
			c.rbuf = append(c.rbuf, message{tag: 'E', body: tError(ErrorField{'S', "ERROR"}, ErrorField{'M', "boom"})})
			c.parse()
			if c.async != asyncReady || c.saved != nil || c.errorResult || c.rbuf != nil {
				t.Fatal("error state")
			}
			r := c.prepareResult()
			if r.Status() != FatalError || r.ErrorMessage() != "ERROR:  boom\n" || c.result != nil || c.saved != nil {
				t.Fatal("error must not leave synthetic success")
			}
			check(t, first, TuplesChunk, []string{"1", "2"}, "")
		}
	})
	t.Run("invalid-data-row", func(t *testing.T) {
		for _, body := range [][]byte{tDataRow([]byte("1"), []byte("2")), {0, 1}, {0, 1, 255, 255, 255, 254}, {0, 1, 0, 0, 0, 2, '1'}} {
			c := stateTestConn(t)
			c.result = newResult(TuplesOK, 8)
			c.result.setFields(fields)
			c.saved = newResult(TuplesOK, 8)
			c.rbuf = []message{{tag: 'D', body: body}}
			c.parse()
			stateTestCheck(t, c, stateTestWant{async: asyncBusy, errorResult: true, err: "insufficient data in \"D\" message\n"})
		}
	})
	t.Run("owned-storage-null-empty-and-metadata", func(t *testing.T) {
		c := stateTestConn(t)
		c.clientEnc, c.partial, c.maxChunk = 8, true, 2
		body := tDataRow([]byte("1"))
		c.rbuf = []message{{tag: 'T', body: tRowDescription(fields...)}, {tag: 'D', body: body}}
		c.parse()
		if c.async != asyncBusy || c.result.NTuples() != 1 || c.saved == nil {
			t.Fatal("premature boundary")
		}
		body[len(body)-1] = 'x'
		c.rbuf = []message{{tag: 'D', body: tDataRow([]byte("2"))}}
		c.parse()
		if c.async != asyncReadyMore {
			t.Fatal("missing exact boundary")
		}
		first := c.prepareResult()
		check(t, first, TuplesChunk, []string{"1", "2"}, "")
		c.async = asyncBusy
		c.rbuf = []message{{tag: 'D', body: tDataRow(nil)}, {tag: 'D', body: tDataRow([]byte{})}}
		c.parse()
		second := c.prepareResult()
		if second.Status() != TuplesChunk || second.NTuples() != 2 || second.CmdStatus() != "" || second.ErrorMessage() != "" || second.ClientEncoding() != 8 || second.Binary() || !reflect.DeepEqual(second.Fields(), fields) {
			t.Fatal("cloned metadata")
		}
		if v, null := second.Value(0, 0); !null || v != nil {
			t.Fatal("NULL")
		}
		if v, null := second.Value(1, 0); null || len(v) != 0 {
			t.Fatal("empty value")
		}
		if !bytes.Equal(second.RowData(), []byte{0, 1, 255, 255, 255, 255, 0, 1, 0, 0, 0, 0}) {
			t.Fatalf("row layout: %v", second.RowData())
		}
		c.dropResult()
		check(t, first, TuplesChunk, []string{"1", "2"}, "")
	})
	t.Run("clone-meta-only", func(t *testing.T) {
		r := newResult(TuplesOK, 8)
		r.setFields([]FieldDesc{{Name: "v", TypeOID: 23, TypeSize: 4, TypeMod: -1, Format: 1}})
		r.setCmdStatus("SELECT 1")
		r.setError([]ErrorField{{'M', "old"}}, "old\n", "old query")
		r.appendRow(tDataRow([]byte("1")))
		copy := r.cloneMeta(TuplesChunk)
		if copy.Status() != TuplesChunk || copy.NTuples() != 0 || copy.RowData() != nil || copy.CmdStatus() != "" || copy.ErrorMessage() != "" || len(copy.ErrorFields()) != 0 || copy.ErrorQuery() != "" || !copy.Binary() || copy.ClientEncoding() != 8 || !reflect.DeepEqual(copy.Fields(), r.Fields()) {
			t.Fatal("clone carries non-metadata")
		}
	})
}
