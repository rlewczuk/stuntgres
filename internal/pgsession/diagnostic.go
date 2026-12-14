// Package pgsession is the transport-neutral PostgreSQL protocol session over
// one engine session: it executes frontend messages and emits backend message
// bodies. It owns no socket, no framing and no authentication.
package pgsession

import (
	"context"
	"errors"

	"stuntgres/internal/sqlstate"
)

// Diagnostic keeps native diagnostics intact. Foreign SQLState errors have no
// trustworthy optional PostgreSQL fields, so only their code/message are used.
func Diagnostic(err error) *sqlstate.Error {
	if err == nil {
		return nil
	}
	var native *sqlstate.Error
	if errors.As(err, &native) {
		return native
	}
	code := "XX000"
	var state interface {
		error
		SQLState() string
	}
	message := err.Error()
	if errors.As(err, &state) {
		code = state.SQLState()
		message = state.Error()
	} else if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		code = "57014"
	}
	return &sqlstate.Error{Code: code, Message: message}
}

func fatalDiagnostic(d sqlstate.Error) sqlstate.Error {
	d.Severity, d.SeverityUnlocalized = "FATAL", "FATAL"
	return d
}
