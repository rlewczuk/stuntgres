package spq

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
)

func TestSPQResultAccessors(t *testing.T) {
	r := newResult(TuplesOK, 6)
	if r.Status() != TuplesOK || r.ClientEncoding() != 6 {
		t.Fatal("constructor lost status or encoding")
	}
	if r.NTuples() != 0 || r.NFields() != 0 || r.Binary() || r.Fields() != nil || r.ParamTypes() != nil || r.RowData() != nil || r.ErrorFields() != nil || r.CmdStatus() != "" || r.ErrorMessage() != "" || r.ErrorQuery() != "" {
		t.Fatal("constructor initialized extra state")
	}
	fields := []FieldDesc{
		{Name: "x", TableOID: 42, ColumnID: 2, Format: 1, TypeOID: 23, TypeSize: 4, TypeMod: -1},
		{Name: "y", TableOID: 43, ColumnID: 3, Format: 1, TypeOID: 25, TypeSize: -1, TypeMod: 8},
	}
	r.setFields(fields)
	wantFields := []FieldDesc{
		{Name: "x", TableOID: 42, ColumnID: 2, Format: 1, TypeOID: 23, TypeSize: 4, TypeMod: -1},
		{Name: "y", TableOID: 43, ColumnID: 3, Format: 1, TypeOID: 25, TypeSize: -1, TypeMod: 8},
	}
	if r.NFields() != 2 || !r.Binary() || !reflect.DeepEqual(r.Fields(), wantFields) {
		t.Fatalf("field metadata: %#v, binary %v", r.Fields(), r.Binary())
	}
	if &r.Fields()[0] != &fields[0] {
		t.Fatal("Fields did not expose stored slice")
	}
	params := []uint32{23, 25}
	r.setParamTypes(params)
	if !reflect.DeepEqual(r.ParamTypes(), []uint32{23, 25}) || &r.ParamTypes()[0] != &params[0] {
		t.Fatal("parameter metadata was not retained directly")
	}
	r.setFields([]FieldDesc{{Format: 1}, {Format: 0}})
	if r.Binary() {
		t.Fatal("mixed formats are not binary")
	}
	r.setFields([]FieldDesc{{Format: 2}})
	if r.Binary() {
		t.Fatal("format other than one is not binary")
	}
	r.setFields(nil)
	if r.Binary() || r.NFields() != 0 {
		t.Fatal("empty fields did not reset binary")
	}
	r.setBinary(true)
	if !r.Binary() {
		t.Fatal("binary override true lost")
	}
	r.setBinary(false)
	if r.Binary() {
		t.Fatal("binary override false lost")
	}
	r.setCmdStatus(strings.Repeat("a", 100))
	if r.CmdStatus() != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Fatalf("ASCII tag truncation: %q", r.CmdStatus())
	}
	r.setCmdStatus(strings.Repeat("a", 62) + "é")
	if r.CmdStatus() != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\xc3" {
		t.Fatalf("tag must truncate bytes, not runes: %q", r.CmdStatus())
	}
	diagnostics := []ErrorField{{'M', "first"}, {'M', "last"}}
	r.setError(diagnostics, "stored message\n", "SELECT broken")
	if r.ErrorMessage() != "" || r.ErrorQuery() != "SELECT broken" {
		t.Fatal("nonerror message or query accessor")
	}
	if got, ok := r.ErrorField('M'); got != "last" || !ok {
		t.Fatalf("last field: %q %v", got, ok)
	}
	if got, ok := r.ErrorField('X'); got != "" || ok {
		t.Fatalf("missing field: %q %v", got, ok)
	}
	if !reflect.DeepEqual(r.ErrorFields(), []ErrorField{{'M', "first"}, {'M', "last"}}) || &r.ErrorFields()[0] != &diagnostics[0] {
		t.Fatal("diagnostics lost arrival order or stored slice")
	}
	r.setError([]ErrorField{{'M', "first"}, {'M', "last"}, {'M', ""}}, "stored message\n", "SELECT broken")
	if got, ok := r.ErrorField('M'); got != "" || !ok {
		t.Fatalf("empty last field: %q %v", got, ok)
	}
	if !reflect.DeepEqual(r.ErrorFields(), []ErrorField{{'M', "first"}, {'M', "last"}, {'M', ""}}) {
		t.Fatal("empty duplicate was dropped")
	}
	for _, status := range []ExecStatus{FatalError, NonfatalError} {
		e := newResult(status, 6)
		e.setError(nil, "stored message\n", "query")
		if e.ErrorMessage() != "stored message\n" {
			t.Fatalf("status %v hid error message", status)
		}
	}
	r.setFields(fields)
	r.setBinary(false) // Preserve an override that disagrees with all-binary metadata.
	r.appendRow([]byte{0, 2, 0, 0, 0, 1, 'a', 0, 0, 0, 1, 'b'})
	clone := r.cloneMeta(SingleTuple)
	if clone.Status() != SingleTuple || clone.ClientEncoding() != 6 || clone.Binary() || clone.NFields() != 2 || !reflect.DeepEqual(clone.Fields(), wantFields) || &clone.Fields()[0] != &fields[0] {
		t.Fatal("clone did not preserve only shared metadata and requested status")
	}
	if clone.NTuples() != 0 || clone.RowData() != nil || clone.ParamTypes() != nil || clone.CmdStatus() != "" || clone.ErrorFields() != nil || clone.ErrorMessage() != "" || clone.ErrorQuery() != "" || clone.errMsg != "" {
		t.Fatal("clone retained nonmetadata state")
	}
	r.setFields(nil)
	r.setBinary(true)
	if c := r.cloneMeta(CopyOut); !c.Binary() || c.NFields() != 0 {
		t.Fatal("clone recomputed forced binary")
	}
}

