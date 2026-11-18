package pgsession

import (
	"bytes"
	"reflect"
	"testing"

	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func TestPGSessionCodec(t *testing.T) {
	in, _ := sqltype.RegisteredEncodingConversion("iso8859_1_to_utf8")
	out, _ := sqltype.RegisteredEncodingConversion("utf8_to_iso8859_1")
	policy, err := sqltype.NewClientEncodingPolicy(sqltype.EncodingID("LATIN1"), in, out)
	if err != nil {
		t.Fatal(err)
	}
	var w TextCodec
	d := sqlstate.Error{Severity: "é", SeverityUnlocalized: "é", Code: "é", Message: "é", Detail: "é", Hint: "é", Position: "é", InternalPosition: "é", InternalQuery: "é", Context: "é", Schema: "é", Table: "é", Column: "é", DataType: "é", Constraint: "é", File: "é", Line: "é", Routine: "é"}
	original := d
	body, err := w.encodedDiagnostic(d, "ERROR")
	if err != nil {
		t.Fatal(err)
	}
	for tag, value := range diagnosticFieldMap(t, body) {
		if value != "é" {
			t.Fatalf("preinit field %c=%x", tag, value)
		}
	}
	rawBody, rawErr := w.encodedDiagnostic(sqlstate.Error{Code: "28000", Message: "raw \xff\xe9"}, "FATAL")
	if rawErr != nil || diagnosticFieldMap(t, rawBody)['M'] != "raw \xff\xe9" {
		t.Fatal("preinit raw bytes were decoded or scrubbed", rawErr, rawBody)
	}
	w.Set(policy)
	body, err = w.encodedDiagnostic(d, "ERROR")
	if err != nil {
		t.Fatal(err)
	}
	fields := diagnosticFieldMap(t, body)
	if len(fields) != 18 {
		t.Fatal("lost diagnostic fields", fields)
	}
	for tag, value := range fields {
		if value != "\xe9" {
			t.Fatalf("normal field %c=%x", tag, value)
		}
	}
	fields = diagnosticFieldMap(t, asciiDiagnostic(d, "ERROR"))
	for tag, value := range fields {
		if value != "??" {
			t.Fatalf("recursion field %c=%x, want per-high-byte replacement", tag, value)
		}
	}
	if !reflect.DeepEqual(d, original) {
		t.Fatal("diagnostic source mutated")
	}
	for _, fatal := range []bool{false, true} {
		var w TextCodec
		w.Set(policy)
		d := sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "P0001", Message: "€", Context: "original context"}
		raw, err := w.ErrorBody(&d, fatal)
		if err != nil {
			t.Fatal(err)
		}
		severity := "ERROR"
		if fatal {
			severity = "FATAL"
		}
		want := map[byte]string{'S': severity, 'V': severity, 'C': "22P05", 'M': `character with byte sequence 0xe2 0x82 0xac in encoding "UTF8" has no equivalent in encoding "LATIN1"`}
		if got := diagnosticFieldMap(t, raw); !reflect.DeepEqual(got, want) {
			t.Fatalf("replacement fields %#v want %#v", got, want)
		}
		if d.Message != "€" || d.Context != "original context" {
			t.Fatal("replacement mutated original")
		}
	}
}

func diagnosticFieldMap(t *testing.T, body []byte) map[byte]string {
	t.Helper()
	fields := make(map[byte]string)
	for len(body) > 0 && body[0] != 0 {
		tag := body[0]
		body = body[1:]
		value, err := ConsumeString(&body)
		if err != nil {
			t.Fatal(err)
		}
		if _, exists := fields[tag]; exists {
			t.Fatalf("duplicate diagnostic field %c", tag)
		}
		fields[tag] = value
	}
	if !bytes.Equal(body, []byte{0}) {
		t.Fatalf("invalid diagnostic terminator: %v", body)
	}
	return fields
}
