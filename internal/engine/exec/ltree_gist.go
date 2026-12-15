package exec

import (
	"context"
	"fmt"
	"slices"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

type CapturedLtreeArrayGiSTIndex struct {
	Address    ids.ObjectAddress
	Name       string
	Definition *catalog.IndexDefinition
	Root       *storage.IndexRoot
	ReadLease  SourceReadLease
}

type ltreeArrayGiSTScan struct {
	filter    *plan.FilterNode
	index     ids.ObjectAddress
	column    int
	strategy  int16
	procedure *catalog.Procedure
	probe     plan.LtreeArrayGiSTProbe
}

func ltreeArrayGiSTAuthorized(auth RoutineAccess, proc *catalog.Procedure) bool {
	if proc == nil || !auth.Live() || auth.CatalogOwner == nil || auth.CatalogOwner.Sepgsql != nil {
		return false
	}
	p, err := routine.ValidateRoutineDescriptor(auth.Catalog, auth.Roles, proc)
	if err != nil || !p.Strict || p.SecurityDefiner || p.Configuration != nil || len(p.Body) != 0 || p.DeclarationBody != nil {
		return false
	}
	if p.Implementation != extension.StockLtree || extension.StockLtree.ValidateProcedure(auth.Catalog, p) != nil {
		return false
	}
	return auth.Check(access.Requirement{
		Object:     auth.Catalog.Domain().Ref(auth.Catalog.Epoch(), p.Address()),
		Privileges: authorization.ExecutePrivilege, RoutineACLOnly: true,
	}) == nil
}

// ChooseLtreeArrayGiSTScan selects an authenticated gist__ltree_ops signature
// scan for an eligible single-source bare operator filter when no earlier
// candidate method was chosen.
func ChooseLtreeArrayGiSTScan(
	current plan.ScanDecision,
	filter *plan.FilterNode,
	ref ids.ObjectRef,
	scope, frame uint32,
	auth RoutineAccess,
	methods settings.PlannerMethods,
	indexes []CapturedLtreeArrayGiSTIndex,
) (plan.ScanDecision, ltreeArrayGiSTScan) {
	if current.Method != plan.FullScan || methods.NoIndexScan || filter == nil || len(indexes) == 0 || !auth.Live() {
		return current, ltreeArrayGiSTScan{}
	}
	probe, ok := plan.LtreeArrayGiSTFilterProbe(filter, ref, scope, frame)
	if !ok {
		return current, ltreeArrayGiSTScan{}
	}
	call, ok := probe.Provider.(functions.LtreeArray)
	if !ok {
		return current, ltreeArrayGiSTScan{}
	}
	op, ok := auth.Catalog.Operator(probe.Operator.Address())
	if !ok || op != probe.Operator {
		return current, ltreeArrayGiSTScan{}
	}
	proc, ok := auth.Catalog.Procedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: op.Function})
	if !ok || proc.Address() != call.Ref.Address || !ltreeArrayGiSTAuthorized(auth, proc) {
		return current, ltreeArrayGiSTScan{}
	}
	for _, capture := range indexes {
		sidecar := capture.Root.LtreeArrayGiST
		if sidecar == nil {
			continue
		}
		for cIdx, col := range sidecar.Columns {
			b := col.Binding
			if b.Slot < 0 || b.Slot != probe.Column.Slot {
				continue
			}
			key := capture.Definition.Keys[b.Ordinal]
			if key.Derived != nil || key.Attribute != probe.Column.Origin.Address.SubID || b.Usage != probe.Column.ResultUsage() {
				continue
			}
			strategy, commuted, matched := extension.LtreeArrayGiSTStrategy(auth.Catalog, b.Class, op)
			if !matched || commuted != probe.Commuted {
				continue
			}
			decision := current
			decision.Method = plan.LtreeArrayGiSTCandidates
			decision.Index = capture.Address
			decision.IndexName = capture.Name
			return decision, ltreeArrayGiSTScan{
				filter:    filter,
				index:     capture.Address,
				column:    cIdx,
				strategy:  strategy,
				procedure: proc,
				probe:     probe,
			}
		}
	}
	return current, ltreeArrayGiSTScan{}
}

