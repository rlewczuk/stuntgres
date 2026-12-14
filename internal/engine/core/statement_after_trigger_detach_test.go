package core

import (
	"sync"
	"testing"

	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/stored"
)

func testAfterStatementTrigger(t *testing.T, oid ids.OID, name string, rel ids.ObjectRef, event stored.TriggerEvent) stored.Trigger {
	t.Helper()
	procAddr := ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 9001}
	trig, err := stored.NewTrigger(stored.TriggerParts{
		OID:        oid,
		Name:       name,
		Relation:   rel,
		Procedure:  ids.ObjectRef{Address: procAddr},
		Timing:     stored.TriggerAfter,
		Level:      stored.TriggerStatement,
		Events:     event,
		References: []ids.ObjectAddress{procAddr},
	})
	if err != nil {
		t.Fatalf("NewTrigger(%q): %v", name, err)
	}
	return trig
}

func TestAfterProducerDetach(t *testing.T) {
	rel1 := ids.ObjectRef{Address: ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 101}}
	rel2 := ids.ObjectRef{Address: ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 102}}
	rel3 := ids.ObjectRef{Address: ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 103}}
	rel4 := ids.ObjectRef{Address: ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 104}}

	t.Run("nil_state_and_absent_frame_do_not_allocate", func(t *testing.T) {
		var scope StatementScope
		scope.triggers.effectCommand = 7

		if got := scope.afterProducerCount(); got != 0 {
			t.Fatalf("afterProducerCount on nil state = %d, want 0", got)
		}
		if scope.afterTriggers != nil {
			t.Fatalf("afterProducerCount allocated afterTriggers")
		}
		if fn := scope.detachAfterProducerCompletion(0); fn != nil {
			t.Fatalf("detachAfterProducerCompletion on nil state = non-nil, want nil")
		}
		if scope.afterTriggers != nil {
			t.Fatalf("detachAfterProducerCompletion allocated afterTriggers")
		}

		scope.afterTriggers = &afterTriggerState{
			frames: map[uint64]*afterTriggerFrame{
				99: {producers: []afterStatementProducer{{key: afterStatementKey{relation: rel1, event: stored.TriggerInsert}}}},
			},
		}
		if got := scope.afterProducerCount(); got != 0 {
			t.Fatalf("afterProducerCount on absent frame = %d, want 0", got)
		}
		if _, exists := scope.afterTriggers.frames[7]; exists {
			t.Fatalf("afterProducerCount inserted absent frame")
		}
		if fn := scope.detachAfterProducerCompletion(0); fn != nil {
			t.Fatalf("detachAfterProducerCompletion on absent frame = non-nil, want nil")
		}
		if _, exists := scope.afterTriggers.frames[7]; exists {
			t.Fatalf("detachAfterProducerCompletion inserted absent frame")
		}
	})

	t.Run("empty_suffix_returns_nil_and_preserves_producers", func(t *testing.T) {
		p0 := afterStatementProducer{key: afterStatementKey{relation: rel1, event: stored.TriggerInsert}}
		frame := &afterTriggerFrame{producers: []afterStatementProducer{p0}}
		scope := StatementScope{
			pendingState: pendingState{
				afterTriggers: &afterTriggerState{frames: map[uint64]*afterTriggerFrame{3: frame}},
			},
		}
		scope.triggers.effectCommand = 3

		if got := scope.afterProducerCount(); got != 1 {
			t.Fatalf("afterProducerCount = %d, want 1", got)
		}
		if fn := scope.detachAfterProducerCompletion(1); fn != nil {
			t.Fatalf("detachAfterProducerCompletion(1) = non-nil, want nil")
		}
		if fn := scope.detachAfterProducerCompletion(5); fn != nil {
			t.Fatalf("detachAfterProducerCompletion(5) = non-nil, want nil")
		}
		if len(frame.producers) != 1 || frame.producers[0].key != p0.key {
			t.Fatalf("producers modified on empty suffix: %+v", frame.producers)
		}
	})

	t.Run("detach_truncates_clears_tail_detaches_backing_and_qualifies_in_order", func(t *testing.T) {
		trig1 := testAfterStatementTrigger(t, 1, "t1", rel1, stored.TriggerInsert)
		trig2 := testAfterStatementTrigger(t, 2, "t2", rel2, stored.TriggerUpdate)
		trig3 := testAfterStatementTrigger(t, 3, "t3", rel3, stored.TriggerDelete)
		trigMut := testAfterStatementTrigger(t, 4, "t_mut", rel4, stored.TriggerInsert)

		p0 := afterStatementProducer{
			key: afterStatementKey{relation: rel1, event: stored.TriggerInsert},
			candidates: []afterTriggerEvent{{
				definition: trig1,
				event:      stored.TriggerInsert,
				qualified:  true,
			}},
		}
		p1 := afterStatementProducer{
			key: afterStatementKey{relation: rel2, event: stored.TriggerUpdate},
			candidates: []afterTriggerEvent{{
				definition: trig2,
				event:      stored.TriggerUpdate,
				qualified:  true,
			}},
		}
		p2 := afterStatementProducer{
			key: afterStatementKey{relation: rel3, event: stored.TriggerDelete},
			candidates: []afterTriggerEvent{{
				definition: trig3,
				event:      stored.TriggerDelete,
				qualified:  true,
			}},
		}

		backing := make([]afterStatementProducer, 3, 4)
		backing[0], backing[1], backing[2] = p0, p1, p2
		frame := &afterTriggerFrame{producers: backing}
		scope := StatementScope{
			pendingState: pendingState{
				afterTriggers: &afterTriggerState{frames: map[uint64]*afterTriggerFrame{11: frame}},
			},
		}
		scope.triggers.effectCommand = 11

		start := 1
		complete := scope.detachAfterProducerCompletion(start)
		if complete == nil {
			t.Fatalf("detachAfterProducerCompletion(%d) = nil, want callback", start)
		}
		if len(frame.producers) != 1 || frame.producers[0].key != p0.key {
			t.Fatalf("frame.producers after detach = %+v, want prefix [%+v]", frame.producers, p0)
		}
		if backing[1].key != (afterStatementKey{}) || backing[1].candidates != nil ||
			backing[2].key != (afterStatementKey{}) || backing[2].candidates != nil {
			t.Fatalf("truncated tail was not cleared: %+v", backing[1:3])
		}
		if len(frame.statements) != 0 {
			t.Fatalf("detach qualified statements eagerly: %+v", frame.statements)
		}

		// Reuse the truncated backing array to verify pending does not alias it.
		frame.producers = append(frame.producers, afterStatementProducer{
			key: afterStatementKey{relation: rel4, event: stored.TriggerInsert},
			candidates: []afterTriggerEvent{{
				definition: trigMut,
				event:      stored.TriggerInsert,
				qualified:  true,
			}},
		})

		if err := complete(); err != nil {
			t.Fatalf("complete() error = %v", err)
		}
		if len(frame.statements) != 2 {
			t.Fatalf("len(frame.statements) = %d, want 2 (%+v)", len(frame.statements), frame.statements)
		}
		if frame.statements[0].definition.OID() != trig2.OID() || frame.statements[1].definition.OID() != trig3.OID() {
			t.Fatalf("statements order = [%d, %d], want [%d, %d]",
				frame.statements[0].definition.OID(), frame.statements[1].definition.OID(),
				trig2.OID(), trig3.OID())
		}
	})

	t.Run("stops_at_first_qualify_error", func(t *testing.T) {
		trig1 := testAfterStatementTrigger(t, 11, "t1", rel1, stored.TriggerInsert)
		trig2 := testAfterStatementTrigger(t, 12, "t2", rel2, stored.TriggerUpdate)
		trig3 := testAfterStatementTrigger(t, 13, "t3", rel3, stored.TriggerDelete)

		frame := &afterTriggerFrame{
			producers: []afterStatementProducer{
				{
					key: afterStatementKey{relation: rel1, event: stored.TriggerInsert},
					candidates: []afterTriggerEvent{{
						definition: trig1,
						event:      stored.TriggerInsert,
						qualified:  true,
					}},
				},
				{
					key: afterStatementKey{relation: rel2, event: stored.TriggerUpdate},
					candidates: []afterTriggerEvent{{
						definition: trig2,
						event:      stored.TriggerUpdate,
						qualified:  false, // Triggers qualifyAfterStatement -> AuthorizationLocked error.
					}},
				},
				{
					key: afterStatementKey{relation: rel3, event: stored.TriggerDelete},
					candidates: []afterTriggerEvent{{
						definition: trig3,
						event:      stored.TriggerDelete,
						qualified:  true,
					}},
				},
			},
		}
		sess := &session.Session{Host: (*sessionHost)(&Engine{Mu: new(sync.Mutex)})}
		scope := StatementScope{
			Op: &session.Operation{Session: sess},
			pendingState: pendingState{
				afterTriggers: &afterTriggerState{frames: map[uint64]*afterTriggerFrame{5: frame}},
			},
		}
		scope.triggers.effectCommand = 5

		complete := scope.detachAfterProducerCompletion(0)
		if complete == nil {
			t.Fatalf("detachAfterProducerCompletion(0) = nil, want callback")
		}
		if err := complete(); err == nil {
			t.Fatalf("complete() error = nil, want qualification error")
		}
		if len(frame.statements) != 2 {
			t.Fatalf("len(frame.statements) = %d, want 2 (stopped before third producer)", len(frame.statements))
		}
		if frame.statements[0].definition.OID() != trig1.OID() || frame.statements[1].definition.OID() != trig2.OID() {
			t.Fatalf("processed statements = [%d, %d], want [%d, %d]",
				frame.statements[0].definition.OID(), frame.statements[1].definition.OID(),
				trig1.OID(), trig2.OID())
		}
	})
}
