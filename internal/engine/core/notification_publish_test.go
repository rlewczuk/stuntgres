package core_test

import (
	"context"
	"reflect"
	"stuntgres/internal/engine/enginetest"
	"testing"
	"time"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
)

// Internal setup uses actual statement/transaction owners, not public SQL or a
// replacement publisher. Assertions below concern retained roots and leases.
func notificationUnitUtility(t *testing.T, s *session.Session, stmt parser.Statement) {
	t.Helper()
	op, err := s.AcquireActivity(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer op.Done()
	scope, err := core.EngineOf(s).StartStatement(op)
	if err != nil {
		t.Fatal(err)
	}
	_, err = scope.Execute(stmt, 0, nil)
	if err = scope.Finish(err); err != nil {
		t.Fatal(err)
	}
}
func notificationUnitReceive(t *testing.T, s *session.Session) session.Notification {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), enginetest.Liveness)
	defer cancel()
	op, err := s.AcquireActivity(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer op.Done()
	event, err := core.EngineOf(s).WaitForNotification(op)
	if err != nil {
		t.Fatal(err)
	}
	return event
}
func notificationUnitListen(t *testing.T, s *session.Session) {
	notificationUnitUtility(t, s, &parser.Listen{Channel: parser.Identifier{Text: "unit"}})
}
func notificationUnitNotify(t *testing.T, s *session.Session, payload string) {
	notificationUnitUtility(t, s, &parser.Notify{Channel: parser.Identifier{Text: "unit"}, Payload: payload})
}

