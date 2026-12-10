package spq

import (
	"bytes"
	"reflect"
	"testing"
)

func TestSPQEnumValues(t *testing.T) {
	// Typed slices check assignability as well as every independent literal value.
	groups := []struct {
		name      string
		got, want any
	}{
		{"ConnStatus", []ConnStatus{ConnectionOK, ConnectionBad, ConnectionStarted, ConnectionMade, ConnectionAwaitingResponse, ConnectionAuthOK, ConnectionSetEnv, ConnectionSSLStartup, ConnectionNeeded, ConnectionCheckWritable, ConnectionConsume, ConnectionGSSStartup, ConnectionCheckTarget, ConnectionCheckStandby, ConnectionAllocated, ConnectionAuthenticating}, []ConnStatus{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}},
		{"PollingStatus", []PollingStatus{PollingFailed, PollingReading, PollingWriting, PollingOK, PollingActive}, []PollingStatus{0, 1, 2, 3, 4}},
		{"ExecStatus", []ExecStatus{EmptyQuery, CommandOK, TuplesOK, CopyOut, CopyIn, BadResponse, NonfatalError, FatalError, CopyBoth, SingleTuple, PipelineSync, PipelineAborted, TuplesChunk}, []ExecStatus{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}},
		{"TransactionStatus", []TransactionStatus{TransIdle, TransActive, TransInTrans, TransInError, TransUnknown}, []TransactionStatus{0, 1, 2, 3, 4}},
		{"Verbosity", []Verbosity{ErrorsTerse, ErrorsDefault, ErrorsVerbose, ErrorsSQLState}, []Verbosity{0, 1, 2, 3}},
		{"ContextVisibility", []ContextVisibility{ShowContextNever, ShowContextErrors, ShowContextAlways}, []ContextVisibility{0, 1, 2}},
		{"PingStatus", []PingStatus{PingOK, PingReject, PingNoResponse, PingNoAttempt}, []PingStatus{0, 1, 2, 3}},
		{"diagnostics", []byte{DiagSeverity, DiagSeverityNonlocalized, DiagSQLState, DiagMessagePrimary, DiagMessageDetail, DiagMessageHint, DiagStatementPosition, DiagInternalPosition, DiagInternalQuery, DiagContext, DiagSchemaName, DiagTableName, DiagColumnName, DiagDatatypeName, DiagConstraintName, DiagSourceFile, DiagSourceLine, DiagSourceFunction}, []byte{'S', 'V', 'C', 'M', 'D', 'H', 'P', 'p', 'q', 'W', 's', 't', 'c', 'd', 'n', 'F', 'L', 'R'}},
	}
	for _, tc := range groups {
		t.Run(tc.name, func(t *testing.T) {
			if !reflect.DeepEqual(tc.got, tc.want) {
				t.Errorf("got %v, want %v", tc.got, tc.want)
			}
		})
	}
	if MaxParams != 65535 {
		t.Errorf("MaxParams = %d, want 65535", MaxParams)
	}
}

