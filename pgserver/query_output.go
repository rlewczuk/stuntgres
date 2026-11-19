package pgserver

import (
	"context"
	"errors"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/pgsession"
	"stuntgres/internal/sqlstate"
	"time"
)

func (c *client) writeSQLError(ctx context.Context, source string, err error) error {
	return c.writeContextError(ctx, session.ProtocolContext{Source: source}, err)
}

// publishedReadError is only called by the serial owner. A live reader is never
// joined here: readDone is the publication barrier for its writable primary.
func (c *client) publishedReadError(err error) error {
	select {
	case <-c.readDone:
	default:
		return err
	}
	if c.readFailure == nil {
		return err
	}
	if primary := pgsession.Diagnostic(err); primary != nil && primary.Severity == "FATAL" && primary.Code != "08P01" {
		return err
	}
	// A genuine native end may already own the terminal diagnostic. Consult
	// its existing authority only after end was requested, not a fresh timer
	// observation on a still-live session.
	if c.session != nil {
		select {
		case <-c.session.EndRequested():
			native := c.session.Check(context.Background())
			if primary := pgsession.Diagnostic(native); primary != nil && primary.Severity == "FATAL" {
				return native
			}
		default:
		}
	}
	return c.readFailure
}

func (c *client) writeContextError(ctx context.Context, source session.ProtocolContext, err error) error {
	// An execution owner may already have enriched the typed diagnostic (COPY
	// line context, for example). Never replace that primary error with a
	// context cause just because cleanup also returned context.Canceled.
	var primary *sqlstate.Error
	if !errors.As(err, &primary) && errors.Is(err, context.Canceled) {
		if cause := context.Cause(ctx); cause == session.UserCancelCause {
			err = cause
		} else if cause != nil && pgsession.Diagnostic(cause).Severity == "FATAL" {
			err = cause
		}
	}
	err = c.publishedReadError(err)
	fatal := pgsession.Diagnostic(err)
	if fatal.Severity == "FATAL" {
		if c.session != nil {
			c.session.ReserveDisconnectCause(session.DisconnectFatal)
		}
		if c.fatalAttempted {
			return fatal
		}
		c.fatalAttempted = true
		if c.socket != nil {
			c.interruptTerminalWrite()
			if e := c.socket.SetWriteDeadline(time.Now().Add(time.Second)); e != nil {
				return e
			}
		}
	}
	if logErr := c.server.logs.sqlError(ctx, source.Source, err, logParameters(source.Parameters), "connection_id", c.id, "database", c.database, "user", c.user); logErr != nil {
		c.server.fail(logErr)
		return logErr
	}
	if err := c.wire.errorResponse(err, false); err != nil {
		return err
	}
	if fatal.Severity == "FATAL" {
		if e := c.wire.flush(); e != nil {
			return e
		}
		c.fatalSent = true
		return fatal
	}
	return nil
}
