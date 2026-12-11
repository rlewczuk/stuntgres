package exec

import (
	"context"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

// BtreeGiSTSearchKey captures the six current same-type search procedures in
// family strategy order and the underlying plain column's physical slot.
type BtreeGiSTSearchKey struct {
	Attribute     int32
	Slot, Ordinal int
	Usage         sqltype.Usage
	CompareType   *sqltype.Descriptor
	Procedures    [6]*catalog.Procedure
	// Indexed by the original comparison's strategy when the indexed column
	// is on the right. The corresponding commuted family member must exist.
	CommutedProcedures [6]*catalog.Procedure
}

type CapturedBtreeGiSTIndex struct {
	Address   ids.ObjectAddress
	Name      string
	Root      *storage.IndexRoot
	Keys      []BtreeGiSTSearchKey
	ReadLease SourceReadLease
}

var btreeGiSTComparison = [...]sqltype.ComparisonOperator{
	sqltype.CompareLess, sqltype.CompareLessEqual, sqltype.CompareEqual,
	sqltype.CompareGreaterEqual, sqltype.CompareGreater, sqltype.CompareNotEqual,
}

func btreeGiSTProbeKey(capture *CapturedBtreeGiSTIndex, probe *plan.BtreeGiSTProbe) int {
	coll, indeterminate := probe.Comparison.Predicate.InputCollation()
	if indeterminate {
		return -1
	}
	colUsage := probe.Column.ResultUsage()
	for i := range capture.Keys {
		key := &capture.Keys[i]
		compareType := key.CompareType
		if compareType == nil {
			compareType = key.Usage.Type
		}
		if key.Attribute != probe.Column.Origin.Address.SubID ||
			key.Slot != probe.Column.Slot ||
			key.Usage.Type != colUsage.Type ||
			key.Usage.Typmod != colUsage.Typmod ||
			probe.HasColumnCoercion != (compareType != key.Usage.Type) ||
			coll != key.Usage.Collation {
			continue
		}
		procedures := &key.Procedures
		if probe.Reversed {
			procedures = &key.CommutedProcedures
		}
		for strategy, procedure := range procedures {
			if procedure == nil || procedure != probe.Comparison.RoutineReference {
				continue
			}
			expected, err := sqltype.BindComparisonPredicate(
				btreeGiSTComparison[strategy],
				compareType,
				compareType,
				probe.Comparison.ResultUsage().Type,
				key.Usage.Collation,
				false,
			)
			if err == nil && probe.Comparison.Predicate.Equal(expected) {
				return i
			}
		}
	}
	return -1
}

// ChooseBtreeGiSTScan treats flat membership as an explicit alternative only;
// it has no estimate of tree selectivity or ordering and never displaces a
// selected hash/bloom path.
func ChooseBtreeGiSTScan(
	current plan.ScanDecision,
	filter *plan.FilterNode,
	ref ids.ObjectRef,
	scope, frame uint32,
	methods settings.PlannerMethods,
	indexes []CapturedBtreeGiSTIndex,
) plan.ScanDecision {
	if current.Method != plan.FullScan || methods.NoIndexScan || !methods.NoSeqScan || len(indexes) == 0 {
		return current
	}
	probe, ok := plan.BtreeGiSTFilterProbe(filter, ref, scope, frame)
	if !ok {
		return current
	}
	for i := range indexes {
		capture := &indexes[i]
		if btreeGiSTProbeKey(capture, &probe) >= 0 {
			current.Method, current.Index, current.IndexName = plan.BtreeGiSTCandidates, capture.Address, capture.Name
			return current
		}
	}
	return current
}

func btreeGiSTFilterCandidates(ctx context.Context, state *State, n *plan.FilterNode, child *Stage) (*candidateSelection, error) {
	state.CapturePlannerAdmission()
	source := child.Source
	if state.Methods.NoIndexScan ||
		!state.Methods.NoSeqScan ||
		state.Locking ||
		state.Outer != nil ||
		state.Invocation != nil ||
		source == nil ||
		source != state.Source ||
		source.btreeGiSTFilter != n ||
		source.Planner.ScanDecision.Method != plan.BtreeGiSTCandidates ||
		source.Kind != sourceHeap ||
		source.View == nil ||
		source.Sources != nil ||
		source.RowSecurity.Program != nil ||
		source.RowSecurity.Denied ||
		source.Heap.PartialMask != nil ||
		source.Input != nil ||
		source.Nested.Root != nil ||
		len(source.Heap.Own) != 0 ||
		len(source.Heap.Repaired) != 0 ||
		child.scanRange ||
		child.Selection != nil ||
		child.Produce != nil {
		return nil, nil
	}
	evaluation := state.Evaluation(ctx)
	if evaluation.routineSourceError != nil {
		return nil, nil
	}
	probe, ok := plan.BtreeGiSTFilterProbe(n, source.Ref, evaluation.Scope, evaluation.Frame)
	if !ok {
		return nil, nil
	}
	for i := range source.BtreeGiSTIndexes {
		capture := &source.BtreeGiSTIndexes[i]
		if capture.Address != source.Planner.ScanDecision.Index || capture.Root == nil {
			continue
		}
		key := btreeGiSTProbeKey(capture, &probe)
		if key < 0 {
			return nil, nil
		}
		selection := &candidateSelection{GiST: capture.Root, Index: source.Ref.Domain().Ref(source.Ref.Epoch, capture.Address), Simple: true}
		if source.Count() == 0 {
			return selection, ctx.Err()
		}
		value, err := probe.Value.Eval(&evaluation)
		if err != nil {
			return nil, err
		}
		if value.IsNull() {
			return selection, ctx.Err()
		}
		selection.Occurrences, ok, err = btreeGiSTOccurrences(ctx, source, capture.Root, &capture.Keys[key], &probe, value)
		if err != nil || !ok {
			return nil, err
		}
		if host := source.LiveHost(); host != nil {
			selection.Access = host.CaptureIndexAccess(selection.Index)
		}
		selection.Access.Record(1, int64(len(selection.Occurrences)), 0)
		if capture.ReadLease != nil {
			capture.ReadLease.Open()
		}
		return selection, nil
	}
	return nil, nil
}

// A flat root has no completeness certificate for a captured view. Check
// exact row/version/position and require one entry per visible occurrence
// even if its key would not match. Neither a corrupt nor a partial root may
// silently suppress rows. Old entries at valid but invisible slots are fine.
func btreeGiSTOccurrences(
	ctx context.Context,
	source *Source,
	root *storage.IndexRoot,
	key *BtreeGiSTSearchKey,
	probe *plan.BtreeGiSTProbe,
	value sqltype.Value,
) ([]int, bool, error) {
	count := source.Count()
	var visible map[int]int
	var seen []uint64
	if source.Heap.Visible != nil {
		visible = make(map[int]int, count)
		for ordinal, position := range source.Heap.Visible {
			if err := ctx.Err(); err != nil {
				return nil, false, err
			}
			if position < 0 || position >= len(source.Heap.Committed) || visible[position] != 0 {
				return nil, false, nil
			}
			visible[position] = ordinal + 1
		}
	}
	var occurrences []int
	covered := 0
	for _, entry := range root.Entries {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		position := entry.Position
		if position < 0 || position >= len(source.Heap.Committed) {
			return nil, false, nil
		}
		row := &source.Heap.Committed[position]
		if row.Row != entry.Row || row.Version != entry.Version {
			return nil, false, nil
		}
		ordinal := position
		if visible != nil {
			selected := visible[position]
			if selected == 0 {
				continue
			}
			if selected < 0 {
				return nil, false, nil
			}
			visible[position], ordinal = -selected, selected-1
		} else if seen != nil || position != covered {
			if seen == nil {
				if position < covered {
					return nil, false, nil
				}
				// The contiguous prefix needed no scratch. Only an unordered
				// root needs a bitset to prove absence of duplicate positions.
				seen = make([]uint64, (count-1)/64+1)
				word := covered / 64
				for i := range word {
					seen[i] = ^uint64(0)
				}
				seen[word] = uint64(1)<<uint(covered%64) - 1
			}
			word, bit := position/64, uint64(1)<<uint(position%64)
			if seen[word]&bit != 0 {
				return nil, false, nil
			}
			seen[word] |= bit
		}
		covered++
		if key.Ordinal >= len(entry.Keys) || entry.Keys[key.Ordinal].Type() != key.Usage.Type {
			return nil, false, nil
		}
		datum := entry.Keys[key.Ordinal]
		if datum.IsNull() {
			continue
		}
		if probe.HasColumnCoercion {
			var err error
			datum, err = probe.ColumnCoercion.Apply(ctx, datum, sqltype.InputEnvironment{}, sqltype.OutputEnvironment{})
			if err != nil {
				return nil, false, err
			}
		}
		left, right := datum, value
		if probe.Reversed {
			// Capture checked the reciprocal seeded commutator. Keep the
			// original operand order for the exact bound comparator.
			left, right = right, left
		}
		result, err := probe.Comparison.Predicate.Evaluate(ctx, left, right, sqltype.InputEnvironment{})
		if err != nil {
			return nil, false, err
		}
		if matches, _ := result.Boolean(); matches {
			occurrences = append(occurrences, ordinal)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if covered != count {
		return nil, false, nil
	}
	return occurrences, true, nil
}
