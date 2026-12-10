package plan

import "stuntgres/internal/engine/expr"

// InstalledCapture returns the captured installed-routine identity of node when
// node embeds RoutineCapture (any InstalledWrapper or InstalledTextExpr).
func InstalledCapture(node expr.Expr) (RoutineCapture, bool) {
	w, ok := node.(interface{ Captured() RoutineCapture })
	if !ok {
		return RoutineCapture{}, false
	}
	return w.Captured(), true
}

// InstalledChildren returns the lexical children of an installed-routine
// wrapper in source order. It reports false for non-installed nodes, including
// InstalledBtreeGiSTExpr.
func InstalledChildren(node expr.Expr) ([]expr.Expr, bool) {
	switch w := node.(type) {
	case InstalledTextExpr:
		if w.Dictionary != nil {
			return []expr.Expr{w.Dictionary, w.Arg}, true
		}
		return []expr.Expr{w.Arg}, true
	case InstalledWrapper:
		return w.Children(), true
	default:
		return nil, false
	}
}

// MapInstalledChildren maps the lexical children of an installed-routine
// wrapper copy-on-write, following MapLexicalChildren's contract.
//
// It visits every child slot in InstalledChildren order (including nil slots),
// stops at the first error and returns the original node, and returns the
// original node unchanged when no child changed and info is nil. When info is
// non-nil, it rebuilds the node with info(old) even if no child changed,
// without mutating or aliasing the original child slice. Non-installed nodes
// (including InstalledBtreeGiSTExpr) are returned untouched without invoking
// info or child.
func MapInstalledChildren(
	node expr.Expr,
	info func(expr.Info) expr.Info,
	child func(expr.Expr) (expr.Expr, bool, error),
) (expr.Expr, bool, error) {
	switch w := node.(type) {
	case InstalledTextExpr:
		var (
			changed bool
			err     error
		)
		if w.Dictionary != nil {
			changed, err = mapSlots(child, &w.Dictionary, &w.Arg)
		} else {
			changed, err = mapSlots(child, &w.Arg)
		}
		if keepOriginal(changed, err, info, &w.Info) {
			return node, false, err
		}
		return w, true, nil
	case InstalledWrapper:
		children := w.Children()
		var mapped []expr.Expr
		changed := false
		for i, old := range children {
			next, replaced, err := child(old)
			if err != nil {
				return node, false, err
			}
			if replaced {
				if mapped == nil {
					mapped = append([]expr.Expr(nil), children...)
				}
				mapped[i] = next
				changed = true
			}
		}
		if !changed && info == nil {
			return node, false, nil
		}
		nextInfo := expr.InfoOf(w)
		if info != nil {
			nextInfo = info(nextInfo)
		}
		if mapped == nil && len(children) > 0 {
			mapped = append([]expr.Expr(nil), children...)
		}
		rebuilt, err := w.Rebuild(nextInfo, mapped)
		if err != nil {
			return node, false, err
		}
		return rebuilt, true, nil
	default:
		return node, false, nil
	}
}
