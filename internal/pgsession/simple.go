package pgsession

import (
	"context"
	"errors"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

// Simple batches retain the existing engine message clock/transaction owner.
// Only detached output or canonical unlocked callbacks may touch the socket.
func (s *Session) executeSimple(ctx context.Context, message Message) (transportErr error) {
	op, options, err := s.session.AcquireCommand(ctx)
	if err != nil {
		s.transport.Release(message)
		if e := s.WriteSQLError(ctx, "", err); e != nil {
			return e
		}
		return s.readyBoundary()
	}
	defer op.Done()
	s.refreshEncoding()
	input := Input{Body: message.Body, Encoding: s.codec.policy(), Ctx: ctx}
	source, decodeErr := input.sqlString(s.observer)
	if decodeErr == nil {
		decodeErr = input.End()
	}
	if s.observer != nil {
		s.observer.Step(message.Tag, 0, "", session.ProtocolContext{Source: source})
	}
	s.transport.Release(message)
	if decodeErr == nil {
		op.OriginalSQL, op.SQLAvailable = source, true
	}
	scope, err := s.engine.StartStatement(op)
	if err == nil && decodeErr != nil {
		err = scope.Finish(decodeErr)
	}
	if err != nil {
		if e := s.WriteSQLError(ctx, source, op.CommandError(err)); e != nil {
			return e
		}
		return s.readyBoundary()
	}
	batch, finished := false, false
	defer func() {
		if !finished {
			if batch {
				_ = scope.FinishMessage(errors.New("frontend output interrupted"))
			} else {
				_ = scope.Finish(errors.New("frontend output interrupted"))
			}
		}
	}()
	err = scope.InvalidateUnnamedProtocolStatement()
	var statements []parser.Statement
	var spans []parser.StatementSpan
	if err == nil {
		statements, spans, err = parser.ParseWithSpans(source, options)
	}
	if err == nil {
		scope.ProtocolSimpleQuery(len(statements))
	}
	if err == nil && len(statements) > 1 {
		err = scope.RetainMessage()
		batch = err == nil
	}
	var buffer []byte
	stream := &s.copyStream
	stream.ctx = op.Context()
	defer stream.closeCommand()
	progress, _ := s.observer.(interface{ SimpleStatement(int) })
	for i, statement := range statements {
		if err != nil {
			break
		}
		if i != 0 {
			var next *core.StatementScope
			next, err = scope.NextStatement()
			if err != nil {
				break
			}
			scope = next
		}
		if batch {
			scope.SetBatchStatementSpan(spans[i])
		}
		if progress != nil {
			progress.SimpleStatement(i)
		}
		var result core.Result
		describe := func(columns []catalog.Column) error {
			if e := op.Context().Err(); e != nil {
				return e
			}
			if logical, socketErr := s.writeNotices(op); logical != nil {
				return logical
			} else if socketErr != nil {
				transportErr = socketErr
				return socketErr
			}
			e := s.writeDescription(columns, nil)
			if e != nil {
				var logical *sqlstate.Error
				if !errors.As(e, &logical) {
					transportErr = e
				}
			}
			return e
		}
		row := func(fields []session.ProtocolField) error {
			if e := op.Context().Err(); e != nil {
				return e
			}
			if logical, socketErr := s.writeNotices(op); logical != nil {
				return logical
			} else if socketErr != nil {
				transportErr = socketErr
				return socketErr
			}
			logicalErr, socketErr := s.writeFields(fields, &buffer)
			if socketErr != nil {
				transportErr = socketErr
			}
			if logicalErr != nil {
				return logicalErr
			}
			return socketErr
		}
		result, err = scope.ExecuteProtocolSimple(statement, describe, row, stream, stream, s.copyHooks)
		stream.release()
		if logical, socketErr := s.writeActiveNotices(scope); socketErr != nil {
			transportErr = socketErr
			if err == nil {
				err = socketErr
			}
		} else if err == nil {
			err = logical
		}
		s.refreshEncoding()
		err = op.CommandError(scope.Finish(err))
		if !batch {
			finished = true
		}
		if stream.transportErr != nil {
			return stream.transportErr
		}
		if transportErr != nil {
			return transportErr
		}
		if s.ctx.Err() != nil {
			return nil
		}
		notices := op.DetachNotices()
		outputFailed := false
		output := func() error {
			for _, notice := range notices {
				if e := s.notice(notice); e != nil {
					return e
				}
			}
			if err != nil {
				return nil
			}
			if e := op.Context().Err(); e != nil {
				err = e
				outputFailed = true
				return nil
			}
			if e := stream.complete(); e != nil {
				return e
			}
			body, encodeErr := s.codec.appendText(ctx, buffer[:0], result.CommandTag)
			if encodeErr != nil {
				return encodeErr
			}
			return s.transport.Send('C', body)
		}
		if batch {
			var callbackErr error
			hookErr := scope.ProtocolOutput(func() error { callbackErr = output(); return callbackErr })
			if callbackErr != nil {
				return callbackErr
			}
			if hookErr != nil {
				err = errors.Join(err, hookErr)
			}
		} else {
			if e := output(); e != nil {
				return e
			}
			if outputFailed {
				err = s.rejectCommand(err)
			}
		}
		if err != nil {
			break
		}
	}
	if batch {
		err = scope.FinishMessage(err)
		finished = true
	} else if !finished {
		err = scope.Finish(err)
		finished = true
	}
	err = op.CommandError(err)
	s.state = protocolNormal
	for _, notice := range op.DetachNotices() {
		if e := s.notice(notice); e != nil {
			return e
		}
	}
	if s.ctx.Err() != nil {
		return nil
	}
	if err != nil {
		if e := s.WriteSQLError(ctx, source, err); e != nil {
			return e
		}
	} else if len(statements) == 0 {
		if e := s.transport.Send('I', nil); e != nil {
			return e
		}
	}
	return s.readyBoundary()
}
