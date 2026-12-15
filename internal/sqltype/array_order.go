package sqltype

import (
	"cmp"
	"context"
	"fmt"

	"stuntgres/internal/sqlstate"
)

// Equal compares bound authority structurally, not immutable child addresses.
func (p Comparison) Equal(other Comparison) bool {
	child, next := p.element, other.element
	composite, nextComposite := p.composite, other.composite
	p.element, other.element = nil, nil
	p.composite, other.composite = nil, nil
	if p != other || !composite.Equal(nextComposite) {
		return false
	}
	if child == nil || next == nil {
		return child == next
	}
	return child.Equal(*next)
}

func (p ComparisonPredicate) Equal(other ComparisonPredicate) bool {
	return p.result == other.result && p.operator == other.operator && p.circle == other.circle && p.point == other.point && p.operands.Equal(other.operands)
}

func bindArrayComparisonElement(array *Descriptor, collation CollationRef, conflict bool) (*Comparison, error) {
	child, err := bindComparisonLeaf(array.Element(), array.Element(), collation, conflict)
	if err != nil {
		return nil, err
	}
	return &child, nil
}

func (p Comparison) demandEquality(input InputEnvironment) error {
	if p.missingEquality {
		return sqlstate.New("42883", "could not identify an equality operator for type "+p.left.enumDiagnosticName(input))
	}
	return nil
}
func (p Comparison) demandOrdering(input InputEnvironment) error {
	if p.missingOrdering {
		return sqlstate.New("42883", "could not identify a comparison function for type "+p.left.enumDiagnosticName(input))
	}
	return nil
}

// EqualValues compares non-NULL datums. SQL strictness belongs to the predicate;
// NULL array elements instead compare equal to one another.
func (p Comparison) EqualValues(ctx context.Context, a, b Value, input InputEnvironment) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if a.typ != p.left || b.typ != p.right || a.null || b.null || !p.left.Concrete() {
		return false, fmt.Errorf("invalid comparison values")
	}
	if err := p.demandEquality(input); err != nil {
		return false, err
	}
	if p.left.BaseType().id == Box && p.right.BaseType().id == Box {
		return boxPredicate(CompareEqual, a, b)
	}
	if p.left.BaseType().id == Line && p.right.BaseType().id == Line {
		return lineEqual(a, b)
	}
	if p.composite != nil {
		sign, err := p.compareComposites(ctx, a, b, input, false)
		return sign == 0, err
	}
	if p.element == nil {
		if p.left.BaseType().ID() == ACLItem {
			return aclEquality(ctx, a, b)
		}
		// Equality-only datum providers do not require SQL ordering.
		p.missingOrdering = false
		sign, err := p.Compare(ctx, a, b, input)
		return sign == 0, err
	}
	if a.arrayPayload() == nil || b.arrayPayload() == nil {
		return false, fmt.Errorf("missing array payload")
	}
	if a.ArrayRank() != b.ArrayRank() {
		return false, nil
	}
	for i := range a.ArrayRank() {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if a.ArrayDimension(i) != b.ArrayDimension(i) {
			return false, nil
		}
	}
	if err := p.element.demandEquality(input); err != nil {
		return false, err
	}
	for i := range a.ArrayLen() {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		left, right := a.ArrayElement(i), b.ArrayElement(i)
		if left.null || right.null {
			if left.null != right.null {
				return false, nil
			}
			continue
		}
		equal, err := p.element.EqualValues(ctx, left, right, input)
		if err != nil || !equal {
			return equal, err
		}
	}
	return true, nil
}

func (p Comparison) compareArrays(ctx context.Context, a, b Value, input InputEnvironment) (int, error) {
	if a.arrayPayload() == nil || b.arrayPayload() == nil {
		return 0, fmt.Errorf("missing array payload")
	}
	if p.left.BaseType().IsCatalogVector() {
		for _, value := range [2]*Value{&a, &b} {
			if !value.validCatalogVectorPayload() {
				return 0, fmt.Errorf("invalid catalog vector comparison shape")
			}
			for i := range value.arrayPayload().elements {
				if err := ctx.Err(); err != nil {
					return 0, err
				}
				element := &value.arrayPayload().elements[i]
				if element.typ != value.typ.BaseType().element || element.null {
					return 0, fmt.Errorf("invalid catalog vector comparison element")
				}
			}
		}
	}
	if p.left.BaseType().id == OidVector {
		if sign := cmp.Compare(a.ArrayLen(), b.ArrayLen()); sign != 0 {
			return sign, nil
		}
		if err := p.element.demandOrdering(input); err != nil {
			return 0, err
		}
		return compareOIDVectorWords(ctx, a.ArrayLen(), b.ArrayLen(),
			func(i int) uint64 { return uint64(a.arrayPayload().elements[i].oid) },
			func(i int) uint64 { return uint64(b.arrayPayload().elements[i].oid) })
	}
	if err := p.element.demandOrdering(input); err != nil {
		return 0, err
	}
	for i := range min(a.ArrayLen(), b.ArrayLen()) {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		left, right := a.ArrayElement(i), b.ArrayElement(i)
		if left.null || right.null {
			if left.null != right.null {
				if left.null {
					return 1, nil
				}
				return -1, nil
			}
			continue
		}
		sign, err := p.element.Compare(ctx, left, right, input)
		if err != nil || sign != 0 {
			return sign, err
		}
	}
	if sign := cmp.Compare(a.ArrayLen(), b.ArrayLen()); sign != 0 {
		return sign, nil
	}
	if sign := cmp.Compare(a.ArrayRank(), b.ArrayRank()); sign != 0 {
		return sign, nil
	}
	for i := range a.ArrayRank() {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if sign := cmp.Compare(a.ArrayDimension(i).Length, b.ArrayDimension(i).Length); sign != 0 {
			return sign, nil
		}
	}
	for i := range a.ArrayRank() {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if sign := cmp.Compare(a.ArrayDimension(i).Lower, b.ArrayDimension(i).Lower); sign != 0 {
			return sign, nil
		}
	}
	return 0, nil
}
