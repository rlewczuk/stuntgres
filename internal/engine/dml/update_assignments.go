package dml

import (
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/sqltype"
)

// All RHS expressions read the unchanged action frame. Partial assignments
// compose only in the replacement, never in the frame seen by the next RHS.
func EvaluateUpdateAssignments(eval *exec.Context, action *analyze.UpdateBinding, targets []int, old []sqltype.Value) ([]sqltype.Value, error) {
	row := make([]sqltype.Value, len(old))
	copy(row, old)
	oldOutputs, oldReady := eval.Update.Outputs, eval.Update.OutputsReady
	if action.OutputWidth != 0 {
		if oldOutputs != nil {
			// A nested mutation owner must not overwrite the caller's live tuple.
			previousScratch := eval.Update.OutputScratch
			var small [4]sqltype.Value
			if action.OutputWidth <= len(small) {
				eval.Update.OutputScratch = small[:action.OutputWidth]
			} else {
				eval.Update.OutputScratch = make([]sqltype.Value, action.OutputWidth)
			}
			defer func() { eval.Update.OutputScratch = previousScratch }()
		}
		if cap(eval.Update.OutputScratch) < action.OutputWidth {
			eval.Update.OutputScratch = make([]sqltype.Value, action.OutputWidth)
		}
		defer func() { eval.Update.Outputs, eval.Update.OutputsReady = oldOutputs, oldReady }()
	}
	group := 0
	for i, expr := range action.Assignments {
		if group < len(action.Groups) && action.Groups[group].Start == i {
			eval.Update.Outputs = eval.Update.OutputScratch[:action.Groups[group].Width]
			eval.Update.OutputsReady = false
			group++
		}
		if expr == nil {
			continue
		}
		target := targets[i]
		var value sqltype.Value
		var err error
		if len(action.ArrayTargets) != 0 && action.ArrayTargets[i] != nil {
			value, err = action.ArrayTargets[i].ApplyExpression(eval, row[target], expr)
		} else if len(action.DefaultOrigins) != 0 && action.DefaultOrigins[i].Requested {
			value, err = analyze.EvalDefault(eval, expr, action.DefaultOrigins[i])
		} else {
			value, err = expr.Eval(eval)
		}
		if err != nil {
			return nil, err
		}
		row[target] = value
	}
	return row, nil
}
