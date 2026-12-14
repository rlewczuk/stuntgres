package sqltype

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// SparsevecMaxDim and SparsevecMaxNnz are the released sparsevec limits.
const (
	SparsevecMaxDim = 1000000000
	SparsevecMaxNnz = 16000
)

// Sparsevec creates the allocated scalar identity owned by the registered provider.
func Sparsevec(id ID, name, declaration string) (*Descriptor, error) {
	if id == 0 || id == Unknown || name == "" || declaration == "" {
		return nil, fmt.Errorf("invalid sparsevec descriptor")
	}
	return &Descriptor{id: id, name: name, sql: declaration, database: "SPARSEVEC", installed: installedSparsevec}, nil
}

func (d *Descriptor) IsSparsevec() bool { return d != nil && d.installed == installedSparsevec }

// SparsevecDatum is one immutable sparse single-precision vector. Indices are
// zero-based and strictly ascending, matching the released on-disk format.
type SparsevecDatum struct {
	Dim     int32     `json:"dim"`
	Indices []int32   `json:"indices"`
	Values  []float32 `json:"values"`
}

func (s SparsevecDatum) valid() bool {
	if s.Dim < 1 || s.Dim > SparsevecMaxDim || len(s.Indices) != len(s.Values) || len(s.Indices) > SparsevecMaxNnz {
		return false
	}
	for i, index := range s.Indices {
		if index < 0 || index >= s.Dim || i > 0 && index <= s.Indices[i-1] {
			return false
		}
		value := s.Values[i]
		if math.IsNaN(float64(value)) || math.IsInf(float64(value), 0) {
			return false
		}
	}
	return true
}

// SparsevecValue copies externally owned index and value buffers.
func SparsevecValue(d *Descriptor, dim int32, indices []int32, values []float32) (Value, error) {
	datum := SparsevecDatum{Dim: dim, Indices: indices, Values: values}
	if !d.IsSparsevec() || !datum.valid() {
		return Value{}, fmt.Errorf("invalid sparsevec payload")
	}
	datum.Indices = slices.Clone(indices)
	datum.Values = slices.Clone(values)
	return Value{typ: d, installed: installedPayloads{sparsevec: &datum}}, nil
}

func (v Value) SparsevecDatum() (SparsevecDatum, error) {
	if v.typ == nil || !v.typ.BaseType().IsSparsevec() || v.null || !v.validSparsevec() {
		return SparsevecDatum{}, fmt.Errorf("invalid sparsevec payload")
	}
	return *v.installed.sparsevec, nil
}

func (v Value) validSparsevec() bool {
	return v.installed.sparsevec != nil && v.installed.sparsevec.valid()
}

func sparsevecValue(d *Descriptor, dim int32, indices []int32, values []float32) Value {
	return Value{typ: d, installed: installedPayloads{sparsevec: &SparsevecDatum{Dim: dim, Indices: indices, Values: values}}}
}

// scanIntegerSubject returns the end of the longest strtol integer prefix.
func scanIntegerSubject(text string, start int) int {
	i := start
	if i < len(text) && (text[i] == '+' || text[i] == '-') {
		i++
	}
	digits := i
	for i < len(text) && text[i] >= '0' && text[i] <= '9' {
		i++
	}
	if i == digits {
		return start
	}
	return i
}

// parseClampedInteger parses a strtol subject that scanIntegerSubject accepted.
func parseClampedInteger(token string, minimum, maximum int64) int64 {
	value, err := strconv.ParseInt(token, 10, 64)
	if err == nil {
		return min(max(value, minimum), maximum)
	}
	if strings.HasPrefix(token, "-") {
		return minimum
	}
	return maximum
}

