package pgsession

import (
	"context"
	"errors"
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
		err = s.executeSimple(ctx, m)
	case 'P', 'B', 'D', 'E', 'C':
		s.state = protocolExtended
		err = s.extendedCommand(ctx, m)
	case 'S':
		s.state = protocolNormal
		e := s.syncCommand(ctx, m)
		s.refreshEncoding()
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
		defer s.transport.Release(m)
		err = s.functionCommand(ctx, &Input{Body: m.Body, Ctx: ctx})
	case 'd', 'c', 'f':
		s.transport.Release(m)
	default:
		s.transport.Release(m)
		return ErrUnknownMessage
	}
	return err
}

// syncCommand ends the protocol cycle and releases m.
func (s *Session) syncCommand(ctx context.Context, m Message) error {
	defer s.transport.Release(m)
	input := Input{Body: m.Body}
	err := input.End()
	op, _, admitErr := s.session.AcquireCommand(ctx)
	if admitErr != nil {
		return admitErr
	}
	defer op.Done()
	if err != nil {
		scope, startErr := s.engine.StartProtocolCommand(op, s.cycle)
		if startErr == nil {
			err = scope.Finish(err)
		} else {
			err = startErr
		}
	}
	return op.CommandError(errors.Join(err, s.engine.SyncProtocolCycle(op, s.cycle)))
}
