package plan

import (
	"fmt"

	"stuntgres/internal/engine/expr"
)

func QuerySetDepth(bound expr.Expr) int {
	depth := 0
	ExpressionChildren(bound, func(child expr.Expr) {
		if d := QuerySetDepth(child); d > depth {
			depth = d
		}
	})
	if expr.IsSetSource(bound) {
		depth++
	}
	return depth
}

func QuerySetScalarSlot(slots []int, index int) int {
	if slots == nil {
		return index
	}
	return slots[index]
}

func StringSetLocalStep(step SetStep, callSlots, scalarSlots []int, scalars int) (SetStep, bool) {
	slots := callSlots
	switch step.Kind {
	case QuerySetCallStep:
	case QuerySetScalarStep:
		if scalarSlots == nil {
			return step, step.Index >= 0 && step.Index < scalars
		}
		slots = scalarSlots
	default:
		return SetStep{}, false
	}
	for i, slot := range slots {
		if slot == step.Index {
			step.Index = i
			return step, true
		}
	}
	return SetStep{}, false
}

func ValidateQuerySetSteps(steps []SetStep, calls, scalars int) error {
	if len(steps) != calls+scalars {
		return fmt.Errorf("stuntgres: incomplete string set schedule")
	}
	for i, step := range steps {
		width := calls
		switch step.Kind {
		case QuerySetCallStep:
		case QuerySetScalarStep:
			width = scalars
		default:
			return fmt.Errorf("stuntgres: invalid string set schedule kind")
		}
		if step.Index < 0 || step.Index >= width {
			return fmt.Errorf("stuntgres: invalid string set schedule index")
		}
		for _, previous := range steps[:i] {
			if previous == step {
				return fmt.Errorf("stuntgres: duplicate string set schedule event")
			}
		}
	}
	return nil
}

func ValidateQuerySetStageOrder(original, executable []SetStep, callSlots, scalarSlots []int, scalars int) error {
	position := 0
	for _, original := range original {
		step, present := StringSetLocalStep(original, callSlots, scalarSlots, scalars)
		if !present {
			continue
		}
		if position >= len(executable) || executable[position] != step {
			return fmt.Errorf("stuntgres: invalid string set schedule order")
		}
		position++
	}
	if position != len(executable) {
		return fmt.Errorf("stuntgres: invalid string set schedule owner")
	}
	return nil
}

const (
	QuerySetCallStep SetStepKind = iota
	QuerySetScalarStep
)

// Result usages are the immutable source of FROM spans. Targets continue to
// occupy one record-valued marker slot; only FROM expands member columns.
func FunctionFromCallWidth(call expr.Expr) int {
	if typ := call.ResultUsage().Type.BaseType(); typ.IsComposite() {
		return typ.CompositeLen()
	}
	return 1
}
