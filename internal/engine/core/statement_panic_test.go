package core_test

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/hostroutine"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/util"
)

const statementPanicProbe = `'{"a":1}'::jsonb @> ('{"a":'||g||'}')::jsonb FROM generate_series(1,2) g`

// statementPanics runs call, which must panic with marker.
func statementPanics(t *testing.T, marker any, call func() error) {
	t.Helper()
	var err error
	defer func() {
		t.Helper()
		if value := recover(); value != marker {
			t.Fatalf("panic = %v, error = %v", value, err)
		}
	}()
	err = call()
}

// statementPanicReleased checks that s holds nothing outside its transaction,
// and nothing at all without one.
func statementPanicReleased(t *testing.T, s *session.Session) {
	t.Helper()
	e, owner := core.EngineOf(s), s.Transactions
	if !owner.Admission.TryLock() {
		t.Fatal("transaction admission stays held")
	}
	owner.Admission.Unlock()
	if !e.ReplacementMu.TryLock() {
		t.Fatal("replacement reservation stays held")
	}
	e.ReplacementMu.Unlock()
	for name, mu := range map[string]interface {
		TryLock() bool
		Unlock()
	}{"owner": &owner.Mu, "engine": e.Mu, "session": &s.Mu} {
		if !mu.TryLock() {
			t.Fatal(name, "mutex stays held")
		}
		mu.Unlock()
	}
	if s.Leases != 0 || len(s.Operations) != 0 || owner.CopyLease != nil || owner.CopyDone != nil || owner.RetainedMessage {
		t.Fatal("statement authority stays", s.Leases, len(s.Operations), owner.CopyLease, owner.RetainedMessage)
	}
	if owner.State == session.TxIdle && (owner.Ticket != nil || len(owner.Writes) != 0 || len(owner.Deletes) != 0 || owner.Journal() != nil || len(owner.Savepoints) != 0) {
		t.Fatal("idle transaction keeps effects", owner.Ticket, len(owner.Writes), len(owner.Deletes), len(owner.Savepoints))
	}
}

