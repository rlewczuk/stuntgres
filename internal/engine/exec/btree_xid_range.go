package exec

import (
	"context"
	"math/bits"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

// CapturedBtreeXIDIndex borrows one ordered root from the same committed
// publication as the source prefix. The search members use B-tree strategy order.
type CapturedBtreeXIDIndex struct {
	Address          ids.ObjectAddress
	Name             string
	Root             *storage.IndexRoot
	Attribute        int32
	Slot             int // Heap column, not the index key position.
	KeyPosition      int
	KeyCount         int
	Usage            sqltype.Usage
	Boolean          *sqltype.Descriptor
	Ordering         sqltype.IndexComparison
	Desc, NullsFirst bool
	Procedures       [5]*catalog.Procedure
	Commutes         [5]bool
	Partial          BtreeXIDBound // A zero cutoff denotes an ordinary index.
	ReadLease        SourceReadLease
}

type BtreeXIDBound struct {
	Cutoff           sqltype.Value
	Upper, Inclusive bool
}

// Bound authenticates both the selected SQL routine and its typed predicate.
// A reversed operand needs the reciprocal, family-owned commuted member.
func (index *CapturedBtreeXIDIndex) Bound(probe plan.BtreeXIDComparison) (BtreeXIDBound, bool) {
	if probe.Column.Origin.Address.SubID != index.Attribute || probe.Column.Slot != index.Slot ||
		probe.Column.ResultUsage() != index.Usage || probe.Comparison.ResultUsage() != index.Boolean.Usage() {
		return BtreeXIDBound{}, false
	}
	for strategy, procedure := range index.Procedures {
		if strategy == 2 || procedure == nil || procedure != probe.Comparison.RoutineReference || probe.Reversed && !index.Commutes[strategy] {
			continue
		}
		typ := index.Usage.Type
		expected, err := sqltype.BindComparisonPredicate(btreeGiSTComparison[strategy], typ, typ, index.Boolean, index.Usage.Collation, false)
		if err != nil || !probe.Comparison.Predicate.Equal(expected) {
			return BtreeXIDBound{}, false
		}
		if probe.Reversed {
			strategy = 4 - strategy
		}
		return BtreeXIDBound{Cutoff: probe.Cutoff, Upper: strategy < 2, Inclusive: strategy == 1 || strategy == 3}, true
	}
	return BtreeXIDBound{}, false
}

func (index *CapturedBtreeXIDIndex) covers(ctx context.Context, query BtreeXIDBound) (bool, error) {
	predicate := index.Partial
	if predicate.Cutoff.Type() == nil {
		return true, nil
	}
	if query.Upper != predicate.Upper {
		return false, nil
	}
	cmp, err := index.Ordering.Compare(ctx, query.Cutoff, predicate.Cutoff, sqltype.InputEnvironment{})
	if err != nil {
		return false, err
	}
	if cmp == 0 {
		return !query.Inclusive || predicate.Inclusive, nil
	}
	return (cmp < 0) == query.Upper, nil
}

func (index *CapturedBtreeXIDIndex) coveredBound(ctx context.Context, probe plan.BtreeXIDComparison) (BtreeXIDBound, bool, error) {
	bound, ok := index.Bound(probe)
	if !ok {
		return BtreeXIDBound{}, false, nil
	}
	ok, err := index.covers(ctx, bound)
	return bound, ok, err
}

// An exact local Filter -> Source can run in a borrowed CTE/subquery state. The
// enclosing source bundle and outer row are not the scan input or cutoff.
func btreeXIDRangeProbe(state *State, filter *plan.FilterNode, child *Stage, evaluation *Context) (plan.BtreeXIDComparison, bool) {
	source := child.Source
	node, direct := filter.Child.(*plan.SourceNode)
	if !direct || node.Sample != nil || !child.physicalScan || source == nil || len(source.Heap.BtreeXIDIndexes) == 0 ||
		source.Ref != node.Ref || source.Identity.Occurrence != node.Occurrence || source.Kind != sourceHeap || source.Input != nil ||
		source.Lineage != nil || source.Locks.RowMarked() || state.Locking && (state.Source.Locks == nil || state.Source.Locks.RowMarked()) ||
		state.Methods.NoIndexScan || child.scanRange || child.Selection != nil || child.Produce != nil || evaluation.routineSourceError != nil {
		return plan.BtreeXIDComparison{}, false
	}
	return plan.BtreeXIDRangeComparison(filter.Predicate, source.Ref, evaluation.Scope, evaluation.Frame)
}

func btreeXIDRangeCandidates(ctx context.Context, methods settings.PlannerMethods, source *Source, probe plan.BtreeXIDComparison, evaluation *Context) (*candidateSelection, error) {
	if probe.Parameter != 0 {
		// A forced-generic invocation must not specialize the cutoff.
		if evaluation.PreserveParameterDemand {
			return nil, ctx.Err()
		}
		usage := probe.Column.ResultUsage()
		if probe.Parameter > len(evaluation.Parameters) || evaluation.Parameters[probe.Parameter-1].Type() != usage.Type {
			return nil, ctx.Err()
		}
		var err error
		probe.Cutoff, err = evaluation.ParameterValue(probe.Parameter, usage)
		if err != nil {
			return nil, err
		}
		if probe.Cutoff.IsNull() {
			return nil, ctx.Err()
		}
	}
	var best *CapturedBtreeXIDIndex
	var bestScore float64
	var low, high int
	for i := range source.Heap.BtreeXIDIndexes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		index := &source.Heap.BtreeXIDIndexes[i]
		if index.KeyPosition != 0 {
			continue
		}
		bound, ok, err := index.coveredBound(ctx, probe)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		lo, hi, ok, err := index.bounds(ctx, bound)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		probes := 2 * bits.Len(uint(len(index.Root.Entries))) // NULL end and cutoff.
		score, cheaper := plan.BtreeRangeScanScore(source.Planner.Costs, source.Planner.ScanFraction, source.Count(), probes, hi-lo)
		if !cheaper && !methods.NoSeqScan {
			continue
		}
		if best == nil || score < bestScore || score == bestScore && index.Address.ObjectID < best.Address.ObjectID {
			best, bestScore, low, high = index, score, lo, hi
		}
	}
	var ordinals []int
	var ok bool
	var err error
	entries := high - low
	switch {
	case best != nil:
		ordinals, ok, err = best.occurrences(ctx, source, low, high)
	case methods.NoSeqScan:
		var bound BtreeXIDBound
		best, bound, err = btreeXIDSuffixIndex(ctx, source.Heap.BtreeXIDIndexes, probe)
		if err != nil || best == nil {
			return nil, err
		}
		ordinals, ok, err = best.suffixOccurrences(ctx, source, bound)
		entries = len(best.Root.Entries)
	default:
		return nil, ctx.Err()
	}
	if err != nil || !ok {
		return nil, err
	}
	selected := &candidateSelection{
		BtreeRangeName: best.Name, Simple: true, Occurrences: ordinals,
		Index: source.Ref.Domain().Ref(source.Ref.Epoch, best.Address),
	}
	if host := source.LiveHost(); host != nil {
		selected.Access = host.CaptureIndexAccess(selected.Index)
	}
	if best.ReadLease != nil {
		best.ReadLease.Open()
	}
	selected.Access.Record(1, int64(entries), 0)
	return selected, nil
}

