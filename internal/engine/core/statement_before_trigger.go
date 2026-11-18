package core

import (
	"fmt"
	"stuntgres/internal/engine/catalog"

	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/stored"

	"stuntgres/internal/sqlstate"
)

// BeforeStatement uses the admitted logical target, not a physical row grant.
// Query progress is marked before any eligibility decision or unlocked callback.
// TRUNCATE supplies its own deduplicated manifest and has no DML query dedup.
func (h *statementHost) BeforeStatement(ref ids.ObjectRef, event stored.TriggerEvent, targets []int32) error {
	s := h.scope()
	if err := s.Active(); err != nil {
		return err
	}
	e := s.Engine()
	mode := lock.RowExclusive
	if event == stored.TriggerTruncate {
		mode = lock.AccessExclusive
	}
	if !e.Locks.Holds(s.LockTicket, lock.Resource{ObjectRef: ref}, mode) {
		return fmt.Errorf("stuntgres: statement trigger target lost its lifecycle grant")
	}
	if event != stored.TriggerTruncate {
		f := s.afterFrame()
		key := afterStatementKey{ref, event}
		if _, fired := f.before[key]; fired {
			return nil
		}
		if f.before == nil {
			f.before = make(map[afterStatementKey]struct{})
		}
		f.before[key] = struct{}{}
	}
	e.Mu.Lock()
	relation, read, definitions, err := captureBeforeTriggersLocked(ref, s)
	e.Mu.Unlock()
	if err != nil {
		return err
	}
	for _, definition := range definitions {
		p := definition.Parts()
		if p.Timing != stored.TriggerBefore || p.Level != stored.TriggerStatement {
			continue
		}
		if err := s.Active(); err != nil {
			return err
		}
		e.Mu.Lock()
		current, err := s.RoutineAuthorizationLocked()
		if err == nil && current.Ref(ref.Address) != ref {
			err = ids.ErrCatalogReplaced
		}
		e.Mu.Unlock()
		if err != nil {
			return err
		}
		if !definition.Mode().Fires(current.RuleReplica()) || !definition.Fires(event, targets) {
			continue
		}
		invocation := afterTriggerEvent{definition: definition, relation: relation, read: read, event: event, actor: s.ForeignKeyActionAuth}
		pass, err := s.afterWhen(invocation, current)
		if err != nil {
			return err
		}
		if pass {
			if err := s.fireTrigger(invocation); err != nil {
				return err
			}
		}
	}
	return nil
}

// captureBeforeTriggersLocked is the lock window of BeforeStatement.
// Engine.Mu is held on entry and on every return.
func captureBeforeTriggersLocked(ref ids.ObjectRef, s *StatementScope) (*catalog.Relation, catalog.Read, []stored.Trigger, error) {
	auth, err := s.RoutineAuthorizationLocked()
	if err != nil {
		return nil, catalog.Read{}, nil, err
	}
	relation, ok := auth.Catalog.Relation(ref.Address)
	if !ok || auth.Ref(ref.Address) != ref {
		return nil, catalog.Read{}, nil, ids.ErrCatalogReplaced
	}
	read, definitions := auth.Catalog, stored.TriggersOf(relation)
	return relation, read, definitions, nil
}

// PL handlers have already discarded composite statement results. Native tuple
// pointers instead violate the executor protocol; never replace a helper error.
func beforeStatementNativeResult(result dml.BeforeResult, err error) error {
	if err != nil {
		return err
	}
	if result.Row != nil {
		return sqlstate.New("39P01", "BEFORE STATEMENT trigger cannot return a value")
	}
	return nil
}