func TestSPQResultRows(t *testing.T) {
	r := newResult(TuplesOK, 6)
	r.setFields([]FieldDesc{{Name: "x"}, {Name: "y"}})
	body := []byte{0, 2, 0, 0, 0, 1, 'a', 0, 0, 0, 1, 'b'}
	r.appendRow(body)
	body[6] = 'z'
	r.appendRow([]byte{0, 2, 0, 0, 0, 0, 0, 0, 0, 1, 'c'})
	r.appendRow([]byte{0, 2, 255, 255, 255, 255, 0, 0, 0, 1, 'd'})
	want := []byte{
		0, 2, 0, 0, 0, 1, 'a', 0, 0, 0, 1, 'b',
		0, 2, 0, 0, 0, 0, 0, 0, 0, 1, 'c',
		0, 2, 255, 255, 255, 255, 0, 0, 0, 1, 'd',
	}
	if r.NTuples() != 3 || !bytes.Equal(r.RowData(), want) {
		t.Fatalf("row storage: %v", r.RowData())
	}
	for _, tc := range []struct {
		row, col int
		value    []byte
		null     bool
	}{
		{0, 0, []byte{'a'}, false}, {0, 1, []byte{'b'}, false},
		{1, 0, []byte{}, false}, {1, 1, []byte{'c'}, false},
		{2, 0, nil, true}, {2, 1, []byte{'d'}, false},
		{-1, 0, nil, true}, {0, -1, nil, true}, {3, 0, nil, true}, {0, 2, nil, true},
		{int(^uint(0) >> 1), 0, nil, true}, {0, int(^uint(0) >> 1), nil, true},
	} {
		got, null := r.Value(tc.row, tc.col)
		if !bytes.Equal(got, tc.value) || null != tc.null || (tc.null && got != nil) {
			t.Errorf("Value(%d,%d) = %v,%v; want %v,%v", tc.row, tc.col, got, null, tc.value, tc.null)
		}
	}
	cell, _ := r.Value(0, 0)
	if &cell[0] != &r.RowData()[6] {
		t.Fatal("Value copied payload instead of returning subslice")
	}
	if &r.RowData()[0] != &r.rows[0] {
		t.Fatal("RowData copied stored slice")
	}
	empty := newResult(TuplesOK, 6)
	for _, rc := range [][2]int{{0, 0}, {-1, 0}, {0, -1}} {
		if v, null := empty.Value(rc[0], rc[1]); v != nil || !null {
			t.Fatal("empty result value is not NULL")
		}
	}
	// Public access must not panic even if an internal body is truncated or corrupt.
	for _, body := range [][]byte{
		{}, {0}, {0, 1}, {0, 1, 0, 0, 0}, {0, 1, 0, 0, 0, 2, 'x'},
		{0, 1, 255, 255, 255, 254}, {0, 1, 127, 255, 255, 255},
	} {
		broken := newResult(TuplesOK, 6)
		broken.setFields([]FieldDesc{{Name: "x"}})
		broken.appendRow(body)
		if v, null := broken.Value(0, 0); v != nil || !null {
			t.Errorf("malformed body %v: %v,%v", body, v, null)
		}
	}
}

