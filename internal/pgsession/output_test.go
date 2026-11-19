package pgsession

import (
	"bytes"
	"errors"
	"testing"

	"stuntgres/internal/engine/session"
)

func TestPGSessionWriteFields(t *testing.T) {
	tr := &testTransport{}
	s := &Session{transport: tr}
	fields := []session.ProtocolField{{Null: true}, {Bytes: []byte{}}, {Bytes: []byte{0, 255}}}
	buffer := make([]byte, 0, 64)
	original := buffer[:cap(buffer)]
	logical, transport := s.writeFields(fields, &buffer)
	if logical != nil || transport != nil {
		t.Fatal(logical, transport)
	}
	if &buffer[0] != &original[0] {
		t.Fatal("encoded row discarded sufficient buffer capacity")
	}
	// Borrowed engine fields can change after the synchronous frame write.
	fields[2].Bytes[0] = 42
	if err := tr.Flush(); err != nil {
		t.Fatal(err)
	}
	wantBody := []byte{0, 3, 255, 255, 255, 255, 0, 0, 0, 0, 0, 0, 0, 2, 0, 255}
	if len(tr.sent) != 1 || tr.sent[0].tag != 'D' || !bytes.Equal(tr.sent[0].body, wantBody) {
		t.Fatalf("encoded row %#v want D %x", tr.sent, wantBody)
	}
	failure := errors.New("socket failed")
	tr.sendErr = failure
	logical, transport = s.writeFields([]session.ProtocolField{{Bytes: make([]byte, 5000)}}, &buffer)
	if logical != nil || !errors.Is(transport, failure) {
		t.Fatalf("socket failure misclassified: %v / %v", logical, transport)
	}
}