func TestSPQMessagesFrontend(t *testing.T) {
	cases := []struct {
		name string
		got  []byte
		want string
	}{
		{"query", appendQuery(nil, "SELECT 1"), "SELECT 1\x00"},
		{"query prefix", appendQuery([]byte("!"), "a\x00discard"), "!a\x00"},
		{"parse empty", appendParse(nil, "s", "q", nil), "s\x00q\x00\x00\x00"},
		{"parse types", appendParse(nil, "s", "q", []uint32{23, 25}), "s\x00q\x00\x00\x02\x00\x00\x00\x17\x00\x00\x00\x19"},
		{"parse clipping", appendParse(nil, "s\x00lost", "q\x00lost", nil), "s\x00q\x00\x00\x00"},
		{"bind empty", appendBind(nil, "", "", nil, 0), "\x00\x00\x00\x00\x00\x00\x00\x01\x00\x00"},
		{"bind text", appendBind(nil, "p", "s", []Param{{Value: []byte("hi")}}, 0), "p\x00s\x00\x00\x00\x00\x01\x00\x00\x00\x02hi\x00\x01\x00\x00"},
		{"bind null", appendBind(nil, "p", "s", []Param{{Null: true, Value: []byte("ignored")}}, 1), "p\x00s\x00\x00\x00\x00\x01\xff\xff\xff\xff\x00\x01\x00\x01"},
		{"bind mixed", appendBind(nil, "p", "s", []Param{{Value: []byte("x")}, {Null: true}, {Binary: true, Value: []byte{0, 255}}}, 1), "p\x00s\x00\x00\x03\x00\x00\x00\x00\x00\x01\x00\x03\x00\x00\x00\x01x\xff\xff\xff\xff\x00\x00\x00\x02\x00\xff\x00\x01\x00\x01"},
		{"bind clipping", appendBind(nil, "p\x00lost", "s\x00lost", nil, 0), "p\x00s\x00\x00\x00\x00\x00\x00\x01\x00\x00"},
		{"bind nonnull empty", appendBind(nil, "", "", []Param{{Value: []byte{}}}, 0), "\x00\x00\x00\x00\x00\x01\x00\x00\x00\x00\x00\x01\x00\x00"},
		{"bind binary null", appendBind(nil, "", "", []Param{{Null: true, Binary: true, Value: []byte("ignored")}}, 1), "\x00\x00\x00\x01\x00\x01\x00\x01\xff\xff\xff\xff\x00\x01\x00\x01"},
		{"describe", appendDescribe(nil, 'S', "s"), "Ss\x00"},
		{"describe clipping", appendDescribe(nil, 'S', "s\x00lost"), "Ss\x00"},
		{"execute", appendExecute(nil, "p", 258), "p\x00\x00\x00\x01\x02"},
		{"execute clipping signed", appendExecute(nil, "p\x00lost", -1), "p\x00\xff\xff\xff\xff"},
		{"close", appendClose(nil, 'P', "p"), "Pp\x00"},
		{"close clipping", appendClose(nil, 'P', "p\x00lost"), "Pp\x00"},
		{"copy fail", appendCopyFail(nil, "bad"), "bad\x00"},
		{"copy fail clipping", appendCopyFail(nil, "bad\x00lost"), "bad\x00"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !bytes.Equal(tc.got, []byte(tc.want)) {
				t.Errorf("got %x, want %x", tc.got, tc.want)
			}
		})
	}
}

