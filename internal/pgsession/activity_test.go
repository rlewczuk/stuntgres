package pgsession

import (
	"context"
	"strconv"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/enginetest"
)

func TestPGSessionActivityTransport(t *testing.T) {
	e := engine.New()
	engineSession := enginetest.StartSession(t, e, nil)
	ctx := context.Background()
	tr := &testTransport{}
	ps := New(Config{Session: engineSession, Context: ctx, Transport: tr})
	readRows := func(want string, count int) {
		t.Helper()
		if err := tr.Flush(); err != nil {
			t.Fatal(err)
		}
		seen := 0
		for _, message := range tr.sent {
			if message.tag == 'E' {
				t.Fatalf("transport SQL failure %q", message.body)
			}
			if message.tag != 'D' {
				continue
			}
			seen++
			input := Input{Body: message.body}
			n, err := input.Uint16()
			if err != nil || n != 2 {
				t.Fatal("field count", n, err)
			}
			length, err := input.Int32()
			if err != nil {
				t.Fatal(err)
			}
			source, err := input.Bytes(int(length))
			if err != nil || string(source) != want {
				t.Fatalf("source %q want %q: %v", source, want, err)
			}
			length, err = input.Int32()
			if err != nil {
				t.Fatal(err)
			}
			pidBytes, err := input.Bytes(int(length))
			if err != nil {
				t.Fatal(err)
			}
			pid, err := strconv.ParseUint(string(pidBytes), 10, 32)
			if err != nil || uint64(engineSession.Token().ID()) != pid {
				t.Fatal("backend/session identity", pid, engineSession.Token().ID(), err)
			}
			if err := input.End(); err != nil {
				t.Fatal(err)
			}
		}
		if seen != count {
			t.Fatalf("rows %d want %d", seen, count)
		}
		tr.sent = nil
	}
	query := " /*λ*/ SELECT current_query(), pg_backend_pid(); SELECT current_query(), pg_backend_pid(); -- tail\n"
	if err := ps.Dispatch(ctx, Message{Tag: 'Q', Body: appendString(nil, query)}); err != nil {
		t.Fatal(err)
	}
	readRows(query, 2)
	if err := ps.Dispatch(ctx, Message{Tag: 'Q', Body: appendString(nil, "BEGIN")}); err != nil {
		t.Fatal(err)
	}
	readRows("", 0)
	query = "/* extended λ */ SELECT current_query(), pg_backend_pid() FROM generate_series(1,2)"
	parse := appendString(appendString(nil, "activity"), query)
	parse = append(parse, 0, 0)
	bind := appendString(appendString(nil, "portal"), "activity")
	bind = append(bind, 0, 0, 0, 0, 0, 0)
	for _, message := range []Message{{Tag: 'P', Body: parse}, {Tag: 'B', Body: bind}} {
		if err := ps.extendedCommand(ctx, message); err != nil {
			t.Fatal(err)
		}
		readRows("", 0)
	}
	for range 2 {
		execute := appendInt32(appendString(nil, "portal"), 1)
		if err := ps.extendedCommand(ctx, Message{Tag: 'E', Body: execute}); err != nil {
			t.Fatal(err)
		}
		readRows(query, 1)
	}
	if err := ps.Dispatch(ctx, Message{Tag: 'Q', Body: appendString(nil, "ROLLBACK")}); err != nil {
		t.Fatal(err)
	}
	readRows("", 0)
	query = "SELECT current_query(), pg_backend_pid()"
	if err := ps.Dispatch(ctx, Message{Tag: 'Q', Body: appendString(nil, query)}); err != nil {
		t.Fatal(err)
	}
	readRows(query, 1)
}