func TestNotificationPublicationAtomicity(t *testing.T) {
	for _, catalog := range []bool{false, true} {
		for _, failure := range []string{"success", "cancel", "epoch", "xid"} {
			name := failure
			if catalog {
				name += "-catalog"
			}
			t.Run(name, func(t *testing.T) {
				e := engine.New()
				receiver, sender := enginetest.StartSession(t, e, nil), enginetest.StartSession(t, e, nil)
				notificationUnitListen(t, receiver)
				ref := enginetest.TransactionBegin(t, sender)
				sender.Transactions.NotificationEvents = []session.Notification{{PID: uint64(sender.SessionToken.ID()), Channel: "unit", Payload: "published"}}
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				op, err := sender.AcquireActivity(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer op.Done()
				var changes *session.Journal
				if catalog {
					changes = session.NewJournal()
				}
				original, frontier, root := e.Catalog.State, e.Visibility.CommitSeq(), core.PayloadNotificationsRef(core.PayloadOf(receiver)).State
				head := core.DatabaseClusterNotificationHead(e.Cluster)
				switch failure {
				case "cancel":
					cancel()
				case "epoch":
					next := *e.Catalog.State
					next.SetEpoch(next.Epoch() + 1)
					e.Catalog.PublishLocked(&next)
					original = e.Catalog.State
				case "xid":
					e.Visibility.SetLastAssignedXIDLocked(^uint64(0))
				}
				err = core.EnginePublishTransaction(e, op, ref, nil, nil, changes, nil, nil, nil)
				if failure != "success" {
					if err == nil {
						t.Fatal("failed preflight published")
					}
					if core.PayloadNotificationsRef(core.PayloadOf(receiver)).State != root || e.Catalog.State != original || e.Visibility.CommitSeq() != frontier || core.DatabaseClusterNotificationHead(e.Cluster) != head {
						t.Fatal("partial catalog/notification installation")
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				if core.DatabaseClusterNotificationHead(e.Cluster) == head || *core.DatabaseClusterNotificationHead(e.Cluster) != (session.NotificationQueuePosition{Offset: 32}) {
					t.Fatal("successful publication did not advance the sole head exactly once", core.DatabaseClusterNotificationHead(e.Cluster))
				}
				if e.Visibility.LastAssignedXID() == 0 {
					t.Fatal("notification-only publication did not assign XID")
				}
				wantFrontier := frontier
				if catalog {
					wantFrontier++
				}
				if e.Visibility.CommitSeq() != wantFrontier {
					t.Fatal("notification publication invented row commit sequence", e.Visibility.CommitSeq(), wantFrontier)
				}
				if got := notificationUnitReceive(t, receiver); got.Payload != "published" {
					t.Fatal(got)
				}
			})
		}
	}
}

// Context.Err is the existing cooperative final preflight seam. No other
// worker owns Engine.mu in this unit: a failed TryLock identifies the publisher's
// own lock, so this one root replacement occurs at that lock-owned boundary.
type notificationRootContext struct {
	context.Context
	engine      *core.Engine
	resource    *session.NotificationListener
	replacement *session.NotificationState
	changed     bool
}

func (c *notificationRootContext) Err() error {
	if !c.changed {
		if c.engine.Mu.TryLock() {
			c.engine.Mu.Unlock()
		} else {
			c.resource.State = c.replacement
			c.changed = true
		}
	}
	return c.Context.Err()
}
func TestNotificationPublicationRoots(t *testing.T) {
	for _, catalog := range []bool{false, true} {
		t.Run(map[bool]string{false: "empty", true: "catalog"}[catalog], func(t *testing.T) {
			e := engine.New()
			r, s := enginetest.StartSession(t, e, nil), enginetest.StartSession(t, e, nil)
			notificationUnitListen(t, r)
			ref := enginetest.TransactionBegin(t, s)
			s.Transactions.NotificationEvents = []session.Notification{{PID: uint64(s.SessionToken.ID()), Channel: "unit", Payload: "after"}}
			replacement := *core.PayloadNotificationsRef(core.PayloadOf(r)).State
			replacement.Ready = replacement.Ready.Append([]session.Notification{{PID: 999, Channel: "unit", Payload: "before"}})
			ctx := &notificationRootContext{Context: context.Background(), engine: e, resource: core.PayloadNotificationsRef(core.PayloadOf(r)), replacement: &replacement}
			op := enginetest.TransactionOperation(t, s)
			op.Ctx = ctx
			var changes *session.Journal
			if catalog {
				changes = session.NewJournal()
			}
			if err := core.EnginePublishTransaction(e, op, ref, nil, nil, changes, nil, nil, nil); err != nil {
				t.Fatal(err)
			}
			if !ctx.changed {
				t.Fatal("stale-root boundary not exercised")
			}
			for _, want := range []string{"before", "after"} {
				if got := notificationUnitReceive(t, r); got.Payload != want {
					t.Fatal("retry lost or reordered root", got, want)
				}
			}
			e.Mu.Lock()
			queue := core.PayloadNotificationsRef(core.PayloadOf(r)).State.Ready
			e.Mu.Unlock()
			if queue.Front != nil || queue.Back != nil {
				t.Fatal("retry duplicated delivery")
			}
		})
	}
	e := engine.New()
	r, s := enginetest.StartSession(t, e, nil), enginetest.StartSession(t, e, nil)
	notificationUnitListen(t, r)
	event := []session.Notification{{PID: uint64(s.SessionToken.ID()), Channel: "unit", Payload: "candidate"}}
	for _, change := range []string{"busy", "dequeue", "registration", "retire"} {
		t.Run(change, func(t *testing.T) {
			candidate := core.EnginePrepareNotificationPublication(e, s, nil, event)
			e.Mu.Lock()
			switch change {
			case "busy":
				core.PayloadNotificationsRef(core.PayloadOf(r)).Busy = !core.PayloadNotificationsRef(core.PayloadOf(r)).Busy
			case "dequeue":
				next := *core.PayloadNotificationsRef(core.PayloadOf(r)).State
				core.PayloadNotificationsRef(core.PayloadOf(r)).State = &next
			case "registration":
				delete(core.EngineNotifications(e), r.SessionToken)
			case "retire":
				core.PayloadNotificationsRef(core.PayloadOf(r)).Ended = true
			}
			unchanged := core.EngineNotificationPublicationUnchangedLocked(e, candidate)
			if change == "registration" {
				core.EngineNotifications(e)[r.SessionToken] = core.PayloadNotificationsRef(core.PayloadOf(r))
			}
			if change == "retire" {
				core.PayloadNotificationsRef(core.PayloadOf(r)).Ended = false
			}
			e.Mu.Unlock()
			if unchanged {
				t.Fatal("accepted stale recipient capture")
			}
		})
	}
}

func TestNotificationSavepointRoots(t *testing.T) {
	e := engine.New()
	s := enginetest.StartSession(t, e, nil)
	enginetest.TransactionBegin(t, s)
	owner := s.Transactions
	owner.Mu.Lock()
	defer owner.Mu.Unlock()
	parent := session.Notification{PID: uint64(s.SessionToken.ID()), Channel: "unit", Payload: "parent"}
	owner.NotificationActions = make([]session.NotificationAction, 1, 8)
	owner.NotificationActions[0] = session.NotificationAction{Channel: "unit", Listen: true}
	owner.NotificationEvents = make([]session.Notification, 1, 8)
	owner.NotificationEvents[0] = parent
	mark := core.CaptureSavepoint(owner, "root")
	if cap(mark.NotificationActions) != len(mark.NotificationActions) || cap(mark.NotificationEvents) != len(mark.NotificationEvents) {
		t.Fatal("savepoint retained mutable append capacity")
	}
	child := session.Notification{PID: parent.PID, Channel: "unit", Payload: "child"}
	owner.NotificationEvents = session.AppendNotificationEvents(owner.NotificationEvents, []session.Notification{parent, child})
	owner.NotificationActions = append(owner.NotificationActions, session.NotificationAction{All: true})
	core.RestoreSavepoint(owner, mark, mark.Settings.Clone())
	owner.NotificationEvents = session.AppendNotificationEvents(owner.NotificationEvents, []session.Notification{parent, child})
	if !reflect.DeepEqual(owner.NotificationEvents, []session.Notification{parent, child}) || len(owner.NotificationActions) != 1 {
		t.Fatal("rollback roots/dedup ancestry corrupted")
	}
	if len(mark.NotificationEvents) != 1 || mark.NotificationEvents[0] != parent {
		t.Fatal("append overwrote retained parent")
	}
}

func TestNotificationIdentityAndAssignment(t *testing.T) {
	e := engine.New()
	s, err := enginetest.OpenSession(context.Background(), e, session.SessionStart{ID: ids.SessionID(1)<<48 | 17})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		s.RequestEnd(session.CleanClose)
		if err := s.WaitEnd(context.Background()); err != nil {
			t.Error(err)
		}
	}()
	if core.EngineNotifications(e) != nil || core.PayloadNotificationsRef(core.PayloadOf(s)).State != nil || core.PayloadNotificationsRef(core.PayloadOf(s)).Wake != nil {
		t.Fatal("unused feature allocated queue state")
	}
	before := e.Visibility.LastAssignedXID()
	notificationUnitListen(t, s)
	if e.Visibility.LastAssignedXID() != before {
		t.Fatal("subscription-only commit assigned XID")
	}
	notificationUnitNotify(t, s, "wide")
	if got := notificationUnitReceive(t, s); got.PID != uint64(s.SessionToken.ID()) || got.PID <= uint64(^uint32(0)) {
		t.Fatal("sender identity narrowed", got)
	}
	if e.Visibility.LastAssignedXID() != before+1 {
		t.Fatal("outgoing-only commit missing XID")
	}
}

func TestNotificationPreparedOriginProgress(t *testing.T) {
	for _, tc := range []struct {
		name     string
		rows     bool
		progress bool
	}{
		{name: "empty-held"},
		{name: "rows-held", rows: true},
		{name: "empty-progress", progress: true},
		{name: "rows-progress", rows: true, progress: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := tc.rows
			e := engine.New()
			origin, finisher, receiver := enginetest.StartSession(t, e, nil), enginetest.StartSession(t, e, nil), enginetest.StartSession(t, e, nil)
			notificationUnitListen(t, finisher)
			notificationUnitListen(t, receiver)
			if rows {
				enginetest.SessionSQL(t, origin, "CREATE TABLE prepared_notification_rows(v INT)")
			}
			enginetest.TransactionBegin(t, origin)
			if rows {
				enginetest.SessionSQL(t, origin, "INSERT INTO prepared_notification_rows VALUES (7)")
			}
			if err := preparedUnitControl(t, e, origin, parser.KindPrepareTransaction, "notification-progress"); err != nil {
				t.Fatal(err)
			}
			live := enginetest.TransactionBegin(t, origin)
			notificationUnitNotify(t, origin, "uncommitted")
			notificationUnitUtility(t, origin, &parser.Listen{Channel: parser.Identifier{Text: "origin-only"}})
			notificationUnitUtility(t, origin, &parser.Unlisten{Channel: parser.Identifier{Text: "unit"}})

			// Held cases retain origin admission until completion returns;
			// progress cases merge a statement into the live owner concurrently.
			originOp := enginetest.TransactionOperation(t, origin)
			scope, err := e.StartStatement(originOp)
			if err != nil {
				t.Fatal(err)
			}
			defer originOp.Done()
			defer scope.Finish(nil)
			finishOp := enginetest.TransactionOperation(t, finisher)
			defer finishOp.Done()
			start, completed := make(chan struct{}), make(chan error, 1)
			go func() {
				<-start
				completed <- core.EngineCompleteTwoPhase(e, finishOp, "notification-progress", true)
			}()
			close(start)
			// Progress the actual origin statement concurrently with detached
			// completion; its private event must remain with this incarnation.
			_, executeErr := scope.Execute(&parser.Notify{Channel: parser.Identifier{Text: "unit"}, Payload: "in-flight"}, 0, nil)
			if tc.progress {
				if err := scope.Finish(executeErr); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case err := <-completed:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(enginetest.Liveness):
				t.Fatal("prepared completion waited for live origin admission")
			}
			if err := scope.Finish(executeErr); err != nil {
				t.Fatal(err)
			}
			originOp.Done()
			finishOp.Done()
			if rows {
				enginetest.TransactionRows(t, finisher, "SELECT v FROM prepared_notification_rows", 7)
			}
			// A committed positive sentinel checks absence without a timeout.
			notificationUnitNotify(t, finisher, "before-origin-end")
			for _, recipient := range []*session.Session{receiver, finisher} {
				if got := notificationUnitReceive(t, recipient); got.Payload != "before-origin-end" || got.PID != uint64(finisher.SessionToken.ID()) {
					t.Fatal("detached completion published live-origin effects", got)
				}
			}
			e.Mu.Lock()
			_, kept := core.PayloadNotificationsRef(core.PayloadOf(finisher)).State.Channels["unit"]
			_, stolen := core.PayloadNotificationsRef(core.PayloadOf(finisher)).State.Channels["origin-only"]
			e.Mu.Unlock()
			if !kept || stolen {
				t.Fatal("detached completion changed finisher subscriptions")
			}
			enginetest.TransactionEnd(t, origin, live, false)
			notificationUnitNotify(t, finisher, "after-origin-rollback")
			for _, recipient := range []*session.Session{receiver, finisher} {
				if got := notificationUnitReceive(t, recipient); got.Payload != "after-origin-rollback" {
					t.Fatal("origin rollback leaked an event", got)
				}
			}
		})
	}
}

func TestNotificationEffectsOwnership(t *testing.T) {
	e := engine.New()
	origin, other := enginetest.StartSession(t, e, nil), enginetest.StartSession(t, e, nil)
	old := enginetest.TransactionBegin(t, origin)
	enginetest.TransactionEnd(t, origin, old, false)
	live := enginetest.TransactionBegin(t, origin)
	notificationUnitNotify(t, origin, "live")
	op := enginetest.TransactionOperation(t, origin)
	defer op.Done()
	for _, ref := range []ids.TxRef{old, e.Catalog.Domain.Tx(other.SessionToken, live.ID(), 0, other.Transactions, 0)} {
		actions, events, err := core.NotificationEffects(op, ref, nil, nil)
		if err == nil || len(actions) != 0 || len(events) != 0 {
			t.Fatal("foreign or stale transaction exposed live effects", err, actions, events)
		}
	}
	_, events, err := core.NotificationEffects(op, live, nil, nil)
	if err != nil || len(events) != 1 || events[0].Payload != "live" {
		t.Fatal("exact live owner lost its effects", err, events)
	}

	// A statement of another operation or owner is rejected after the owner
	// checks; the exact statement's effects follow the owner's, deduplicated.
	peerOp := enginetest.TransactionOperation(t, origin)
	for _, scope := range []*core.StatementScope{{Op: peerOp, Owner: origin.Transactions}, {Op: op, Owner: &session.TransactionOwner{}}} {
		actions, events, err := core.NotificationEffects(op, live, nil, scope)
		if err == nil || err.Error() != "stuntgres: foreign notification statement" || len(actions) != 0 || len(events) != 0 {
			t.Fatal("foreign statement exposed effects", err, actions, events)
		}
	}
	if _, _, err := core.NotificationEffects(op, old, nil, &core.StatementScope{Op: peerOp, Owner: origin.Transactions}); err == nil || err.Error() == "stuntgres: foreign notification statement" {
		t.Fatal("statement check preceded the owner check", err)
	}
	listen := session.NotificationAction{Channel: "unit", Listen: true}
	statement := core.NewScope(core.ScopeFields{Op: op, Owner: origin.Transactions, NotificationActions: []session.NotificationAction{listen},
		NotificationEvents: []session.Notification{events[0], {PID: events[0].PID, Channel: "unit", Payload: "statement"}}})
	actions, merged, err := core.NotificationEffects(op, live, nil, statement)
	if err != nil || !reflect.DeepEqual(actions, []session.NotificationAction{listen}) || len(merged) != 2 || merged[0] != events[0] || merged[1].Payload != "statement" {
		t.Fatal("statement effects not merged after the owner's", err, actions, merged)
	}
	if actions, events, err := core.NotificationEffects(op, live, &session.TwoPhasePublish{}, statement); err != nil || actions != nil || events != nil {
		t.Fatal("prepared completion read live effects", err, actions, events)
	}
}
