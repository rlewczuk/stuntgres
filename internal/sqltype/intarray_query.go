package sqltype

import (
	"context"
	"fmt"
)

// IntarrayQueryOperation identifies a released query_int predicate overload.
type IntarrayQueryOperation uint8

const (
	IntarrayQueryForward IntarrayQueryOperation = iota
	IntarrayQueryReverse
	IntarrayQueryOperationCount
)

func (op IntarrayQueryOperation) Validate(left, right, result *Descriptor) error {
	if op == IntarrayQueryReverse {
		left, right = right, left
	}
	if op >= IntarrayQueryOperationCount || left == nil || left.ID() != Int4Array ||
		!left.Concrete() || !left.IsArray() || left.Element().ID() != Int4 ||
		!right.IsQueryInt() || result == nil || result.ID() != Bool || !result.Concrete() {
		return fmt.Errorf("invalid intarray query signature")
	}
	return nil
}

// Eval borrows the flat array and parsed query; only the overload's argument
// order is normalized, never the operands themselves.
func (op IntarrayQueryOperation) Eval(ctx context.Context, left, right Value, leftType, rightType, result *Descriptor) (Value, error) {
	if err := ctx.Err(); err != nil {
		return Value{}, err
	}
	if err := op.Validate(leftType, rightType, result); err != nil {
		return Value{}, err
	}
	if left.typ != leftType || right.typ != rightType {
		return Value{}, fmt.Errorf("foreign intarray query operand generation")
	}
	if left.null || right.null {
		return Null(result), nil
	}
	if op == IntarrayQueryReverse {
		left, right = right, left
	}
	// PostgreSQL rejects a NULL element anywhere, including elements a
	// successful membership test would otherwise never need to inspect.
	if err := validateIntarray(ctx, left); err != nil {
		return Value{}, err
	}
	if !right.validQueryInt() {
		return Value{}, fmt.Errorf("invalid intarray query payload")
	}
	matched, err := evaluateIntarrayQuery(ctx, left.arrayPayload().elements, right.queryIntPayload())
	if err != nil {
		return Value{}, err
	}
	return Boolean(result, matched), nil
}

func evaluateIntarrayQuery(ctx context.Context, elements []Value, query *queryIntPayload) (bool, error) {
	lookup := intarrayQueryMembership{elements: elements, budget: 4 * len(elements)}
	var inline [32]int
	_, matched, err := walkIntarrayQuery(ctx, query, inline[:0], func(_ int, value int32) (bool, error) {
		return lookup.contains(ctx, value)
	})
	return matched, err
}

// Both the scalar predicate and the GIN consistency callback walk the same
// parsed program. Returning the slice lets posting scans reuse grown scratch
// without forcing the scalar path's stack buffer onto the heap.
func walkIntarrayQuery(ctx context.Context, query *queryIntPayload, pending []int, contains func(int, int32) (bool, error)) ([]int, bool, error) {
	index := query.root
	var matched bool
	for steps := 0; index >= 0 || len(pending) != 0; steps++ {
		if steps&255 == 0 {
			if err := ctx.Err(); err != nil {
				return pending[:0], false, err
			}
		}
		if index >= 0 {
			node := query.nodes[index]
			if !node.valid(index) {
				return pending[:0], false, fmt.Errorf("invalid intarray query payload")
			}
			switch node.op {
			case 'v':
				var err error
				matched, err = contains(index, node.value)
				if err != nil {
					return pending[:0], false, err
				}
				index = -1
			case '!':
				pending = append(pending, index)
				index = node.right
			case '&', '|':
				pending = append(pending, index)
				index = node.left
			}
			continue
		}
		at := len(pending) - 1
		parent := query.nodes[pending[at]]
		pending = pending[:at]
		switch parent.op {
		case '!':
			matched = !matched
		case '&':
			if matched {
				index = parent.right
			}
		case '|':
			if !matched {
				index = parent.right
			}
		}
	}
	return pending[:0], matched, ctx.Err()
}

// Cheap probes stay allocation-free. Charge only comparisons past the small
// prefix; if their cumulative cost exceeds a few scans, index the array once.
// This bounds total work in the size of the array plus the visited query nodes.
type intarrayQueryMembership struct {
	elements []Value
	budget   int
	index    map[int32]struct{}
}

func (m *intarrayQueryMembership) contains(ctx context.Context, wanted int32) (bool, error) {
	if m.index != nil {
		_, found := m.index[wanted]
		return found, nil
	}
	const prefix = 16
	limit := min(len(m.elements), prefix+m.budget)
	for i := range limit {
		if i&255 == 255 {
			if err := ctx.Err(); err != nil {
				return false, err
			}
		}
		if m.elements[i].integer == int64(wanted) {
			m.budget -= max(0, i+1-prefix)
			return true, nil
		}
	}
	m.budget -= max(0, limit-prefix)
	if limit == len(m.elements) {
		return false, nil
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	m.index = make(map[int32]struct{}, len(m.elements))
	for i := range m.elements {
		if i&255 == 255 {
			if err := ctx.Err(); err != nil {
				return false, err
			}
		}
		m.index[int32(m.elements[i].integer)] = struct{}{}
	}
	_, found := m.index[wanted]
	return found, nil
}