func TestSPQMessagesBackend(t *testing.T) {
	rowFields := []FieldDesc{
		{Name: "x", TableOID: 42, ColumnID: -2, Format: -1, TypeOID: 25, TypeSize: -1, TypeMod: -1},
		{Name: "y", TableOID: 0, ColumnID: 1, Format: 0, TypeOID: 23, TypeSize: 4, TypeMod: 0},
	}
	errorFields := []ErrorField{{Code: 'S', Value: "ERROR"}, {Code: 'C', Value: "22012"}, {Code: 'M', Value: "boom"}}
	type pair struct{ name, value string }
	type copyResult struct {
		binary  bool
		formats []int16
	}
	row := func(b []byte) (any, error) { return decodeRowDescription(b) }
	data := func(b []byte) (any, error) { return nil, checkDataRow(b, 3) }
	str := func(b []byte) (any, error) { return decodeString(b) }
	errs := func(b []byte) (any, error) { return decodeErrorFields(b) }
	param := func(b []byte) (any, error) { n, v, e := decodeParameterStatus(b); return pair{n, v}, e }
	ready := func(b []byte) (any, error) { return decodeReadyForQuery(b) }
	notify := func(b []byte) (any, error) { return decodeNotification(b) }
	types := func(b []byte) (any, error) { return decodeParameterDescription(b) }
	copyResponse := func(b []byte) (any, error) { v, f, e := decodeCopyResponse(b); return copyResult{v, f}, e }
	cases := []struct {
		name    string
		body    []byte
		literal string
		decode  func([]byte) (any, error)
		want    any
	}{
		{"row", tRowDescription(rowFields...), "\x00\x02x\x00\x00\x00\x00\x2a\xff\xfe\x00\x00\x00\x19\xff\xff\xff\xff\xff\xff\xff\xffy\x00\x00\x00\x00\x00\x00\x01\x00\x00\x00\x17\x00\x04\x00\x00\x00\x00\x00\x00", row, rowFields},
		{"data", tDataRow([]byte("hi"), nil, []byte{}), "\x00\x03\x00\x00\x00\x02hi\xff\xff\xff\xff\x00\x00\x00\x00", data, nil},
		{"string", tCommandComplete("SELECT 1"), "SELECT 1\x00", str, "SELECT 1"},
		{"errors", tError(errorFields...), "SERROR\x00C22012\x00Mboom\x00\x00", errs, errorFields},
		{"parameter", tParameterStatus("client_encoding", "UTF8"), "client_encoding\x00UTF8\x00", param, pair{"client_encoding", "UTF8"}},
		{"ready", tReady('I'), "I", ready, TransactionStatus(0)},
		{"notification", tNotification(42, "chan", "msg"), "\x00\x00\x00\x2achan\x00msg\x00", notify, Notification{Channel: "chan", BackendPID: 42, Payload: "msg"}},
		{"types", tParameterDescription(23, 25), "\x00\x02\x00\x00\x00\x17\x00\x00\x00\x19", types, []uint32{23, 25}},
		{"copy", tCopyResponse(true, 0, 1, -1), "\x01\x00\x03\x00\x00\x00\x01\xff\xff", copyResponse, copyResult{true, []int16{0, 1, -1}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if !bytes.Equal(tc.body, []byte(tc.literal)) {
				t.Fatalf("helper = %x, want literal %x", tc.body, tc.literal)
			}
			original := append([]byte(nil), tc.body...)
			got, err := tc.decode(tc.body)
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("decode = %#v, %v; want %#v", got, err, tc.want)
			}
			if !bytes.Equal(tc.body, original) {
				t.Fatal("decoder modified input")
			}
			for _, bad := range [][]byte{original[:len(original)-1], append(append([]byte(nil), original...), 0)} {
				if _, err := tc.decode(bad); err == nil {
					t.Errorf("accepted malformed body %x", bad)
				}
			}
			for i := range tc.body {
				tc.body[i] = 0xa5
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("result aliases overwritten body: %#v", got)
			}
			independent, independentErr := tc.decode(original)
			if independentErr != nil || !reflect.DeepEqual(independent, tc.want) {
				t.Fatalf("independent decode = %#v, %v", independent, independentErr)
			}
			// Mutating the first result must not affect another call's owned slice.
			switch v := got.(type) {
			case []FieldDesc:
				v[0].Name = "changed"
				v[0].TableOID = 999
			case []ErrorField:
				v[0].Value = "changed"
				v[0].Code = '!'
			case []uint32:
				v[0] = 999
			case copyResult:
				v.formats[0] = 99
			}
			if !reflect.DeepEqual(independent, tc.want) {
				t.Errorf("distinct calls share mutable results: %#v", independent)
			}
			again, err := tc.decode(original)
			if err != nil || !reflect.DeepEqual(again, tc.want) {
				t.Errorf("second decode = %#v, %v; want %#v", again, err, tc.want)
			}
		})
	}
	valid := []struct {
		name   string
		decode func([]byte) (any, error)
		body   string
		want   any
	}{
		{"empty string", str, "\x00", ""},
		{"empty parameter", param, "\x00\x00", pair{"", ""}},
		{"transaction", ready, "T", TransactionStatus(2)},
		{"failed transaction", ready, "E", TransactionStatus(3)},
		{"unknown transaction", ready, "?", TransactionStatus(4)},
		{"signed pid", notify, "\xff\xff\xff\xff\x00\x00", Notification{BackendPID: -1}},
		{"unsigned oid", types, "\x00\x01\xff\xff\xff\xff", []uint32{0xffffffff}},
		{"text copy", copyResponse, "\x00\x00\x00", copyResult{false, []int16{}}},
		{"duplicate unknown errors", errs, "!one\x00!two\x00SNOTICE\x00\x00", []ErrorField{{Code: '!', Value: "one"}, {Code: '!', Value: "two"}, {Code: 'S', Value: "NOTICE"}}},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.decode([]byte(tc.body))
			// Nil and allocated empty slices are both valid empty results.
			if v, ok := got.(copyResult); ok && len(v.formats) == 0 {
				v.formats = []int16{}
				got = v
			}
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %#v, %v; want %#v", got, err, tc.want)
			}
		})
	}
	t.Run("empty counts", func(t *testing.T) {
		if v, e := decodeRowDescription([]byte{0, 0}); e != nil || len(v) != 0 {
			t.Errorf("rows = %v, %v", v, e)
		}
		if v, e := decodeErrorFields([]byte{0}); e != nil || len(v) != 0 {
			t.Errorf("errors = %v, %v", v, e)
		}
		if v, e := decodeParameterDescription([]byte{0, 0}); e != nil || len(v) != 0 {
			t.Errorf("types = %v, %v", v, e)
		}
		if e := checkDataRow([]byte{0, 0}, 0); e != nil {
			t.Error(e)
		}
		if e := checkDataRow([]byte{0, 1, 255, 255, 255, 255}, 1); e != nil {
			t.Error(e)
		}
	})
	malformed := []struct {
		name   string
		decode func([]byte) (any, error)
		bodies []string
	}{
		{"row", row, []string{"", "\x00", "\x00\x01x", "\x00\x01x\x00", "\x00\x02x\x00\x00\x00\x00\x2a\xff\xfe\x00\x00\x00\x19\xff\xff\xff\xff\xff\xff\xff\xff", "\xff\xff"}},
		{"data", data, []string{"", "\x00", "\x00\x03\x00\x00\x00", "\x00\x03\x00\x00\x00\x03hi", "\x00\x03\xff\xff\xff\xfe", "\x00\x03\xff\xff\xff\xff", "\x00\x03\x7f\xff\xff\xff"}},
		{"string", str, []string{"", "missing", "a\x00b"}},
		{"errors", errs, []string{"", "SERROR\x00", "SERROR", "\x00x"}},
		{"parameter", param, []string{"", "name", "name\x00value", "name\x00value\x00x"}},
		{"ready", ready, []string{"", "II"}},
		{"notification", notify, []string{"", "\x00\x00\x00", "\x00\x00\x00\x01chan", "\x00\x00\x00\x01chan\x00payload", "\x00\x00\x00\x01\x00\x00x"}},
		{"types", types, []string{"", "\x00", "\x00\x01\x00\x00\x00", "\x00\x02\x00\x00\x00\x17", "\xff\xff"}},
		{"copy", copyResponse, []string{"", "\x01", "\x01\x00", "\x01\x00\x01\x00", "\x01\x00\x02\x00\x01", "\x01\xff\xff"}},
	}
	for _, tc := range malformed {
		t.Run("malformed "+tc.name, func(t *testing.T) {
			for _, body := range tc.bodies {
				if _, err := tc.decode([]byte(body)); err == nil {
					t.Errorf("accepted %x", body)
				}
			}
		})
	}
	t.Run("data malformed lengths", func(t *testing.T) {
		cases := []struct {
			name    string
			body    string
			nfields int
		}{
			{"negative length", "\x00\x01\xff\xff\xff\xfe", 1},
			{"overrun length", "\x00\x01\x00\x00\x00\x03hi", 1},
			{"maximum positive length", "\x00\x01\x7f\xff\xff\xff", 1},
			{"partial subsequent length", "\x00\x02\x00\x00\x00\x02hi\x00\x00", 2},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				// Matching counts and sufficient initial length reach per-value checks.
				if err := checkDataRow([]byte(tc.body), tc.nfields); err == nil {
					t.Errorf("accepted %x", tc.body)
				}
			})
		}
	})
	t.Run("data field mismatch", func(t *testing.T) {
		body := []byte("\x00\x01\xff\xff\xff\xff")
		for _, n := range []int{-1, 0, 2, 65537} {
			if err := checkDataRow(body, n); err == nil {
				t.Errorf("accepted nfields %d", n)
			}
		}
	})
	t.Run("unsigned counts", func(t *testing.T) {
		// Counts must not become signed int16 or acquire an artificial smaller limit.
		fields := make([]FieldDesc, 65535)
		if got, e := decodeRowDescription(tRowDescription(fields...)); e != nil || len(got) != 65535 {
			t.Errorf("row count = %d, %v", len(got), e)
		}
		oids := make([]uint32, 65535)
		if got, e := decodeParameterDescription(tParameterDescription(oids...)); e != nil || len(got) != 65535 {
			t.Errorf("type count = %d, %v", len(got), e)
		}
		formats := make([]int16, 65535)
		if _, got, e := decodeCopyResponse(tCopyResponse(false, formats...)); e != nil || len(got) != 65535 {
			t.Errorf("format count = %d, %v", len(got), e)
		}
		values := make([][]byte, 65535)
		if e := checkDataRow(tDataRow(values...), 65535); e != nil {
			t.Error(e)
		}
	})
}
