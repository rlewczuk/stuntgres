package dml

import (
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/fdw"
	"stuntgres/internal/sqltype"
)

// BEFORE row triggers require each accepted foreign insertion to reach the
// existing participant before the next invocation. The participant retains its
// existing Finish/rollback contract; this is not an independent transaction.
type foreignTriggerInsert struct {
	modification *fdw.Modification
	binding      analyze.Binding
	output       *exec.FinalRows
	count        int64
	after        bool
	localResult  []sqltype.Value
}

func (s *foreignTriggerInsert) accept(h Host, row []sqltype.Value, evaluation *exec.Context) error {
	rows := [1][]sqltype.Value{row}
	acceptRow := func(actual []sqltype.Value, ctid string) error {
		if actual == nil {
			actual = s.localResult
		}
		if err := setForeignPhysicalTID(h.Context(), &evaluation.Physical, ctid); err != nil {
			return err
		}
		if err := CheckViewRow(h, &s.binding, actual, evaluation); err != nil {
			return err
		}
		if s.after {
			if err := h.AfterRow(BeforeRow{Relation: s.binding.Ref, Event: BeforeInsert, New: actual}); err != nil {
				return err
			}
		}
		return projectReturning(h, s.binding, s.output, actual, nil, evaluation)
	}
	var count int64
	var err error
	if s.modification.UsesPostgresModify() {
		count, err = s.modification.InsertPostgresRows(h.Context(), h, rows[:], true, acceptRow)
	} else {
		count, err = s.modification.InsertRows(h.Context(), h, rows[:], true, func(actual []sqltype.Value) error {
			return acceptRow(actual, "")
		})
	}
	if err == nil {
		s.count += count
	}
	return err
}