func TestSPQResultCmdTuples(t *testing.T) {
	for _, tc := range []struct {
		tag, count string
		ok         bool
	}{
		{"INSERT 0 5", "5", true}, {"INSERT 0", "", false},
		{"SELECT 3", "3", true}, {"UPDATE 2", "2", true}, {"DELETE 0", "0", true},
		{"MERGE 4", "4", true}, {"FETCH 7", "7", true}, {"MOVE 1", "1", true}, {"COPY 9", "9", true},
		{"CREATE TABLE", "", true}, {"", "", true}, {"SELECT x", "", false}, {"SELECT ", "", false},
		{"INSERT x 5", "5", true}, {"SELECT 03", "03", true}, {"SELECT 3 ", "", false},
		{"SELECT 184467440737095516160000000000", "184467440737095516160000000000", true},
		{"select 3", "", true}, {"SELECT", "", true}, {"SELECT -1", "", false},
		{"SELECT +1", "", false}, {"SELECT １", "", false}, {"SELECT 1\x00", "", false},
		{"INSERT  5", "5", true}, {"INSERT 0  5", "", false}, {"INSERT ", "", false},
	} {
		r := newResult(CommandOK, 6)
		r.setCmdStatus(tc.tag)
		if got, ok := r.CmdTuples(); got != tc.count || ok != tc.ok {
			t.Errorf("CmdTuples(%q) = %q,%v; want %q,%v", tc.tag, got, ok, tc.count, tc.ok)
		}
	}
}

func TestSPQResultOidValue(t *testing.T) {
	for _, tc := range []struct {
		tag string
		oid uint32
	}{
		{"INSERT 16385 1", 16385}, {"INSERT 0 1", 0}, {"INSERT x 1", 0}, {"SELECT 1", 0},
		{"INSERT 16385", 16385}, {"INSERT 12x 1", 0}, {"INSERT -1 1", 0},
		{"INSERT 4294967295 1", 4294967295}, {"INSERT 4294967296 1", 0}, {"INSERT 4294967297 1", 1},
		{"INSERT 18446744073709551615 1", 4294967295}, {"INSERT 18446744073709551616 1", 4294967295},
		{"INSERT 9999999999999999999999999999999999999999 1", 4294967295},
		{"INSERT ", 0}, {"INSERT +1 1", 0}, {"INSERT  1", 0}, {"insert 12 1", 0},
		{"INSERT 12\t1", 0}, {"INSERT 0012 1", 12}, {"INSERT 12 ", 12},
	} {
		r := newResult(CommandOK, 6)
		r.setCmdStatus(tc.tag)
		if got := r.OidValue(); got != tc.oid {
			t.Errorf("OidValue(%q) = %d; want %d", tc.tag, got, tc.oid)
		}
	}
}

func TestSPQResultFieldNumber(t *testing.T) {
	r := newResult(TuplesOK, 6)
	r.setFields([]FieldDesc{{Name: "id"}, {Name: "Mixed"}, {Name: "a\"b"}, {Name: "id"}, {Name: ""}, {Name: "Ä"}, {Name: "ä"}, {Name: "aB"}})
	for _, tc := range []struct {
		name  string
		index int
	}{
		{"id", 0}, {"ID", 0}, {`"Mixed"`, 1}, {"Mixed", -1}, {`"a""b"`, 2},
		{"", -1}, {"nope", -1}, {`""`, 4}, {`i"d`, 0},
		{"Ä", 5}, {"ä", 6}, {`"Ä"`, 5}, {`A"B"`, 7}, {`"Mixed`, 1},
	} {
		if got := r.FieldNumber(tc.name); got != tc.index {
			t.Errorf("FieldNumber(%q) = %d; want %d", tc.name, got, tc.index)
		}
	}
	if got := newResult(TuplesOK, 6).FieldNumber("id"); got != -1 {
		t.Fatal("empty metadata matched a field")
	}
}

