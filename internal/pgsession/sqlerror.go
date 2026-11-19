package pgsession

import (
	"context"
	"errors"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqlstate"
)

func (s *Session) WriteSQLError(ctx context.Context, source string, err error) error {
	return s.WriteContextError(ctx, session.ProtocolContext{Source: source}, err)
}

// WriteContextError is a temporary export, unexported in step 16.
func (s *Session) WriteContextError(ctx context.Context, source session.ProtocolContext, err error) error {
	// An execution owner may already have enriched the typed diagnostic (COPY
	// line context, for example). Never replace that primary error with a
	// context cause just because cleanup also returned context.Canceled.
	var primary *sqlstate.Error
	if !errors.As(err, &primary) && errors.Is(err, context.Canceled) {
		if cause := context.Cause(ctx); cause == session.UserCancelCause {
			err = cause
		} else if cause != nil && Diagnostic(cause).Severity == "FATAL" {
			err = cause
		}
	}
	if s.observer != nil {
		err = s.observer.SelectSQLError(err)
	}
	fatal := Diagnostic(err)
	if fatal.Severity == "FATAL" {
		if s.session != nil {
			s.session.ReserveDisconnectCause(session.DisconnectFatal)
		}
		if s.fatalAttempted {
			return fatal
		}
		s.fatalAttempted = true
		if e := s.transport.BeginFatal(); e != nil {
			return e
		}
	}
	if s.observer != nil {
		if e := s.observer.SQLError(ctx, source, err); e != nil {
			return e
		}
	}
	body, e := s.codec.ErrorBody(err, false)
	if e != nil {
		return e
	}
	if e := s.transport.Send('E', body); e != nil {
		return e
	}
	if fatal.Severity == "FATAL" {
		if e := s.transport.Flush(); e != nil {
			return e
		}
		s.fatalSent = true
		return fatal
	}
	return nil
}

func (s *Session) Fatal(err error) {
	if s.observer != nil {
		err = s.observer.SelectSQLError(err)
	}
	fatal := *Diagnostic(err)
	fatal.Severity, fatal.SeverityUnlocalized = "FATAL", "FATAL"
	_ = s.WriteSQLError(s.ctx, "", &fatal)
}

func (s *Session) FatalAttempted() bool { return s.fatalAttempted }
func (s *Session) FatalSent() bool      { return s.fatalSent }
