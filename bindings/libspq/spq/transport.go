package spq

import (
	"context"
	"errors"
	"fmt"

	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/pgsession"
	"stuntgres/internal/sqlstate"
)

func (c *Conn) startSession() error {
	settings, err := StartupSettings(c.options)
	if err != nil {
		return err
	}
	cl, err := clusterFor(c.target.cluster)
	if err != nil {
		return err
	}
	es, id, notice, err := cl.admit(context.Background(), c.target.user, c.target.database, settings)
	if err != nil {
		if es != nil {
			es.RequestEnd(session.Terminated)
			_ = es.WaitEnd(context.Background())
		}
		return err
	}
	return c.startLink(c.ownSession(cl, es, id), notice)
}

// Publish the owner before protocol construction or any startup output. A caller
// recovering from partial setup can therefore retire the genuine native session.
func (c *Conn) ownSession(cl *cluster, es *session.Session, id ids.SessionID) *link {
	l := &link{c: c, es: es, outbox: make(chan pgsession.Message, outboxCap), workerDone: make(chan struct{}), starting: true}
	cl.attach()
	c.cl = cl
	c.backendPID = int(id)
	c.link.Store(l)
	l.ctx, l.stop = context.WithCancel(context.Background())
	l.sess = pgsession.New(pgsession.Config{Session: es, Context: l.ctx, Transport: transport{l}})
	l.ended, l.watchDone = pgsession.WatchEnd(l.ctx, es, pgsession.EndHooks{
		Terminate: func(fatal *sqlstate.Error) { c.in.setClosing(true); l.slot.Cancel(fatal) },
		Abandon:   func() { c.in.setClosing(true) },
	})
	return l
}

func (c *Conn) startLink(l *link, notice *sqlstate.Error) (err error) {
	defer func() {
		if err != nil {
			c.stopSession()
		}
	}()
	c.async, c.cmd, c.cmdActive = asyncBusy, cmdStartup, true
	if notice != nil {
		fields, e := DecodeErrorFields(pgsession.DiagnosticBody(*notice, "NOTICE"))
		if e != nil {
			return e
		}
		c.noticeArrived(fields)
	}
	if err = l.sess.ReportSettings(); err != nil {
		return err
	}
	if err = l.sess.SendReady(); err != nil {
		return err
	}
	l.starting = false
	l.workerStarted = true
	go l.run()
	c.pull()
	c.parse()
	if c.async != asyncIdle {
		return errors.New("startup did not reach ReadyForQuery")
	}
	c.clientEnc = CharToEncoding(c.params["client_encoding"])
	if c.clientEnc < 0 {
		c.clientEnc = 0
	}
	c.stdStrings = c.params["standard_conforming_strings"] == "on"
	staticEncoding.Store(int32(c.clientEnc))
	staticStdStrings.Store(c.stdStrings)
	c.status = ConnectionOK
	c.clearError()
	return nil
}

type transport struct{ l *link }

func (t transport) Send(tag byte, body []byte) error {
	if t.l.closing.Load() {
		return errClosing
	}
	if tag == 'E' || tag == 'Z' {
		t.l.c.finishCancelCommand(t.l)
	}
	if t.l.starting || t.l.terminal && tag == 'E' {
		t.l.c.in.pushNow(message{tag: tag, body: append([]byte(nil), body...)})
		return nil
	}
	return t.l.c.in.push(tag, body)
}
func (t transport) Flush() error { return nil }
func (t transport) BeginFatal() error {
	if t.l.closing.Load() || t.l.ctx.Err() != nil {
		return errClosing
	}
	t.l.terminal = true
	return nil
}
func (t transport) Messages() <-chan pgsession.Message { return t.l.outbox }
func (t transport) Release(pgsession.Message)          {}
func (t transport) Ended() <-chan error                { return t.l.ended }

func (l *link) run() {
	defer close(l.workerDone)
	defer func() {
		reason := session.Terminated
		if l.closing.Load() {
			reason = session.CleanClose
		}
		defer l.finish(reason)
		if r := recover(); r != nil {
			if !l.closing.Load() && !l.sess.FatalAttempted() {
				l.c.in.pushPanic(r)
			}
		} else {
			// An end request may precede the watcher event, including when an ordinary
			// blocked Send returned errClosing before WatchEnd published its diagnostic.
			l.fatal(nil)
		}
	}()
	for {
		wake, err := l.sess.DrainNotifications()
		if err != nil {
			l.fatal(err)
			return
		}
		select {
		case <-l.ctx.Done():
			return
		case terminal := <-l.ended:
			l.fatal(terminal)
			return
		case <-wake:
		case m, open := <-l.outbox:
			if !open || l.closing.Load() {
				return
			}
			err := func() error {
				c := l.c
				c.cancelStateMu.Lock()
				ctx, done := l.slot.Begin(l.ctx)
				c.cancelActiveGeneration = c.cancelGeneration
				c.cancelTarget = l
				if c.cancelCycle && c.cancelRequested {
					l.slot.Cancel(session.UserCancelCause)
				}
				c.cancelStateMu.Unlock()
				defer func() {
					c.cancelStateMu.Lock()
					c.cancelTarget = nil
					c.cancelActiveGeneration = 0
					done()
					c.cancelStateMu.Unlock()
				}()
				if l.closing.Load() {
					return context.Canceled
				}
				return l.sess.Dispatch(ctx, m)
			}()
			if err != nil {
				l.fatal(err)
				return
			}
		}
	}
}

func (l *link) fatal(err error) {
	if l.closing.Load() || l.ctx.Err() != nil || l.sess.FatalAttempted() {
		return
	}
	select {
	case <-l.es.EndRequested():
		d := *pgsession.Diagnostic(l.es.Check(context.Background()))
		d.Severity, d.SeverityUnlocalized = "FATAL", "FATAL"
		err = &d
	default:
	}
	if err != nil && pgsession.Diagnostic(err).Severity == "FATAL" {
		_ = l.sess.WriteSQLError(l.ctx, "", err)
	}
}
func (in *inbox) pushPanic(r any) {
	body := pgsession.DiagnosticBody(sqlstate.Error{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: "XX000", Message: fmt.Sprintf("libspq: internal error: %v", r)}, "FATAL")
	in.pushNow(message{tag: 'E', body: body})
}

// No lock is held across cancellation or joins. Native reason is selected before
// physical cancellation; a prior engine end reason always retains precedence.
func (l *link) finish(reason session.EndReason) {
	l.c.cancelStateMu.Lock()
	l.c.cancelCycle, l.c.cancelRequested = false, false
	l.c.cancelStateMu.Unlock()
	l.c.in.setClosing(true)
	if l.es != nil {
		l.es.RequestEnd(reason)
	}
	if l.stop != nil {
		l.stop()
	}
	if l.watchDone != nil {
		<-l.watchDone
	}
	if l.es != nil {
		_ = l.es.WaitEnd(context.Background())
	}
	l.c.in.markDead()
}
func (c *Conn) stopSession() {
	l := c.link.Load()
	if l == nil {
		return
	}
	if !l.closing.Swap(true) && l.outbox != nil {
		close(l.outbox)
	}
	c.in.setClosing(true)
	l.slot.Cancel(context.Canceled)
	if l.workerStarted {
		<-l.workerDone
	} else {
		l.finish(session.CleanClose)
	}
	c.link.Store(nil)
	if c.cl != nil {
		c.cl.detach()
		c.cl = nil
	}
}
