package core

import (
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqlstate"
)

// notificationEffects binds the existing sole publisher's transaction effects.
func notificationEffects(
	op *session.Operation,
	ref ids.TxRef,
	phase *session.TwoPhasePublish,
	scope *StatementScope,
) ([]session.NotificationAction, []session.Notification, error) {
	var statement *session.NotificationStatement
	if scope != nil {
		statement = &session.NotificationStatement{
			Op:      scope.Op,
			Owner:   scope.Owner,
			Actions: scope.commit.NotificationActions,
			Events:  scope.commit.NotificationEvents,
		}
	}
	return session.NotificationEffects(op, ref, phase != nil && !phase.Preparing, statement)
}

type notificationTargetPublish struct {
	name    string
	engine  *Engine
	publish session.NotificationPublish
}

// notificationPublish captures all cluster roots under the shared mutex.
// Preparation is unlocked; installation is pointer-only at the existing fence.
type notificationPublish struct {
	head    *session.NotificationQueuePosition
	next    *session.NotificationQueuePosition
	targets []notificationTargetPublish
	err     error
}

func (e *Engine) prepareNotificationPublish(sender *session.Session, actions []session.NotificationAction, events []session.Notification) *notificationPublish {
	if len(actions) == 0 && len(events) == 0 {
		return nil
	}
	p := &notificationPublish{}
	e.Mu.Lock()
	p.head = e.Cluster.notificationHead
	p.targets = make([]notificationTargetPublish, 0, len(e.Cluster.Targets))
	for name, runtime := range e.Cluster.Targets {
		p.targets = append(p.targets, notificationTargetPublish{name: name, engine: runtime})
		target := &p.targets[len(p.targets)-1]
		var own *session.NotificationListener
		if runtime == e {
			own = &PayloadOf(sender).notifications
		}
		runtime.notifications.CaptureLocked(&target.publish, own)
	}
	e.Mu.Unlock()
	var start session.NotificationQueuePosition
	if p.head != nil {
		start = *p.head
	}
	head := start.Advance(events)
	if len(events) != 0 {
		p.next = new(session.NotificationQueuePosition)
		*p.next = head
	}
	tail := head
	for i := range p.targets {
		target := &p.targets[i]
		var localActions []session.NotificationAction
		if target.engine == e {
			localActions = actions
		}
		target.publish.Prepare(localActions, events, start, target.engine == e)
		tail = target.publish.OldestPrepared(tail)
	}
	if head.Page-tail.Page >= session.NotificationQueuePages {
		p.err = &sqlstate.Error{Code: "54000", Message: "too many notifications in the NOTIFY queue"}
	}
	return p
}

func (cluster *DatabaseCluster) notificationPublishUnchangedLocked(p *notificationPublish) bool {
	if p == nil {
		return true
	}
	if cluster.notificationHead != p.head || len(cluster.Targets) != len(p.targets) {
		return false
	}
	for i := range p.targets {
		target := &p.targets[i]
		if cluster.Targets[target.name] != target.engine || !target.engine.notifications.UnchangedLocked(&target.publish) {
			return false
		}
	}
	return true
}

func (cluster *DatabaseCluster) installNotificationPublishLocked(p *notificationPublish) {
	if p == nil {
		return
	}
	if p.next != nil {
		cluster.notificationHead = p.next
	}
	for i := range p.targets {
		target := &p.targets[i]
		target.engine.notifications.InstallLocked(&target.publish)
	}
}

func notificationPublishError(p *notificationPublish) error {
	if p == nil {
		return nil
	}
	return p.err
}

// notificationQueueUsageLocked eagerly accounts idle processing at publication
// and outer boundaries; only registered busy unread cursors retain pages.
func (cluster *DatabaseCluster) notificationQueueUsageLocked() float64 {
	if cluster.notificationHead == nil {
		return 0
	}
	head := *cluster.notificationHead
	tail := head
	for _, runtime := range cluster.Targets {
		for _, listener := range runtime.notifications {
			state := listener.State
			if !listener.Ended && state != nil && state.Unread && state.Position.Before(tail) {
				tail = state.Position
			}
		}
	}
	return float64(head.Page-tail.Page) / float64(session.NotificationQueuePages)
}
