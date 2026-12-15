package sqltype

import (
	"context"
	"math"
	"slices"
)

// SamePayload compares stored datum representation, not SQL equality or descriptor
// ownership. Replacement uses it to distinguish a retag from a changed CHECK input.
// Immutable array/composite containers may have been reowned without changing any
// cell. No datum is rendered, coerced, copied, or evaluated by this comparison.
func (v Value) SamePayload(ctx context.Context, other Value) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if v.null || other.null {
		return v.null == other.null, nil
	}
	if v.ddlCommandPayload() != nil || other.ddlCommandPayload() != nil {
		return v.typ != nil && other.typ != nil && v.typ.ID() == PgDDLCommand && other.typ.ID() == PgDDLCommand &&
			v.ValidResult(v.typ.Usage()) && other.ValidResult(other.typ.Usage()) &&
			v.ddlCommandPayload() != nil && other.ddlCommandPayload() != nil &&
			v.ddlCommandPayload().command == other.ddlCommandPayload().command, nil
	}
	if v.xmlPayload() != nil || other.xmlPayload() != nil || v.typ != nil && v.typ.BaseType().id == XML || other.typ != nil && other.typ.BaseType().id == XML {
		if !v.validXML() || !other.validXML() {
			return false, nil
		}
		if v.xmlPayload() != other.xmlPayload() {
			a, b := v.xmlPayload().result, other.xmlPayload().result
			if a.RequestedMode() != b.RequestedMode() || a.EffectiveMode() != b.EffectiveMode() || len(a.Original()) != len(b.Original()) {
				return false, nil
			}
			// Declaration metadata is derived from the accepted spelling and mode.
			// Compare that spelling without copying or an unbounded whole-string scan.
			left, right := a.Original(), b.Original()
			for start := 0; start < len(left); start += 4096 {
				if err := ctx.Err(); err != nil {
					return false, err
				}
				end := min(start+4096, len(left))
				if left[start:end] != right[start:end] {
					return false, nil
				}
			}
		}
		v.payload, other.payload = nil, nil
	}
	if v.statisticArrayPayload() != nil || other.statisticArrayPayload() != nil {
		if !v.validStatisticResult() || !other.validStatisticResult() || v.statisticArrayPayload() == nil || other.statisticArrayPayload() == nil {
			return false, nil
		}
		a, b := v.statisticArrayPayload(), other.statisticArrayPayload()
		if a.element.Type.ID() != b.element.Type.ID() || a.element.Typmod != b.element.Typmod || a.element.Collation != b.element.Collation {
			return false, nil
		}
		v.payload, other.payload = a.array, b.array
	}
	if v.typ != nil && other.typ != nil && (v.typ.BaseType().IsSeg() || other.typ.BaseType().IsSeg()) {
		if !v.typ.BaseType().IsSeg() ||
			!other.typ.BaseType().IsSeg() ||
			!v.segPayload().valid() ||
			!other.segPayload().valid() ||
			v.segPayload() != other.segPayload() {
			return false, nil
		}
	}
	if v.typ != nil && other.typ != nil && v.typ.BaseType().id == Regclass && other.typ.BaseType().id == Regclass && v.integer == 1 && other.integer == 1 {
		// Canonical decimal text is optional for inline numeric identities.
		v.text, other.text = "", ""
	}
	if v.typ != nil && other.typ != nil && v.typ.BaseType().id == Float4 && other.typ.BaseType().id == Float4 {
		if v.float4Bits() != other.float4Bits() {
			return false, nil
		}
		// A raw word and an ordinary computed value with that word are the
		// same payload, regardless of sidecar provenance or widened NaN bits.
		v.floating, other.floating = 0, 0
		v.float4Raw, other.float4Raw = 0, 0
		v.float4RawValid, other.float4RawValid = false, false
	}
	if v.hstorePayload() != nil || other.hstorePayload() != nil {
		if !v.validHstore() || !other.validHstore() || len(v.hstorePayload().pairs) != len(other.hstorePayload().pairs) {
			return false, nil
		}
		for i, pair := range v.hstorePayload().pairs {
			if i&255 == 0 {
				if err := ctx.Err(); err != nil {
					return false, err
				}
			}
			if pair != other.hstorePayload().pairs[i] {
				return false, nil
			}
		}
		v.payload, other.payload = nil, nil
	}
	if v.lqueryPayload() != nil || other.lqueryPayload() != nil {
		if !v.validLquery() || !other.validLquery() || v.lqueryPayload().text != other.lqueryPayload().text {
			return false, nil
		}
		v.payload, other.payload = nil, nil
	}
	if v.ltxtqueryPayload() != nil || other.ltxtqueryPayload() != nil {
		if !v.validLtxtquery() || !other.validLtxtquery() || v.ltxtqueryPayload().text != other.ltxtqueryPayload().text {
			return false, nil
		}
		v.payload, other.payload = nil, nil
	}
	if v.ltreePayload() != nil || other.ltreePayload() != nil {
		if !v.validLtree() || !other.validLtree() || v.ltreePayload().text != other.ltreePayload().text {
			return false, nil
		}
		v.payload, other.payload = nil, nil
	}
	if v.statisticsPayload() != nil || other.statisticsPayload() != nil {
		if !v.validStatistics() || !other.validStatistics() || !sameStatistics(v.statisticsPayload(), other.statisticsPayload()) {
			return false, nil
		}
		v.payload, other.payload = nil, nil
	}
	v.typ, other.typ = nil, nil
	v.representation, other.representation = datumRepresentation{}, datumRepresentation{}
	if math.Float64bits(v.floating) != math.Float64bits(other.floating) {
		return false, nil
	}
	v.floating, other.floating = 0, 0
	if !v.sameGeometry(other) {
		return false, nil
	}
	switch v.payload.(type) {
	case circleDatum, *geometryPayload:
		v.payload = nil
	}
	switch other.payload.(type) {
	case circleDatum, *geometryPayload:
		other.payload = nil
	}
	if v.pathPayload() != nil || other.pathPayload() != nil {
		if !samePath(v, other) {
			return false, nil
		}
		v.payload, other.payload = nil, nil
	}
	if v.ftsVectorPayload() != nil || other.ftsVectorPayload() != nil || v.ftsQueryPayload() != nil || other.ftsQueryPayload() != nil {
		same, err := v.sameFTS(ctx, other)
		if err != nil || !same {
			return same, err
		}
		v.payload, other.payload = nil, nil
	}
	if v == other {
		return true, nil
	}
	leftArray, rightArray := v.arrayPayload(), other.arrayPayload()
	leftRecord, rightRecord := v.compositePayload(), other.compositePayload()
	if leftArray != nil || leftRecord != nil {
		v.payload = nil
	}
	if rightArray != nil || rightRecord != nil {
		other.payload = nil
	}
	if v != other {
		return false, nil
	}
	if leftArray != rightArray {
		if leftArray == nil ||
			rightArray == nil ||
			!slices.Equal(leftArray.dimensions, rightArray.dimensions) ||
			len(leftArray.elements) != len(rightArray.elements) {
			return false, nil
		}
		for i, value := range leftArray.elements {
			same, err := value.SamePayload(ctx, rightArray.elements[i])
			if err != nil || !same {
				return same, err
			}
		}
	}
	if leftRecord != rightRecord {
		if leftRecord == nil || rightRecord == nil || len(leftRecord.fields) != len(rightRecord.fields) {
			return false, nil
		}
		for i, value := range leftRecord.fields {
			same, err := value.SamePayload(ctx, rightRecord.fields[i])
			if err != nil || !same {
				return same, err
			}
		}
	}
	return true, ctx.Err()
}
