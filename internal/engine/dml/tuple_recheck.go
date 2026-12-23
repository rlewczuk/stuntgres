package dml

import (
	"errors"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/sqlstate"
)

// ErrTupleRecheck is an internal, unaccepted-candidate control outcome. It is
// consumed by the producing executor's EPQ boundary, never exposed as a SQL
// error and never confused with index/catalog binding revalidation.
var ErrTupleRecheck = errors.New("stuntgres: tuple producer recheck required")

// Trigger prelocking uses the key-column assignment mode, before callbacks can
// change NEW. Action classification still uses the final actual key change.
func updatePrelockMode(h Host, ref ids.ObjectRef, targets, layout []int) (lock.Mode, error) {
	unique, err := BindUniqueWrite(h, ref)
	if err != nil {
		return 0, err
	}
	for _, target := range targets {
		if layout != nil {
			target = layout[target]
		}
		for _, key := range unique.KeySlots {
			if target == key {
				return lock.ForUpdate, nil
			}
		}
	}
	return lock.ForNoKeyUpdate, nil
}

// triggeredChangeError rejects a candidate that another command of the
// transaction ended after the running command's snapshot. action names what
// the statement was about to do with the row.
func triggeredChangeError(action string) error {
	failure := sqlstate.New("27000", "tuple to be "+action+" was already modified by an operation triggered by the current command")
	failure.Hint = "Consider using an AFTER trigger instead of a BEFORE trigger to propagate changes to other rows."
	return failure
}

// TriggeredDeleteError is the error for a deletion candidate that is Triggered.
// As PostgreSQL does, it says "updated" when the row was found while being
// locked for a BEFORE trigger that has not fired yet.
func TriggeredDeleteError(operation TupleOperation, beforeDone bool) error {
	if operation == TupleLock && !beforeDone {
		return triggeredChangeError("updated")
	}
	return triggeredChangeError("deleted")
}
