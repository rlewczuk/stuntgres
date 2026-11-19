package pgsession

import (
	"context"
	"errors"
	"reflect"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqlstate"
	"testing"
	"time"
)

const testLiveness = 30 * time.Second

func TestPGSessionCopyHooksReuseActualStreamState(t *testing.T) {
	tr := &testTransport{}
	s := &Session{ctx: context.Background(), transport: tr}
	s.copyStream.session = s
	s.copyHooks = core.CopyProtocolHooks{Start: s.copyStream.start, FinishInput: s.copyStream.finishInput, Notices: s.copyStream.notices}
	p := &s.copyStream
	defer p.closeCommand()
	p.ctx = context.Background()
	if err := s.copyHooks.Start(core.CopyProtocolMetadata{}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Write([]byte("out")); err != nil {
		t.Fatal(err)
	}
	if err := p.complete(); err != nil {
		t.Fatal(err)
	}
	p.closeCommand()
	if err := tr.Flush(); err != nil {
		t.Fatal(err)
	}
	want := []sentMessage{{'H', []byte{0, 0, 0}}, {'d', []byte("out")}, {'c', nil}}
	if !reflect.DeepEqual(tr.sent, want) {
		t.Fatalf("COPY output %x want %x", tr.sent, want)
	}
	// Ordinary commands share the capability but must not repeat CopyDone.
	p.ctx = context.Background()
	if err := p.complete(); err != nil {
		t.Fatal(err)
	}
	p.closeCommand()
	if err := tr.Flush(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(tr.sent, want) {
		t.Fatal("inactive stream emitted another CopyDone")
	}
	for range 2 {
		p.ctx = context.Background()
		messages := make(chan Message, 2)
		messages <- Message{Tag: 'd', Body: []byte("next")}
		messages <- Message{Tag: 'c'}
		tr.messages = messages
		tr.released = make(chan []byte, 2)
		if err := s.copyHooks.Start(core.CopyProtocolMetadata{From: true, Format: 1, ColumnFormats: []int16{1}}); err != nil {
			t.Fatal(err)
		}
		var data [8]byte
		n, err := p.Read(data[:])
		if err != nil || string(data[:n]) != "next" {
			t.Fatalf("reused input %q %v", data[:n], err)
		}
		if err := s.copyHooks.FinishInput(); err != nil {
			t.Fatal(err)
		}
		if err := p.complete(); err != nil {
			t.Fatal(err)
		}
		p.closeCommand()
		if p.ctx != nil || p.borrowed || p.current.Body != nil {
			t.Fatal("completed stream retained operation/frame")
		}
		want = append(want, sentMessage{'G', []byte{1, 0, 1, 0, 1}})
		if err := tr.Flush(); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(tr.sent, want) {
			t.Fatalf("input completion %x want %x", tr.sent, want)
		}
	}
	// Error cleanup must relinquish an only partially consumed frame.
	p.ctx = context.Background()
	messages := make(chan Message, 1)
	messages <- Message{Tag: 'd', Body: []byte("tail")}
	tr.messages = messages
	tr.released = make(chan []byte, 2)
	if err := s.copyHooks.Start(core.CopyProtocolMetadata{From: true}); err != nil {
		t.Fatal(err)
	}
	var data [1]byte
	if n, err := p.Read(data[:]); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	p.closeCommand()
	p.closeCommand()
	if p.ctx != nil || p.borrowed || p.current.Body != nil {
		t.Fatal("error cleanup pinned a borrowed frame")
	}
	select {
	case body := <-tr.released:
		if string(body) != "tail" {
			t.Fatalf("returned frame %q", body)
		}
	default:
		t.Fatal("borrowed frame not returned")
	}
	select {
	case <-tr.released:
		t.Fatal("borrowed frame returned twice")
	default:
	}
}

func TestPGSessionCopyFrameBytesDeferOnlyRegisteredUserCancel(t *testing.T) {
	for _, tc := range []struct {
		name    string
		cause   error
		packets [][]byte
		want    string
	}{
		{"split frame bytes", session.UserCancelCause, [][]byte{[]byte("1"), []byte("\n")}, "1\n"},
		{"conversion belongs to engine", session.UserCancelCause, [][]byte{[]byte("bad\n")}, "bad\n"},
		{"arbitrary bytes remain opaque", session.UserCancelCause, [][]byte{{255, 0}}, "\xff\x00"},
		{"unknown cause", errors.New(session.UserCancelCause.Message), [][]byte{[]byte("1\n")}, ""},
		{"fatal operation", &sqlstate.Error{Severity: "FATAL", Code: "57P01", Message: "terminal"}, [][]byte{[]byte("1\n")}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(context.Background())
			cancel(tc.cause)
			messages := make(chan Message, 2)
			for _, body := range tc.packets {
				messages <- Message{Tag: 'd', Body: body}
			}
			close(messages)
			tr := &testTransport{messages: messages, released: make(chan []byte, 2)}
			s := &Session{ctx: context.Background(), transport: tr}
			p := ProtocolCopy{session: s, ctx: ctx}
			defer p.release()
			var got []byte
			var scratch [2]byte
			if tc.want == "" {
				n, err := p.Read(scratch[:])
				if n != 0 || !errors.Is(err, context.Canceled) || len(messages) != len(tc.packets) {
					t.Fatalf("non-user cancel consumed frame: %d %v queued %d", n, err, len(messages))
				}
				return
			}
			for len(got) < len(tc.want) {
				n, err := p.Read(scratch[:])
				got = append(got, scratch[:n]...)
				if err != nil {
					t.Fatal(err)
				}
			}
			if string(got) != tc.want || context.Cause(ctx) != tc.cause {
				t.Fatalf("bytes %q cause %v", got, context.Cause(ctx))
			}
		})
	}
}

func TestPGSessionCopyPhysicalCloseInterruptsBorrowedData(t *testing.T) {
	physical, closePhysical := context.WithCancel(context.Background())
	defer closePhysical()
	ctx, cancel := context.WithCancelCause(physical)
	cancel(session.UserCancelCause)
	messages := make(chan Message, 1)
	messages <- Message{Tag: 'd', Body: []byte("1\n")}
	tr := &testTransport{messages: messages, released: make(chan []byte, 2)}
	s := &Session{ctx: physical, transport: tr}
	p := ProtocolCopy{session: s, ctx: ctx}
	defer p.release()
	var scratch [1]byte
	if n, err := p.Read(scratch[:]); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	closePhysical()
	if n, err := p.Read(scratch[:]); n != 0 || !errors.Is(err, context.Canceled) {
		t.Fatalf("physical close ignored: %d %v", n, err)
	}
}

func TestPGSessionCopyLogicalCancelWakesThenAwaitsPhysicalFrame(t *testing.T) {
	physical, closePhysical := context.WithCancel(context.Background())
	ctx, cancel := context.WithCancelCause(physical)
	messages := make(chan Message)
	tr := &testTransport{messages: messages, released: make(chan []byte, 2)}
	s := &Session{ctx: physical, transport: tr}
	p := ProtocolCopy{session: s, ctx: ctx}
	type outcome struct {
		data string
		err  error
	}
	result := make(chan outcome, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer p.release()
		var data [2]byte
		n, err := p.Read(data[:])
		result <- outcome{string(data[:n]), err}
	}()
	t.Cleanup(func() {
		closePhysical()
		select {
		case <-done:
		case <-time.After(testLiveness):
			t.Error("COPY frame reader did not join")
		}
	})
	// Receiving and releasing Flush establishes actual frame-read progress.
	select {
	case messages <- Message{Tag: 'H'}:
	case <-time.After(testLiveness):
		t.Fatal("COPY reader did not receive Flush")
	}
	select {
	case <-tr.released:
	case <-time.After(testLiveness):
		t.Fatal("COPY reader did not release Flush")
	}
	cancel(session.UserCancelCause)
	select {
	case messages <- Message{Tag: 'd', Body: []byte("1\n")}:
	case out := <-result:
		t.Fatalf("logical cancel ended physical frame read: %+v", out)
	case <-time.After(testLiveness):
		t.Fatal("COPY reader did not await Data")
	}
	select {
	case out := <-result:
		if out.data != "1\n" || out.err != nil {
			t.Fatalf("fulfilled frame: %+v", out)
		}
	case <-time.After(testLiveness):
		t.Fatal("COPY reader did not return fulfilled bytes")
	}
}

func TestPGSessionCopyLaterFatalInterruptsWaitAfterUserCancel(t *testing.T) {
	physical, closePhysical := context.WithCancel(context.Background())
	ctx, cancel := context.WithCancelCause(physical)
	cancel(session.UserCancelCause)
	messages := make(chan Message)
	terminal := make(chan error, 1)
	fatal := &sqlstate.Error{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: "57P01", Message: "canonical terminal"}
	tr := &testTransport{messages: messages, ended: terminal, released: make(chan []byte, 2)}
	s := &Session{ctx: physical, transport: tr}
	p := ProtocolCopy{session: s, ctx: ctx}
	result := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer p.release()
		var data [2]byte
		_, err := p.Read(data[:])
		result <- err
	}()
	t.Cleanup(func() {
		closePhysical()
		select {
		case <-done:
		case <-time.After(testLiveness):
			t.Error("terminal COPY reader did not join")
		}
	})
	select {
	case messages <- Message{Tag: 'H'}:
	case <-time.After(testLiveness):
		t.Fatal("COPY reader did not receive Flush")
	}
	select {
	case <-tr.released:
	case <-time.After(testLiveness):
		t.Fatal("COPY reader did not release Flush")
	}
	terminal <- fatal
	select {
	case err := <-result:
		if err != fatal || context.Cause(ctx) != session.UserCancelCause {
			t.Fatalf("terminal priority lost: %v / %v", err, context.Cause(ctx))
		}
	case <-time.After(testLiveness):
		t.Fatal("later fatal waited for CopyData")
	}
}