func (s *Source) admitLtreeArrayGiSTScan(root plan.Node, filter *plan.FilterNode, frame uint32, methods settings.PlannerMethods) {
	s.ltreeArrayGiSTScan = nil
	if s.Planner.ScanDecision.Method != plan.FullScan ||
		len(s.LtreeArrayGiSTIndexes) == 0 ||
		s.Kind != sourceHeap ||
		s.Sources != nil ||
		s.Locks.RowMarked() ||
		s.Heap.PartialMask != nil {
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
	if filter == nil {
		filter = BtreeGiSTQueryFilter(root)
	}
	decision, scan := ChooseLtreeArrayGiSTScan(s.Planner.ScanDecision, filter, s.Ref, 1, frame, auth, methods, s.LtreeArrayGiSTIndexes)
	s.Planner.ScanDecision = decision
	if scan.strategy != 0 {
		s.ltreeArrayGiSTScan = &scan
	}
}

func ltreeArrayGiSTFilterCandidates(ctx context.Context, state *State, n *plan.FilterNode, source *Source) (*candidateSelection, error) {
	state.CapturePlannerAdmission()
	if state.Methods.NoIndexScan ||
		source == nil ||
		source != state.Source ||
		source.ltreeArrayGiSTScan == nil ||
		source.ltreeArrayGiSTScan.filter != n ||
		source.Planner.ScanDecision.Method != plan.LtreeArrayGiSTCandidates ||
		source.Kind != sourceHeap ||
		source.Locks.RowMarked() ||
		source.View == nil ||
		source.Sources != nil ||
		source.RowSecurity.Program != nil ||
		source.RowSecurity.Denied ||
		source.Input != nil ||
		source.Nested.Root != nil ||
		len(source.Heap.Own) != 0 ||
		len(source.Heap.Repaired) != 0 ||
		source.Heap.PartialMask != nil {
		return nil, nil
	}
	if _, ok := n.Child.(*plan.SourceNode); !ok {
		return nil, nil
	}
	scan := source.ltreeArrayGiSTScan
	eval := state.Evaluation(ctx)
	if eval.routineSourceError != nil {
		return nil, ctx.Err()
	}
	auth, dependencies, err := RoutineInvocationAuthority(&eval)
	if err != nil || !ltreeArrayGiSTAuthorized(auth, scan.procedure) {
		return nil, ctx.Err()
	}
	if CheckRecipeRoutineDescriptor(&eval, auth, dependencies, scan.procedure) != nil {
		return nil, ctx.Err()
	}
	rhs, ok, err := plan.QueryPredicateProofValue(&eval, scan.probe.Value)
	if !ok || err != nil {
		return nil, ctx.Err()
	}
	for i := range source.LtreeArrayGiSTIndexes {
		capture := &source.LtreeArrayGiSTIndexes[i]
		if capture.Address != scan.index || capture.Root == nil || capture.Root.LtreeArrayGiST == nil {
			continue
		}
		sidecar := capture.Root.LtreeArrayGiST
		if scan.column < 0 || scan.column >= len(sidecar.Columns) {
			return nil, nil
		}
		col := &sidecar.Columns[scan.column]
		if len(col.Signatures) != len(capture.Root.Entries) {
			return nil, nil
		}
		compiled, usable, err := sqltype.CompileLtreeArrayProbe(ctx, scan.strategy, rhs, col.Binding.Siglen)
		if err != nil {
			return nil, err
		}
		if !usable {
			return nil, ctx.Err()
		}
		selection := &candidateSelection{
			GiST:        capture.Root,
			Occurrences: []int{},
			Simple:      true,
			Index:       source.Ref.Domain().Ref(source.Ref.Epoch, capture.Address),
		}
		if host := source.LiveHost(); host != nil {
			selection.Access = host.CaptureIndexAccess(selection.Index)
		}
		selection.Access.Record(1, 0, 0)
		if len(col.Signatures) != 0 && capture.ReadLease != nil {
			capture.ReadLease.Open()
		}
		for idx, sig := range col.Signatures {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if !compiled.Matches(sig) {
				continue
			}
			entry := capture.Root.Entries[idx]
			if entry.Position < 0 || entry.Position >= len(source.Heap.Committed) {
				return nil, fmt.Errorf("stuntgres: invalid ltree array GiST candidate position")
			}
			row := source.Heap.Committed[entry.Position]
			if row.Row != entry.Row || row.Version != entry.Version {
				return nil, fmt.Errorf("stuntgres: invalid ltree array GiST candidate identity")
			}
			ordinal := entry.Position
			if source.Heap.Visible != nil {
				var found bool
				ordinal, found = slices.BinarySearch(source.Heap.Visible, entry.Position)
				if !found {
					return nil, fmt.Errorf("stuntgres: incomplete ltree array GiST candidate visibility")
				}
			}
			selection.Occurrences = append(selection.Occurrences, ordinal)
			selection.Access.Record(0, 1, 0)
		}
		return selection, ctx.Err()
	}
	return nil, nil
}
