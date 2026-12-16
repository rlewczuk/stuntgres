package restore_test

import (
	"context"
	"sync/atomic"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
)

var testSessionID atomic.Uint64

func statement(t *testing.T, sql string) parser.Statement {
	t.Helper()
	s, err := parser.Parse(sql)
	if err != nil {
		t.Fatal(err)
	}
	if len(s) != 1 {
		t.Fatalf("expected single statement, got %d", len(s))
	}
	return s[0]
}

func roleOperation(t *testing.T, e *core.Engine, name string) (*session.Operation, func()) {
	t.Helper()
	ref, err := e.ResolveLogin(name)
	if err != nil {
		t.Fatal(err)
	}
	s, err := enginetest.OpenSession(context.Background(), e, session.SessionStart{ID: ids.SessionID(testSessionID.Add(1))}, ref)
	if err != nil {
		t.Fatal(err)
	}
	op, err := s.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return op, func() {
		op.Done()
		s.RequestEnd(session.CleanClose)
		if err := s.WaitEnd(context.Background()); err != nil {
			t.Error(err)
		}
	}
}

// isnUnitExecute runs one SQL statement that returns no rows on op.
func isnUnitExecute(t *testing.T, e *core.Engine, op *session.Operation, q string) {
	t.Helper()
	r, err := e.Execute(op, statement(t, q), 0, nil)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	if r.Rows != nil {
		if err := r.Rows.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// isnUnitInstalled returns a fresh engine with the isn extension created
// through SQL, its catalog entry and its first member type.
func isnUnitInstalled(t *testing.T) (*core.Engine, *catalog.Extension, *catalog.Type) {
	t.Helper()
	e := engine.New()
	op, done := roleOperation(t, e, "postgres")
	t.Cleanup(done)
	isnUnitExecute(t, e, op, "CREATE EXTENSION isn")
	ext := e.Catalog.State.MustExtension(e.Catalog.State.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: "isn"}))
	return e, ext, e.Catalog.State.MustType(ext.Members[0])
}

func run(t *testing.T, e *core.Engine, sql string) {
	t.Helper()
	op, done := roleOperation(t, e, "postgres")
	defer done()
	isnUnitExecute(t, e, op, sql)
}
