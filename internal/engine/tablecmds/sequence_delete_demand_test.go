package tablecmds_test

import (
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/session"
)

// Observe the real manager while the initiating explicit transaction remains
// alive: absence of allocation alone would not prove absence of sequence RX.
func TestSequenceDeleteUndemandedLocks(t *testing.T) {
	for _, prepared := range []bool{false, true} {
		for _, q := range []string{"DELETE FROM empty_t WHERE nextval('s')>0", "DELETE FROM t WHERE false AND nextval(NULL::regclass)>0"} {
			t.Run(q+map[bool]string{false: "/direct", true: "/prepared"}[prepared], func(t *testing.T) {
				e := engine.New()
				a := enginetest.StartSession(t, e, nil)
				b := enginetest.StartSession(t, e, nil)
				for _, sql := range []string{"CREATE TABLE empty_t(id INT)", "CREATE TABLE t(id INT)", "INSERT INTO t VALUES(1)", "CREATE SEQUENCE s START 31 CACHE 1"} {
					enginetest.SessionSQL(t, a, sql)
				}
				sequence := enginetest.CatalogRef(t, e, e.CatalogRead(), "s")
				targetName := "t"
				if q == "DELETE FROM empty_t WHERE nextval('s')>0" {
					targetName = "empty_t"
				}
				target := enginetest.CatalogRef(t, e, e.CatalogRead(), targetName)
				tx := enginetest.TransactionBegin(t, a)
				if prepared {
					ast, description := sequencePreparedDescription(t, e, a, q)
					result, err := sequencePreparedExecute(e, a, ast, &description)
					if err != nil || result.Count != 0 || result.Rows != nil {
						t.Fatal(result, err)
					}
				} else {
					deleteCount(t, a, q, 0)
				}
				ticket := a.Transactions.Ticket
				lockState := e.Locks.Inspect(ticket)
				entry := lockState.Resources[lock.Resource{ObjectRef: sequence}]
				sequenceHeld := entry != nil && entry.Holders[ticket].Mode != 0
				_, sequenceJournaled := lockState.Journals[ticket][lock.Resource{ObjectRef: sequence}]
				targetEntry := lockState.Resources[lock.Resource{ObjectRef: target}]
				targetHeld := targetEntry != nil && targetEntry.Holders[ticket].Mode == lock.RowExclusive
				if sequenceHeld || sequenceJournaled || !targetHeld {
					t.Fatal("wrong live transaction grants", sequenceHeld, sequenceJournaled, targetHeld)
				}
				e.Mu.Lock()
				generator := *e.Storage.Sequences[sequence.Address]
				e.Mu.Unlock()
				if generator.Last != 31 || generator.Called {
					t.Fatal("undemanded DELETE allocated", generator)
				}
				// The state check is after lock observation so it cannot create AS
				// and obscure which resources the DELETE itself demanded.
				enginetest.TransactionRows(t, a, "SELECT last_value FROM s", 31)
				enginetest.SessionSQL(t, b, "ALTER SEQUENCE s RESTART 80")
				enginetest.TransactionEnd(t, a, tx, true)
				enginetest.TransactionRows(t, a, "SELECT last_value FROM s", 80)
				enginetest.TransactionRows(t, a, "SELECT nextval('s')", 80)
				enginetest.TransactionRows(t, a, "SELECT id FROM t", 1)
				enginetest.LockEmpty(t, e)
			})
		}
	}
}

func TestSequenceDeletePredicateDemand(t *testing.T) {
	for _, tc := range []struct {
		name, predicate string
		demanded        bool
		last, next      int64
	}{
		{"decisive_false", "false AND nextval('s') > 0", false, 101, 101},
		{"reached", "nextval('s') < 0", true, 103, 104},
	} {
		for _, prepared := range []bool{false, true} {
			t.Run(tc.name+map[bool]string{false: "/direct", true: "/prepared"}[prepared], func(t *testing.T) {
				e := engine.New()
				a := enginetest.StartSession(t, e, nil)
				for _, q := range []string{"CREATE TABLE t(id INT)", "INSERT INTO t VALUES(1),(1),(2)", "CREATE SEQUENCE s START 101 CACHE 1"} {
					enginetest.SessionSQL(t, a, q)
				}
				ref := enginetest.CatalogRef(t, e, e.CatalogRead(), "s")
				tx := enginetest.TransactionBegin(t, a)
				q := "DELETE FROM t WHERE " + tc.predicate
				if prepared {
					ast, description := sequencePreparedDescription(t, e, a, q)
					r, err := sequencePreparedExecute(e, a, ast, &description)
					if err != nil || r.Count != 0 || r.Rows != nil {
						t.Fatal(r, err)
					}
				} else {
					deleteCount(t, a, q, 0)
				}
				ticket := a.Transactions.Ticket
				lockState := e.Locks.Inspect(ticket)
				resource := lock.Resource{ObjectRef: ref}
				entry := lockState.Resources[resource]
				_, journaled := lockState.Journals[ticket][resource]
				var mode lock.Mode
				if entry != nil {
					mode = entry.Holders[ticket].Mode
				}
				var wantMode lock.Mode
				if tc.demanded {
					wantMode = lock.RowExclusive
				}
				if mode != wantMode || journaled != tc.demanded {
					t.Fatal("wrong sequence grant or journal for DELETE", mode, journaled)
				}
				e.Mu.Lock()
				generator := *e.Storage.Sequences[ref.Address]
				e.Mu.Unlock()
				if generator.Last != tc.last || generator.Called != tc.demanded {
					t.Fatal("wrong sequence state after DELETE", generator)
				}
				enginetest.TransactionEnd(t, a, tx, false)
				enginetest.LockEmpty(t, e)
				enginetest.TransactionRows(t, a, "SELECT id FROM t ORDER BY id", 1, 1, 2)
				for _, q := range []string{"SELECT currval('s')", "SELECT lastval()"} {
					if tc.demanded {
						enginetest.TransactionRows(t, a, q, tc.last)
					} else {
						func() {
							op := enginetest.TransactionOperation(t, a)
							defer op.Done()
							_, err := e.Execute(op, enginetest.Statement(t, q), 0, nil)
							enginetest.State(t, err, "55000")
						}()
					}
				}
				enginetest.TransactionRows(t, a, "SELECT nextval('s')", tc.next)
			})
		}
	}
}

func deleteCount(t *testing.T, s *session.Session, query string, want int64) {
	t.Helper()
	result := enginetest.SessionSQL(t, s, query)
	if result.Count != want || result.Rows != nil {
		t.Fatalf("%s: count=%d rows=%v, want %d/no relation", query, result.Count, result.Rows, want)
	}
}
