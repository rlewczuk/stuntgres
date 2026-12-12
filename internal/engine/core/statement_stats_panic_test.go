package core_test

import (
	"errors"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqlstate"
)

type interruptedStatementJumble struct {
	expr.Expr
	failure error
}

func (p interruptedStatementJumble) JumbleFields(expr.StatementFields) { panic(p.failure) }

func TestStatementStatsPanicBoundary(t *testing.T) {
	for _, tc := range []struct {
		name     string
		explicit bool
	}{{"implicit", false}, {"explicit", true}} {
		t.Run(tc.name, func(t *testing.T) {
			e := engine.New()
			worker := enginetest.StartSession(t, e, nil)
			peer := enginetest.StartSession(t, e, nil)
			enginetest.SessionSQL(t, worker, "SET pg_stat_statements.track = 'top'")
			enginetest.SessionSQL(t, worker, "CREATE TABLE stats_panic_rows (n integer)")
			enginetest.SessionSQL(t, worker, "INSERT INTO stats_panic_rows VALUES (1)")
			var tx ids.TxRef
			if tc.explicit {
				tx = enginetest.TransactionBegin(t, worker)
				enginetest.SessionSQL(t, worker, "INSERT INTO stats_panic_rows VALUES (7)")
			}

			const sql = "UPDATE stats_panic_rows SET n = 99"
			stmt := enginetest.Statement(t, sql)
			op, _, err := worker.AcquireCommand(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer op.Done()
			op.OriginalSQL, op.SQLAvailable = sql, true
			scope, err := e.StartStatement(op)
			if err != nil {
				t.Fatal(err)
			}
			marker := errors.New("test interruption during bound statement jumble")
			core.SetStatementStatsTestBinding(scope, &analyze.Binding{Predicate: interruptedStatementJumble{failure: marker}})
			var escaped any
			var r core.Result
			func() {
				defer func() { escaped = recover() }()
				r, err = scope.Execute(stmt, 0, nil)
			}()
			unlocked := e.Mu.TryLock()
			if unlocked || escaped == marker {
				// If this controlled interruption escaped with the lock, release
				// it for test teardown only; do not enter Finish with it held.
				e.Mu.Unlock()
			} else {
				t.Fatal("statement left Engine.Mu held")
			}
			failure := err
			if failure == nil {
				failure = marker
			}
			finished := scope.Finish(failure)
			op.Done()
			var diagnostic *sqlstate.Error
			if !unlocked || escaped != nil || !errors.As(err, &diagnostic) ||
				diagnostic.Code != "XX000" || diagnostic.Message != "internal error while analyzing statement" {
				t.Fatalf("statement boundary: unlocked=%t, escaped=%v, error=%v", unlocked, escaped, err)
			}
			if finished != err || r.Count != 0 || r.Rows != nil || !scope.Finished || scope.ReplacementRead || scope.LockTicket != nil {
				t.Fatalf("failed statement retained effects or ownership: finish=%v result=%+v", finished, r)
			}
			if !scope.Owner.Admission.TryLock() {
				t.Fatal("failed statement kept session admission")
			}
			scope.Owner.Admission.Unlock()
			if tc.explicit {
				if scope.Owner.State != session.TxAborted {
					t.Fatal("explicit transaction was not aborted", scope.Owner.State)
				}
				next := enginetest.TransactionOperation(t, worker)
				_, err := e.Execute(next, enginetest.Statement(t, "SELECT 1"), 0, nil)
				next.Done()
				if !errors.As(err, &diagnostic) || diagnostic.Code != "25P02" {
					t.Fatalf("statement in aborted transaction: %v", err)
				}
				enginetest.TransactionEnd(t, worker, tx, false)
			}
			if scope.Owner.State != session.TxIdle || scope.Owner.Ticket != nil {
				t.Fatal("transaction did not release its ticket")
			}
			if !e.ReplacementMu.TryLock() {
				t.Fatal("failed statement kept replacement admission")
			}
			e.ReplacementMu.Unlock()
			enginetest.TransactionRows(t, peer, "SELECT n FROM stats_panic_rows", 1)
			enginetest.SessionSQL(t, worker, "UPDATE stats_panic_rows SET n = 2")
			enginetest.TransactionRows(t, peer, "SELECT n FROM stats_panic_rows", 2)
		})
	}
}
