package pgserver

import (
	"errors"
	"log/slog"
	"net"

	"stuntgres/internal/engine/session"
	"stuntgres/internal/pgsession"
	"stuntgres/internal/sqlstate"
)

func (s *server) serve(listener net.Listener) {
	for {
		socket, err := listener.Accept()
		if err != nil {
			if !s.admissionIsClosed() {
				s.fail(err)
			}
			return
		}
		c, err := s.newClient(socket)
		if err != nil {
			_ = socket.Close()
			if !s.admissionIsClosed() {
				s.fail(err)
			}
			return
		}
		go c.run()
	}
}
func (c *client) run() {
	reason := session.InvalidConnection
	defer func() { c.emitQuery(); c.finish(reason) }()
	c.server.log(slog.LevelInfo, "connection opened", "connection_id", c.id)
	admitted, err := c.startup()
	if err != nil {
		if primary := c.fastShutdownDiagnostic(); primary != nil && c.ps != nil {
			reason = session.Terminated
			c.ps.Fatal(primary)
			return
		}
		var diagnostic *sqlstate.Error
		// In cluster mode only startup diagnostics have a protocol response.
		// A failed auth read/write must not trigger more output (notably EOF).
		if c.server.cluster == nil || errors.As(err, &diagnostic) {
			_ = c.wire.errorResponse(err, true)
			_ = c.wire.flush()
		}
		reason = session.InitFailure
		return
	}
	if !admitted {
		reason = session.CleanClose
		return
	}
	if primary := c.fastShutdownDiagnostic(); primary != nil {
		reason = session.Terminated
		c.ps.Fatal(primary)
		return
	}
	if c.server.logs.queries != nil {
		c.capture = &queryCapture{}
		if c.server.cluster != nil && c.reference != nil && c.reference.session != nil {
			c.capture.reference = &referenceCredentials{settings: c.reference.session.lexSettings}
		}
		c.wire.capture = c.capture
	}
	c.stopPeerWatch, err = watchPeerShutdown(c.socket, func() { c.cancel(); _ = c.socket.Close() }, func(e error) {
		c.server.log(slog.LevelError, "peer shutdown monitor failed", "connection_id", c.id, "error", e.Error())
	})
	if err != nil {
		if !errors.Is(err, errPeerWatchUnsupported) {
			c.ps.Fatal(err)
			return
		}
		c.server.log(slog.LevelWarn, "passive peer shutdown monitor unavailable", "error", err.Error())
	}
	c.messages, c.sessionEnded = c.startReader(), c.watchSessionEnd()
	reason = c.dispatch()
}

func (c *client) dispatch() (reason session.EndReason) {
	reason = session.InvalidConnection
	defer func() {
		// Active query/COPY output may return a transport error without
		// reaching the closed-message branch. Decide its published primary
		// before finish; a failed bufio frame remains failed, never retried.
		if !c.ps.FatalAttempted() {
			if primary := c.SelectSQLError(nil); primary != nil {
				reason = session.Terminated
				c.ps.Fatal(primary)
			}
		}
	}()
	for {
		wake, err := c.ps.DrainNotifications()
		if c.capture != nil && !c.capture.open {
			c.emitQuery() // idle notifications sent outside any cycle
		}
		if err != nil {
			if !c.ps.FatalAttempted() {
				_ = c.ps.WriteSQLError(c.ctx, "", err)
			}
			return
		}
		var m frontendMessage
		select {
		case terminal := <-c.sessionEnded:
			reason = session.Terminated
			if !c.ps.FatalAttempted() {
				_ = c.ps.WriteSQLError(c.ctx, "", terminal)
			}
			return
		case <-wake:
			if err = c.wire.flush(); err != nil {
				return
			}
			continue
		case current, open := <-c.messages:
			if !open {
				if c.readFailure != nil {
					c.ps.Fatal(c.readFailure)
				}
				return
			}
			m = current
		}
		if c.ctx.Err() != nil {
			c.releaseMessage(m)
			continue
		}
		if m.Tag == 'X' {
			c.session.ReserveDisconnectCause(session.DisconnectNormal)
			if c.reference != nil {
				c.reference.forward(m)
			}
			c.releaseMessage(m)
			reason = session.CleanClose
			return
		}
		if m.Tag != 'd' && m.Tag != 'c' && m.Tag != 'f' {
			if c.reference != nil {
				if c.capture != nil && !c.capture.open {
					c.emitQuery() // reference output received while idle
				}
				if c.capture != nil {
					c.capture.reference.observe(m, !c.capture.open)
				}
				c.reference.forward(m)
			}
			c.capture.begin(m.Tag)
		}
		if c.ps.Recovering() && m.Tag != 'S' {
			c.releaseMessage(m)
			continue
		}
		// Publish the command slot only after sending its reference message:
		// an earlier CancelRequest could reach an idle reference and miss it.
		ctx, done := c.beginCommand()
		if done == nil {
			c.releaseMessage(m)
			return
		}
		err = c.ps.Dispatch(ctx, m)
		c.clearCredentialLog()
		if errors.Is(err, pgsession.ErrUnknownMessage) {
			c.ps.Fatal(framingError("08P01", "invalid frontend message type"))
			done()
			return
		}
		done()
		if c.capture != nil && c.capture.ready {
			c.emitQuery()
		}
		if err != nil {
			if pgsession.Diagnostic(err).Severity == "FATAL" {
				c.session.ReserveDisconnectCause(session.DisconnectFatal)
				reason = session.Terminated
				if !c.ps.FatalAttempted() {
					_ = c.ps.WriteSQLError(c.ctx, "", err)
				}
			}
			return
		}
	}
}
func knownFrontendTag(tag byte) bool {
	switch tag {
	case 'Q', 'P', 'B', 'D', 'E', 'C', 'S', 'H', 'F', 'd', 'c', 'f':
		return true
	}
	return false
}