// Pick a suffix root without walking any entries. This path is considered only
// when no single-key root won and sequential scans are discouraged.
func btreeXIDSuffixIndex(ctx context.Context, indexes []CapturedBtreeXIDIndex, probe plan.BtreeXIDComparison) (*CapturedBtreeXIDIndex, BtreeXIDBound, error) {
	var best *CapturedBtreeXIDIndex
	var cutoff BtreeXIDBound
	for i := range indexes {
		if err := ctx.Err(); err != nil {
			return nil, BtreeXIDBound{}, err
		}
		index := &indexes[i]
		if index.KeyPosition == 0 {
			continue
		}
		if best != nil {
			count, bestCount := len(index.Root.Entries), len(best.Root.Entries)
			if count > bestCount || count == bestCount && index.Address.ObjectID >= best.Address.ObjectID {
				continue
			}
		}
		bound, ok, err := index.coveredBound(ctx, probe)
		if err != nil {
			return nil, BtreeXIDBound{}, err
		}
		if ok {
			best, cutoff = index, bound
		}
	}
	return best, cutoff, ctx.Err()
}

// Trim the physical NULL end, then bisect at the appropriate edge of the
// equal run. Neither search walks members outside the candidate span.
func (index *CapturedBtreeXIDIndex) bounds(ctx context.Context, bound BtreeXIDBound) (int, int, bool, error) {
	entries := index.Root.Entries
	first, ok, err := btreeXIDSearch(ctx, entries, 0, len(entries), index.Usage.Type, true, func(key sqltype.Value) (bool, error) {
		return key.IsNull() != index.NullsFirst, nil
	})
	if err != nil || !ok {
		return 0, 0, ok, err
	}
	lo, hi := 0, first
	if index.NullsFirst {
		lo, hi = first, len(entries)
	}
	prefix := bound.Upper != index.Desc
	at, ok, err := btreeXIDSearch(ctx, entries, lo, hi, index.Usage.Type, false, func(key sqltype.Value) (bool, error) {
		cmp, err := index.Ordering.Compare(ctx, key, bound.Cutoff, sqltype.InputEnvironment{})
		if index.Desc {
			cmp = -cmp
		}
		return cmp > 0 || cmp == 0 && bound.Inclusive != prefix, err
	})
	if prefix {
		return lo, at, ok, err
	}
	return at, hi, ok, err
}

