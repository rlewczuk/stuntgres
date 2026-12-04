package stored

import (
	"slices"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
)

// projectDomainVariadic preserves the array passed by an authenticated domain
// invocation when its selected declaration drops VARIADIC. The child expressions
// have already been mapped; no new argument binding takes place here.
func (r *scalarRoutineRefresh) projectDomainVariadic(call *plan.SQLRoutineExpr) (bool, error) {
	slot := len(call.InputMap) - 1
	if slot < 0 {
		return false, nil
	}
	tail := call.InputMap[slot]
	if !tail.Expanded && !call.Variadic {
		return false, nil
	}
	before, after := r.before.RoutineDefinition(), r.after.RoutineDefinition()
	if before.Formals[before.InputFormals[slot]].Mode != "v" || after.Formals[after.InputFormals[slot]].Mode == "v" {
		return false, nil
	}
	if !tail.Expanded {
		// An explicit VARIADIC argument is already a single array child.
		call.Variadic = false
		return true, nil
	}

	end := tail.Start + tail.Count
	elements := call.Args[tail.Start:end:end]
	properties := elements[0].Properties()
	for _, element := range elements[1:] {
		properties = expr.MergeProperties(properties, element.Properties())
	}
	info, err := analyze.CollatedInfo(r.target, expr.Info{Usage: call.Signature.Inputs[slot], Property: properties}, elements...)
	if err != nil {
		return false, err
	}

	removed := tail.Count - 1
	args := make([]expr.Expr, len(call.Args)-removed)
	copy(args[:tail.Start], call.Args[:tail.Start])
	args[tail.Start] = plan.ArrayExpr{Info: info, Elements: elements}
	copy(args[tail.Start+1:], call.Args[end:])

	inputs := slices.Clone(call.InputMap)
	for i, input := range inputs {
		if input.Start >= end {
			inputs[i].Start -= removed
		}
	}
	inputs[slot] = plan.RoutineInput{Start: tail.Start, Count: 1}
	call.Args = args
	call.InputMap = inputs
	// Only positional calls can expand; the hidden children remain after this
	// boundary, in the same evaluation order and with the same formal slots.
	call.WrittenCount -= removed
	*call, err = call.AssembleArguments()
	return true, err
}
