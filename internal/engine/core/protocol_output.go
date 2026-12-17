package core

import (
	"context"

	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// protocolRowEncoding carries the caller-owned output encoding inputs. The
// codec is initialized and cached by the caller; it stays nil without sepgsql.
type protocolRowEncoding struct {
	context context.Context
	formats []int16
	codec   *exec.Context
}

// encodeProtocolRow applies the shared wire output environment, row encoding
// and codec validation sequence. It takes no lock and assigns enc.codec only
// when sepgsql is installed.
func (s *StatementScope) encodeProtocolRow(
	values []sqltype.Value,
	output sqltype.OutputEnvironment,
	fields []session.ProtocolField,
	scratch []byte,
	enc protocolRowEncoding,
) ([]session.ProtocolField, []byte, error) {
	output.Transport = s.Op.EffectiveSettings().ClientEncoding()
	output.XMLNotice = func(d sqlstate.Error) { s.Op.EmitNotice(session.LevelWarning, d) }
	if s.Engine().Sepgsql != nil && enc.codec != nil {
		output.TypeIO = enc.codec
		output.Conversion = enc.codec
	}
	fields, scratch, err := session.EncodeProtocolRow(enc.context, values, enc.formats, output, fields, scratch)
	if err != nil {
		return fields, scratch, err
	}
	if err = s.validateCodecOutput(); err != nil {
		return fields, scratch, err
	}
	return fields, scratch, nil
}
