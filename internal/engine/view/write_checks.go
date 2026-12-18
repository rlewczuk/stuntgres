package view

import (
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
)

// Checks returns the stored check groups for read-only iteration. Callers
// must not mutate the returned slice or its elements.
func (w *Write) Checks() []CheckGroup {
	return w.checks
}

// AddCheckGroup appends group to the write's check groups.
func (w *Write) AddCheckGroup(group CheckGroup) {
	w.checks = append(w.checks, group)
}

// SetChecks replaces the write's check groups.
func (w *Write) SetChecks(checks []CheckGroup) {
	w.checks = checks
}

// PreflightViewWriteChecks folds the check predicates of a view write,
// copying only the changed groups.
func PreflightViewWriteChecks(evaluation *exec.Context, b *analyze.Binding) error {
	if b.ViewWrite == nil {
		return nil
	}
	w := ViewWriteOf(b.ViewWrite)
	groups := w.Checks()
	var checks []CheckGroup
	for i, group := range groups {
		var predicates []expr.Expr
		for j, expression := range group.Predicates {
			folded, changed, foldErr := exec.PreflightCoercions(evaluation, expression)
			if foldErr != nil {
				return foldErr
			}
			if changed {
				if predicates == nil {
					predicates = append([]expr.Expr(nil), group.Predicates...)
				}
				predicates[j] = folded
			}
		}
		if predicates != nil {
			if checks == nil {
				checks = append([]CheckGroup(nil), groups...)
			}
			checks[i].Predicates = predicates
		}
	}
	if checks != nil {
		w.SetChecks(checks)
	}
	return nil
}
