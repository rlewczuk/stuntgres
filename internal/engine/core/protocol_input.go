package core

import (
	"context"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqltype"
)

// importProtocolParameters runs the shared session parameter import and lets
// the caller decorate an import error with its own diagnostic wording and
// context. The caller prepares env and supplies the receive kind.
func importProtocolParameters(
	ctx context.Context,
	output sqltype.OutputEnvironment,
	input session.ProtocolInput,
	formats []int16,
	formal analyze.ParameterInfo,
	frame []sqltype.Value,
	env sqltype.InputEnvironment,
	log *session.ProtocolContext,
	kind session.ProtocolReceiveKind,
	decorate func(error, session.ProtocolContext, analyze.ParameterInfo, session.ProtocolInput, sqltype.InputEnvironment) error,
) error {
	err := session.ImportProtocolParameters(
		ctx,
		output,
		input,
		formats,
		formal.Count,
		formal.Types,
		frame,
		env,
		log,
		kind,
	)
	if err == nil {
		return nil
	}
	return decorate(err, *log, formal, input, env)
}