func TestStatementPanicExecute(t *testing.T) {
	const insert = "INSERT INTO t VALUES(1,'{2}')"
	deferred := []string{
		"CREATE FUNCTION tf() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN IF EXISTS(SELECT 1 FROM generate_series(1,1) g WHERE '{\"a\":1}'::jsonb @> ('{\"a\":'||g||'}')::jsonb) THEN RETURN NULL; END IF; RETURN NULL; END$$",
		"CREATE CONSTRAINT TRIGGER tt AFTER INSERT ON t DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION tf()",
	}
	gin := []string{"CREATE INDEX ON t USING gin(v)"}
	// It has stored its own row when the probe panics.
	const written = "WITH i AS (INSERT INTO t VALUES(2,NULL) RETURNING a) SELECT i.a, '{\"a\":1}'::jsonb @> ('{\"a\":'||g||'}')::jsonb FROM i, generate_series(1,2) g"
	const probe, publish = "jsonb.containment", "gin.publication.prepared"
	for _, test := range []struct {
		name, point string
		setup       []string
		before      []string
		query       string
		failed      bool   // The explicit transaction stays, aborted.
		after       string // Then this finishes the case.
		count       int64
	}{
		{name: "expression", point: probe, query: written},
		{name: "expression_explicit", point: probe, before: []string{"BEGIN", insert}, query: written, failed: true, after: "COMMIT"},
		{name: "expression_savepoint", point: probe, before: []string{"BEGIN", insert, "SAVEPOINT s"}, query: written, failed: true, after: "ROLLBACK TO s", count: 1},
		{name: "deferred", point: probe, setup: deferred, query: insert},
		{name: "deferred_commit", point: probe, setup: deferred, before: []string{"BEGIN", insert}, query: "COMMIT"},
		{name: "deferred_prepare", point: probe, setup: deferred, before: []string{"BEGIN", insert}, query: "PREPARE TRANSACTION 'g'"},
		{name: "held_cursor", point: probe, before: []string{"BEGIN", insert, "DECLARE c CURSOR WITH HOLD FOR SELECT " + statementPanicProbe}, query: "COMMIT"},
		{name: "publish", point: publish, setup: gin, query: insert},
		{name: "publish_commit", point: publish, setup: gin, before: []string{"BEGIN", insert}, query: "COMMIT"},
		{name: "publish_prepared", point: publish, setup: gin, before: []string{"BEGIN", insert, "PREPARE TRANSACTION 'g'"}, query: "COMMIT PREPARED 'g'", after: "COMMIT PREPARED 'g'", count: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			e := engine.New()
			s, other := enginetest.StartSession(t, e, nil), enginetest.StartSession(t, e, nil)
			for _, query := range append(append([]string{"CREATE TABLE t(a integer,v integer[])"}, test.setup...), test.before...) {
				enginetest.SessionSQL(t, s, query)
			}
			marker := &struct{ name string }{test.name}
			statementPanics(t, marker, func() error {
				op, err := s.Acquire(util.WithExecutionPause(context.Background(), util.NewExecutionPanic(test.point, marker)))
				if err != nil {
					return err
				}
				defer op.Done()
				result, err := e.Execute(op, enginetest.Statement(t, test.query), 0, nil)
				if result.Rows != nil {
					err = errors.Join(err, result.Rows.Close())
				}
				return err
			})
			statementPanicReleased(t, s)
			if want := map[bool]session.TxState{true: session.TxAborted, false: session.TxIdle}[test.failed]; s.Transactions.State != want {
				t.Fatal("transaction state", s.Transactions.State, "want", want)
			}
			if test.after != "" {
				enginetest.SessionSQL(t, s, test.after)
			}
			if s.Transactions.State != session.TxIdle {
				enginetest.SessionSQL(t, s, "COMMIT")
			}
			statementPanicReleased(t, s)
			for _, reader := range []*session.Session{s, other} {
				enginetest.SequenceScalar(t, reader, "SELECT count(*) FROM t", test.count)
			}
			enginetest.SequenceScalar(t, other, "SELECT (SELECT count(*) FROM pg_locks WHERE locktype<>'virtualxid' AND mode<>'AccessShareLock')+(SELECT count(*) FROM pg_prepared_xacts)+(SELECT count(*) FROM pg_cursors)", 0)
			enginetest.SessionSQL(t, s, "ALTER TABLE t DISABLE TRIGGER USER")
			enginetest.SessionSQL(t, s, insert)
			enginetest.SessionSQL(t, other, "ALTER TABLE t ADD b integer")
			enginetest.SequenceScalar(t, other, "SELECT count(*) FROM t WHERE v @> '{2}'", test.count+1)
		})
	}
}

// Engine.Describe and every other caller that only finishes its scope end with
// FinishDeferred.
func TestStatementPanicFinishDeferred(t *testing.T) {
	e := engine.New()
	s := enginetest.StartSession(t, e, nil)
	enginetest.SessionSQL(t, s, "CREATE TABLE t(a integer)")
	marker := &struct{ name string }{"scope"}
	op := enginetest.TransactionOperation(t, s)
	var scope *core.StatementScope
	statementPanics(t, marker, func() (err error) {
		scope, err = e.StartStatement(op)
		if err != nil {
			return err
		}
		defer scope.FinishDeferred(&err)
		if _, err := scope.Execute(enginetest.Statement(t, "INSERT INTO t VALUES(1)"), 0, nil); err != nil {
			return err
		}
		panic(marker)
	})
	if err := scope.Finish(nil); !errors.Is(err, util.ErrUnwound) {
		t.Fatal("second Finish", err)
	}
	op.Done()
	statementPanicReleased(t, s)
	enginetest.SequenceScalar(t, s, "SELECT count(*) FROM t", 0)
}

