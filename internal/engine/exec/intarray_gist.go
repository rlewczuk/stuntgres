package exec

import (
	"context"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

// CapturedIntarrayGiSTIndex borrows the installed family's current search rows
// and one exact logical root from the heap source's committed frontier.
// It owns no native page or extension key Datum.
type CapturedIntarrayGiSTIndex struct {
	Address                  ids.ObjectAddress
	Root                     *storage.IndexRoot
	HeapSlot                 int
	Overlap, Contains, Query *catalog.Operator
	Equality                 bool
	ReadLease                SourceReadLease
}

func (s *Source) finishIntarrayGiSTReadLeases() {
	for i := range s.IntarrayGiSTIndexes {
		capture := &s.IntarrayGiSTIndexes[i]
		if capture.ReadLease != nil {
			capture.ReadLease.Close()
			capture.ReadLease = nil
		}
	}
}

type intarrayGiSTProbe struct {
	slot     int
	value    expr.Expr
	operator *catalog.Operator
	routine  *catalog.Procedure
	formals  [2]*sqltype.Descriptor
	result   *sqltype.Descriptor
	overlap  bool
	query    bool
}

func intarrayGiSTPredicate(n *plan.FilterNode, ref ids.ObjectRef, scope, frame uint32) (intarrayGiSTProbe, bool) {
	var probe intarrayGiSTProbe
	var col plan.ColumnExpr
	switch e := n.Predicate.(type) {
	case plan.ComparisonExpr:
		if e.Named || e.RoutineRecipeReference != nil {
			return probe, false
		}
		var ok bool
		col, probe.value, ok = plan.HashFilterProbe(n, ref, scope, frame)
		if !ok {
			return probe, false
		}
		if e.RoutineReference != nil {
			probe.routine, ok = e.RoutineReference.(*catalog.Procedure)
			if !ok || probe.routine.Address().ObjectID != 744 { // pg_catalog.array_eq
				return probe, false
			}
		}
	case plan.SelectedOperatorExpr:
		if e.Operator == nil || e.Ref != ref.Domain().Ref(ref.Epoch, e.Operator.Address()) {
			return probe, false
		}
		probe.operator = e.Operator
		var operands [2]expr.Expr
		var routine expr.RoutineReference
		var selected ids.ObjectRef
		switch op := e.Provider.(type) {
		case functions.IntarraySet:
			if op.RoutineRecipeReference != nil {
				return probe, false
			}
			operands, routine, selected = op.Args, op.RoutineReference, op.Ref
			probe.formals, probe.overlap = op.Formals, op.Operation == sqltype.IntarrayOverlap
		case functions.IntarrayQuery:
			if op.Operation != sqltype.IntarrayQueryForward || op.RoutineRecipeReference != nil {
				return probe, false
			}
			operands, routine, selected = op.Args, op.RoutineReference, op.Ref
			probe.formals, probe.result, probe.query = op.Formals, op.Usage.Type, true
		default:
			return probe, false
		}
		var ok bool
		probe.routine, ok = routine.(*catalog.Procedure)
		if !ok || probe.routine.Address().ObjectID != e.Operator.Function || selected != ref.Domain().Ref(ref.Epoch, probe.routine.Address()) {
			return probe, false
		}
		col, ok = operands[0].(plan.ColumnExpr)
		if !ok || col.ResultUsage().Type != probe.formals[0] || operands[1].ResultUsage().Type != probe.formals[1] {
			return probe, false
		}
		probe.value = operands[1]
	default:
		return probe, false
	}
	if col.Virtual != nil || col.MergeSource || col.Scope != scope || col.Frame != frame ||
		col.Origin.Domain() != ref.Domain() || col.Origin.Epoch != ref.Epoch ||
		col.Origin.Address.ClassID != ref.Address.ClassID || col.Origin.Address.ObjectID != ref.Address.ObjectID ||
		col.ResultUsage().Type.ID() != 1007 {
		return probe, false
	}
	switch probe.value.(type) {
	case plan.LiteralExpr, plan.ParameterExpr:
		probe.slot = col.Slot
		return probe, true
	default:
		return probe, false
	}
}

func (p intarrayGiSTProbe) matches(c *CapturedIntarrayGiSTIndex) bool {
	if c.HeapSlot != p.slot {
		return false
	}
	if p.operator == nil {
		return c.Equality
	}
	if p.query {
		return p.operator == c.Query
	}
	return p.operator == c.Overlap || p.operator == c.Contains
}

func intarrayGiSTProbeBounds(ctx context.Context, value sqltype.Value) (lo, hi int64, err error) {
	if value.ArrayLen() == 0 {
		return 0, 0, nil
	}
	lo, err = value.ArrayElement(0).Integer()
	if err != nil {
		return 0, 0, err
	}
	hi = lo
	for i := 1; i < value.ArrayLen(); i++ {
		if err = ctx.Err(); err != nil {
			return 0, 0, err
		}
		n, err := value.ArrayElement(i).Integer()
		if err != nil {
			return 0, 0, err
		}
		lo, hi = min(lo, n), max(hi, n)
	}
	return lo, hi, nil
}

func (p intarrayGiSTProbe) mayMatch(ctx context.Context, key, value sqltype.Value, lo, hi int64) (bool, error) {
	if p.operator == nil {
		// Let the original comparator distinguish order, duplicates, rank and
		// lower bounds. Equal arrays necessarily have the same cardinality.
		return key.ArrayLen() == value.ArrayLen(), nil
	}
	if p.query {
		verdict, err := sqltype.IntarrayQueryForward.Eval(ctx, key, value, p.formals[0], p.formals[1], p.result)
		if err != nil {
			return false, err
		}
		truth, err := plan.TruthOf(verdict)
		return truth == plan.True, err
	}
	if value.ArrayLen() == 0 {
		return !p.overlap, nil
	}
	// Necessary conditions only. Avoid normalizing either array on the
	// index path; the installed operators remain the actual recheck.
	seenLo, seenHi := false, false
	for i := range key.ArrayLen() {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		n, err := key.ArrayElement(i).Integer()
		if err != nil {
			return false, err
		}
		if p.overlap {
			if lo <= n && n <= hi {
				return true, nil
			}
		} else {
			seenLo, seenHi = seenLo || n == lo, seenHi || n == hi
			if seenLo && seenHi {
				return true, nil
			}
		}
	}
	return false, nil
}

func intarrayGiSTFilterCandidates(ctx context.Context, state *State, n *plan.FilterNode, source *Source) (*candidateSelection, error) {
	if source == nil || len(source.IntarrayGiSTIndexes) == 0 || state.HashFilter != n || state.Source != source ||
		state.Outer != nil || state.Ctes != nil || source.Kind != sourceHeap || source.Sources != nil || source.Input != nil ||
		source.RowSecurity.Program != nil || source.RowSecurity.Denied || source.Manifest.Recipe != nil || source.Manifest.Checks != nil || source.Heap.PartialMask != nil {
		return nil, nil
	}
	state.CapturePlannerAdmission()
	if state.Methods.NoIndexScan {
		return nil, nil
	}
	if _, ok := n.Child.(*plan.SourceNode); !ok {
		return nil, nil
	}
	frame := state.Frame
	if frame == 0 {
		frame = 1
	}
	probe, ok := intarrayGiSTPredicate(n, source.Ref, 1, frame)
	if !ok {
		return nil, nil
	}
	for i := range source.IntarrayGiSTIndexes {
		capture := &source.IntarrayGiSTIndexes[i]
		if !probe.matches(capture) || len(capture.Root.Entries) != source.Count() {
			continue
		}
		selection, err := scanIntarrayGiSTCandidates(ctx, state, source, capture, probe)
		if selection != nil || err != nil {
			return selection, err
		}
	}
	return nil, nil
}

func scanIntarrayGiSTCandidates(ctx context.Context, state *State, source *Source, capture *CapturedIntarrayGiSTIndex, probe intarrayGiSTProbe) (*candidateSelection, error) {
	eval := state.Evaluation(ctx)
	value, err := probe.value.Eval(&eval)
	if err != nil {
		return nil, err
	}
	var occurrences []int
	var probeErr error
	var lo, hi int64
	checked := false
	// UPDATE can reuse a physical slot while the logical root appends a new
	// entry. Prove complete, duplicate-free coverage; ordered roots need
	// no auxiliary memory.
	var seen []uint64
	for i := range capture.Root.Entries {
		entry := &capture.Root.Entries[i]
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(entry.Keys) != 1 || entry.Position < 0 || entry.Position >= len(source.Heap.Committed) {
			return nil, nil
		}
		ordinal := entry.Position
		if source.Heap.Visible != nil {
			ordinal = i
			if source.Heap.Visible[i] != entry.Position {
				var ok bool
				ordinal, ok = slices.BinarySearch(source.Heap.Visible, entry.Position)
				if !ok {
					return nil, nil
				}
			}
		}
		if seen == nil && ordinal != i {
			seen = make([]uint64, (len(capture.Root.Entries)+63)/64)
			for j := range i / 64 {
				seen[j] = ^uint64(0)
			}
			seen[i/64] = (uint64(1) << (i % 64)) - 1
		}
		if seen != nil {
			bit := uint64(1) << (ordinal % 64)
			if seen[ordinal/64]&bit != 0 {
				return nil, nil
			}
			seen[ordinal/64] |= bit
		}
		row := &source.Heap.Committed[entry.Position]
		key := entry.Keys[0]
		if row.Row != entry.Row || row.Version != entry.Version || capture.HeapSlot >= len(row.Values) || row.Values[capture.HeapSlot] != key {
			return nil, nil
		}
		if key.IsNull() || value.IsNull() {
			continue
		}
		// Loose family callbacks can be removed and re-added without a
		// rebuild. An unchecked key must not suppress the scalar error.
		if err := sqltype.ValidateIntarrayGiSTKey(ctx, key, 0); err != nil {
			return nil, ctx.Err()
		}
		if probeErr != nil {
			continue
		}
		if !checked {
			if probe.routine != nil {
				auth, dependencies, err := RoutineAdmissionAuthority(&eval)
				if err != nil || !auth.Live() || CheckRecipeRoutineDescriptor(&eval, auth, dependencies, probe.routine) != nil {
					return nil, nil // Preserve the original lifetime/ACL failure path.
				}
			}
			if !probe.query {
				// The indexed consistency callback rejects a NULL element in
				// the probe, even for builtin array equality. No range leaf cap
				// applies to a search argument, and no callback sees a NULL key.
				probeErr = sqltype.ValidateIntarrayGiSTKey(ctx, value, 0)
				if probeErr != nil {
					continue
				}
				if probe.operator != nil {
					lo, hi, probeErr = intarrayGiSTProbeBounds(ctx, value)
					if probeErr != nil {
						continue
					}
				}
			}
			checked = true
		}
		var matches bool
		matches, probeErr = probe.mayMatch(ctx, key, value, lo, hi)
		if matches && probeErr == nil {
			occurrences = append(occurrences, ordinal)
		}
	}
	if probeErr != nil {
		return nil, probeErr // Complete coverage was proved before raising it.
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	selected := &candidateSelection{IntarrayGiST: capture.Root, Occurrences: occurrences}
	if value.IsNull() {
		return selected, nil
	}
	selected.Index = source.Ref.Domain().Ref(source.Ref.Epoch, capture.Address)
	if host := source.LiveHost(); host != nil {
		selected.Access = host.CaptureIndexAccess(selected.Index)
		selected.HeapAccess = host.CaptureRelationAccess(source.Ref)
	}
	selected.Access.Record(1, int64(len(occurrences)), 0)
	if len(capture.Root.Entries) != 0 && capture.ReadLease != nil {
		capture.ReadLease.Open()
	}
	return selected, nil
}
