package exec

import (
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/settings"
)

// ChooseScan is metadata-only: it neither evaluates nor hashes the probe. The
// final source visibility/root checks remain at hashFilterCandidates.
func ChooseScan(
	filter *plan.FilterNode,
	ref ids.ObjectRef,
	scope, frame uint32,
	methods settings.PlannerMethods,
	costs settings.PlannerCosts,
	rows, fraction float64,
	indexes []CapturedHashIndex,
) plan.ScanDecision {
	full := plan.DecideScan(costs, rows, fraction, ids.ObjectAddress{}, "")
	if methods.NoIndexScan || filter == nil {
		return full
	}
	column, _, ok := plan.HashFilterProbe(filter, ref, scope, frame)
	if !ok {
		return full
	}
	for _, capture := range indexes {
		key := capture.Definition.Keys[0]
		if key.Derived == nil &&
			key.Attribute == column.Origin.Address.SubID &&
			column.Slot == capture.Root.Binding.Slot &&
			capture.Usage == column.ResultUsage() &&
			capture.Root.Binding.Provider.OrdinaryEquality() {
			decision := plan.DecideScan(costs, rows, fraction, capture.Address, capture.Name)
			if methods.NoSeqScan {
				decision.Method = plan.HashCandidates
			}
			return decision
		}
	}
	return full
}

// AdmitScan copies a detached decision onto this execution-owned source before
// a cursor/portal can retain it. Reopening that source never reads settings.
func AdmitScan(root plan.Node, source *Source) {
	admitScan(root, source, true)
}

func admitScan(root plan.Node, source *Source, topLevel bool) {
	if source == nil {
		return
	}
	source.btreeGiSTFilter = nil
	filter := HashQueryFilter(root)
	frame := uint32(1)
	if project, ok := root.(*plan.ProjectNode); ok && project.Frame != 0 {
		frame = project.Frame
	}
	indexes := source.Heap.HashIndexes
	bloom := source.Heap.BloomIndexes
	gist := source.BtreeGiSTIndexes
	if source.RowSecurity.Program != nil ||
		source.RowSecurity.Denied ||
		source.Input != nil ||
		source.Kind == SourceMaterialized ||
		source.Nested.Root != nil ||
		len(source.Heap.Own) != 0 ||
		source.Sources != nil {
		indexes = nil
		bloom = nil
		gist = nil
	}
	fraction := source.Planner.ScanFraction
	if fraction == 0 {
		fraction = 1
	} // Sources constructed without cursor admission are ordinary.
	methods := sourcePlannerMethods(source)
	source.Planner.ScanDecision = ChooseScan(filter, source.Ref, 1, frame, methods, source.Planner.Costs, source.Planner.Rows, fraction, indexes)
	source.Planner.ScanDecision = ChooseBloomScan(
		source.Planner.ScanDecision,
		filter,
		source.Ref,
		1,
		frame,
		methods,
		source.Planner.Costs,
		source.Planner.Rows,
		fraction,
		bloom,
	)
	if topLevel &&
		len(gist) != 0 &&
		source.Manifest.Ref == (ids.ObjectRef{}) &&
		source.Manifest.Checks == nil &&
		source.Locks == nil &&
		source.Heap.PartialMask == nil {
		if filter == nil {
			filter = BtreeGiSTQueryFilter(root)
		}
		source.Planner.ScanDecision = ChooseBtreeGiSTScan(source.Planner.ScanDecision, filter, source.Ref, 1, frame, methods, gist)
		if source.Planner.ScanDecision.Method == plan.BtreeGiSTCandidates {
			source.btreeGiSTFilter = filter
		}
	}
	source.trigramScan = nil
	if len(source.TrigramIndexes) != 0 && source.Kind == sourceHeap && source.Sources == nil && !source.Locks.RowMarked() {
		if host := source.LiveHost(); host != nil {
			if auth, _, err := host.RoutineAdmission(); err == nil {
				q := TrigramQueryFor(root, methods)
				if q.Source != nil && q.Source.Ref == source.Ref {
					decision, scan := ChooseTrigramScan(source.Planner.ScanDecision, q, auth, methods, source.TrigramIndexes)
					source.Planner.ScanDecision = decision
					if scan.strategy != 0 {
						source.trigramScan = &scan
					}
				}
			}
		}
	}
	source.ltreeArrayGiSTScan = nil
	if source.Planner.ScanDecision.Method == plan.FullScan &&
		len(source.LtreeArrayGiSTIndexes) != 0 &&
		source.Kind == sourceHeap &&
		source.Sources == nil &&
		!source.Locks.RowMarked() &&
		source.Heap.PartialMask == nil {
		if host := source.LiveHost(); host != nil {
			if auth, _, err := host.RoutineAdmission(); err == nil {
				if filter == nil {
					filter = BtreeGiSTQueryFilter(root)
				}
				decision, scan := ChooseLtreeArrayGiSTScan(source.Planner.ScanDecision, filter, source.Ref, 1, frame, auth, methods, source.LtreeArrayGiSTIndexes)
				source.Planner.ScanDecision = decision
				if scan.strategy != 0 {
					source.ltreeArrayGiSTScan = &scan
				}
			}
		}
	}
}
