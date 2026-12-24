package pgsession

import (
	"bytes"
	"context"
	"encoding/binary"
	"slices"
	"strconv"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/util"
)

// panicObserver panics after the message with this tag was executed, before its
// statement ends.
type panicObserver struct {
	tag   byte
	value any
}

func (o *panicObserver) Step(tag, _ byte, _ string, _ session.ProtocolContext) {
	if tag == o.tag {
		panic(o.value)
	}
}
func (*panicObserver) SelectSQLError(err error) error { return err }
func (*panicObserver) SQLError(context.Context, session.ProtocolContext, error) error {
	return nil
}
func (*panicObserver) BeforeReady(context.Context) {}
func (*panicObserver) CopyInput(Message)           {}

// panicFrontend is one protocol session under test.
type panicFrontend struct {
	*Session
	tr *testTransport
}

func newPanicFrontend(t *testing.T, e *core.Engine, id ids.SessionID, observer Observer) *panicFrontend {
	t.Helper()
	physical, _, err := Start(context.Background(), StartConfig{Engine: e, ID: id, Role: "postgres"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		physical.RequestEnd(session.CleanClose)
		if err := physical.WaitEnd(context.Background()); err != nil {
			t.Error(err)
		}
	})
	tr := &testTransport{messages: make(chan Message, 4)}
	return &panicFrontend{New(Config{Session: physical, Context: context.Background(), Transport: tr, Observer: observer}), tr}
}

func (f *panicFrontend) dispatch(t *testing.T, messages ...Message) {
	t.Helper()
	for _, m := range messages {
		if err := f.Dispatch(context.Background(), m); err != nil {
			t.Fatalf("%c: %v", m.Tag, err)
		}
	}
}

// query runs source, which must succeed and leave the transaction in state, and
// returns the first field of its last row.
func (f *panicFrontend) query(t *testing.T, source string, state byte) (field string) {
	t.Helper()
	f.tr.sent = nil
	f.dispatch(t, panicQuery(source))
	for _, m := range f.tr.sent {
		switch m.tag {
		case 'E':
			t.Fatalf("%s: %q", source, m.body)
		case 'D':
			field = string(m.body[6 : 6+binary.BigEndian.Uint32(m.body[2:])])
		}
	}
	f.ready(t, source, state)
	return field
}

func (f *panicFrontend) ready(t *testing.T, after string, state byte) {
	t.Helper()
	if last := f.tr.sent[len(f.tr.sent)-1]; last.tag != 'Z' || string(last.body) != string(state) {
		t.Fatalf("%s: last message %c %q, want ReadyForQuery %c", after, last.tag, last.body, state)
	}
}

func panicQuery(source string) Message { return Message{Tag: 'Q', Body: appendString(nil, source)} }

// panicExtended returns Parse, Bind and Execute of source.
func panicExtended(source string) []Message {
	return []Message{
		{Tag: 'P', Body: appendInt16(appendString(appendString(nil, ""), source), 0)},
		{Tag: 'B', Body: append(appendString(appendString(nil, ""), ""), 0, 0, 0, 0, 0, 0)},
		{Tag: 'E', Body: appendInt32(appendString(nil, ""), 0)},
	}
}

