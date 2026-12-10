package pgserver

import (
	"encoding/binary"
	"errors"
	"io"
	"testing"
	"time"
)

func TestServerClusterAuthenticationFraming(t *testing.T) {
	for _, method := range []struct {
		name, tagError string
		code, tooLong  uint32
	}{
		{"password", "expected password response, got message type 81", 3, 65536},
		{"scram-sha-256", "expected SASL response, got message type 81", 10, 1025},
	} {
		t.Run(method.name, func(t *testing.T) {
			s := embeddedStart(t, Config{Listen: "127.0.0.1:0", Cluster: &ClusterConfig{
				HBA: []HBARule{{Type: "host", Address: "all", Method: method.name}},
			}})
			for _, tc := range []struct {
				name, message string
				prefix        []byte
			}{
				{"tag only", method.tagError, []byte{'Q'}},
				{"header only", "invalid message length", binary.BigEndian.AppendUint32([]byte{'p'}, method.tooLong)},
			} {
				t.Run(tc.name, func(t *testing.T) {
					conn, reader := clusterDial(t, s.Addr())
					clusterStartupPacket(t, conn, "user", "postgres", "database", "postgres")
					tag, body := nextClusterFrame(t, reader)
					if tag != 'R' || len(body) < 4 || binary.BigEndian.Uint32(body) != method.code {
						t.Fatalf("expected challenge R(%d), got %c (%d bytes)", method.code, tag, len(body))
					}
					// Leave the write side open without supplying the rest of the
					// message. A reader that waits for it cannot produce a FATAL.
					if _, err := conn.Write(tc.prefix); err != nil {
						t.Fatal(err)
					}
					if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
						t.Fatal(err)
					}
					tag, body = nextClusterFrame(t, reader)
					if tag != 'E' {
						t.Fatalf("expected a terminal ErrorResponse, got %c", tag)
					}
					fields := framingFields(t, body)
					if fields['C'] != "08P01" || fields['S'] != "FATAL" || fields['V'] != "FATAL" || fields['M'] != tc.message {
						t.Fatalf("unexpected authentication framing diagnostic: %v", fields)
					}
					if _, err := reader.ReadByte(); !errors.Is(err, io.EOF) {
						t.Fatalf("expected EOF after FATAL, got %v", err)
					}
				})
			}
		})
	}
}