func (d *Descriptor) sparsevecInput(ctx context.Context, text string, typmod int32) (Value, error) {
	if err := ctx.Err(); err != nil {
		return Value{}, err
	}
	commas := strings.Count(text, ",")
	if commas+1 > SparsevecMaxNnz {
		return Value{}, vectorDataError("54000", fmt.Sprintf("sparsevec cannot have more than %d non-zero elements", SparsevecMaxNnz))
	}
	pt := 0
	for pt < len(text) && isVectorSpace(text[pt]) {
		pt++
	}
	if pt == len(text) || text[pt] != '{' {
		return Value{}, vectorInvalidSyntax(d, text, `Vector contents must start with "{".`)
	}
	pt++
	for pt < len(text) && isVectorSpace(text[pt]) {
		pt++
	}
	type pair struct {
		index int32
		value float32
	}
	pairs := make([]pair, 0, commas+1)
	closed := false
	if pt < len(text) && text[pt] == '}' {
		pt++
		closed = true
	}
	for !closed {
		if err := ctx.Err(); err != nil {
			return Value{}, err
		}
		for pt < len(text) && isVectorSpace(text[pt]) {
			pt++
		}
		if pt == len(text) {
			return Value{}, vectorInvalidSyntax(d, text, "")
		}
		indexEnd := scanIntegerSubject(text, pt)
		if indexEnd == pt {
			return Value{}, vectorInvalidSyntax(d, text, "")
		}
		index := parseClampedInteger(text[pt:indexEnd], math.MinInt32+1, math.MaxInt32)
		pt = indexEnd
		for pt < len(text) && isVectorSpace(text[pt]) {
			pt++
		}
		if pt == len(text) || text[pt] != ':' {
			return Value{}, vectorInvalidSyntax(d, text, "")
		}
		pt++
		for pt < len(text) && isVectorSpace(text[pt]) {
			pt++
		}
		valueEnd := scanFloatSubject(text, pt)
		if valueEnd == pt {
			return Value{}, vectorInvalidSyntax(d, text, "")
		}
		scanned := scanFloatToken(text, pt, valueEnd)
		if scanned.overflow || scanned.value == 0 && scanned.nonzero {
			return Value{}, vectorDataError("22003", `"`+text[pt:valueEnd]+`" is out of range for type sparsevec`)
		}
		if math.IsNaN(float64(scanned.value)) {
			return Value{}, vectorDataError("22000", "NaN not allowed in sparsevec")
		}
		if math.IsInf(float64(scanned.value), 0) {
			return Value{}, vectorDataError("22000", "infinite value not allowed in sparsevec")
		}
		if scanned.value != 0 {
			pairs = append(pairs, pair{index: int32(index) - 1, value: scanned.value})
		}
		pt = valueEnd
		for pt < len(text) && isVectorSpace(text[pt]) {
			pt++
		}
		if pt < len(text) && text[pt] == ',' {
			pt++
			continue
		}
		if pt < len(text) && text[pt] == '}' {
			pt++
			break
		}
		return Value{}, vectorInvalidSyntax(d, text, "")
	}
	for pt < len(text) && isVectorSpace(text[pt]) {
		pt++
	}
	if pt == len(text) || text[pt] != '/' {
		return Value{}, vectorInvalidSyntax(d, text, "Unexpected end of input.")
	}
	pt++
	for pt < len(text) && isVectorSpace(text[pt]) {
		pt++
	}
	dimEnd := scanIntegerSubject(text, pt)
	if dimEnd == pt {
		return Value{}, vectorInvalidSyntax(d, text, "")
	}
	dim := parseClampedInteger(text[pt:dimEnd], math.MinInt32, math.MaxInt32)
	pt = dimEnd
	for pt < len(text) && isVectorSpace(text[pt]) {
		pt++
	}
	if pt != len(text) {
		return Value{}, vectorInvalidSyntax(d, text, "Junk after closing.")
	}
	if err := vectorCheckDim("sparsevec", int(dim), SparsevecMaxDim); err != nil {
		return Value{}, err
	}
	if err := vectorCheckExpectedDim(typmod, int(dim)); err != nil {
		return Value{}, err
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].index < pairs[j].index })
	indices := make([]int32, len(pairs))
	values := make([]float32, len(pairs))
	for i, element := range pairs {
		if element.index < 0 || element.index >= int32(dim) {
			return Value{}, vectorDataError("22000", "sparsevec index out of bounds")
		}
		if i > 0 && element.index == indices[i-1] {
			return Value{}, vectorDataError("22000", "sparsevec indices must not contain duplicates")
		}
		indices[i], values[i] = element.index, element.value
	}
	return sparsevecValue(d, int32(dim), indices, values), nil
}

func (d *Descriptor) sparsevecOutput(ctx context.Context, v Value) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if v.typ != d || v.null || !v.validSparsevec() {
		return "", fmt.Errorf("invalid sparsevec payload")
	}
	s := v.installed.sparsevec
	var out strings.Builder
	out.Grow(15 + len(s.Indices)*24)
	out.WriteByte('{')
	var scratch [32]byte
	for i, index := range s.Indices {
		if i > 0 {
			out.WriteByte(',')
		}
		out.Write(strconv.AppendInt(scratch[:0], int64(index)+1, 10))
		out.WriteByte(':')
		out.Write(appendShortestFloat(scratch[:0], s.Values[i]))
	}
	out.WriteString("}/")
	out.Write(strconv.AppendInt(scratch[:0], int64(s.Dim), 10))
	return out.String(), nil
}

// RemapSparsevec is used only after the catalog importer admits the source and
// destination provider identities.
func (v Value) RemapSparsevec(target *Descriptor) (Value, error) {
	if v.typ == nil || !v.typ.IsSparsevec() || !target.IsSparsevec() || !v.null && !v.validSparsevec() {
		return Value{}, fmt.Errorf("incompatible imported sparsevec")
	}
	v.typ = target
	return v, nil
}
