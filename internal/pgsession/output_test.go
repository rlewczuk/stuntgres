package pgsession

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqlstate"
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

func TestPGSessionFlushActiveNotices(t *testing.T) {
	priorFailure := errors.New("prior statement failure")
	existingLatch := errors.New("existing transport latch")
	logicalFailure := &sqlstate.Error{Code: "54000", Message: "notice exceeds maximum allowed length"}
	socketFailure := errors.New("notice socket failure")

	type noticeOutcome struct {
		name      string
		hasNotice bool
		sendErr   error
		wantSent  int
	}
	outcomes := []noticeOutcome{
		{name: "empty", hasNotice: false, sendErr: nil, wantSent: 0},
		{name: "success", hasNotice: true, sendErr: nil, wantSent: 1},
		{name: "logical", hasNotice: true, sendErr: logicalFailure, wantSent: 0},
		{name: "socket", hasNotice: true, sendErr: socketFailure, wantSent: 0},
	}

	e := engine.New()
	engineSession := enginetest.StartSession(t, e, nil)

	for _, prior := range []struct {
		name string
		err  error
	}{
		{name: "no_prior", err: nil},
		{name: "with_prior", err: priorFailure},
	} {
		for _, latch := range []struct {
			name string
			err  error
		}{
			{name: "no_latch", err: nil},
			{name: "with_latch", err: existingLatch},
		} {
			for _, outcome := range outcomes {
				name := prior.name + "/" + latch.name + "/" + outcome.name
				t.Run(name, func(t *testing.T) {
					ctx := context.Background()
					tr := &testTransport{sendErr: outcome.sendErr}
					ps := New(Config{Session: engineSession, Context: ctx, Transport: tr})

					op, _, err := engineSession.AcquireCommand(ctx)
					if err != nil {
						t.Fatal(err)
					}
					defer op.Done()
					scope, err := e.StartStatement(op)
					if err != nil {
						t.Fatal(err)
					}
					defer func() { _ = scope.Finish(nil) }()

					if outcome.hasNotice {
						scope.Op.Notices = append(scope.Op.Notices, sqlstate.Error{
							Severity: "NOTICE",
							Code:     "00000",
							Message:  "active notice",
						})
					}

					transportErr := latch.err
					got := ps.flushActiveNotices(scope, prior.err, &transportErr)

					// Notices must always be attempted and drained when present.
					if len(scope.Op.Notices) != 0 {
						t.Fatalf("notices were not drained: %d remaining", len(scope.Op.Notices))
					}
					if len(tr.sent) != outcome.wantSent {
						t.Fatalf("sent count = %d, want %d", len(tr.sent), outcome.wantSent)
					}
					if outcome.wantSent == 1 && tr.sent[0].tag != 'N' {
						t.Fatalf("sent tag = %q, want 'N'", tr.sent[0].tag)
					}

					// Expected return precedence: priorErr > socketErr > logical > nil.
					var wantErr error
					switch {
					case prior.err != nil:
						wantErr = prior.err
					case outcome.name == "socket":
						wantErr = socketFailure
					case outcome.name == "logical":
						wantErr = logicalFailure
					}
					if !errors.Is(got, wantErr) {
						t.Fatalf("returned error = %v, want %v", got, wantErr)
					}

					// Latch updates only on socket failure; never cleared on non-socket outcomes.
					wantLatch := latch.err
					if outcome.name == "socket" {
						wantLatch = socketFailure
					}
					if !errors.Is(transportErr, wantLatch) {
						t.Fatalf("transportErr latch = %v, want %v", transportErr, wantLatch)
					}
				})
			}
		}
	}
}
