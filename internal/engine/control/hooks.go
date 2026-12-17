package control

import (
	"context"

	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"

	"stuntgres/internal/sqlstate"
)

// Admission is an admit entry's answer for one statement.
type Admission uint8

const (
	NotHandled Admission = iota // not this entry's statement kind
	Admitted                    // the statement goes on to execute
	Consumed                    // the entry replayed it; nothing executes
)

// rejection is the error text for a statement no admit entry handles.
const rejection = "restore accepts only CREATE/ALTER/DROP SCHEMA, CREATE TABLE/SEQUENCE/VIEW/INDEX/POLICY/RULE, materialized extension dependency ALTER, row-security/existing-index/eligible NOT VALID ALTER TABLE, INSERT, deferred reference DEFAULT, database-local COMMENT, generated sequence ownership/state and SET SESSION AUTHORIZATION"

// Hooks is Restore's hook table, split into one ordered slice per phase.
// Entries share state only through the run they are bound to, the only channel
// between entries. Restore runs each phase by walking its slice in order; the
// phase policy decides where it stops.
type Hooks struct {
	Decode  []DecodeHook
	Before  []BeforeHook
	Admit   []AdmitHook
	Prepare []PrepareHook
	After   []AfterHook
	Finish  []FinishHook
}

// DecodeHook reads one script line comment while the script is parsed. The
// first entry that recognizes the comment owns it.
type DecodeHook struct {
	Name string // diagnostics and tests only
	Run  func(comment string, position parser.Position) (recognized bool, err error)
}

// BeforeHook runs ahead of admission. A consumed statement skips the rest of
// its replay.
type BeforeHook struct {
	Name string // diagnostics and tests only
	Run  func(op *session.Operation, stmt parser.Statement) (consumed bool, err error)
}

// AdmitHook is the statement allow-list. The first entry that does not answer
// NotHandled decides; if none does, Restore rejects the statement.
type AdmitHook struct {
	Name string // diagnostics and tests only
	Run  func(op *session.Operation, stmt parser.Statement) (Admission, error)
}

// PrepareHook runs after admission and before execution.
type PrepareHook struct {
	Name string // diagnostics and tests only
	Run  func(op *session.Operation, stmt parser.Statement) error
}

// AfterHook runs once the statement executed and its rows are closed.
type AfterHook struct {
	Name string // diagnostics and tests only
	Run  func(op *session.Operation, stmt parser.Statement, outcome Outcome) error
}

// FinishHook runs once after the last statement, before publication.
type FinishHook struct {
	Name string // diagnostics and tests only
	Run  func(ctx context.Context, op *session.Operation) error
}

// decodeComment offers a line comment to the Decode entries in order.
func decodeComment(hooks []DecodeHook, comment string, position parser.Position) error {
	for _, hook := range hooks {
		recognized, err := hook.Run(comment, position)
		if err != nil || recognized {
			return err
		}
	}
	return nil
}

// runBefore walks the Before entries until one consumes stmt or fails.
func runBefore(hooks []BeforeHook, op *session.Operation, stmt parser.Statement) (bool, error) {
	for _, hook := range hooks {
		if consumed, err := hook.Run(op, stmt); err != nil || consumed {
			return consumed, err
		}
	}
	return false, nil
}

// runAdmit asks the Admit entries in order; the first answer wins.
func runAdmit(hooks []AdmitHook, op *session.Operation, stmt parser.Statement) (Admission, error) {
	for _, hook := range hooks {
		if answer, err := hook.Run(op, stmt); err != nil || answer != NotHandled {
			return answer, err
		}
	}
	return NotHandled, sqlstate.New("0A000", rejection)
}

// runPrepare walks the Prepare entries until one fails.
func runPrepare(hooks []PrepareHook, op *session.Operation, stmt parser.Statement) error {
	for _, hook := range hooks {
		if err := hook.Run(op, stmt); err != nil {
			return err
		}
	}
	return nil
}

// runAfter walks the After entries until one fails.
func runAfter(hooks []AfterHook, op *session.Operation, stmt parser.Statement, outcome Outcome) error {
	for _, hook := range hooks {
		if err := hook.Run(op, stmt, outcome); err != nil {
			return err
		}
	}
	return nil
}

// runFinish walks the Finish entries until one fails.
func runFinish(ctx context.Context, hooks []FinishHook, op *session.Operation) error {
	for _, hook := range hooks {
		if err := hook.Run(ctx, op); err != nil {
			return err
		}
	}
	return nil
}