func TestSPQResStatus(t *testing.T) {
	for _, tc := range []struct {
		status ExecStatus
		name   string
	}{
		{EmptyQuery, "PGRES_EMPTY_QUERY"}, {CommandOK, "PGRES_COMMAND_OK"}, {TuplesOK, "PGRES_TUPLES_OK"},
		{CopyOut, "PGRES_COPY_OUT"}, {CopyIn, "PGRES_COPY_IN"}, {BadResponse, "PGRES_BAD_RESPONSE"},
		{NonfatalError, "PGRES_NONFATAL_ERROR"}, {FatalError, "PGRES_FATAL_ERROR"}, {CopyBoth, "PGRES_COPY_BOTH"},
		{SingleTuple, "PGRES_SINGLE_TUPLE"}, {PipelineSync, "PGRES_PIPELINE_SYNC"},
		{PipelineAborted, "PGRES_PIPELINE_ABORTED"}, {TuplesChunk, "PGRES_TUPLES_CHUNK"},
		{-1, "invalid ExecStatusType code"}, {13, "invalid ExecStatusType code"},
		{ExecStatus(int(^uint(0) >> 1)), "invalid ExecStatusType code"},
	} {
		if got := ResStatus(tc.status); got != tc.name {
			t.Errorf("ResStatus(%d) = %q; want %q", tc.status, got, tc.name)
		}
	}
}

func TestSPQResultVerboseErrorMessage(t *testing.T) {
	for _, status := range []ExecStatus{EmptyQuery, CommandOK, TuplesOK, CopyOut, CopyIn, BadResponse, CopyBoth, SingleTuple, PipelineSync, PipelineAborted, TuplesChunk} {
		r := newResult(status, 6)
		r.setError([]ErrorField{{'M', "ignored"}}, "stored", "query")
		if got := r.VerboseErrorMessage(ErrorsVerbose, ShowContextAlways); got != "PGresult is not an error result\n" {
			t.Errorf("nonerror %d: %q", status, got)
		}
		if r.ErrorMessage() != "" {
			t.Errorf("nonerror %d exposed message", status)
		}
	}
	r := newResult(FatalError, 6)
	r.setError([]ErrorField{{'S', "ERROR"}, {'C', "42601"}, {'M', `syntax error at or near "FORM"`}, {'P', "10"}, {'F', "scan.l"}, {'L', "1244"}, {'R', "scanner_yyerror"}}, "not the formatted message", "SELECT * FORM t")
	if got := r.VerboseErrorMessage(ErrorsVerbose, ShowContextErrors); got != "ERROR:  42601: syntax error at or near \"FORM\"\nLINE 1: SELECT * FORM t\n                 ^\nLOCATION:  scanner_yyerror, scan.l:1244\n" {
		t.Fatalf("syntax diagnostic: %q", got)
	}
	for _, status := range []ExecStatus{FatalError, NonfatalError} {
		r := newResult(status, 6)
		r.setError([]ErrorField{{'M', "first"}, {'M', "last"}}, "stored nonempty", "")
		if got := r.VerboseErrorMessage(ErrorsDefault, ShowContextErrors); got != "last\n" {
			t.Errorf("duplicate diagnostic: %q", got)
		}
		r.setError([]ErrorField{{'M', "first"}, {'M', "last"}, {'M', ""}}, "stored nonempty", "")
		if got := r.VerboseErrorMessage(ErrorsDefault, ShowContextErrors); got != "\n" {
			t.Errorf("empty last diagnostic: %q", got)
		}
		r.setError(nil, "stored message\n", "")
		if got := r.VerboseErrorMessage(ErrorsVerbose, ShowContextAlways); got != "stored message\n" {
			t.Errorf("stored fallback: %q", got)
		}
		r.setError([]ErrorField{}, "", "")
		if got := r.VerboseErrorMessage(ErrorsDefault, ShowContextErrors); got != "no error message available\n" {
			t.Errorf("empty fallback: %q", got)
		}
	}
	for _, tc := range []struct {
		status  ExecStatus
		context ContextVisibility
		want    string
	}{
		{FatalError, ShowContextErrors, "hello\nCONTEXT:  context\n"},
		{NonfatalError, ShowContextErrors, "hello\n"},
		{FatalError, ShowContextAlways, "hello\nCONTEXT:  context\n"},
		{NonfatalError, ShowContextAlways, "hello\nCONTEXT:  context\n"},
		{FatalError, ShowContextNever, "hello\n"}, {NonfatalError, ShowContextNever, "hello\n"},
	} {
		r := newResult(tc.status, 6)
		r.setError([]ErrorField{{'M', "hello"}, {'W', "context"}}, "stored", "")
		if got := r.VerboseErrorMessage(ErrorsDefault, tc.context); got != tc.want {
			t.Errorf("status %d context %d: %q; want %q", tc.status, tc.context, got, tc.want)
		}
	}
}
