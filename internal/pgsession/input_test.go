package pgsession

import (
	"bytes"
	"testing"
)

func TestPGSessionInput(t *testing.T) {
	p := Input{Body: []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 'x'}}
	n, err := p.Uint16()
	if err != nil || n != 65535 {
		t.Fatal(n, err)
	}
	size, err := p.Int32()
	if err != nil || size != -1 {
		t.Fatal(size, err)
	}
	if err := p.End(); Diagnostic(err).Message != "invalid message format" {
		t.Fatal(err)
	}
	if _, err := p.Bytes(2); Diagnostic(err).Message != "insufficient data left in message" {
		t.Fatal(err)
	}
	if _, err := p.Bytes(-1); err == nil {
		t.Fatal("negative byte count accepted")
	}
	if _, err := p.Byte(); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Byte(); Diagnostic(err).Message != "no data left in message" {
		t.Fatal(err)
	}
}

func TestPGSessionConsumeString(t *testing.T) {
	body := []byte{'a', 0, 0, 'z'}
	value, err := ConsumeString(&body)
	if err != nil || value != "a" || !bytes.Equal(body, []byte{0, 'z'}) {
		t.Fatalf("first string = %q, %v, remainder %v", value, err, body)
	}
	value, err = ConsumeString(&body)
	if err != nil || value != "" || !bytes.Equal(body, []byte{'z'}) {
		t.Fatalf("empty string = %q, %v, remainder %v", value, err, body)
	}
	_, err = ConsumeString(&body)
	if d := Diagnostic(err); d.Code != "08P01" || d.Severity == "FATAL" {
		t.Fatalf("logical string error = %v", err)
	}
	if !bytes.Equal(body, []byte{'z'}) {
		t.Fatal("failed consume changed the input")
	}
	body = nil
	_, err = ConsumeString(&body)
	if d := Diagnostic(err); d.Code != "08P01" || d.Severity == "FATAL" {
		t.Fatalf("logical string error = %v", err)
	}
}
