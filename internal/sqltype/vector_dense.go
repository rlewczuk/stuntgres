package sqltype

import (
	"context"
	"fmt"
)

// denseElement converts one scanned float subject for a dense vector kind. It
// owns the kind's range and finiteness diagnostics.
type denseElement[T any] func(scanned scannedFloat, token string) (T, error)

// parseDenseVector implements the released bracket grammar shared by vector and
// halfvec: optional whitespace, comma separators, junk rejection and dimension
// checks. Element conversion stays with the kind.
func parseDenseVector[T any](ctx context.Context, d *Descriptor, text string, typmod int32, name string, convert denseElement[T]) ([]T, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	pt := 0
	for pt < len(text) && isVectorSpace(text[pt]) {
		pt++
	}
	if pt == len(text) || text[pt] != '[' {
		return nil, vectorInvalidSyntax(d, text, `Vector contents must start with "[".`)
	}
	pt++
	for pt < len(text) && isVectorSpace(text[pt]) {
		pt++
	}
	if pt < len(text) && text[pt] == ']' {
		return nil, vectorDataError("22000", name+" must have at least 1 dimension")
	}
	elements := make([]T, 0, 3)
	for {
		if len(elements) == VectorMaxDim {
			return nil, vectorDataError("54000", fmt.Sprintf("%s cannot have more than %d dimensions", name, VectorMaxDim))
		}
		if pt&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		for pt < len(text) && isVectorSpace(text[pt]) {
			pt++
		}
		if pt == len(text) {
			return nil, vectorInvalidSyntax(d, text, "")
		}
		end := scanFloatSubject(text, pt)
		if end == pt {
			return nil, vectorInvalidSyntax(d, text, "")
		}
		element, err := convert(scanFloatToken(text, pt, end), text[pt:end])
		if err != nil {
			return nil, err
		}
		elements = append(elements, element)
		pt = end
		for pt < len(text) && isVectorSpace(text[pt]) {
			pt++
		}
		if pt < len(text) && text[pt] == ',' {
			pt++
			continue
		}
		if pt < len(text) && text[pt] == ']' {
			pt++
			break
		}
		return nil, vectorInvalidSyntax(d, text, "")
	}
	for pt < len(text) && isVectorSpace(text[pt]) {
		pt++
	}
	if pt != len(text) {
		return nil, vectorInvalidSyntax(d, text, "Junk after closing right brace.")
	}
	if err := vectorCheckDim(name, len(elements), VectorMaxDim); err != nil {
		return nil, err
	}
	if err := vectorCheckExpectedDim(typmod, len(elements)); err != nil {
		return nil, err
	}
	return elements, nil
}

// denseVectorOutput renders one validated dense vector with the kind's element
// spelling; callers own payload validation.
func denseVectorOutput[T any](elements []T, appendElement func([]byte, T) []byte) string {
	out := make([]byte, 0, 2+12*len(elements))
	out = append(out, '[')
	for i, element := range elements {
		if i > 0 {
			out = append(out, ',')
		}
		out = appendElement(out, element)
	}
	out = append(out, ']')
	return string(out)
}
