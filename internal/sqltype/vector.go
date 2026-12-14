package sqltype

import (
	"context"
	"fmt"
	"math"
	"slices"

	"stuntgres/internal/sqlstate"
)

// VectorMaxDim is the released pgvector vector/halfvec dimension limit.
const VectorMaxDim = 16000

// Vector creates the allocated scalar identity owned by the registered provider.
func Vector(id ID, name, declaration string) (*Descriptor, error) {
	if id == 0 || id == Unknown || name == "" || declaration == "" {
		return nil, fmt.Errorf("invalid vector descriptor")
	}
	return &Descriptor{id: id, name: name, sql: declaration, database: "VECTOR", installed: installedVector}, nil
}

func (d *Descriptor) IsVector() bool { return d != nil && d.installed == installedVector }

// VectorDatum is one immutable dense single-precision vector.
type VectorDatum struct {
	Elements []float32 `json:"elements"`
}

func (s VectorDatum) valid() bool {
	if len(s.Elements) < 1 || len(s.Elements) > VectorMaxDim {
		return false
	}
	for _, element := range s.Elements {
		if math.IsNaN(float64(element)) || math.IsInf(float64(element), 0) {
			return false
		}
	}
	return true
}

// VectorValue copies an externally owned element buffer into an immutable value.
func VectorValue(d *Descriptor, elements []float32) (Value, error) {
	datum := VectorDatum{Elements: elements}
	if !d.IsVector() || !datum.valid() {
		return Value{}, fmt.Errorf("invalid vector payload")
	}
	datum.Elements = slices.Clone(elements)
	return Value{typ: d, installed: installedPayloads{vector: &datum}}, nil
}

func (v Value) VectorDatum() (VectorDatum, error) {
	if v.typ == nil || !v.typ.BaseType().IsVector() || v.null || !v.validVector() {
		return VectorDatum{}, fmt.Errorf("invalid vector payload")
	}
	return *v.installed.vector, nil
}

func (v Value) validVector() bool {
	return v.installed.vector != nil && v.installed.vector.valid()
}

func vectorValue(d *Descriptor, elements []float32) Value {
	return Value{typ: d, installed: installedPayloads{vector: &VectorDatum{Elements: elements}}}
}

// SupportsTypeModifiers reports whether d owns a SQL type-modifier provider for
// declarations such as vector(3). Other user-defined types keep the ordinary
// "type modifier is not allowed" diagnostic.
func (d *Descriptor) SupportsTypeModifiers() bool {
	if d == nil {
		return false
	}
	if d.IsArray() {
		return d.element.SupportsTypeModifiers()
	}
	switch d.installedKind() {
	case installedVector, installedHalfvec, installedSparsevec:
		return true
	}
	return false
}

func vectorKindName(k installedKind) string {
	switch k {
	case installedVector:
		return "vector"
	case installedHalfvec:
		return "halfvec"
	case installedSparsevec:
		return "sparsevec"
	}
	return ""
}

func vectorKindMaxDim(k installedKind) int32 {
	if k == installedSparsevec {
		return SparsevecMaxDim
	}
	return VectorMaxDim
}

// vectorModifiers implements the released pgvector typmod_in functions.
func (d *Descriptor) vectorModifiers(modifiers []int32) (Usage, *sqlstate.Error, error) {
	u := d.Usage()
	if len(modifiers) != 1 {
		return u, nil, sqlstate.New("22023", "invalid type modifier")
	}
	kind := d.installedKind()
	name := vectorKindName(kind)
	dimension := modifiers[0]
	if dimension < 1 {
		return u, nil, sqlstate.New("22023", "dimensions for type "+name+" must be at least 1")
	}
	if maximum := vectorKindMaxDim(kind); dimension > maximum {
		return u, nil, sqlstate.New("22023", fmt.Sprintf("dimensions for type %s cannot exceed %d", name, maximum))
	}
	u.Typmod = dimension
	return u, nil, nil
}

func isVectorSpace(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\r', '\v', '\f':
		return true
	}
	return false
}

func vectorInvalidSyntax(d *Descriptor, text, detail string) error {
	err := &sqlstate.Error{
		Severity:            "ERROR",
		SeverityUnlocalized: "ERROR",
		Code:                "22P02",
		Message:             `invalid input syntax for type ` + d.Name() + `: "` + text + `"`,
	}
	err.Detail = detail
	return err
}

func vectorDataError(code, message string) error {
	return &sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: code, Message: message}
}

// vectorCheckDim reports the released CheckDim diagnostics in kind order.
func vectorCheckDim(name string, dim, maximum int) error {
	if dim < 1 {
		return vectorDataError("22000", name+" must have at least 1 dimension")
	}
	if dim > maximum {
		return vectorDataError("54000", fmt.Sprintf("%s cannot have more than %d dimensions", name, maximum))
	}
	return nil
}

func vectorCheckExpectedDim(typmod int32, dim int) error {
	if typmod != -1 && int(typmod) != dim {
		return vectorDataError("22000", fmt.Sprintf("expected %d dimensions, not %d", typmod, dim))
	}
	return nil
}

func (d *Descriptor) vectorInput(ctx context.Context, text string, typmod int32) (Value, error) {
	elements, err := parseDenseVector(ctx, d, text, typmod, "vector", vectorElement)
	if err != nil {
		return Value{}, err
	}
	return vectorValue(d, elements), nil
}

func vectorElement(scanned scannedFloat, token string) (float32, error) {
	if scanned.overflow {
		return 0, vectorDataError("22003", `"`+token+`" is out of range for type vector`)
	}
	if math.IsNaN(float64(scanned.value)) {
		return 0, vectorDataError("22000", "NaN not allowed in vector")
	}
	if math.IsInf(float64(scanned.value), 0) {
		return 0, vectorDataError("22000", "infinite value not allowed in vector")
	}
	return scanned.value, nil
}

func (d *Descriptor) vectorOutput(ctx context.Context, v Value) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if v.typ != d || v.null || !v.validVector() {
		return "", fmt.Errorf("invalid vector payload")
	}
	return denseVectorOutput(v.installed.vector.Elements, appendShortestFloat), nil
}

// vectorCheckTypmod enforces the declared dimension at assignment. The same-type
// coercion identity plans use it; input functions check their own typmod earlier.
func vectorCheckTypmod(d *Descriptor, v Value, typmod int32) (Value, error) {
	base := v.typ.BaseType()
	dim := 0
	switch base.installedKind() {
	case installedVector:
		if v.installed.vector == nil {
			return Value{}, fmt.Errorf("invalid vector payload")
		}
		dim = len(v.installed.vector.Elements)
	case installedHalfvec:
		if v.installed.halfvec == nil {
			return Value{}, fmt.Errorf("invalid halfvec payload")
		}
		dim = len(v.installed.halfvec.Elements)
	case installedSparsevec:
		if v.installed.sparsevec == nil {
			return Value{}, fmt.Errorf("invalid sparsevec payload")
		}
		dim = int(v.installed.sparsevec.Dim)
	}
	if typmod < 0 {
		return v, nil
	}
	if err := vectorCheckExpectedDim(typmod, dim); err != nil {
		return Value{}, err
	}
	return v, nil
}

// RemapVector is used only after the catalog importer admits the source and
// destination provider identities.
func (v Value) RemapVector(target *Descriptor) (Value, error) {
	if v.typ == nil || !v.typ.IsVector() || !target.IsVector() || !v.null && !v.validVector() {
		return Value{}, fmt.Errorf("incompatible imported vector")
	}
	v.typ = target
	return v, nil
}
