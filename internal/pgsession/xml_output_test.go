package pgsession

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// Exercises the active codec/notice/framing mechanics used by simple and portal
// sends. Reservation ownership is covered by TestClientEncodingNoticeOwnership.
func TestPGSessionXMLActiveOutput(t *testing.T) {
	var d *sqltype.Descriptor
	for _, candidate := range sqltype.Builtins() {
		if candidate.ID() == sqltype.XML {
			d = candidate
			break
		}
	}
	if d == nil {
		t.Fatal("missing XML descriptor")
	}
	parse := func(text string) sqltype.Value {
		t.Helper()
		v, err := d.InputWithEnvironment(context.Background(), text, -1, sqltype.InputEnvironment{XMLMode: sqltype.XMLDocument})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	warning := parse(`<?xml version="1.0" encoding="UTF8"standalone="yes"?><a/>`)
	untranslatable := parse("<a>中</a>")
	for _, tc := range []struct {
		name, encoding, tags string
		threshold            session.NoticeLevel
		values               []sqltype.Value
		code                 string
	}{
		{"active row", "UTF8", "ND", session.LevelWarning, []sqltype.Value{warning}, ""},
		{"warning before later failure", "LATIN1", "N", session.LevelWarning, []sqltype.Value{warning, untranslatable}, "22P05"},
		{"captured suppression", "LATIN1", "", session.LevelError, []sqltype.Value{warning, untranslatable}, "22P05"},
		{"NULL", "UTF8", "D", session.LevelWarning, []sqltype.Value{sqltype.Null(d)}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			schema := make([]catalog.Column, len(tc.values))
			for i := range schema {
				schema[i] = catalog.Column{Name: "x", Usage: d.Usage()}
			}
			rows := exec.NewFinalRows(schema, 1)
			rows.Values = tc.values
			in, out := sqltype.EncodingConversionHandler{}, sqltype.EncodingConversionHandler{}
			if tc.encoding == "LATIN1" {
				in, _ = sqltype.RegisteredEncodingConversion("iso8859_1_to_utf8")
				out, _ = sqltype.RegisteredEncodingConversion("utf8_to_iso8859_1")
			}
			policy, err := sqltype.NewClientEncodingPolicy(sqltype.EncodingID(tc.encoding), in, out)
			if err != nil {
				t.Fatal(err)
			}
			rows.Output.Transport = policy
			op := &session.Operation{NoticeThreshold: tc.threshold}
			tr := &testTransport{}
			s := &Session{transport: tr}
			s.codec.Set(policy)
			// Attach only to this send's copy, not retained presentation. The
			// admitted threshold belongs to the operation, not later settings.
			output := rows.OutputEnvironment()
			output.XMLNotice = func(d sqlstate.Error) { op.EmitNotice(session.LevelWarning, d) }
			fields, _, logical := session.EncodeProtocolRow(context.Background(), rows.Values, nil, output, nil, nil)
			noticeErr, transport := s.WriteNotices(op)
			if noticeErr != nil {
				t.Fatal(noticeErr)
			}
			if logical == nil && transport == nil {
				var buffer []byte
				logical, transport = s.WriteFields(fields, &buffer)
			}
			if transport != nil {
				t.Fatal(transport)
			}
			var diagnostic *sqlstate.Error
			if tc.code == "" {
				if logical != nil {
					t.Fatal(logical)
				}
			} else if !errors.As(logical, &diagnostic) || diagnostic.Code != tc.code {
				t.Fatalf("logical=%v diagnostic=%#v", logical, diagnostic)
			}
			if rows.Output.XMLNotice != nil {
				t.Fatal("active output installed a retained sink")
			}
			if len(op.DetachNotices()) != 0 {
				t.Fatal("output notices were not drained")
			}
			if err := rows.Close(); err != nil {
				t.Fatal(err)
			}
			if err := tr.Flush(); err != nil {
				t.Fatal(err)
			}
			var tags []byte
			for _, message := range tr.sent {
				tags = append(tags, message.tag)
				if message.tag == 'N' && (!bytes.Contains(message.body, []byte("XX001")) || !bytes.Contains(message.body, []byte("Space required."))) {
					t.Fatalf("notice payload=%q", message.body)
				}
			}
			if string(tags) != tc.tags {
				t.Fatalf("frame order=%q want=%q", tags, tc.tags)
			}
		})
	}
}
