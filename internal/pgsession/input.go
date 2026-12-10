package pgsession

import (
	"bytes"
	"context"
	"encoding/binary"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// Input only consumes bounded intact frame storage. Semantic ordering
// belongs to the engine, particularly Bind and fastpath receive/conversion.
type Input struct {
	Body     []byte
	Encoding sqltype.ClientEncodingPolicy
	Ctx      context.Context
}

func ProtocolError(message string) error { return &sqlstate.Error{Code: "08P01", Message: message} }
func (p *Input) Uint16() (uint16, error) {
	b, err := p.Bytes(2)
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint16(b), nil
}
func (p *Input) Int32() (int32, error) {
	b, err := p.Bytes(4)
	if err != nil {
		return 0, err
	}
	return int32(binary.BigEndian.Uint32(b)), nil
}
func (p *Input) Bytes(n int) ([]byte, error) {
	if n < 0 || n > len(p.Body) {
		return nil, ProtocolError("insufficient data left in message")
	}
	b := p.Body[:n]
	p.Body = p.Body[n:]
	return b, nil
}
func (p *Input) Byte() (byte, error) {
	if len(p.Body) == 0 {
		return 0, ProtocolError("no data left in message")
	}
	b := p.Body[0]
	p.Body = p.Body[1:]
	return b, nil
}
func (p *Input) String() (string, error) {
	value, err := ConsumeString(&p.Body)
	if err == nil {
		ctx := p.Ctx
		if ctx == nil {
			ctx = context.Background()
		}
		value, err = p.Encoding.Decode(ctx, value)
	}
	return value, err
}

// sqlString reports the raw SQL field only when decoding consumed a complete
// C string and failed. The log observer borrows its bytes during the callback.
func (p *Input) sqlString(observer Observer) (string, error) {
	raw := p.Body
	value, err := p.String()
	if err != nil && len(p.Body) < len(raw) {
		if observer, ok := observer.(interface{ SQLInputDecodeFailed([]byte) }); ok {
			observer.SQLInputDecodeFailed(raw[:len(raw)-len(p.Body)-1])
		}
	}
	return value, err
}
func (p *Input) End() error {
	if len(p.Body) != 0 {
		return ProtocolError("invalid message format")
	}
	return nil
}

// ConsumeString consumes one complete C string only. Its caller validates the
// string's meaning and checks for unexpected trailing bytes in the payload.
func ConsumeString(body *[]byte) (string, error) {
	end := bytes.IndexByte(*body, 0)
	if end < 0 {
		return "", ProtocolError("invalid string in message")
	}
	value := string((*body)[:end])
	*body = (*body)[end+1:]
	return value, nil
}

// Ensure the receiver contract stays mechanical, without importing transport
// ownership into engine or introducing a second parameter conversion registry.
var _ session.ProtocolInput = (*Input)(nil)
