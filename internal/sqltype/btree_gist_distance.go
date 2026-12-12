package sqltype

import (
	"fmt"
	"math"

	"stuntgres/internal/sqlstate"
)

// BtreeGiSTDistance evaluates the SQL distance of two already-coerced values.
// This is not the GiST access method's float8 distance support callback.
func BtreeGiSTDistance(result *Descriptor, left, right Value) (Value, error) {
	if result == nil || left.typ == nil || right.typ == nil || left.typ != right.typ {
		return Value{}, fmt.Errorf("stuntgres: invalid btree_gist distance operands")
	}
	switch left.typ.id {
	case Int2, Int4, Int8, Float4, Float8, Money, Oid:
		if result != left.typ {
			return Value{}, fmt.Errorf("stuntgres: invalid btree_gist distance operands")
		}
	case Date:
		if result.id != Int4 {
			return Value{}, fmt.Errorf("stuntgres: unsupported btree_gist distance type")
		}
		if left.null || right.null {
			return Null(result), nil
		}
		if timestampInfinity(left.integer) != 0 || timestampInfinity(right.integer) != 0 {
			return Value{}, sqlstate.New("22008", "cannot subtract infinite dates")
		}
		diff := left.integer - right.integer
		if diff < 0 {
			diff = -diff
		}
		return Integer(result, diff)
	case Time:
		if result.id != Interval {
			return Value{}, fmt.Errorf("stuntgres: unsupported btree_gist distance type")
		}
		if left.null || right.null {
			return Null(result), nil
		}
		diff := left.integer - right.integer
		if diff < 0 {
			diff = -diff
		}
		return IntervalValue(result, 0, 0, diff)
	case Timestamp, Timestamptz:
		if result.id != Interval {
			return Value{}, fmt.Errorf("stuntgres: unsupported btree_gist distance type")
		}
		if left.null || right.null {
			return Null(result), nil
		}
		if timestampInfinity(left.integer) != 0 || timestampInfinity(right.integer) != 0 {
			return arithmeticIntervalInfinity(result, 1)
		}
		u, ok := arithmeticSubtractInt64(left.integer, right.integer)
		if !ok {
			return Value{}, sqlstate.New("22008", "interval out of range")
		}
		days, micros := int32(u/microsPerDay), u%microsPerDay
		if u < 0 {
			days, micros = -days, -micros
		}
		return IntervalValue(result, 0, days, micros)
	case Interval:
		if result.id != Interval {
			return Value{}, fmt.Errorf("stuntgres: unsupported btree_gist distance type")
		}
		if left.null || right.null {
			return Null(result), nil
		}
		diff, err := addIntervals(left, right, result, true)
		if err != nil {
			return Value{}, err
		}
		if compareIntervals(diff, Value{typ: result}) < 0 {
			return negateInterval(diff, result)
		}
		return diff, nil
	default:
		return Value{}, fmt.Errorf("stuntgres: unsupported btree_gist distance type")
	}
	if left.null || right.null {
		return Null(result), nil
	}
	if result.id == Oid {
		a, b := left.oid, right.oid
		if a < b {
			a, b = b, a
		}
		return OIDValue(result, a-b)
	}
	if result.id == Int2 || result.id == Int4 || result.id == Int8 || result.id == Money {
		a, b := left.integer, right.integer
		if a < b {
			a, b = b, a
		}
		// The ordered difference is in [0, MaxUint64], so unsigned
		// subtraction preserves the exact magnitude before the signed check.
		n := uint64(a) - uint64(b)
		if n > math.MaxInt64 {
			if result.id == Money {
				return Value{}, sqlstate.New("22003", "money out of range")
			}
			return Value{}, integerCastRange(result.id)
		}
		if result.id == Money {
			return MoneyValue(result, int64(n))
		}
		return Integer(result, int64(n))
	}
	a, b := left.floating, right.floating
	switch {
	case a == b || math.IsNaN(a) && math.IsNaN(b):
		return Value{typ: result}, nil
	case math.IsNaN(a) || math.IsNaN(b) || math.IsInf(a, 0) || math.IsInf(b, 0):
		return Value{typ: result, floating: math.Inf(1)}, nil
	}
	var n float64
	if result.id == Float4 {
		n = float64(float32(float32(a) - float32(b)))
	} else {
		n = a - b
	}
	if math.IsInf(n, 0) {
		return Value{}, sqlstate.New("22003", "value out of range: overflow")
	}
	return Value{typ: result, floating: math.Abs(n)}, nil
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
