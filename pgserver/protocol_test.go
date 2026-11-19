package pgserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"stuntgres/internal/engine"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/pgsession"
	"stuntgres/internal/sqlstate"
	"testing"
	"time"
)

func TestServerProtocolFraming(t *testing.T) {
	t.Run("unknown tag before length", func(t *testing.T) {
		conn := framingInput([]byte{'?', 1, 2, 3, 4})
		w := newWire(conn)
		_, err := w.readMessage(nil)
		assertFramingState(t, err, "08P01")
		// bufio may read ahead, but no body/length parsing or allocation occurs.
		if pgsession.Diagnostic(err).Message != "invalid frontend message type 63" {
			t.Fatal(err)
		}
	})
	t.Run("large announcement tiny fulfilled prefix", func(t *testing.T) {
		w := newWire(framingInput(framingPacket('Q', maxMessageLength, []byte("tiny"))))
		_, err := w.readMessage(nil)
		if !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatal(err)
		}
		// Direct reader exercise exposes capacity, independent of frame retirement.
		w = newWire(framingInput([]byte("tiny")))
		body, err := w.readBody(nil, 1<<29)
		if !errors.Is(err, io.ErrUnexpectedEOF) || cap(body) > 8192 || string(body) != "tiny" {
			t.Fatalf("body %q cap %d err %v", body, cap(body), err)
		}
	})
	t.Run("per tag limits", func(t *testing.T) {
		for _, tag := range []byte{'C', 'D', 'E', 'H', 'S', 'c', 'f', 'X'} {
			w := newWire(framingInput(framingPacket(tag, maxSmallMessageLength+1, nil)))
			if _, err := w.readMessage(nil); !errors.Is(err, errInvalidFrame) {
				t.Fatalf("%c: %v", tag, err)
			}
		}
		for _, tag := range []byte{'P', 'B', 'Q', 'F', 'd'} {
			w := newWire(framingInput(framingPacket(tag, maxSmallMessageLength+1, nil)))
			if _, err := w.readMessage(nil); !errors.Is(err, io.EOF) {
				t.Fatalf("%c: %v", tag, err)
			}
		}
	})
}
func TestServerProtocolCancellation(t *testing.T) {
	s := &server{backends: make(map[uint32]*client)}
	c := &client{server: s, id: 2, keyLength: 32}
	for i := range c.key {
		c.key[i] = byte(i + 1)
	}
	s.backends[c.id] = c
	first, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	c.commandCancel = cancel
	for _, key := range [][]byte{nil, c.key[:4], append(append([]byte{}, c.key[:]...), 0), bytes.Repeat([]byte{1}, 32)} {
		s.cancelCommand(c.id, key)
		if first.Err() != nil {
			t.Fatal("wrong key canceled owner")
		}
	}
	s.cancelCommand(3, c.key[:])
	if first.Err() != nil {
		t.Fatal("wrong PID canceled owner")
	}
	s.cancelCommand(c.id, c.key[:])
	if context.Cause(first) != session.UserCancelCause {
		t.Fatal(context.Cause(first))
	}
	c.commandCancel = nil
	s.cancelCommand(c.id, c.key[:])
	second, cancelSecond := context.WithCancelCause(context.Background())
	defer cancelSecond(nil)
	if second.Err() != nil {
		t.Fatal("idle cancel leaked")
	}
	c.commandCancel = cancelSecond
	c.key[31]++
	stale := append([]byte{}, c.key[:]...)
	stale[31]--
	s.cancelCommand(c.id, stale)
	if second.Err() != nil {
		t.Fatal("stale full key canceled")
	}
	s.cancelCommand(c.id, c.key[:])
	if context.Cause(second) != session.UserCancelCause {
		t.Fatal("current command not canceled")
	}
	c.keyLength = 4
	third, cancelThird := context.WithCancelCause(context.Background())
	defer cancelThird(nil)
	c.commandCancel = cancelThird
	s.cancelCommand(c.id, c.key[:])
	if third.Err() != nil {
		t.Fatal("long key matched 3.0")
	}
	s.cancelCommand(c.id, c.key[:4])
	if context.Cause(third) != session.UserCancelCause {
		t.Fatal("3.0 key not matched")
	}
	t.Run("sql error observer writes the error log record", func(t *testing.T) {
		var log bytes.Buffer
		logs := &serverLogs{ops: logHandler(io.Discard, false), sql: logHandler(&log, false)}
		c := &client{server: &server{logs: logs}}
		if err := c.SQLError(context.Background(), session.ProtocolContext{Source: "exact source"}, &sqlstate.Error{Code: "57014", Message: "m"}); err != nil {
			t.Fatal(err)
		}
		var record map[string]any
		if err := json.Unmarshal(log.Bytes(), &record); err != nil {
			t.Fatal(err)
		}
		if record["error"] != "57014" || record["errmsg"] != "m" || record["query"] != "exact source" {
			t.Fatal(record)
		}
	})
	t.Run("physical watcher requests end before held lease drains", func(t *testing.T) {
		e := engine.NewWithSettings(nil, "watcher mechanics", false)
		principal, err := e.ResolveLogin("postgres")
		if err != nil {
			t.Fatal(err)
		}
		sess, err := enginetest.OpenSession(context.Background(), e, session.SessionStart{ID: 2}, principal)
		if err != nil {
			t.Fatal(err)
		}
		operationCtx, cancelOperation := context.WithCancelCause(context.Background())
		op, err := sess.Acquire(operationCtx)
		if err != nil {
			cancelOperation(nil)
			sess.RequestEnd(session.InitFailure)
			joined, cancel := context.WithTimeout(context.Background(), testLiveness)
			cleanupErr := sess.WaitEnd(joined)
			cancel()
			t.Fatal(errors.Join(err, cleanupErr))
		}
		physical, closePhysical := context.WithCancel(context.Background())
		c := &client{server: &server{}, ctx: physical, session: sess}
		c.watchSessionEnd()
		t.Cleanup(func() {
			closePhysical()
			cancelOperation(nil)
			sess.RequestEnd(session.InvalidConnection)
			op.Done()
			joined, cancel := context.WithTimeout(context.Background(), testLiveness)
			defer cancel()
			if err := sess.WaitEnd(joined); err != nil {
				t.Error(err)
			}
			select {
			case <-c.sessionDone:
			case <-joined.Done():
				t.Error("session watcher did not join")
			}
		})
		cancelOperation(session.UserCancelCause)
		closePhysical()
		// The operation still owns its lease and still has its first cause.
		// Physical retirement must therefore use independent session authority.
		select {
		case <-sess.EndRequested():
		case <-time.After(testLiveness):
			t.Fatal("physical close waited for operation lease")
		}
		if context.Cause(op.Context()) != session.UserCancelCause {
			t.Fatal("first operation cause replaced")
		}
		select {
		case <-c.sessionDone:
		case <-time.After(testLiveness):
			t.Fatal("physical watcher waited for cleanup")
		}
	})
}
func TestServerPreparedLogValues(t *testing.T) {
	parameters := []session.ProtocolLogParameter{
		{OID: 23, Type: "integer", Format: 1, Decoded: true, Bytes: []byte("42")},
		{OID: 25, Type: "text", Null: true},
		{OID: 25, Type: "text", Decoded: true, Bytes: []byte{}},
		{OID: 23, Type: "integer", Format: 1, Bytes: []byte{0xff, 0}},
		{OID: 25, Type: "text", Bytes: []byte{0xff}},
	}
	got := logParameters(parameters)
	before := append([]byte{}, parameters[3].Bytes...)
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var values []map[string]any
	if err = json.Unmarshal(encoded, &values); err != nil {
		t.Fatal(err)
	}
	if values[0]["value"] != "42" || values[0]["format"] != "binary" || values[0]["encoding"] != "text" {
		t.Fatal(values[0])
	}
	if values[1]["null"] != true || values[1]["value"] != nil || values[2]["value"] != "" {
		t.Fatal(values)
	}
	if values[3]["value"] != "/wA=" || values[3]["encoding"] != "base64" || values[4]["value"] != "/w==" {
		t.Fatal(values)
	}
	if !reflect.DeepEqual(before, parameters[3].Bytes) {
		t.Fatal("logging mutated input")
	}
	parameters[0].Bytes[0] = '0'
	if *got[0].Value != "42" {
		t.Fatal("log record borrowed mutable bytes")
	}
	empty, err := json.Marshal(logParameters(nil))
	if err != nil || string(empty) != "[]" {
		t.Fatal(string(empty), err)
	}
}
