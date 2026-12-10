package pgsession

import (
	"context"
	"math"

	"stuntgres/internal/engine/session"
)

func (s *Session) rejectCommand(err error) error {
	op, _, e := s.session.AcquireCommand(s.ctx)
	if e != nil {
		return e
	}
	defer op.Done()
	scope, e := s.engine.StartStatement(op)
	if e != nil {
		return op.CommandError(e)
	}
	return op.CommandError(scope.Finish(err))
}

func (s *Session) rejectProtocolCommand(ctx context.Context, err error) error {
	op, _, e := s.session.AcquireCommand(ctx)
	if e != nil {
		return e
	}
	defer op.Done()
	scope, e := s.engine.StartProtocolCommand(op, s.cycle)
	if e != nil {
		return op.CommandError(e)
	}
	return op.CommandError(scope.Finish(err))
}

func (s *Session) functionCommand(ctx context.Context, input *Input) error {
	op, _, err := s.session.AcquireCommand(ctx)
	if err != nil {
		if e := s.WriteSQLError(ctx, "", err); e != nil {
			return e
		}
		return s.readyBoundary()
	}
	defer op.Done()
	s.refreshEncoding()
	input.Encoding = s.codec.policy()
	scope, err := s.engine.StartStatement(op)
	var field session.ProtocolField
	var transportErr error
	if err == nil {
		field, err = scope.CallProtocolFunction(input)
		if logical, socketErr := s.writeActiveNotices(scope); socketErr != nil {
			transportErr = socketErr
			if err == nil {
				err = socketErr
			}
		} else if err == nil {
			err = logical
		}
		s.refreshEncoding()
		err = scope.Finish(err)
	}
	err = op.CommandError(err)
	if transportErr != nil {
		return transportErr
	}
	for _, notice := range op.DetachNotices() {
		if e := s.notice(notice); e != nil {
			return e
		}
	}
	if s.ctx.Err() != nil {
		return nil
	}
	if err != nil {
		if e := s.WriteSQLError(ctx, "", err); e != nil {
			return e
		}
	} else {
		body := appendInt32(nil, math.MaxUint32)
		if !field.Null {
			body = appendInt32(body[:0], uint32(len(field.Bytes)))
			body = append(body, field.Bytes...)
		}
		if e := s.transport.Send('V', body); e != nil {
			return e
		}
	}
	return s.readyBoundary()
}
