package core

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/parser"

	"stuntgres/internal/sqlstate"
)

// routineCommandPolicy borrows the calling query's immutable visibility roots.
// Its lexical lifetime ends before the caller releases its view. It contains no
// authorization: every reached command acquires the effective actor afresh.
type routineCommandPolicy struct {
	active   bool
	readOnly bool
	base     *visibility.Data
	writes   map[ids.ObjectAddress][]storage.RowVersion
	deletes  map[ids.ObjectAddress]*visibility.PrivateDeletes
}

func (s *StatementScope) activateRoutineCommandPolicy(d *catalog.Procedure, constantPlanning bool) func() {
	return s.activateCommandPolicy(d.Volatility != expr.Volatile, constantPlanning)
}

func (s *StatementScope) activateCommandPolicy(readOnly, constantPlanning bool) func() {
	wasNil := s.sqlRoutine == nil
	previous := s.sqlRoutineDemandOrZero().policy
	ref := s.TxRef
	policy := routineCommandPolicy{active: true, readOnly: readOnly, writes: s.OwnWrites, deletes: s.OwnDeletes}
	if s.View != nil {
		policy.base = s.View.Load()
	} else if constantPlanning && policy.readOnly && previous.active {
		// Actual constant evaluation precedes the executor snapshot. Ordinary
		// runtime calls can also have no View (a source-free SELECT), but must
		// keep their reached command's merged private frontier.
		policy.base, policy.writes, policy.deletes = previous.base, previous.writes, previous.deletes
	}
	s.sqlRoutineDemand().policy = policy
	return func() {
		if wasNil {
			s.sqlRoutine = nil
			return
		}
		if s.TxRef != ref {
			previous.base, previous.writes, previous.deletes = nil, nil, nil
		}
		s.sqlRoutineDemand().policy = previous
	}
}

// Optimizable commands must reach analysis before the readonly decision; in
// particular row marks and modifying CTEs belong to the executable binding.
func (s *StatementScope) routineUtilityEligibility(statement parser.Statement) error {
	r := s.sqlRoutineDemandOrZero()
	if !r.policy.readOnly && !r.readOnlySPI {
		return nil
	}
	switch statement.(type) {
	case *parser.Select, *parser.Insert, *parser.Update, *parser.Delete, *parser.Merge:
		return nil
	}
	return sqlstate.New("0A000", RoutineCommandTag(statement)+" is not allowed in a non-volatile function")
}

func (s *StatementScope) routineReadOnlyEligibility(statement parser.Statement, read catalog.Read, sources []exec.Leaf, query *plan.Query) error {
	if loop := s.invocation.loops; loop != nil && loop.opening == statement {
		if query != nil {
			loop.readOnly = plLoopReadOnly(statement, query.Root)
		}
	}
	r := s.sqlRoutineDemandOrZero()
	if !r.readOnlySPI && !r.policy.readOnly {
		return nil
	}
	if tag := routineReadOnlyViolation(statement, read, sources, query); tag != "" {
		return sqlstate.New("0A000", tag+" is not allowed in a non-volatile function")
	}
	return nil
}