func TestPGSessionPanic(t *testing.T) {
	const (
		probe    = `'{"a":1}'::jsonb @> ('{"a":'||g||'}')::jsonb`
		insert   = "INSERT INTO t VALUES(1)"
		selected = "WITH i AS (INSERT INTO t VALUES(1) RETURNING a) SELECT f(a) FROM i"
		copyIn   = "COPY t FROM STDIN WHERE f(a)=a"
		copyOut  = "COPY (SELECT f(1)) TO STDOUT"
	)
	trigger := func(kind string) []string {
		return []string{
			"CREATE FUNCTION tf() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN PERFORM f(NEW.a); RETURN NEW; END'",
			"CREATE " + kind + " FOR EACH ROW EXECUTE FUNCTION tf()",
		}
	}
	after := trigger("TRIGGER tt AFTER INSERT ON t")
	deferred := trigger("CONSTRAINT TRIGGER tt AFTER INSERT ON t DEFERRABLE INITIALLY DEFERRED")
	gin := []string{"CREATE INDEX ON t USING gin((ARRAY[a]))"}
	input := []Message{{Tag: 'd', Body: []byte("1\n2\n")}, {Tag: 'c'}}
	execute := func(source string) []Message { return append([]Message{panicQuery(insert)}, panicExtended(source)...) }
	sync := Message{Tag: 'S'}
	for _, test := range []struct {
		name  string
		setup []string
		// The last message panics: in f, or in the observer.
		messages []Message
		input    []Message
		observed bool
		publish  bool // The last message panics when it publishes a commit.
		explicit bool
		kept     string
	}{
		{name: "simple", messages: []Message{panicQuery(selected)}},
		{name: "simple_after_extended", messages: append(execute("SELECT 1"), panicQuery(selected)), kept: "1"},
		{name: "simple_after_trigger", setup: after, messages: []Message{panicQuery(insert)}},
		{name: "simple_deferred_trigger", setup: deferred, messages: []Message{panicQuery(insert)}},
		{name: "simple_batch", messages: []Message{panicQuery(insert + "; SELECT f(1); SELECT 2")}},
		{name: "simple_batch_end", setup: deferred, messages: []Message{panicQuery(insert + "; SELECT 2")}},
		{name: "simple_explicit", explicit: true, messages: []Message{panicQuery(selected)}},
		{name: "simple_commit", setup: deferred, messages: []Message{panicQuery("BEGIN"), panicQuery(insert), panicQuery("COMMIT")}},
		{name: "simple_copy_in", messages: []Message{panicQuery(copyIn)}, input: input},
		{name: "simple_copy_in_trigger", setup: after, messages: []Message{panicQuery("COPY t FROM STDIN")}, input: input},
		{name: "simple_copy_out", explicit: true, messages: []Message{panicQuery(copyOut)}},
		{name: "parse", observed: true, messages: execute(insert)[:2], kept: "1"},
		{name: "bind", observed: true, messages: execute(insert)[:3], kept: "1"},
		{name: "bind_input", setup: []string{"CREATE DOMAIN d AS integer CHECK(f(VALUE)=VALUE)"}, messages: append(panicExtended(insert),
			Message{Tag: 'P', Body: appendInt16(appendString(appendString(nil, ""), "SELECT $1::d"), 0)},
			Message{Tag: 'B', Body: append(appendString(appendString(nil, ""), ""), 0, 0, 0, 1, 0, 0, 0, 1, '1', 0, 0)})},
		{name: "describe", observed: true, messages: append(execute(insert)[:3], Message{Tag: 'D', Body: appendString([]byte{'P'}, "")}), kept: "1"},
		{name: "close", observed: true, messages: append(execute(insert)[:3], Message{Tag: 'C', Body: appendString([]byte{'P'}, "")}), kept: "1"},
		{name: "execute_end", observed: true, messages: execute(insert), kept: "1"},
		{name: "execute", messages: execute(selected), kept: "1"},
		{name: "execute_pipeline", messages: append(panicExtended(insert), panicExtended("SELECT f(1)")...)},
		{name: "execute_after_trigger", setup: after, messages: panicExtended(insert)},
		{name: "execute_explicit", explicit: true, messages: panicExtended(selected)},
		{name: "execute_commit", setup: deferred, messages: append([]Message{panicQuery("BEGIN"), panicQuery(insert)}, panicExtended("COMMIT")...)},
		{name: "execute_copy_in", messages: panicExtended(copyIn), input: input},
		{name: "execute_copy_out", explicit: true, messages: panicExtended(copyOut)},
		{name: "sync", setup: deferred, messages: append(panicExtended(insert), sync)},
		{name: "publish_simple", publish: true, setup: gin, messages: []Message{panicQuery(insert)}},
		{name: "publish_simple_batch", publish: true, setup: gin, messages: []Message{panicQuery(insert + "; SELECT 2")}},
		{name: "publish_simple_commit", publish: true, setup: gin, messages: []Message{panicQuery("BEGIN"), panicQuery(insert), panicQuery("COMMIT")}},
		{name: "publish_simple_copy_in", publish: true, setup: gin, messages: []Message{panicQuery("COPY t FROM STDIN")}, input: input},
		{name: "publish_execute_commit", publish: true, setup: gin, messages: append([]Message{panicQuery("BEGIN"), panicQuery(insert)}, panicExtended("COMMIT")...)},
		{name: "publish_sync", publish: true, setup: gin, messages: append(panicExtended(insert), sync)},
		{name: "publish_sync_copy_in", publish: true, setup: gin, messages: append(panicExtended("COPY t FROM STDIN"), sync), input: input},
		{name: "publish_function", publish: true, setup: append([]string{"CREATE OR REPLACE FUNCTION f(v integer) RETURNS integer LANGUAGE sql AS 'INSERT INTO t VALUES(v) RETURNING a'"}, gin...), messages: []Message{{Tag: 'F'}}},
		{name: "function", messages: []Message{{Tag: 'F'}}},
		{name: "function_explicit", explicit: true, messages: []Message{{Tag: 'F'}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			marker := &struct{ name string }{test.name}
			messages := slices.Clone(test.messages)
			last := messages[len(messages)-1]
			point := "jsonb.containment"
			if test.publish {
				point = "gin.publication.prepared"
			}
			ctx := util.WithExecutionPause(context.Background(), util.NewExecutionPanic(point, marker))
			observer := &panicObserver{value: marker}
			if test.observed {
				ctx = context.Background()
			}
			e := engine.New()
			f, other := newPanicFrontend(t, e, 1, observer), newPanicFrontend(t, e, 2, nil)
			for _, source := range append([]string{
				"CREATE TABLE t(a integer)",
				"CREATE FUNCTION f(v integer) RETURNS integer LANGUAGE plpgsql AS $$BEGIN IF EXISTS(SELECT 1 FROM generate_series(1,1) g WHERE " + probe + ") THEN RETURN v; END IF; END$$",
			}, test.setup...) {
				f.query(t, source, 'I')
			}
			if last.Tag == 'F' {
				oid, err := strconv.Atoi(f.query(t, "SELECT 'f'::regproc::oid", 'I'))
				if err != nil {
					t.Fatal(err)
				}
				last.Body = append(appendInt32(append(appendInt32(nil, uint32(oid)), 0, 0, 0, 1), 1), '1', 0, 0)
			}
			if test.explicit {
				f.query(t, "BEGIN; "+insert, 'T')
			}
			for _, m := range test.input {
				f.tr.messages <- m
			}
			f.dispatch(t, messages[:len(messages)-1]...)
			if test.observed {
				observer.tag = last.Tag
			}
			var value any
			var err error
			func() {
				defer func() { value = recover() }()
				err = f.Dispatch(ctx, last)
			}()
			if value != marker {
				t.Fatalf("panic %v, error %v, sent %q", value, err, f.tr.sent)
			}
			observer.tag = 0
			state := byte('I')
			if test.explicit {
				state = 'E'
			}
			if last.Tag != 'Q' && last.Tag != 'F' && last.Tag != 'S' {
				// The extended protocol skips messages until Sync.
				f.tr.sent = nil
				f.dispatch(t, panicExtended("INSERT INTO t VALUES(3)")...)
				if len(f.tr.sent) != 0 {
					t.Fatalf("not skipped: %q", f.tr.sent)
				}
				f.dispatch(t, sync)
				f.ready(t, "Sync", state)
			}
			if test.explicit {
				f.query(t, "COMMIT", 'I')
			}
			const rows = "SELECT coalesce(string_agg(a::text,',' ORDER BY a),'') FROM t"
			for _, reader := range []*panicFrontend{f, other} {
				if got := reader.query(t, rows, 'I'); got != test.kept {
					t.Fatalf("rows %q, want %q", got, test.kept)
				}
			}
			f.query(t, "ALTER TABLE t DISABLE TRIGGER USER; ALTER TABLE t ADD b integer; INSERT INTO t VALUES(3)", 'I')
			other.query(t, "ALTER TABLE t ADD c integer; INSERT INTO t VALUES(4)", 'I')
			f.dispatch(t, append(panicExtended("INSERT INTO t VALUES(5)"), sync)...)
			f.ready(t, "INSERT", 'I')
			want := test.kept + ",3,4,5"
			if test.kept == "" {
				want = want[1:]
			}
			if got := other.query(t, rows, 'I'); got != want {
				t.Fatalf("rows %q, want %q", got, want)
			}
		})
	}
}

