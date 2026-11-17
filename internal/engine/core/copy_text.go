package core

import (
	"context"
	"errors"
	"io"
	"stuntgres/internal/engine/copyfmt"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// Wire cancellation carries an immutable SQL diagnostic through the operation's
// context. Ordinary embedded Go cancellation retains its existing identity.
func (s *StatementScope) copyCommandError(err error) error {
	var primary *sqlstate.Error
	if errors.As(err, &primary) {
		return err
	}
	err = s.Op.CommandError(err)
	if errors.As(err, &primary) || !(s.protocolOrZero().command || s.protocolOrZero().simple) {
		return err
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		cancellation := context.Cause(s.Op.Context())
		if cancellation == nil {
			cancellation = context.Cause(s.Op.Ctx)
		}
		var cause *sqlstate.Error
		if errors.As(cancellation, &cause) && cause != nil && (cause.Code == "57014" || cause.Severity == "FATAL") {
			return cause
		}
	}
	return err
}

// copyOutput writes a COPY TO through the reservation-releasing writer and
// re-checks the statement after the last row.
func (s *StatementScope) copyOutput(rows exec.RowResult, o copyfmt.Options, w io.Writer) (int64, error) {
	protocol := s.protocolOrZero()
	// One detached COPY output owns the current effective pull context.
	execution := s.ActivateRuntime(s.executionContext())
	source := copyOutputRows{RowResult: rows, notice: func(d sqlstate.Error) { s.Op.EmitNotice(session.LevelWarning, d) }}
	if e := s.Engine(); e.Sepgsql != nil {
		e.Mu.Lock()
		auth, captureErr := e.AuthorizationLocked(s.Op)
		e.Mu.Unlock()
		if captureErr != nil {
			return 0, captureErr
		}
		evaluation := &exec.Context{EvalStatement: exec.EvalStatement{Context: execution, Host: HostOf(s), Catalog: auth.Catalog}}
		source.typeIO, source.conversion = evaluation, evaluation
	}
	count, err := copyfmt.WriteRows(
		execution,
		copyWriter{s, w},
		copyTransportRows{source, s.Op.EffectiveSettings()},
		rows.Schema(),
		o,
		protocol.command || protocol.simple,
		s.progress.copying.completeRow,
	)
	if err != nil {
		return 0, err
	}
	return count, s.Active()
}

// This send-only wrapper is never installed on the retained RowResult.
type copyOutputRows struct {
	exec.RowResult
	notice     func(sqlstate.Error)
	typeIO     sqltype.TypeIOBoundary
	conversion sqltype.EncodingConversionBoundary
}

func (r copyOutputRows) OutputEnvironment() sqltype.OutputEnvironment {
	output := r.RowResult.OutputEnvironment()
	output.XMLNotice = r.notice
	output.TypeIO = r.typeIO
	output.Conversion = r.conversion
	return output
}
