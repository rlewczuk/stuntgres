package sqltype

import (
	"context"
	"fmt"
)

// InlineReplayForm identifies only historical inline forms that ordinary input
// plus today's column policy cannot reconstruct. It grants no compressed or
// external-pointer authority to a replay annotation.
func InlineReplayForm(ctx context.Context, v Value, storage string) (string, error) {
	if v.typ == nil || v.null || v.typ.PostgreSQLTypeLength() != -1 {
		return "", nil
	}
	if v.DatumCompression() != "" {
		return "", fmt.Errorf("stuntgres: compressed datum cannot be reconstructed by inline replay")
	}
	n, err := flatDatumSize(ctx, v)
	if err != nil {
		return "", err
	}
	if storage == "" {
		storage = v.typ.AttributeFacts().Storage
	}
	short := v.representation.form == datumShort
	if short == (storage != "p" && n <= 130) {
		return "", nil
	}
	if short {
		return "short", nil
	}
	return "long", nil
}

// RestoreInlineDatum validates the annotation against destination-owned logical
// payload and layout. A total byte count, arbitrary compression method or TOAST
// identity is never accepted from the script.
func RestoreInlineDatum(ctx context.Context, v Value, form string) (Value, error) {
	if v.typ == nil || v.null || v.typ.PostgreSQLTypeLength() != -1 {
		return Value{}, nativeLayoutError()
	}
	n, err := flatDatumSize(ctx, v)
	if err != nil {
		return Value{}, err
	}
	switch form {
	case "short":
		if n < 4 || n > 130 {
			return Value{}, nativeLayoutError()
		}
		v.representation = datumRepresentation{size: int32(n - 3), form: datumShort, replay: true}
	case "long":
		v.representation = datumRepresentation{size: int32(n), form: datumLong, replay: true}
	default:
		return Value{}, nativeLayoutError()
	}
	return v, nil
}

// PublishInlineDatum finishes the destination-owned replay admission. It does
// no measurement or policy work and is safe in a final publication window.
// Future heap formations may short-pack a retained long datum normally.
func PublishInlineDatum(v Value) Value {
	v.representation.replay = false
	return v
}
