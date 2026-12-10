package pgsession

import (
	"context"
	"errors"

	"stuntgres/internal/engine/session"
)

var ErrUnknownMessage = errors.New("pgsession: unknown frontend message type")

func (s *Session) Dispatch(ctx context.Context, m Message) (err error) {
	if s.state == protocolRecovery && m.Tag != 'S' {
		s.transport.Release(m)
		return nil
	}
	s.refreshEncoding()
	switch m.Tag {
	case 'Q':
		input := Input{Body: m.Body, Encoding: s.codec.policy(), Ctx: ctx}
		source, e := input.sqlString(s.observer)
		if e == nil {
			e = input.End()
		}
		if s.observer != nil {
			s.observer.Step(m.Tag, 0, "", session.ProtocolContext{Source: source})
		}
		s.transport.Release(m)
		if e != nil {
			e = s.rejectCommand(e)
			err = s.WriteSQLError(ctx, source, e)
			if err == nil {
				err = s.readyBoundary()
			}
		} else {
			err = s.executeSimple(ctx, source)
		}
	case 'P', 'B', 'D', 'E', 'C':
		s.state = protocolExtended
		err = s.extendedCommand(ctx, m)
	case 'S':
		s.state = protocolNormal
		input := Input{Body: m.Body}
		e := input.End()
		op, _, admitErr := s.session.AcquireCommand(ctx)
		if admitErr != nil {
			e = admitErr
		} else {
			if e != nil {
				scope, se := s.engine.StartProtocolCommand(op, s.cycle)
				if se == nil {
					e = scope.Finish(e)
				} else {
					e = se
				}
			}
			syncErr := s.engine.SyncProtocolCycle(op, s.cycle)
			e = op.CommandError(errors.Join(e, syncErr))
			op.Done()
		}
		s.transport.Release(m)
		if e != nil {
			err = s.WriteSQLError(ctx, "", e)
		}
		if err == nil {
			err = s.readyBoundary()
		}
	case 'H':
		input := Input{Body: m.Body}
		e := input.End()
		s.transport.Release(m)
		if e != nil {
			e = s.rejectProtocolCommand(ctx, e)
			err = s.WriteSQLError(ctx, "", e)
			s.state = protocolRecovery
		}
		if err == nil {
			err = s.transport.Flush()
		}
	case 'F':
		err = s.functionCommand(ctx, &Input{Body: m.Body, Encoding: s.codec.policy(), Ctx: ctx})
		s.transport.Release(m)
	case 'd', 'c', 'f':
		s.transport.Release(m)
	default:
		s.transport.Release(m)
		return ErrUnknownMessage
	}
	return err
}
