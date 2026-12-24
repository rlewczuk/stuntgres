package logical

import (
	"context"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	stream "stuntgres/internal/engine/logical"
	"stuntgres/internal/engine/logical/testdecoding"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/util"
)

// panicPlugin panics with *value, if set, after it formatted a change.
type panicPlugin struct {
	stream.Plugin
	value *any
}

func (p *panicPlugin) Change(o *stream.Output, t *stream.Txn, c *stream.Change) error {
	if err := p.Plugin.Change(o, t, c); err != nil {
		return err
	}
	if *p.value != nil {
		panic(*p.value)
	}
	return nil
}

// A statement or commit that panics leaves no change in a slot, also for a table
// published with a row filter. A panic while a slot is read leaves the slot free
// and unconfirmed.
func TestLogicalPanic(t *testing.T) {
	const probe = `'{"a":1}'::jsonb @> ('{"a":'||id||'}')::jsonb`
	var plugin any
	e := engine.NewWithStartup(nil, "postgres", core.Startup{LogicalWAL: true, OutputPlugins: map[string]stream.Factory{
		"panics": func() stream.Plugin { return &panicPlugin{Plugin: testdecoding.New(), value: &plugin} },
	}})
	f := &fixture{t: t, e: e}
	s, peer := enginetest.StartSession(t, e, nil), enginetest.StartSession(t, e, nil)
	for _, query := range []string{
		"SET output_plugin_libraries=panics",
		"CREATE TABLE t(id integer PRIMARY KEY)",
		"CREATE PUBLICATION p FOR TABLE t WHERE (id > 0)",
		"CREATE FUNCTION tf() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN IF EXISTS(SELECT 1 FROM generate_series(1,1) id WHERE " + probe + ") THEN RETURN NULL; END IF; RETURN NULL; END$$",
		"CREATE CONSTRAINT TRIGGER tt AFTER INSERT ON t DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION tf()",
		"SELECT pg_create_logical_replication_slot('slot','panics')",
	} {
		f.must(s, query)
	}
	f.must(peer, "SET output_plugin_libraries=panics")
	confirmed := func() string {
		t.Helper()
		if active := f.value(peer, "SELECT active FROM pg_replication_slots"); active != "f" {
			t.Fatal("slot stays active", active)
		}
		return f.value(peer, "SELECT confirmed_flush_lsn::text FROM pg_replication_slots").(string)
	}
	panics := func(s *session.Session, point, query string) {
		t.Helper()
		marker := &struct{ query string }{query}
		ctx := util.WithExecutionPause(context.Background(), util.NewExecutionPanic(point, marker))
		if point == "" {
			plugin = marker
			defer func() { plugin = nil }()
		}
		defer func() {
			t.Helper()
			if value := recover(); value != marker {
				t.Fatalf("%s: panic %v", query, value)
			}
		}()
		op, err := s.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer op.Done()
		_, err = e.Execute(op, enginetest.Statement(t, query), 0, nil)
		t.Error(err)
	}
	before := confirmed()
	panics(s, "jsonb.containment", "WITH i AS (INSERT INTO t VALUES(1) RETURNING id) SELECT "+probe+" FROM i")
	panics(s, "jsonb.containment", "INSERT INTO t VALUES(1)")
	f.must(s, "BEGIN")
	f.must(s, "INSERT INTO t VALUES(1)")
	panics(s, "jsonb.containment", "COMMIT")
	f.must(s, "INSERT INTO t VALUES(2)")
	const read = "SELECT data FROM pg_logical_slot_get_changes('slot',NULL,NULL,'include-xids','0','skip-empty-xacts','1')"
	panics(s, "", read)
	if after := confirmed(); after != before {
		t.Fatal("panicked plugin confirmed", before, after)
	}
	panics(s, "logical.decode.before-confirm", read)
	if after := confirmed(); after != before {
		t.Fatal("panicked read confirmed", before, after)
	}
	f.expect(f.changes(peer, "slot", "include-xids", "0", "skip-empty-xacts", "1"), "BEGIN", "table public.t: INSERT: id[integer]:2", "COMMIT")
	f.must(s, "SELECT pg_drop_replication_slot('slot')")
}
