package core

import (
	"context"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

// SQL waits never retain replacement admission or state/manager mutexes.
func (s *StatementScope) acquireUpdateRowMode(ref ids.ObjectRef, row storage.RowVersion, expected *storage.Relation, mode lock.Mode, wait dml.TupleWait) error {
	policy := lock.Policy{TimeoutSlot: &s.Op.LockWait, Timeout: s.Op.LockTimeout, StatementDeadline: s.Op.StatementDeadline, Source: s.Op.SourceContext}
	if err := s.acquireTuple(ref, row, expected, mode, policy, wait, nil); err != nil {
		return err
	}
	e := s.Engine()
	e.Mu.Lock()
	defer e.Mu.Unlock()
	return s.ValidateLockedRelation(e)
}

// executeUpdate runs the dml UPDATE executor over the scope's host.
func executeUpdate(
	ctx context.Context,
	s *StatementScope,
	b analyze.Binding,
	source, from *exec.Source,
	parameters []sqltype.Value,
	schema string,
	occurrence exec.DefaultOccurrence,
) (Result, error) {
	outcome, err := dml.ExecuteUpdate(
		s.WriteHost(),
		dml.UpdateInput{Context: ctx, Binding: b, Source: source, From: from, Parameters: parameters, Schema: schema, DefaultOccurrence: occurrence},
	)
	if err != nil {
		return Result{}, err
	}
	return outcomeResult(outcome), nil
}

// Capture only immutable authority under metadata locks. Provider output runs
// unlocked; disclosure uses the named target's supplied-column manifest.
func (e *Engine) rowConstraintDetail(s *StatementScope, b *analyze.Binding, row []sqltype.Value) (string, error) {
	if s != nil && s.PartitionInsert != nil && b != nil && b.Relation.Address() == s.PartitionInsert.Target.Address() {
		row = s.PartitionInsert.NamedRow
	}
	return e.rowDiagnosticDetail(s, b, row, false)
}

func (e *Engine) rowDiagnosticDetail(s *StatementScope, b *analyze.Binding, row []sqltype.Value, suppressEmpty bool) (string, error) {
	e.Mu.Lock()
	err := s.ValidateLockedRelation(e)
	if err == nil && s.ForeignKeyActionAuth != nil {
		err = s.validateForeignKeyActionLocked(e, b.Ref)
	}
	var auth AuthorizationView
	riOwner := false
	if err == nil {
		auth, err = s.writeAuthorizationLocked(e)
		if err == nil && !suppressEmpty && s.ForeignKeyActionAuth != nil {
			admission := s.foreignKeyActionsOrZero().Admissions[b.Ref.Address]
			riOwner = s.foreignKeyActionsOrZero().Settling &&
				admission != nil &&
				admission.Writable &&
				auth.State.CurrentUser == admission.Relation.Owner &&
				b.Relation.Owner == admission.Relation.Owner
		}
	}
	e.Mu.Unlock()
	if err != nil {
		return "", err
	}
	// Ordinary RLS eligibility withholds values even under table SELECT.
	// SPI-local RI constraints instead use the validated, writable child-owner
	// action context (including FORCE); a mere acting-authority marker is not
	// sufficient. This does not change after-event FK key disclosure.
	if !riOwner {
		applies, err := access.RowSecurityApplies(auth.Roles, b.Relation, auth.State.CurrentUser)
		if err != nil || applies {
			return "", err
		}
	}
	return dml.RowDiagnosticDetail(auth.View, auth, b, row, s.Output, suppressEmpty)
}