// A portal that panicked stays failed after ROLLBACK TO an earlier savepoint.
func TestPGSessionPanicPortal(t *testing.T) {
	execute := Message{Tag: 'E', Body: appendInt32(appendString(nil, "p"), 0)}
	const insert = "WITH i AS (INSERT INTO t VALUES(1) RETURNING a) SELECT "
	const rows = `generate_series(1,3) g WHERE '{"a":1}'::jsonb @> ('{"a":'||g||'}')::jsonb`
	for _, test := range []struct {
		name, source string
		run          Message // Writes a row and panics in the portal p over source.
	}{
		{"execute", insert + "g FROM i," + rows, execute},
		{"cursor_to_xml", "SELECT g FROM " + rows, panicQuery(insert + "cursor_to_xml('p',2,false,false,'') FROM i")},
	} {
		t.Run(test.name, func(t *testing.T) {
			e := engine.New()
			f, other := newPanicFrontend(t, e, 1, nil), newPanicFrontend(t, e, 2, nil)
			f.query(t, "CREATE TABLE t(a integer)", 'I')
			f.query(t, "BEGIN", 'T')
			sync := Message{Tag: 'S'}
			f.dispatch(t,
				Message{Tag: 'P', Body: appendInt16(appendString(appendString(nil, "s"), test.source), 0)},
				Message{Tag: 'B', Body: append(appendString(appendString(nil, "p"), "s"), 0, 0, 0, 0, 0, 0)},
				sync)
			f.ready(t, "Bind", 'T')
			f.query(t, "SAVEPOINT s", 'T')
			marker := &struct{ name string }{test.name}
			var value any
			func() {
				defer func() { value = recover() }()
				_ = f.Dispatch(util.WithExecutionPause(context.Background(), util.NewExecutionPanic("jsonb.containment", marker)), test.run)
			}()
			if value != marker {
				t.Fatal("panic", value)
			}
			f.dispatch(t, sync)
			f.query(t, "ROLLBACK TO s", 'T')
			f.tr.sent = nil
			f.dispatch(t, execute, sync)
			if first := f.tr.sent[0]; first.tag != 'E' || !bytes.Contains(first.body, []byte("C55000\x00")) || !bytes.Contains(first.body, []byte("Mportal \"p\" cannot be run\x00")) {
				t.Fatalf("Execute of the failed portal: %c %q", first.tag, first.body)
			}
			f.ready(t, "Execute", 'E')
			f.query(t, "ROLLBACK TO s", 'T')
			f.query(t, "COMMIT", 'I')
			const locks = "SELECT count(*) FROM pg_locks WHERE locktype<>'virtualxid' AND mode<>'AccessShareLock'"
			if got := other.query(t, locks, 'I'); got != "0" {
				t.Fatal("locks", got)
			}
			f.query(t, "ALTER TABLE t ADD b integer; INSERT INTO t VALUES(3)", 'I')
			other.query(t, "ALTER TABLE t ADD c integer; INSERT INTO t VALUES(4)", 'I')
			if got := f.query(t, "SELECT string_agg(a::text,',' ORDER BY a) FROM t", 'I'); got != "3,4" {
				t.Fatal("rows", got)
			}
		})
	}
}
