package exec

import (
	"context"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

func (s *Source) admitTrigramScan(root plan.Node, methods settings.PlannerMethods) {
	s.trigramScan = nil
	if len(s.TrigramIndexes) == 0 || s.Kind != sourceHeap || s.Sources != nil || s.Locks.RowMarked() {
		return
	}
	host := s.LiveHost()
	if host == nil {
		return
	}
	auth, _, err := host.RoutineAdmission()
	if err != nil {
		return
	}
	q := TrigramQueryFor(root, methods)
	if q.Source == nil || q.Source.Ref != s.Ref {
		return
	}
	decision, scan := ChooseTrigramScan(s.Planner.ScanDecision, q, auth, methods, s.TrigramIndexes)
	s.Planner.ScanDecision = decision
	if scan.strategy != 0 {
		s.trigramScan = &scan
	}
}

func trigramFilterCandidates(ctx context.Context, state *State, n *plan.FilterNode, source *Source) (*candidateSelection, error) {
	if source == nil || source != state.Source || source.trigramScan == nil || source.trigramScan.filter != n {
		return nil, nil
	}
	// When a verified distance sort has this filter below it, visit every
	// index entry in original heap-occurrence order before the unmodified WHERE.
	return trigramCandidates(ctx, state, source, source.Planner.ScanDecision.Method == plan.GiSTTrigramOrder)
}

func trigramSortCandidates(ctx context.Context, state *State, n *plan.SortNode, source *Source) (*candidateSelection, error) {
	if source == nil || source != state.Source || source.Planner.ScanDecision.Method != plan.GiSTTrigramOrder ||
		source.trigramScan == nil || source.trigramScan.order != n || n.Child != source.trigramScan.source {
		return nil, nil
	}
	return trigramCandidates(ctx, state, source, true)
}

func trigramCandidates(ctx context.Context, state *State, source *Source, ordered bool) (*candidateSelection, error) {
	state.CapturePlannerAdmission()
	method := source.Planner.ScanDecision.Method
	scan := source.trigramScan
	if scan.strategy == 0 || state.ScanRange || state.Methods.NoIndexScan || source.Kind != sourceHeap || source.Locks.RowMarked() ||
		source.View == nil || source.Sources != nil || source.RowSecurity.Program != nil || source.RowSecurity.Denied || len(source.Heap.Own) != 0 || len(source.Heap.Repaired) != 0 ||
		source.Heap.PartialMask != nil || source.Count() == 0 || (method == plan.GINTrigramCandidates && state.Methods.NoBitmapScan) {
		return nil, nil
	}
	if method != plan.GINTrigramCandidates && method != plan.GiSTTrigramCandidates && (!ordered || method != plan.GiSTTrigramOrder) {
		return nil, nil
	}
	eval := state.Evaluation(ctx)
	if eval.routineSourceError != nil {
		return nil, ctx.Err()
	}
	auth, dependencies, err := RoutineInvocationAuthority(&eval)
	if err != nil || !scan.clause.authorized(auth) {
		return nil, ctx.Err()
	}
	if !ordered {
		// An empty lossy set must not hide a routine lifetime or ACL failure.
		// SQL's direct caller checks still own the actual diagnostic and demand.
		if CheckRecipeRoutineDescriptor(&eval, auth, dependencies, scan.clause.procedure) != nil {
			return nil, ctx.Err()
		}
	}
	for i := range source.TrigramIndexes {
		capture := &source.TrigramIndexes[i]
		if capture.Address != source.Planner.ScanDecision.Index || len(capture.Root.Entries) != source.Count() {
			continue
		}
		var probe sqltype.TrigramProbe
		if !ordered {
			value, ok, err := plan.QueryPredicateProofValue(&eval, scan.clause.value)
			if !ok || err != nil {
				// Parameter/frame errors belong to the scalar occurrence if reached.
				return nil, ctx.Err()
			}
			var threshold float64
			// A blocking sort drains the WHERE input under this command. A
			// streaming portal may resume after a settings change: threshold
			// zero asks only for non-NULL membership, preserving live recheck.
			if !value.IsNull() && scan.clause.threshold != "" && scan.order != nil {
				runtime, ok := eval.FunctionHost().(functions.PgTrgmRuntime)
				if !ok {
					return nil, ctx.Err()
				}
				threshold, err = runtime.PgTrgmThreshold(scan.clause.threshold)
				if err != nil {
					// Do not load a module or publish a probe-side error to make
					// an optimization possible. The usual scalar path owns both.
					return nil, ctx.Err()
				}
			}
			probe, err = sqltype.BindTrigramProbe(ctx, scan.strategy, value, scan.clause.usage.Collation, threshold)
			if err != nil {
				return nil, err
			}
		}
		positions, err := trigramOccurrences(ctx, source, capture, scan.ordinal, ordered, probe, &eval)
		if err != nil || positions == nil {
			return nil, err
		}
		selection := &candidateSelection{
			Trigram: capture.Root, Occurrences: positions, Simple: capture.Method == catalog.GistMethod,
			Index: source.Ref.Domain().Ref(source.Ref.Epoch, capture.Address),
		}
		if host := source.LiveHost(); host != nil {
			selection.Access = host.CaptureIndexAccess(selection.Index)
			if !selection.Simple {
				selection.HeapAccess = host.CaptureRelationAccess(source.Ref)
			}
		}
		selection.Access.Record(1, int64(len(positions)), 0)
		if capture.ReadLease != nil {
			capture.ReadLease.Open()
		}
		return selection, ctx.Err()
	}
	return nil, nil
}

// Nil positions mean the captured root no longer proves this source's exact
// occurrence mapping. An allocated empty slice is a successful empty probe.
func trigramOccurrences(ctx context.Context, source *Source, capture *CapturedTrigramIndex, ordinal int, ordered bool, probe sqltype.TrigramProbe, eval *Context) ([]int, error) {
	var positions []int
	if capture.Method == catalog.GinMethod {
		postings, err := storage.GinTrigramCandidates(ctx, capture.Root.Gin, ordinal, probe, eval.FunctionInput())
		if err != nil {
			return nil, err
		}
		positions = make([]int, 0, len(postings))
		for _, posting := range postings {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			position, ok := trigramVisiblePosition(source, posting.Position, posting.Row, posting.Version)
			if !ok {
				return nil, nil
			}
			positions = append(positions, position)
		}
	} else {
		positions = []int{}
		if ordered {
			positions = make([]int, 0, len(capture.Root.Entries))
		} else {
			var err error
			probe, err = probe.Prepare(ctx)
			if err != nil {
				return nil, err
			}
		}
		for _, entry := range capture.Root.Entries {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			position, ok := trigramVisiblePosition(source, entry.Position, entry.Row, entry.Version)
			if !ok || ordinal >= len(entry.Keys) || entry.Keys[ordinal].Type() != source.trigramScan.clause.usage.Type {
				return nil, nil
			}
			if !ordered {
				maybe, err := probe.Maybe(ctx, entry.Keys[ordinal])
				if err != nil {
					return nil, err
				}
				if !maybe {
					continue
				}
			}
			positions = append(positions, position)
		}
	}
	// Keep the original evaluation order, including errors and equal-distance
	// ties. Posting dictionaries are not a source or sort order.
	slices.Sort(positions)
	for i := 1; i < len(positions); i++ {
		if positions[i-1] == positions[i] {
			return nil, nil
		}
	}
	return positions, ctx.Err()
}

func trigramVisiblePosition(source *Source, position int, row ids.RowID, version ids.VersionID) (int, bool) {
	if position < 0 || position >= len(source.Heap.Committed) {
		return 0, false
	}
	heap := source.Heap.Committed[position]
	if heap.Row != row || heap.Version != version {
		return 0, false
	}
	if source.Heap.Visible != nil {
		return slices.BinarySearch(source.Heap.Visible, position)
	}
	return position, true
}

func (s *candidateSelection) next(child *Stage) (int, bool) {
	if s.Position == len(s.Occurrences) {
		return 0, false
	}
	i := s.Occurrences[s.Position]
	s.Position++
	child.observeIndexedRead(s.BtreeRangeName)
	if s.Position > s.Fetched && (s.Simple || s.Bloom != nil || s.Trigram != nil || s.IntarrayGiST != nil) {
		if s.Simple {
			// The statement's own rows are not in the published index.
			if s.BtreeRangeName == "" || child.Source.RawIndex(child.Index(i)) < len(child.Source.Heap.Committed) {
				s.Access.Record(0, 0, 1)
			}
		} else {
			s.HeapAccess.Record(0, 0, 1)
		}
		s.Fetched = s.Position
	}
	return i, true
}
