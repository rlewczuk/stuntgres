package sqltype

import (
	"fmt"
	"math"

	"stuntgres/internal/sqlstate"
)

// BtreeGiSTDistance evaluates the SQL distance of two already-coerced values.
// This is not the GiST access method's float8 distance support callback.
func BtreeGiSTDistance(typ *Descriptor, left, right Value) (Value, error) {
	if typ == nil || left.typ != typ || right.typ != typ {
		return Value{}, fmt.Errorf("stuntgres: invalid btree_gist distance operands")
	}
	switch typ.id {
	case Int2, Int4, Int8, Float4, Float8, Money:
	default:
		return Value{}, fmt.Errorf("stuntgres: unsupported btree_gist distance type")
	}
	if left.null || right.null {
		return Null(typ), nil
	}
	if typ.id == Int2 || typ.id == Int4 || typ.id == Int8 || typ.id == Money {
		a, b := left.integer, right.integer
		if a < b {
			a, b = b, a
		}
		// The ordered difference is in [0, MaxUint64], so unsigned
		// subtraction preserves the exact magnitude before the signed check.
		n := uint64(a) - uint64(b)
		if n > math.MaxInt64 {
			if typ.id == Money {
				return Value{}, sqlstate.New("22003", "money out of range")
			}
			return Value{}, integerCastRange(typ.id)
		}
		if typ.id == Money {
			return MoneyValue(typ, int64(n))
		}
		return Integer(typ, int64(n))
	}
	a, b := left.floating, right.floating
	switch {
	case a == b || math.IsNaN(a) && math.IsNaN(b):
		return Value{typ: typ}, nil
	case math.IsNaN(a) || math.IsNaN(b) || math.IsInf(a, 0) || math.IsInf(b, 0):
		return Value{typ: typ, floating: math.Inf(1)}, nil
	}
	var n float64
	if typ.id == Float4 {
		n = float64(float32(float32(a) - float32(b)))
	} else {
		n = a - b
	}
	if math.IsInf(n, 0) {
		return Value{}, sqlstate.New("22003", "value out of range: overflow")
	}
	return Value{typ: typ, floating: math.Abs(n)}, nil
}

// BtreeGiSTTranslateComparison maps CompareType values accepted by the stock
// GiST translator to their B-tree strategy numbers (zero means unsupported).
func BtreeGiSTTranslateComparison(result *Descriptor, input Value) (Value, error) {
	if result == nil || result.id != Int2 || input.typ == nil || input.typ.id != Int4 {
		return Value{}, fmt.Errorf("stuntgres: invalid btree_gist comparison translation operands")
	}
	if input.null {
		return Null(result), nil
	}
	n := input.integer
	if n < 1 || n > 5 {
		n = 0
	}
	return Value{typ: result, integer: n}, nil
}
