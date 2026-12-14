package sqltype

import (
	"context"
	"fmt"
	"math"
	"slices"
)

// Halfvec creates the allocated scalar identity owned by the registered provider.
func Halfvec(id ID, name, declaration string) (*Descriptor, error) {
	if id == 0 || id == Unknown || name == "" || declaration == "" {
		return nil, fmt.Errorf("invalid halfvec descriptor")
	}
	return &Descriptor{id: id, name: name, sql: declaration, database: "HALFVEC", installed: installedHalfvec}, nil
}

func (d *Descriptor) IsHalfvec() bool { return d != nil && d.installed == installedHalfvec }

// HalfvecDatum is one immutable dense half-precision vector. Elements retain the
// released IEEE binary16 bit patterns so output does not depend on host floats.
type HalfvecDatum struct {
	Elements []uint16 `json:"elements"`
}

func (s HalfvecDatum) valid() bool {
	if len(s.Elements) < 1 || len(s.Elements) > VectorMaxDim {
		return false
	}
	for _, element := range s.Elements {
		if halfIsNaN(element) || halfIsInf(element) {
			return false
		}
	}
	return true
}

// HalfvecValue copies an externally owned half-precision buffer.
func HalfvecValue(d *Descriptor, elements []uint16) (Value, error) {
	datum := HalfvecDatum{Elements: elements}
	if !d.IsHalfvec() || !datum.valid() {
		return Value{}, fmt.Errorf("invalid halfvec payload")
	}
	datum.Elements = slices.Clone(elements)
	return Value{typ: d, installed: installedPayloads{halfvec: &datum}}, nil
}

func (v Value) HalfvecDatum() (HalfvecDatum, error) {
	if v.typ == nil || !v.typ.BaseType().IsHalfvec() || v.null || !v.validHalfvec() {
		return HalfvecDatum{}, fmt.Errorf("invalid halfvec payload")
	}
	return *v.installed.halfvec, nil
}

func (v Value) validHalfvec() bool {
	return v.installed.halfvec != nil && v.installed.halfvec.valid()
}

func halfvecValue(d *Descriptor, elements []uint16) Value {
	return Value{typ: d, installed: installedPayloads{halfvec: &HalfvecDatum{Elements: elements}}}
}

// roundHalfvec rounds a parsed binary32 element and reports the released
// out-of-range condition: a finite value whose half rounds to infinity.
func roundHalfvec(element float32) (uint16, bool) {
	half := float32ToHalf(element)
	if halfIsInf(half) && !math.IsInf(float64(element), 0) && !math.IsNaN(float64(element)) {
		return half, true
	}
	return half, false
}

func (d *Descriptor) halfvecInput(ctx context.Context, text string, typmod int32) (Value, error) {
	elements, err := parseDenseVector(ctx, d, text, typmod, "halfvec", halfvecElement)
	if err != nil {
		return Value{}, err
	}
	return halfvecValue(d, elements), nil
}

func halfvecElement(scanned scannedFloat, token string) (uint16, error) {
	half, overflow := roundHalfvec(scanned.value)
	if scanned.overflow || overflow {
		return 0, vectorDataError("22003", `"`+token+`" is out of range for type halfvec`)
	}
	if halfIsNaN(half) {
		return 0, vectorDataError("22000", "NaN not allowed in halfvec")
	}
	if halfIsInf(half) {
		return 0, vectorDataError("22000", "infinite value not allowed in halfvec")
	}
	return half, nil
}

func (d *Descriptor) halfvecOutput(ctx context.Context, v Value) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if v.typ != d || v.null || !v.validHalfvec() {
		return "", fmt.Errorf("invalid halfvec payload")
	}
	return denseVectorOutput(v.installed.halfvec.Elements, func(dst []byte, half uint16) []byte {
		return appendShortestFloat(dst, halfToFloat32(half))
	}), nil
}

// RemapHalfvec is used only after the catalog importer admits the source and
// destination provider identities.
func (v Value) RemapHalfvec(target *Descriptor) (Value, error) {
	if v.typ == nil || !v.typ.IsHalfvec() || !target.IsHalfvec() || !v.null && !v.validHalfvec() {
		return Value{}, fmt.Errorf("incompatible imported halfvec")
	}
	v.typ = target
	return v, nil
}
