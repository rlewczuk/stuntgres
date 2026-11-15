package functions

import (
	"fmt"
	"stuntgres/internal/engine/expr"
)

// writtenShape validates numeric bounds without retaining receiver storage.
func writtenShape(count, limit int) (expr.WrittenOperands, bool, error) {
	if count < 0 || limit < 0 || count > limit {
		return expr.WrittenOperands{}, true, fmt.Errorf("invalid capture count")
	}
	return expr.WrittenOperands{Count: count, Indexed: true}, true, nil
}

// writtenSlots validates transient storage; only numeric metadata is returned.
func writtenSlots(args []expr.Expr, slots []uint8, count, limit int) (expr.WrittenOperands, bool, error) {
	if limit < 0 || limit > len(args) || count < 0 || count > limit || count > len(slots) {
		return expr.WrittenOperands{}, true, fmt.Errorf("invalid written capture operands")
	}
	for written := range count {
		if _, err := writtenSlotAt(args, slots, count, limit, written); err != nil {
			return expr.WrittenOperands{}, true, err
		}
	}
	return expr.WrittenOperands{Count: count, Indexed: true}, true, nil
}

// writtenSlotAt maps existing provenance directly, without operand copies.
func writtenSlotAt(args []expr.Expr, slots []uint8, count, limit, written int) (expr.Expr, error) {
	if limit < 0 || limit > len(args) || count < 0 || count > limit || count > len(slots) || written < 0 || written >= count {
		return nil, fmt.Errorf("invalid written capture operands")
	}
	return writtenAt(args, limit, int(slots[written]))
}

// writtenAt returns only the selected Expr, never the transient argument slice.
func writtenAt(args []expr.Expr, count, written int) (expr.Expr, error) {
	if count < 0 || count > len(args) || written < 0 || written >= count {
		return nil, fmt.Errorf("invalid capture operand slot")
	}
	arg := args[written]
	if arg == nil {
		return nil, fmt.Errorf("nil written capture operand")
	}
	return arg, nil
}
