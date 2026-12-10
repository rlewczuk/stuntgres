package pgsession

import (
	"context"
	"fmt"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/session"
)

func (s *Session) extendedCommand(ctx context.Context, message Message) (transportErr error) {
	released := false
	release := func() {
		if !released {
			s.transport.Release(message)
			released = true
		}
	}
	defer release()
	op, _, err := s.session.AcquireCommand(ctx)
	if err != nil {
		s.state = protocolRecovery
		return s.WriteSQLError(ctx, "", err)
	}
	defer op.Done()
	s.refreshEncoding()
	input := Input{Body: message.Body, Encoding: s.codec.policy(), Ctx: ctx}
	scope, err := s.engine.StartProtocolCommand(op, s.cycle)
	if err != nil {
		s.state = protocolRecovery
		return s.WriteSQLError(ctx, "", op.CommandError(err))
	}
	var provenance session.ProtocolContext
	var stepName string // statement or portal name, for query.log
	var stepTarget byte // Describe/Close subtype, for query.log
	var response func() error
	var stream *protocolCopy
	switch message.Tag {
	case 'P':
		var name, source string
		name, err = input.String()
		if err == nil {
			source, err = input.sqlString(s.observer)
		}
		provenance.Source, stepName = source, name
		var count uint16
		if err == nil {
			count, err = input.Uint16()
		}
		var hints []uint32
		if err == nil {
			// Count never controls a capacity until all its bytes are present.
			if int(count) > len(input.Body)/4 {
				err = ProtocolError("insufficient data left in message")
			} else {
				hints = make([]uint32, int(count))
				for i := range hints {
					v, _ := input.Int32()
					hints[i] = uint32(v)
				}
				err = input.End()
			}
		}
		if err == nil {
			_, err = scope.ParseProtocol(name, source, hints)
		}
		response = func() error { return s.transport.Send('1', nil) }
	case 'B':
		var portal, statement string
		portal, err = input.String()
		if err == nil {
			statement, err = input.String()
		}
		if err == nil {
			provenance, err = scope.BindProtocolPortal(portal, statement, &input)
		}
		stepName = portal
		response = func() error { return s.transport.Send('2', nil) }
	case 'D', 'C':
		var subtype byte
		var name string
		subtype, err = input.Byte()
		if err == nil {
			name, err = input.String()
		}
		stepName, stepTarget = name, subtype
		if err == nil {
			err = input.End()
		}
		if err == nil {
			switch subtype {
			case 'S':
				provenance = scope.ProtocolStatementContext(name)
				if message.Tag == 'C' {
					err = scope.CloseProtocolStatement(name)
				} else {
					var statement core.ProtocolStatement
					statement, err = scope.DescribeProtocolStatement(name)
					var description []byte
					if err == nil && statement.HasRows {
						description, err = s.descriptionBody(statement.Description.Results, nil)
					}
					if err == nil {
						response = func() error {
							body := appendInt16(nil, int16(len(statement.ParameterOIDs)))
							for _, oid := range statement.ParameterOIDs {
								body = appendInt32(body, oid)
							}
							if e := s.transport.Send('t', body); e != nil {
								return e
							}
							if !statement.HasRows {
								return s.transport.Send('n', nil)
							}
							return s.transport.Send('T', description)
						}
					}
				}
			case 'P':
				provenance = scope.ProtocolPortalContext(name)
				if message.Tag == 'C' {
					err = scope.CloseProtocolPortal(name)
				} else {
					var portal core.ProtocolPortalDescription
					portal, err = scope.DescribeProtocolPortal(name)
					var description []byte
					if err == nil && portal.HasRows {
						description, err = s.descriptionBody(portal.Columns, portal.Formats)
					}
					if err == nil {
						response = func() error {
							if !portal.HasRows {
								return s.transport.Send('n', nil)
							}
							return s.transport.Send('T', description)
						}
					}
				}
			default:
				command := "DESCRIBE"
				if message.Tag == 'C' {
					command = "CLOSE"
				}
				err = ProtocolError(fmt.Sprintf("invalid %s message subtype %d", command, subtype))
			}
		}
		if message.Tag == 'C' {
			response = func() error { return s.transport.Send('3', nil) }
		}
	case 'E':
		var name string
		var limit int32
		name, err = input.String()
		if err == nil {
			limit, err = input.Int32()
		}
		stepName = name
		if err == nil {
			err = input.End()
		}
		if err == nil {
			provenance = scope.ProtocolPortalContext(name)
			release() // COPY must have both bounded reader buffers available.
			stream = &s.copyStream
			stream.ctx = op.Context()
			defer stream.closeCommand()
			var body []byte
			sink := func(fields []session.ProtocolField) error {
				if e := op.Context().Err(); e != nil {
					return e
				}
				if logical, socketErr := s.writeNotices(op); logical != nil {
					return logical
				} else if socketErr != nil {
					transportErr = socketErr
					return socketErr
				}
				logicalErr, socketErr := s.writeFields(fields, &body)
				if socketErr != nil {
					transportErr = socketErr
				}
				if logicalErr != nil {
					return logicalErr
				}
				return socketErr
			}
			var execution core.ProtocolExecution
			execution, err = scope.ExecuteProtocolPortal(name, uint32(max(limit, 0)), sink, stream, stream, s.copyHooks)
			response = func() error {
				if e := stream.complete(); e != nil {
					return e
				}
				if execution.Empty {
					return s.transport.Send('I', nil)
				}
				if execution.Suspended {
					return s.transport.Send('s', nil)
				}
				body, err := s.codec.appendText(ctx, nil, execution.CommandTag)
				if err != nil {
					return err
				}
				return s.transport.Send('C', body)
			}
		}
	}
	if s.observer != nil {
		s.observer.Step(message.Tag, stepTarget, stepName, provenance)
	}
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
	if stream != nil && stream.transportErr != nil {
		return stream.transportErr
	}
	if transportErr != nil {
		return transportErr
	}
	if s.ctx.Err() != nil {
		return nil
	}
	for _, notice := range op.DetachNotices() {
		if e := s.notice(notice); e != nil {
			return e
		}
	}
	if err != nil {
		s.state = protocolRecovery
		if e := s.writeContextError(ctx, provenance, err); e != nil {
			return e
		}
		return s.transport.Flush()
	}
	s.state = protocolExtended
	if response != nil {
		return response()
	}
	return nil
}