func btreeXIDSearch(ctx context.Context, entries []storage.IndexEntry, lo, hi int, typ *sqltype.Descriptor, allowNull bool, after func(sqltype.Value) (bool, error)) (int, bool, error) {
	for lo < hi {
		if err := ctx.Err(); err != nil {
			return 0, false, err
		}
		mid := lo + (hi-lo)/2
		keys := entries[mid].Keys
		if len(keys) != 1 || keys[0].Type() != typ || !allowNull && keys[0].IsNull() {
			return 0, false, ctx.Err()
		}
		match, err := after(keys[0])
		if err != nil {
			return 0, false, err
		}
		if match {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	return lo, true, ctx.Err()
}

// Validate the whole bounded span before emitting anything. A matching but
// invisible old version is skipped, never replaced with its RowID's head.
func (index *CapturedBtreeXIDIndex) occurrences(ctx context.Context, source *Source, lo, hi int) ([]int, bool, error) {
	var ordinals []int
	for i := lo; i < hi; i++ {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		entry := &index.Root.Entries[i]
		ordinal, ok := index.candidateOrdinal(source, entry)
		if !ok {
			return nil, false, ctx.Err()
		}
		if ordinal < 0 {
			continue
		}
		if len(entry.Keys) != 1 || entry.Keys[0].Type() != index.Usage.Type || entry.Keys[0].IsNull() {
			return nil, false, ctx.Err()
		}
		if ordinals == nil {
			ordinals = make([]int, 0, hi-lo)
		}
		ordinals = append(ordinals, ordinal)
	}
	return ordinals, true, ctx.Err()
}

// Entries are ordered by the full key, not by the selected suffix. Validate
// the whole walk before giving any candidates or reporting index access.
func (index *CapturedBtreeXIDIndex) suffixOccurrences(ctx context.Context, source *Source, bound BtreeXIDBound) ([]int, bool, error) {
	var ordinals []int
	for i := range index.Root.Entries {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		entry := &index.Root.Entries[i]
		if len(entry.Keys) != index.KeyCount {
			return nil, false, ctx.Err()
		}
		key := entry.Keys[index.KeyPosition]
		if key.Type() != index.Usage.Type {
			return nil, false, ctx.Err()
		}
		if key.IsNull() {
			continue
		}
		cmp, err := index.Ordering.Compare(ctx, key, bound.Cutoff, sqltype.InputEnvironment{})
		if err != nil {
			return nil, false, err
		}
		if cmp < 0 && !bound.Upper || cmp > 0 && bound.Upper || cmp == 0 && !bound.Inclusive {
			continue
		}
		ordinal, ok := index.candidateOrdinal(source, entry)
		if !ok {
			return nil, false, ctx.Err()
		}
		if ordinal >= 0 {
			ordinals = append(ordinals, ordinal)
		}
	}
	return ordinals, true, ctx.Err()
}

// A negative ordinal with ok=true denotes an exact but invisible version.
func (index *CapturedBtreeXIDIndex) candidateOrdinal(source *Source, entry *storage.IndexEntry) (ordinal int, ok bool) {
	pos := entry.Position
	if pos < 0 || pos >= len(source.Heap.Committed) {
		return 0, false
	}
	row := &source.Heap.Committed[pos]
	if row.Row != entry.Row || row.Version != entry.Version {
		return 0, false
	}
	ordinal = pos
	// With neither private nor repaired rows the visibility selection is
	// monotone in physical slot order.
	if visible := source.Heap.Visible; visible != nil {
		var found bool
		ordinal, found = slices.BinarySearch(visible, pos)
		if !found {
			return -1, true
		}
	}
	if index.Partial.Cutoff.Type() != nil && !index.Root.IsMember(row.Row, row.Version) {
		return 0, false
	}
	return ordinal, true
}
