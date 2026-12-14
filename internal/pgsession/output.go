package pgsession

import (
	"errors"
	"math"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqlstate"
)

func (s *Session) descriptionBody(schema []catalog.Column, formats []int16) ([]byte, error) {
	s.refreshEncoding()
	if len(schema) > math.MaxInt16 {
		return nil, &sqlstate.Error{Code: "54000", Message: "too many result columns"}
	}
	body := appendInt16(nil, int16(len(schema)))
	for i, column := range schema {
		var err error
		body, err = s.codec.appendText(s.ctx, body, column.Name)
		if err != nil {
			return nil, err
		}
		body = appendInt32(body, column.OriginTable)
		body = appendInt16(body, column.OriginAttribute)
		usage := column.Usage.BaseUsage()
		body = appendInt32(body, uint32(usage.Type.ID()))
		body = appendInt16(body, usage.Type.PostgreSQLTypeLength())
		body = appendInt32(body, uint32(usage.Typmod))
		var format int16
		if len(formats) == 1 {
			format = formats[0]
		} else if len(formats) > 1 {
			format = formats[i]
		}
		body = appendInt16(body, format)
	}
	return body, nil
}

func (s *Session) writeDescription(schema []catalog.Column, formats []int16) error {
	body, err := s.descriptionBody(schema, formats)
	if err != nil {
		return err
	}
	return s.transport.Send('T', body)
}

// writeFields frames already encoded values from the engine's shared codecs.
// It never retains the borrowed fields after this synchronous write.
func (s *Session) writeFields(fields []session.ProtocolField, buffer *[]byte) (logicalErr, transportErr error) {
	if len(fields) > math.MaxInt16 {
		return &sqlstate.Error{Code: "54000", Message: "too many result columns"}, nil
	}
	body := appendInt16((*buffer)[:0], int16(len(fields)))
	defer func() { *buffer = body }()
	for _, field := range fields {
		if field.Null {
			body = appendInt32(body, math.MaxUint32)
			continue
		}
		if len(field.Bytes) > MaxMessageLength-8-len(body) {
			return &sqlstate.Error{Code: "54000", Message: "data row exceeds maximum allowed length"}, nil
		}
		body = appendInt32(body, uint32(len(field.Bytes)))
		body = append(body, field.Bytes...)
	}
	return nil, s.transport.Send('D', body)
}

// writeRow delivers one DataRow of borrowed fields after draining pending
// notices. Cancellation comes first; a logical notice or size error is returned
// immediately; a socket failure is latched in the caller's named transport error
// before it is returned so it keeps precedence over execution errors. The
// operation, reusable buffer and latch stay command-local; only writeFields may
// retain the encoded body, and only until its synchronous Send returns.
func (s *Session) writeRow(op *session.Operation, buffer *[]byte, transportErr *error, fields []session.ProtocolField) error {
	if err := op.Context().Err(); err != nil {
		return err
	}
	if logical, socketErr := s.writeNotices(op); logical != nil {
		return logical
	} else if socketErr != nil {
		*transportErr = socketErr
		return socketErr
	}
	logical, socketErr := s.writeFields(fields, buffer)
	if socketErr != nil {
		*transportErr = socketErr
	}
	if logical != nil {
		return logical
	}
	return socketErr
}

func (s *Session) writeNotices(op *session.Operation) (logical, transport error) {
	s.refreshEncoding()
	for _, notice := range op.DetachNotices() {
		if err := s.notice(notice); err != nil {
			var diagnostic *sqlstate.Error
			if errors.As(err, &diagnostic) {
				return err, nil
			}
			return nil, err
		}
	}
	return nil, nil
}

func (s *Session) writeActiveNotices(scope *core.StatementScope) (logical, transport error) {
	if len(scope.Op.Notices) == 0 {
		return nil, nil
	}
	err := scope.ProtocolNotices(func() error {
		logical, transport = s.writeNotices(scope.Op)
		if logical != nil {
			return logical
		}
		return transport
	})
	if transport != nil {
		return nil, transport
	}
	return err, nil
}

// flushActiveNotices drains pending notices for an active statement scope and
// applies the shared error precedence: a socket failure always latches into
// transportErr (even when priorErr is non-nil) and never clears an existing
// latch on non-socket outcomes; the returned statement error prefers priorErr,
// then socketErr, then logical notice error.
func (s *Session) flushActiveNotices(scope *core.StatementScope, priorErr error, transportErr *error) error {
	logical, socketErr := s.writeActiveNotices(scope)
	if socketErr != nil {
		*transportErr = socketErr
		if priorErr == nil {
			return socketErr
		}
		return priorErr
	}
	if priorErr == nil {
		return logical
	}
	return priorErr
}

func (s *Session) notice(d sqlstate.Error) error {
	body, err := s.codec.NoticeBody(d)
	if err != nil {
		return err
	}
	return s.transport.Send('N', body)
}
