package exec

import (
	"maps"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// admitPgBuffercacheOccupied proves whether predicate strictly rejects
// unoccupied pg_buffercache_pages() rows (where columns 1..8 are NULL and only
// bufferid slot 0 is non-NULL) without erroring or producing side effects on
// those rows. Admissions are scoped to this opening and reverted by the
// returned restore function; view admissions are keyed per *Source to prevent
// self-join cross-talk when two occurrences share one cached view plan.
func admitPgBuffercacheOccupied(state *State, node plan.Node, predicate expr.Expr, offset int, frame uint32) func() {
	if state == nil || node == nil || predicate == nil || frame == 0 {
		return func() {}
	}
	if !pgBuffercachePredicatePure(predicate, frame) {
		return func() {}
	}
	prevDirect := state.buffercacheOccupied
	prevView := state.buffercacheView
	clonedDirect := false
	clonedView := false
	var clonedViewEntries map[*Source]bool

	recordDirect := func(fn *plan.FunctionFromNode) {
		if state.buffercacheOccupied[fn] {
			return
		}
		if !clonedDirect {
			next := make(map[*plan.FunctionFromNode]bool, len(prevDirect)+1)
			maps.Copy(next, prevDirect)
			state.buffercacheOccupied = next
			clonedDirect = true
		}
		state.buffercacheOccupied[fn] = true
	}
	recordView := func(owner *Source, fn *plan.FunctionFromNode) {
		if state.buffercacheView[owner][fn] {
			return
		}
		if !clonedView {
			next := make(map[*Source]map[*plan.FunctionFromNode]bool, len(prevView)+1)
			maps.Copy(next, prevView)
			state.buffercacheView = next
			clonedView = true
		}
		if !clonedViewEntries[owner] {
			prevInner := state.buffercacheView[owner]
			inner := make(map[*plan.FunctionFromNode]bool, len(prevInner)+1)
			maps.Copy(inner, prevInner)
			state.buffercacheView[owner] = inner
			if clonedViewEntries == nil {
				clonedViewEntries = map[*Source]bool{owner: true}
			} else {
				clonedViewEntries[owner] = true
			}
		}
		state.buffercacheView[owner][fn] = true
	}

	rootMap := func(slot int) (int, bool) {
		s := slot - offset
		return s, s >= 0
	}
	admitPgBuffercacheNode(state, node, state.Source, nil, predicate, frame, rootMap, recordDirect, recordView)
	if !clonedDirect && !clonedView {
		return func() {}
	}
	return func() {
		state.buffercacheOccupied = prevDirect
		state.buffercacheView = prevView
	}
}

func pgBuffercachePredicatePure(e expr.Expr, frame uint32) bool {
	if e == nil {
		return false
	}
	switch n := e.(type) {
	case plan.LiteralExpr, plan.ParameterExpr:
		return true
	case plan.ColumnExpr:
		return frame != 0 && n.Scope == 1 && n.Frame == frame && n.Virtual == nil
	case plan.ComparisonExpr:
		return pgBuffercachePredicatePure(n.Left, frame) && pgBuffercachePredicatePure(n.Right, frame)
	case plan.NullTestExpr:
		return pgBuffercachePredicatePure(n.Child, frame)
	case plan.LogicalExpr:
		if (n.Op != parser.LogicalAnd && n.Op != parser.LogicalOr) || n.Left == nil || n.Right == nil {
			return false
		}
		return pgBuffercachePredicatePure(n.Left, frame) && pgBuffercachePredicatePure(n.Right, frame)
	case plan.CoercionExpr:
		if n.UnknownInputCast != nil || n.Plan.EvaluationFunctionCount() != 0 || n.Plan.ChecksDomain() || sqltype.ContainsDomainConstraints(n.Usage.Type) {
			return false
		}
		return pgBuffercachePredicatePure(n.Child, frame)
	}
	return false
}

func pgBuffercacheAlwaysNullWhenUnoccupied(e expr.Expr, slotMap func(int) (int, bool), width int) bool {
	switch n := e.(type) {
	case plan.ColumnExpr:
		slot, ok := slotMap(n.Slot)
		return ok && slot >= 1 && slot < width
	case plan.CoercionExpr:
		return pgBuffercacheAlwaysNullWhenUnoccupied(n.Child, slotMap, width)
	}
	return false
}

func pgBuffercacheRejectsUnoccupied(e expr.Expr, slotMap func(int) (int, bool), width int) bool {
	switch n := e.(type) {
	case plan.LogicalExpr:
		switch n.Op {
		case parser.LogicalAnd:
			return pgBuffercacheRejectsUnoccupied(n.Left, slotMap, width) || pgBuffercacheRejectsUnoccupied(n.Right, slotMap, width)
		case parser.LogicalOr:
			return pgBuffercacheRejectsUnoccupied(n.Left, slotMap, width) && pgBuffercacheRejectsUnoccupied(n.Right, slotMap, width)
		}
	case plan.NullTestExpr:
		return n.Not && pgBuffercacheAlwaysNullWhenUnoccupied(n.Child, slotMap, width)
	case plan.ComparisonExpr:
		return pgBuffercacheAlwaysNullWhenUnoccupied(n.Left, slotMap, width) || pgBuffercacheAlwaysNullWhenUnoccupied(n.Right, slotMap, width)
	case plan.ColumnExpr, plan.CoercionExpr:
		return pgBuffercacheAlwaysNullWhenUnoccupied(n, slotMap, width)
	}
	return false
}

func isPgBuffercachePagesNode(n *plan.FunctionFromNode) bool {
	if n == nil || len(n.Calls) != 1 || n.Ordinality {
		return false
	}
	call, ok := n.Calls[0].(plan.InstalledPgBuffercacheExpr)
	if !ok || call.Kind != functions.PgBuffercachePages {
		return false
	}
	w := len(n.Schema())
	return w == 8 || w == 9
}

func pgBuffercacheProjectPure(project *plan.ProjectNode) bool {
	if project == nil || project.Frame == 0 || project.Child == nil ||
		project.CTEOwner || project.HasTargetSet || project.FrozenValues || project.RuleInvocation {
		return false
	}
	for _, e := range project.Expressions {
		if !pgBuffercachePredicatePure(e, project.Frame) {
			return false
		}
	}
	return true
}

func composeProjectSlotMap(project *plan.ProjectNode, prev func(int) (int, bool)) func(int) (int, bool) {
	childWidth := len(project.Child.Schema())
	return func(outerSlot int) (int, bool) {
		slot, ok := prev(outerSlot)
		if !ok || slot < 0 || slot >= len(project.Expressions) {
			return 0, false
		}
		inner, ok := project.Expressions[slot].(plan.ColumnExpr)
		if !ok || project.Frame == 0 || inner.Scope != 1 || inner.Frame != project.Frame || inner.Virtual != nil || inner.Slot < 0 || inner.Slot >= childWidth {
			return 0, false
		}
		return inner.Slot, true
	}
}

func admitPgBuffercacheNode(
	state *State,
	node plan.Node,
	inputs *Source,
	viewOwner *Source,
	predicate expr.Expr,
	currentFrame uint32,
	slotMap func(int) (int, bool),
	recordDirect func(*plan.FunctionFromNode),
	recordView func(*Source, *plan.FunctionFromNode),
) {
	switch n := node.(type) {
	case *plan.FilterNode:
		if !pgBuffercachePredicatePure(n.Predicate, currentFrame) {
			return
		}
		admitPgBuffercacheNode(state, n.Child, inputs, viewOwner, predicate, currentFrame, slotMap, recordDirect, recordView)
	case *plan.RowLockNode:
		admitPgBuffercacheNode(state, n.Child, inputs, viewOwner, predicate, currentFrame, slotMap, recordDirect, recordView)
	case *plan.JoinNode:
		if n.Kind != parser.JoinInner || n.CorrelatedRight || len(n.Merges) != 0 {
			return
		}
		if n.Predicate != nil && !pgBuffercachePredicatePure(n.Predicate, currentFrame) {
			return
		}
		leftMap := func(outerSlot int) (int, bool) {
			s, ok := slotMap(outerSlot)
			return s, ok && s >= 0 && s < n.LeftWidth
		}
		rightWidth := len(n.Schema()) - n.LeftWidth
		rightMap := func(outerSlot int) (int, bool) {
			s, ok := slotMap(outerSlot)
			if !ok {
				return 0, false
			}
			r := s - n.LeftWidth
			return r, r >= 0 && r < rightWidth
		}
		admitPgBuffercacheNode(state, n.Left, inputs, viewOwner, predicate, currentFrame, leftMap, recordDirect, recordView)
		admitPgBuffercacheNode(state, n.Right, inputs, viewOwner, predicate, currentFrame, rightMap, recordDirect, recordView)
	case *plan.DerivedNode:
		if n.CTE != nil || n.Query == nil || n.ScanFrame == 0 || n.ScanFrame != currentFrame {
			return
		}
		project, ok := n.Query.Root.(*plan.ProjectNode)
		if !ok || !pgBuffercacheProjectPure(project) {
			return
		}
		nextMap := composeProjectSlotMap(project, slotMap)
		admitPgBuffercacheNode(state, project.Child, inputs, viewOwner, predicate, project.Frame, nextMap, recordDirect, recordView)
	case *plan.SourceNode:
		if inputs == nil {
			return
		}
		source := QuerySourceAt(inputs, n.Occurrence)
		width := len(n.Schema())
		srcMap := func(outerSlot int) (int, bool) {
			s, ok := slotMap(outerSlot)
			return s, ok && s >= 0 && s < width
		}
		admitPgBuffercacheSource(state, source, predicate, currentFrame, srcMap, recordDirect, recordView)
	case *plan.FunctionFromNode:
		if !isPgBuffercachePagesNode(n) {
			return
		}
		if !pgBuffercacheRejectsUnoccupied(predicate, slotMap, len(n.Schema())) {
			return
		}
		if viewOwner != nil {
			recordView(viewOwner, n)
		} else {
			recordDirect(n)
		}
	}
}

func admitPgBuffercacheSource(
	state *State,
	source *Source,
	predicate expr.Expr,
	currentFrame uint32,
	slotMap func(int) (int, bool),
	recordDirect func(*plan.FunctionFromNode),
	recordView func(*Source, *plan.FunctionFromNode),
) {
	if source == nil || state.sharedReads || state.SourceMode == SourceBorrowed || source.RowSecurity.Program != nil {
		return
	}
	if source.Input != nil {
		layout := source.Layout
		nextMap := func(outerSlot int) (int, bool) {
			s, ok := slotMap(outerSlot)
			if !ok || s < 0 || s >= len(layout) || layout[s] < 0 {
				return 0, false
			}
			return layout[s], true
		}
		admitPgBuffercacheSource(state, source.Input, predicate, currentFrame, nextMap, recordDirect, recordView)
		return
	}
	if source.Nested.Stage != nil {
		return
	}
	project, ok := source.Nested.Root.(*plan.ProjectNode)
	if !ok || !pgBuffercacheProjectPure(project) {
		return
	}
	nextMap := composeProjectSlotMap(project, slotMap)
	admitPgBuffercacheNode(state, project.Child, source.Nested.Inputs, source, predicate, project.Frame, nextMap, recordDirect, recordView)
}
