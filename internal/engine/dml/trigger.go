package dml

import (
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

type beforeEvent uint8

const (
	BeforeInsert beforeEvent = 1 << iota
	BeforeUpdate
	BeforeDelete
)

type BeforeRow struct {
	Relation ids.ObjectRef
	Event    beforeEvent
	Old, New []sqltype.Value
	Targets  []int32
	Instead  bool
}

type BeforeResult struct {
	Row     []sqltype.Value
	Proceed bool
}

type BeforeKey struct {
	Relation ids.ObjectRef
	Event    beforeEvent
	Instead  bool
}

// BeforeCapture belongs to one command activation, never a prepared statement.
// Its immutable list is captured once for an admitted relation/event/timing.
type BeforeCapture struct {
	Relation            *catalog.Relation
	Catalog             catalog.Read
	Definitions         []stored.Trigger
	WhenInitializations map[TriggerWhenKey]exec.RoutineInitialization
}

type TriggerWhenKey struct {
	Relation *catalog.Relation
	Trigger  ids.OID
	Actor    authorization.PrincipalRef
	Event    stored.TriggerEvent
	Timing   stored.TriggerTiming
}

// before invokes the physical relation's admitted chain exactly once at the
// semantic row boundary, before generation and proposal checks. It never holds
// Engine.mu. Relations without triggers allocate nothing and call no host.
func before(h Host, relation *catalog.Relation, request BeforeRow) (BeforeResult, error) {
	if !HasRowTriggers(relation, stored.TriggerEvent(request.Event), stored.TriggerBefore) {
		return BeforeResult{Row: request.New, Proceed: true}, nil
	}
	if request.Event != BeforeDelete {
		for attribute := range relation.ColumnMeta.Generations {
			for slot, a := range relation.Attributes {
				if a == attribute {
					request.New[slot] = sqltype.Null(relation.Columns[slot].Usage.Type)
					break
				}
			}
		}
	}
	return h.BeforeRow(request)
}

func HasRowTriggers(relation *catalog.Relation, event stored.TriggerEvent, timing stored.TriggerTiming) bool {
	for _, definition := range stored.TriggersOf(relation) {
		p := definition.Parts()
		if p.Timing == timing && p.Level == stored.TriggerRow && p.Events&event != 0 {
			return true
		}
	}
	return false
}

// needsTransition gates logical hierarchy capture without an irrelevant host
// call. Physical ROW firing remains at the storage acceptance boundary.
func needsTransition(relation *catalog.Relation, event stored.TriggerEvent) bool {
	old, next := transitionDemand(relation, event)
	return old || next
}

func transitionDemand(relation *catalog.Relation, event stored.TriggerEvent) (old, next bool) {
	for _, definition := range stored.TriggersOf(relation) {
		p := definition.Parts()
		if p.Timing == stored.TriggerAfter && p.Events&event != 0 {
			old, next = old || p.OldTable != "", next || p.NewTable != ""
		}
	}
	return old, next
}

// The producer gates demand before projecting either image.
func captureTransition(h Host, b analyze.Binding, event stored.TriggerEvent, old, next []sqltype.Value) error {
	var targets []int32
	if event == stored.TriggerUpdate {
		targets = updateTargetAttributes(h, b.Ref, b.Relation, b.Targets, nil)
	}
	return h.AfterTransition(BeforeRow{Relation: b.Ref, Event: beforeEvent(event), Old: old, New: next, Targets: targets})
}

func hasTransitionRowTriggers(relation *catalog.Relation, event stored.TriggerEvent) bool {
	for _, definition := range stored.TriggersOf(relation) {
		p := definition.Parts()
		if p.Timing == stored.TriggerAfter && p.Level == stored.TriggerRow && p.Events&event != 0 && (p.OldTable != "" || p.NewTable != "") {
			return true
		}
	}
	return false
}

// BeforeStatement is gated only by metadata relevance. Mode, WHEN and UPDATE OF
// belong to the host after it marks this query's first relation/event producer.
// Trigger-free and irrelevant metadata paths call no host and allocate nothing.
func BeforeStatement(h Host, b analyze.Binding, event stored.TriggerEvent) error {
	if !HasStatementTriggers(b.Relation, event, stored.TriggerBefore) {
		return nil
	}
	var targets []int32
	if event == stored.TriggerUpdate {
		targets = updateTargetAttributes(h, b.Ref, b.Relation, b.Targets, nil)
	}
	return h.BeforeStatement(b.Ref, event, targets)
}

func HasStatementTriggers(relation *catalog.Relation, event stored.TriggerEvent, timing stored.TriggerTiming) bool {
	if relation == nil {
		return false
	}
	for _, definition := range stored.TriggersOf(relation) {
		p := definition.Parts()
		if p.Timing == timing && p.Level == stored.TriggerStatement && p.Events&event != 0 {
			return true
		}
	}
	return false
}

// StatementEvents is the logical event set of an accepted mutation, independent
// of affected rows or chosen conflict/MERGE actions.
func StatementEvents(b analyze.Binding, statement parser.Statement) stored.TriggerEvent {
	if b.Merge != nil {
		var events stored.TriggerEvent
		for _, arm := range b.Merge.Arms {
			switch arm.Action {
			case parser.MergeInsertAction:
				events |= stored.TriggerInsert
			case parser.MergeUpdateAction:
				events |= stored.TriggerUpdate
			case parser.MergeDeleteAction:
				events |= stored.TriggerDelete
			}
		}
		return events
	}
	switch StatementCTERoot(statement).(type) {
	case *parser.Insert:
		events := stored.TriggerInsert
		if b.Insert.Conflict != nil && b.Insert.Conflict.Update != nil {
			events |= stored.TriggerUpdate
		}
		return events
	case *parser.Update:
		return stored.TriggerUpdate
	case *parser.Delete:
		return stored.TriggerDelete
	}
	return 0
}

// RegisterAfterStatement is execution-only and independent of row production.
func RegisterAfterStatement(h Host, b analyze.Binding, event stored.TriggerEvent) error {
	for _, definition := range stored.TriggersOf(b.Relation) {
		p := definition.Parts()
		if p.Timing == stored.TriggerAfter && p.Level == stored.TriggerStatement && p.Events&event != 0 {
			var targets []int32
			if event == stored.TriggerUpdate {
				targets = updateTargetAttributes(h, b.Ref, b.Relation, b.Targets, nil)
			}
			return h.AfterStatement(b.Ref, event, targets)
		}
	}
	return nil
}

// enterMutationStatement fires the BEFORE statement triggers and registers
// the AFTER statement triggers of event. On failure it closes inputs, the
// query sources the executor was given (nil without them).
func enterMutationStatement(h Host, b analyze.Binding, event stored.TriggerEvent, inputs *exec.Source) error {
	err := BeforeStatement(h, b, event)
	if err == nil {
		err = RegisterAfterStatement(h, b, event)
	}
	if err != nil && inputs != nil {
		inputs.Close()
	}
	return err
}

// CompleteAfterStatement qualifies statement conditions at producer exhaustion,
// without draining the shared query's row or statement bodies. Writers defer it
// directly: while a panic unwinds nothing has set *failure, and a WHEN must not
// run then, so it only lets the panic go on.
func CompleteAfterStatement(h Host, b analyze.Binding, event stored.TriggerEvent, outcome *Outcome, failure *error) {
	if interrupted := recover(); interrupted != nil {
		panic(interrupted)
	}
	if *failure != nil {
		return
	}
	for _, definition := range stored.TriggersOf(b.Relation) {
		p := definition.Parts()
		if p.Timing != stored.TriggerAfter || p.Level != stored.TriggerStatement || p.Events&event == 0 {
			continue
		}
		if err := h.CompleteAfterStatement(b.Ref, event); err != nil {
			if outcome.Rows != nil {
				outcome.Rows.Close()
			}
			*outcome, *failure = Outcome{}, err
		}
		return
	}
}
