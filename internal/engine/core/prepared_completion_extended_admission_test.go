package core_test

import (
	"context"
	"fmt"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

// preparedCompletionRun executes one extended-protocol command scope of cycle:
// an unnamed Parse, an unnamed parameterless Bind and the Execute whose
// admission is under test. It returns the Execute command tag and diagnostic.
func preparedCompletionRun(t *testing.T, e *core.Engine, s *session.Session, cycle *session.ProtocolCycle, sql string) (string, error) {
	t.Helper()
	op, _, err := s.AcquireCommand(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer op.Done()
	scope, err := e.StartProtocolCommand(op, cycle)
	if err != nil {
		t.Fatal(err)
	}
	tag := ""
	_, err = scope.ParseProtocol("", sql, nil)
	if err == nil {
		_, err = scope.BindProtocolPortal("", "", &enginetest.ProtocolReader{Data: []byte{0, 0, 0, 0, 0, 0}})
	}
	if err == nil {
		var execution core.ProtocolExecution
		execution, err = scope.ExecuteProtocolPortal("", 0, func([]session.ProtocolField) error { return nil }, nil, nil, core.CopyProtocolHooks{})
		tag = execution.CommandTag
	}
	if finish := scope.Finish(err); finish != err {
		t.Fatal("protocol command Finish replaced its execution diagnostic", err, finish)
	}
	return tag, err
}

// preparedCompletionSync ends the cycle exactly as an idle Sync message does.
func preparedCompletionSync(t *testing.T, e *core.Engine, s *session.Session, cycle *session.ProtocolCycle) {
	t.Helper()
	op, _, err := s.AcquireCommand(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer op.Done()
	if err := e.SyncProtocolCycle(op, cycle); err != nil {
		t.Fatal(err)
	}
}

// preparedCompletionPrepare writes one real row and prepares it under gid.
func preparedCompletionPrepare(t *testing.T, s *session.Session, gid string, value int) {
	t.Helper()
	for _, q := range []string{"BEGIN", fmt.Sprintf("INSERT INTO t VALUES (%d)", value), "PREPARE TRANSACTION '" + gid + "'"} {
		enginetest.SessionSQL(t, s, q)
	}
}

func preparedCompletionSQL(kind parser.TransactionControlKind, gid string) string {
	word := "COMMIT"
	if kind == parser.KindRollbackPrepared {
		word = "ROLLBACK"
	}
	return word + " PREPARED '" + gid + "'"
}

func preparedCompletionFixture(t *testing.T) (*core.Engine, *session.Session, *session.Session) {
	t.Helper()
	e := engine.New()
	origin, peer := enginetest.StartSession(t, e, nil), enginetest.StartSession(t, e, nil)
	enginetest.SessionSQL(t, peer, "CREATE TABLE t(v INT)")
	return e, origin, peer
}

type preparedCompletionKind struct {
	name    string
	control parser.TransactionControlKind
	tag     string
	refusal string
}

var preparedCompletionKinds = []preparedCompletionKind{
	{"commit", parser.KindCommitPrepared, "COMMIT PREPARED", "COMMIT PREPARED cannot run inside a transaction block"},
	{"rollback", parser.KindRollbackPrepared, "ROLLBACK PREPARED", "ROLLBACK PREPARED cannot run inside a transaction block"},
}

func TestPreparedTransactionExtendedCompletionAdmission(t *testing.T) {
	t.Run("commit", func(t *testing.T) {
		e, origin, peer := preparedCompletionFixture(t)
		const gid = "xa_unit_commit"
		preparedCompletionPrepare(t, origin, gid, 1)
		cycle := origin.NewProtocolCycle()
		tag, err := preparedCompletionRun(t, e, origin, cycle, "COMMIT PREPARED '"+gid+"'")
		if err != nil || tag != "COMMIT PREPARED" {
			t.Fatalf("extended COMMIT PREPARED: tag=%q err=%v", tag, err)
		}
		if state := origin.TransactionState(); state != session.TxImplicit {
			t.Fatalf("first Execute finished in %v, want the implicit block", state)
		}
		preparedCompletionSync(t, e, origin, cycle)
		if state := origin.TransactionState(); state != session.TxIdle || cycle.Active || cycle.Executed {
			t.Fatalf("Sync kept state=%v active=%v executed=%v", state, cycle.Active, cycle.Executed)
		}
		if core.EngineTwoPhaseRef(e).Len() != 0 {
			t.Fatal("committed entry survived")
		}
		enginetest.TransactionRows(t, peer, "SELECT v FROM t ORDER BY v", 1)
		enginetest.TransactionRows(t, peer, "SELECT count(*) FROM pg_prepared_xacts", 0)
	})

	t.Run("rollback", func(t *testing.T) {
		e, origin, peer := preparedCompletionFixture(t)
		const gid = "xa_unit_rollback"
		preparedCompletionPrepare(t, origin, gid, 2)
		cycle := origin.NewProtocolCycle()
		tag, err := preparedCompletionRun(t, e, origin, cycle, "ROLLBACK PREPARED '"+gid+"'")
		if err != nil || tag != "ROLLBACK PREPARED" {
			t.Fatalf("extended ROLLBACK PREPARED: tag=%q err=%v", tag, err)
		}
		if state := origin.TransactionState(); state != session.TxImplicit {
			t.Fatalf("first Execute finished in %v, want the implicit block", state)
		}
		preparedCompletionSync(t, e, origin, cycle)
		if state := origin.TransactionState(); state != session.TxIdle || cycle.Active || cycle.Executed {
			t.Fatalf("Sync kept state=%v active=%v executed=%v", state, cycle.Active, cycle.Executed)
		}
		if core.EngineTwoPhaseRef(e).Len() != 0 {
			t.Fatal("rolled-back entry survived")
		}
		enginetest.TransactionRows(t, peer, "SELECT v FROM t ORDER BY v")
		enginetest.TransactionRows(t, peer, "SELECT count(*) FROM pg_prepared_xacts", 0)
	})

	t.Run("retained_message", func(t *testing.T) {
		e, origin, peer := preparedCompletionFixture(t)
		for i, kind := range preparedCompletionKinds {
			gid := "xa_unit_retained_" + kind.name
			preparedCompletionPrepare(t, origin, gid, 10+i)
			m := batchUnitStart(t, origin, context.Background())
			if _, err := m.step(enginetest.Statement(t, fmt.Sprintf("INSERT INTO t VALUES (%d)", 20+i))); err != nil {
				t.Fatal(err)
			}
			_, err := m.step(enginetest.Statement(t, preparedCompletionSQL(kind.control, gid)))
			enginetest.Diagnostic(t, err, sqlstate.Error{Code: "25001", Message: kind.refusal})
			if end := m.end(err); end != err {
				t.Fatal("retained message Finish replaced its refusal", end, err)
			}
			if state := origin.TransactionState(); state != session.TxIdle {
				t.Fatalf("message end kept state %v", state)
			}
			if core.EngineTwoPhaseRef(e).Lookup(gid) == nil {
				t.Fatal("retained-message refusal consumed the prepared entry")
			}
		}
		if core.EngineTwoPhaseRef(e).Len() != len(preparedCompletionKinds) {
			t.Fatal("retained-message refusals changed the registry")
		}
		enginetest.TransactionRows(t, peer, "SELECT v FROM t ORDER BY v")
		for _, kind := range preparedCompletionKinds {
			preparedUnitControl(t, e, origin, parser.KindRollbackPrepared, "xa_unit_retained_"+kind.name)
		}
		if core.EngineTwoPhaseRef(e).Len() != 0 {
			t.Fatal("surviving entries did not complete after the message")
		}
	})

	t.Run("prior_execute", func(t *testing.T) {
		e, origin, peer := preparedCompletionFixture(t)
		for i, kind := range preparedCompletionKinds {
			gid := "xa_unit_prior_" + kind.name
			preparedCompletionPrepare(t, origin, gid, 30+i)
			cycle := origin.NewProtocolCycle()
			priorTag := ""
			enginetest.PreparedFoldProtocolCommand(t, e, origin, cycle, func(scope *core.StatementScope) error {
				if _, err := scope.ParseProtocol("", "SELECT 1", nil); err != nil {
					return err
				}
				if _, err := scope.BindProtocolPortal("", "", &enginetest.ProtocolReader{Data: []byte{0, 0, 0, 0, 0, 0}}); err != nil {
					return err
				}
				execution, err := scope.ExecuteProtocolPortal("", 0, func([]session.ProtocolField) error { return nil }, nil, nil, core.CopyProtocolHooks{})
				priorTag = execution.CommandTag
				return err
			})
			if priorTag != "SELECT 1" {
				t.Fatalf("first Execute tag %q", priorTag)
			}
			tag, err := preparedCompletionRun(t, e, origin, cycle, preparedCompletionSQL(kind.control, gid))
			enginetest.Diagnostic(t, err, sqlstate.Error{Code: "25001", Message: kind.refusal})
			if tag != "" {
				t.Fatalf("refused completion published tag %q", tag)
			}
			preparedCompletionSync(t, e, origin, cycle)
			if state := origin.TransactionState(); state != session.TxIdle {
				t.Fatalf("Sync kept state %v", state)
			}
			if core.EngineTwoPhaseRef(e).Lookup(gid) == nil {
				t.Fatal("later Execute consumed the prepared entry")
			}
			preparedUnitControl(t, e, origin, parser.KindRollbackPrepared, gid)
		}
		if core.EngineTwoPhaseRef(e).Len() != 0 {
			t.Fatal("surviving entries did not complete after Sync")
		}
		enginetest.TransactionRows(t, peer, "SELECT v FROM t ORDER BY v")
	})

	t.Run("explicit_block", func(t *testing.T) {
		e, origin, peer := preparedCompletionFixture(t)
		for i, kind := range preparedCompletionKinds {
			gid := "xa_unit_block_" + kind.name
			preparedCompletionPrepare(t, origin, gid, 40+i)
			enginetest.SessionSQL(t, origin, "BEGIN")
			cycle := origin.NewProtocolCycle()
			tag, err := preparedCompletionRun(t, e, origin, cycle, preparedCompletionSQL(kind.control, gid))
			enginetest.Diagnostic(t, err, sqlstate.Error{Code: "25001", Message: kind.refusal})
			if tag != "" {
				t.Fatalf("blocked completion published tag %q", tag)
			}
			preparedCompletionSync(t, e, origin, cycle)
			if state := origin.TransactionState(); state != session.TxAborted {
				t.Fatalf("refused block finished in %v", state)
			}
			if core.EngineTwoPhaseRef(e).Lookup(gid) == nil {
				t.Fatal("blocked completion consumed the prepared entry")
			}
			enginetest.SessionSQL(t, origin, "ROLLBACK")
			if state := origin.TransactionState(); state != session.TxIdle {
				t.Fatalf("ROLLBACK kept state %v", state)
			}
			tag, err = preparedCompletionRun(t, e, origin, cycle, preparedCompletionSQL(kind.control, gid))
			if err != nil || tag != kind.tag {
				t.Fatalf("completion after ROLLBACK: tag=%q err=%v", tag, err)
			}
			preparedCompletionSync(t, e, origin, cycle)
			if state := origin.TransactionState(); state != session.TxIdle {
				t.Fatalf("post-block Sync kept state %v", state)
			}
		}
		if core.EngineTwoPhaseRef(e).Len() != 0 {
			t.Fatal("completed entries survived")
		}
		enginetest.TransactionRows(t, peer, "SELECT v FROM t ORDER BY v", 40)
	})

	t.Run("unknown_gid", func(t *testing.T) {
		e, origin, _ := preparedCompletionFixture(t)
		for _, kind := range preparedCompletionKinds {
			gid := "xa_unit_missing_" + kind.name
			cycle := origin.NewProtocolCycle()
			tag, err := preparedCompletionRun(t, e, origin, cycle, preparedCompletionSQL(kind.control, gid))
			enginetest.Diagnostic(t, err, sqlstate.Error{Code: "42704", Message: `prepared transaction with identifier "` + gid + `" does not exist`})
			if tag != "" {
				t.Fatalf("missing-gid completion published tag %q", tag)
			}
			preparedCompletionSync(t, e, origin, cycle)
			if state := origin.TransactionState(); state != session.TxIdle {
				t.Fatalf("missing-gid completion finished in %v", state)
			}
			if core.EngineTwoPhaseRef(e).Len() != 0 {
				t.Fatal("missing-gid completion changed the registry")
			}
		}
	})
}