// Restore replays generated columns, indexes, checks, defaults and materialized
// views, each in its own scope. A panic at any host callback discards the staged
// database and leaves the published one as it was.
func TestStatementPanicRestore(t *testing.T) {
	var marker any
	countdown := 0
	enter := func() {
		if countdown--; countdown == 0 {
			panic(marker)
		}
	}
	int4 := hostroutine.Int4
	runtime, err := hostroutine.New(hostroutine.LanguageDefinition{
		Provider: "panic-host", ABIVersion: "v1", Name: "panic_host",
		HandlerName: hostroutine.Name{Schema: "public", Name: "panic_host_handler"},
		Handler: func(ctx context.Context, p hostroutine.ProgramFunc, args []hostroutine.Object) (hostroutine.Object, error) {
			return p(ctx, args)
		},
		Conversions: []hostroutine.ConversionDefinition{{
			ID: "int4", Type: int4, Bootstrap: true,
			FromName: hostroutine.Name{Schema: "public", Name: "panic_host_from"},
			ToName:   hostroutine.Name{Schema: "public", Name: "panic_host_to"},
			FromSQL: func(_ context.Context, v hostroutine.SQLValue) (hostroutine.Object, error) {
				return hostroutine.Object{Null: v.Null, Value: v.Int64}, nil
			},
			ToSQL: func(_ context.Context, v hostroutine.Object) (hostroutine.SQLValue, error) {
				return hostroutine.SQLValue{Type: int4, Int64: v.Value.(int64)}, nil
			},
		}},
		Defaults: []hostroutine.DefaultDefinition{{Type: int4, FromID: "int4", ToID: "int4"}},
		Programs: []hostroutine.ProgramDefinition{{
			ID: "boom", Version: "1", Inputs: []hostroutine.Type{int4}, Result: int4,
			Execute: func(_ context.Context, args []hostroutine.Object) (hostroutine.Object, error) {
				enter()
				return args[0], nil
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	e := engine.New()
	if err := e.InstallHostDefinitions([]*hostroutine.Runtime{runtime}); err != nil {
		t.Fatal(err)
	}
	s := enginetest.StartSession(t, e, nil)
	for _, query := range []string{
		"CREATE FUNCTION boom(v integer) RETURNS integer IMMUTABLE LANGUAGE panic_host AS 'boom'",
		"CREATE DOMAIN d AS integer DEFAULT 3 CHECK(boom(VALUE)>0)",
		"CREATE TABLE t(a integer CHECK(boom(a)>0),g integer GENERATED ALWAYS AS (boom(a)) STORED,v integer[],x d)",
		"INSERT INTO t(a,v) VALUES(1,'{1}'),(2,'{2}')",
		"CREATE INDEX ON t(boom(a))",
		"CREATE INDEX ON t USING gin((ARRAY[boom(a)]))",
		"CREATE INDEX ON t USING brin(boom(a))",
		"CREATE MATERIALIZED VIEW m AS SELECT boom(a) b FROM t",
	} {
		enginetest.SessionSQL(t, s, query)
	}
	var image bytes.Buffer
	if err := engine.Dump(context.Background(), e, &image); err != nil {
		t.Fatal(err)
	}
	enginetest.SessionSQL(t, s, "INSERT INTO t(a) VALUES(3)")
	panics := 0
	for ; ; panics++ {
		marker, countdown = &struct{ call int }{panics + 1}, panics+1
		var value any
		func() {
			defer func() { value = recover() }()
			err = engine.Restore(context.Background(), e, bytes.NewReader(image.Bytes()))
		}()
		if value == nil {
			break
		}
		if value != marker {
			t.Fatal("panic", value)
		}
		countdown = 0
		statementPanicReleased(t, s)
		enginetest.SequenceScalar(t, s, "SELECT count(*) FROM t", 3)
		enginetest.SessionSQL(t, s, "ALTER TABLE t ADD n integer")
		enginetest.SessionSQL(t, s, "ALTER TABLE t DROP n")
	}
	if err != nil {
		t.Fatal(err)
	}
	countdown = 0
	t.Log("panicking callbacks", panics)
	if panics < 6 {
		t.Fatal("Restore reached too few callbacks", panics)
	}
	enginetest.SequenceScalar(t, enginetest.StartSession(t, e, nil), "SELECT count(*) FROM t", 2)
}
