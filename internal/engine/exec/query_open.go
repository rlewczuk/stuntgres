package exec

import (
	"context"
	"fmt"
	"time"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

func OpenNode(ctx context.Context, state *State, node plan.Node) (Stage, error) {
	return openQueryNode(ctx, state, node, false)
}

func openQueryNode(ctx context.Context, state *State, node plan.Node, deferSourceRead bool) (Stage, error) {
	state.sharedDeferral()
	state.CaptureAsyncAdmission()
	state.inheritCTEs()
	observer, _ := ctx.Value(observationKey{}).(*Observation)
	if state.observation == nil {
		state.observation = observer
	} else if observer != state.observation {
		observer = state.observation
		ctx = context.WithValue(ctx, observationKey{}, observer)
	}
	var record *stageObservation
	var started time.Time
	if observer != nil && !observer.presentationOnly {
		identity := node
		if join, ok := node.(*plan.JoinNode); ok && join.ScanOwner != nil {
			identity = join.ScanOwner
		}
		if aliases, _ := ctx.Value(observationAliasesKey{}).(map[plan.Node]plan.Node); aliases[node] != nil {
			identity = aliases[node]
		}
		identity = observer.canonical(identity)
		record = observer.stage(identity)
		if _, source := node.(*plan.SourceNode); source && observer.logicalAccesses {
			record.baseSource = true
		}
		if eagerObservationNode(node) {
			record.entered, record.loops = true, 1
		}
		if observer.timing {
			started = time.Now()
		}
	}
	out, err := openRetainedQueryNode(ctx, state, node, deferSourceRead)
	if record != nil && err == nil {
		if observer.timing {
			record.elapsed = time.Since(started)
		}
		if _, project := node.(*plan.ProjectNode); project {
			out.projection = record
		} else {
			out.observations = append(out.observations, record)
		}
	}
	return out, err
}

func openRetainedQueryNode(ctx context.Context, state *State, node plan.Node, deferSourceRead bool) (out Stage, err error) {
	defer func() { out.Retain = state.Retain }()
	if err := ctx.Err(); err != nil {
		return Stage{}, err
	}
	if replacement, selected, failure := tryOpenForeignQuery(ctx, state, node); selected || failure != nil {
		return replacement, failure
	}
	switch n := node.(type) {
	case *plan.NamedRelationScanNode:
		host := state.Source.LiveHost()
		if host == nil {
			return Stage{}, fmt.Errorf("stuntgres: missing named relation invocation")
		}
		source, err := host.OpenNamedRelation(n.Name, n.QuerySchema)
		if err != nil {
			return Stage{}, err
		}
		source.Host, source.Authority = state.Source.Host, state.Source.Authority
		EstablishSourcePresence(source, n.PresenceSlot)
		return Stage{Source: source, Columns: n.Schema()}, nil
	case *plan.FunctionFromNode:
		return OpenFunctionFromNode(ctx, state, n)
	case *plan.SetProjectNode:
		return OpenSetProjectNode(ctx, state, n)
	case *plan.WindowNode:
		return openWindowNode(ctx, state, n)
	case *plan.SetNode:
		return OpenSetNode(ctx, state, n)
	case *plan.RecursiveUnionNode:
		return openRecursiveUnion(ctx, state, n)
	case *plan.WorktableScanNode:
		return openWorktableScan(ctx, state, n)
	case *plan.LimitNode:
		return OpenLimitNode(ctx, state, n)
	case *plan.EvaluationNode:
		return OpenEvaluationNode(ctx, state, n)
	case *plan.RowLockNode:
		return openRowLockNode(ctx, state, n)
	case *plan.JoinNode:
		return OpenJoinNode(ctx, state, n)
	case *plan.DistinctNode:
		return openDistinctNode(ctx, state, n)
	case *plan.DistinctOnNode:
		return openDistinctOnNode(ctx, state, n)
	case *plan.DerivedNode:
		return OpenDerivedNode(ctx, state, n)
	case *plan.AggregateNode:
		return openAggregateNode(ctx, state, n)
	case *plan.ValuesNode:
		return openRetainedValuesNode(state, n)
	case *plan.SingletonNode:
		if state.Source == nil {
			return Stage{}, fmt.Errorf("stuntgres: missing singleton statement source")
		}
		source := &Source{Kind: SourceSingleton, Authority: state.Source.Authority, Host: state.Source.Host, Locks: state.Source.Locks}
		return Stage{Source: source, Columns: n.Schema()}, nil
	case *plan.SourceNode:
		if n.Sample != nil {
			return openSampleStage(ctx, state, n)
		}
		return openRelationSource(ctx, state, n, deferSourceRead)
	case *plan.FilterNode:
		return openRetainedFilterNode(ctx, state, n)
	case *plan.SortNode:
		return openRetainedSortNode(ctx, state, n)
	case *plan.ProjectNode:
		return openRetainedProjectNode(ctx, state, n)
	default:
		return Stage{}, fmt.Errorf("stuntgres: invalid logical query node")
	}
}

// openRetainedValuesNode is the *plan.ValuesNode case of openRetainedQueryNode.
func openRetainedValuesNode(state *State, n *plan.ValuesNode) (Stage, error) {
	if state.Source == nil {
		return Stage{}, fmt.Errorf("stuntgres: invalid VALUES query source")
	}
	source := &Source{Flat: FlatRows{Width: len(n.Schema())}, Kind: SourceMaterialized, Authority: state.Source.Authority}
	EstablishSourcePresence(source, n.PresenceSlot)
	out := Stage{Source: source, Columns: n.Schema(), Selection: []int{}}
	evaluation := state.Evaluation(nil)
	evaluation.Context = nil
	out.Reset = func(ctx context.Context, out *Stage) (bool, error) {
		source.resetFlat()
		out.Selection, out.Done = out.Selection[:0], false
		return true, ctx.Err()
	}
	out.Produce = func(ctx context.Context, out *Stage) (bool, error) {
		defer func() { evaluation.Context = nil }()
		i := source.Flat.Count
		if i == len(n.Rows) {
			return false, nil
		}
		evaluation.setContext(ctx)
		start := len(source.Flat.Values)
		committed := false
		defer func() {
			if !committed {
				clear(source.Flat.Values[start:])
				source.Flat.Values = source.Flat.Values[:start]
			}
		}()
		for j, expr := range n.Rows[i] {
			if err := sampleCheckpoint(ctx); err != nil {
				return false, err
			}
			value, err := expr.Eval(&evaluation)
			if err != nil {
				return false, err
			}
			if err := ValidateProducedValue(value, n.Schema()[j].Usage); err != nil {
				return false, err
			}
			if err := sampleCheckpoint(ctx); err != nil {
				return false, err
			}
			source.Flat.Values = append(source.Flat.Values, value)
		}
		out.Selection = append(out.Selection, i)
		source.Flat.Count++
		committed = true
		return true, nil
	}
	return out, nil
}

// openRetainedFilterNode is the *plan.FilterNode case of openRetainedQueryNode.
func openRetainedFilterNode(ctx context.Context, state *State, n *plan.FilterNode) (Stage, error) {
	evaluation := state.Evaluation(ctx)
	defer func() { evaluation.Context = nil }()
	rejects, err := QueryPredicateRejectsAll(&evaluation, n.Predicate)
	if err != nil {
		return Stage{}, err
	}
	// HAVING rejection follows ordered-set finalization, including direct
	// side effects/errors on empty global input. This is a local aggregate
	// frontier, not a reason to force unrelated derived/WHERE producers.
	finalizesOrderedSet := false
	if aggregate, ok := n.Child.(*plan.AggregateNode); ok {
		for _, call := range aggregate.Calls {
			if _, ordered := call.Provider.(functions.OrderedAggregate); ordered {
				finalizesOrderedSet = true
				break
			}
		}
	}
	if rejects && !finalizesOrderedSet && !queryHasMandatoryPhysicalFrontier(n.Child, state.Source) {
		// Only child-reachable consumed physical marks require the eager
		// input frontier. Unrelated semantic context, identity-only manifests
		// and unopened opaque CTE bodies do not demand this child.
		source := &Source{
			Flat: FlatRows{
				Width: len(n.Schema()),
			},
			Kind:      SourceMaterialized,
			Authority: state.Source.Authority,
			Host:      state.Source.Host,
			Locks:     state.Source.Locks,
		}
		return Stage{Source: source, Columns: n.Schema()}, nil
	}
	if join, ok := n.Child.(*plan.JoinNode); ok && !queryHasMandatoryPhysicalFrontier(n.Child, state.Source) {
		if state.associationFilter(n) {
			proof := plan.JoinAssociationProof{Plain: state.associationPlain, AdmittedCall: state.associationCall}
			if associated := plan.AssociateJoinPrefix(join, n.Predicate, proof); associated != nil {
				defer admitPgBuffercacheOccupied(state, n.Child, n.Predicate, 0, evaluation.Frame)()
				defer qualifyInputs(state, n.Child, n.Predicate)()
				return OpenNode(ctx, state, associated)
			}
		}
		// A function right input always admits its predecessor rows
		// first. Other inputs do so only in plain reads: locking and
		// identity reads keep the post-join filter order.
		_, function := join.Right.(*plan.FunctionFromNode)
		if function || !retainsQueryIdentity(state) {
			proof := plan.JoinAssociationProof{}
			if state.associationContext() {
				proof.AdmittedCall = state.joinRestrictionCall
			}
			if restricted := proof.Restrict(join, n.Predicate); restricted != nil {
				// Keep canonical/view literal paths intact. Only this
				// execution filters left rows before the join. EPQ instead
				// retains its captured, identity-keyed topology even after
				// its physical locking frontier has been cleared.
				defer admitPgBuffercacheOccupied(state, n.Child, n.Predicate, 0, evaluation.Frame)()
				defer qualifyInputs(state, n.Child, n.Predicate)()
				return OpenNode(ctx, state, restricted)
			}
		}
	}
	AdmitPGSequencesPredicate(n.Child, state.Source, n.Predicate, 0, evaluation.Frame)
	restoreBuffercache := admitPgBuffercacheOccupied(state, n.Child, n.Predicate, 0, evaluation.Frame)
	restore := qualifyInputs(state, n.Child, n.Predicate)
	child, err := openQueryNode(ctx, state, n.Child, true)
	restore()
	restoreBuffercache()
	if err != nil {
		return Stage{}, err
	}
	branches, err := selectQueryBranches(ctx, state, n, &child)
	if err != nil {
		child.Close()
		return Stage{}, err
	}
	rangeProbe, rangePending := btreeXIDRangeProbe(state, n, &child, &evaluation)
	rangePending = rangePending && !branches.selection.Applied
	var lookup plan.BtreeLookup
	lookupPending := false
	if !rangePending && !branches.selection.Applied {
		lookup, lookupPending = btreeLookupPlan(state, n, &child, &evaluation)
	}
	if !rangePending && !lookupPending {
		child.beginRead()
	}
	var candidates *candidateSelection
	keyed := false
	if !branches.selection.Applied && !sampledSource(n.Child) {
		candidates, err = hashFilterCandidates(ctx, state, n, child.Source)
		if err != nil {
			child.Close()
			return Stage{}, err
		}
		if candidates == nil {
			candidates, err = trigramFilterCandidates(ctx, state, n, child.Source)
			if err != nil {
				child.Close()
				return Stage{}, err
			}
		}
		if candidates == nil {
			candidates, err = bloomFilterCandidates(ctx, state, n, child.Source)
			if err != nil {
				child.Close()
				return Stage{}, err
			}
		}
		if candidates == nil {
			candidates, err = btreeGiSTFilterCandidates(ctx, state, n, &child)
			if err != nil {
				child.Close()
				return Stage{}, err
			}
		}
		if candidates == nil {
			candidates, err = intarrayGiSTFilterCandidates(ctx, state, n, child.Source)
			if err != nil {
				child.Close()
				return Stage{}, err
			}
		}
		if candidates == nil {
			candidates, err = ltreeArrayGiSTFilterCandidates(ctx, state, n, child.Source)
			if err != nil {
				child.Close()
				return Stage{}, err
			}
		}
		if candidates == nil {
			candidates, err = catalogRootCandidates(ctx, state, n, &child)
			if err != nil {
				child.Close()
				return Stage{}, err
			}
			keyed = candidates != nil
		}
	}
	if candidates != nil && (rangePending || lookupPending) {
		rangePending, lookupPending = false, false
		child.beginRead()
	}
	qualification := NewQualification(n.Predicate)
	out := ProducingStage(&child, n.Schema())
	out.HashCandidates = candidates
	baseReset := out.Reset
	out.Reset = func(ctx context.Context, out *Stage) (bool, error) {
		changed, err := baseReset(ctx, out)
		if err != nil {
			return false, err
		}
		if changed {
			if selection := out.HashCandidates; rangePending || lookupPending || selection != nil && selection.BtreeRangeName != "" {
				// Replaced rows cannot reuse the old proof or its ordinals.
				// Defer the ordinary read until the next actual pull.
				rangeProbe, lookupPending = plan.BtreeXIDComparison{}, false
				rangePending = true
				out.HashCandidates = nil
			}
			branches, err = selectQueryBranches(ctx, state, n, &child)
			if err != nil {
				return false, err
			}
			// Captured candidate ordinals belong to the child's previous rows.
			if branches.selection.Applied || keyed || out.HashCandidates != nil && (out.HashCandidates.Bloom != nil || out.HashCandidates.GiST != nil || out.HashCandidates.Trigram != nil || out.HashCandidates.IntarrayGiST != nil) {
				out.HashCandidates = nil
			}
		} else {
			branches.position = 0
		}
		if n.Predicate.Properties().Volatility == expr.Volatile {
			if !changed {
				if _, err := child.Rewind(ctx); err != nil {
					return false, err
				}
			}
			out.Selection, out.CacheOccurrences, out.Done = out.Selection[:0], out.CacheOccurrences[:0], false
			if out.HashCandidates != nil {
				out.HashCandidates.Position = 0
			}
			return true, nil
		}
		return changed, nil
	}
	out.Produce = func(ctx context.Context, out *Stage) (bool, error) {
		defer func() { evaluation.Context = nil }()
		for {
			if err := ctx.Err(); err != nil {
				return false, err
			}
			if lookupPending {
				lookupPending = false
				var started time.Time
				if len(child.observations) != 0 && child.observations[0].timing {
					started = time.Now()
				}
				evaluation.setContext(ctx)
				selected, err := btreeLookupCandidates(ctx, child.Source, lookup, &evaluation)
				if err != nil {
					return false, err
				}
				out.HashCandidates = selected
				if selected != nil {
					child.observeBtreeRangeProbe(selected.BtreeRangeName, started)
				}
				if selected == nil || len(selected.Occurrences) != 0 {
					child.beginRead()
				}
			}
			if rangePending {
				rangePending = false
				if rangeProbe.Comparison.RoutineReference != nil {
					var started time.Time
					if len(child.observations) != 0 && child.observations[0].timing {
						started = time.Now()
					}
					evaluation.setContext(ctx)
					selected, err := btreeXIDRangeCandidates(ctx, state.Methods, child.Source, rangeProbe, &evaluation)
					if err != nil {
						return false, err
					}
					out.HashCandidates = selected
					if selected != nil {
						child.observeBtreeRangeProbe(selected.BtreeRangeName, started)
					}
				}
				if selected := out.HashCandidates; selected == nil || len(selected.Occurrences) != 0 {
					child.beginRead()
				}
			}
			var i int
			if candidates := out.HashCandidates; candidates != nil {
				var present bool
				i, present = candidates.next(&child)
				if !present {
					return false, ctx.Err()
				}
			} else {
				var present bool
				var err error
				i, present, err = branches.next(ctx, &child)
				if err != nil || !present {
					return present, err
				}
			}
			if mask := child.Source.Heap.PartialMask; mask != nil {
				row := child.Source.VersionAt(child.Source.RawIndex(child.Index(i)))
				if !PartialMaskContains(mask, row) {
					continue
				}
			}
			evaluation.setContext(ctx)
			evaluation.BindQueryRow(child.Source, child.Index(i))
			matches, err := qualification.matches(&evaluation, state.deferring())
			if err != nil {
				return false, err
			}
			if matches {
				RetainOccurrence(out, &child, i)
				return true, ctx.Err()
			}
		}
	}
	return out, nil
}

// openRetainedSortNode is the *plan.SortNode case of openRetainedQueryNode.
func openRetainedSortNode(ctx context.Context, state *State, n *plan.SortNode) (out Stage, err error) {
	if n.PresenceOnly {
		return OpenNode(ctx, state, n.Child)
	}
	var child Stage
	child, err = OpenNode(ctx, state, n.Child)
	if err != nil {
		return Stage{}, err
	}
	child, err = SettlePendingQueryMarks(ctx, state, n.Child, child)
	if err != nil {
		return Stage{}, err
	}
	transferred := false
	defer func() {
		if !transferred {
			closeErr := child.Close()
			_, exhausted := err.(*sampleBudget)
			if closeErr != nil && (err == nil || exhausted) {
				out, err = Stage{}, closeErr
			}
		}
	}()
	indexed, err := trigramSortCandidates(ctx, state, n, child.Source)
	if err != nil {
		return Stage{}, err
	}
	if indexed != nil {
		// Use the retained GiST entries as the sort's physical input. Distances,
		// secondary keys and NULL placement still belong to the ordinary sorter.
		child.Selection = indexed.Occurrences
		for range child.Selection {
			if err := sampleCheckpoint(ctx); err != nil {
				return Stage{}, err
			}
			indexed.next(&child)
		}
	} else if err := child.Drain(ctx); err != nil {
		return Stage{}, err
	}
	if child.Selection == nil {
		child.Selection = make([]int, child.Count())
		for i := range child.Selection {
			if err := sampleCheckpoint(ctx); err != nil {
				return Stage{}, err
			}
			child.Selection[i] = i
			if child.scanRange {
				child.Selection[i] += child.scanStart
			}
		}
	}
	if n.CacheWidth != 0 {
		child.CacheWidth = n.CacheWidth
		child.CacheOccurrences = nil
		child.OrderValues = make([]sqltype.Value, child.Count()*n.CacheWidth)
		child.Permutation = make([]int, child.Count())
		evaluation := state.Evaluation(ctx)
		for i := range child.Count() {
			if err := sampleCheckpoint(ctx); err != nil {
				return Stage{}, err
			}
			child.Permutation[i] = i
			evaluation.BindQueryRow(child.Source, child.Selection[i])
			for _, key := range n.Keys {
				if err := sampleCheckpoint(ctx); err != nil {
					return Stage{}, err
				}
				if key.Cache < 0 || child.OrderValues[i*n.CacheWidth+key.Cache].Type() != nil {
					continue
				}
				value, err := key.Expression.Eval(&evaluation)
				if err != nil {
					return Stage{}, err
				}
				if value.Type() != key.Expression.ResultUsage().Type {
					return Stage{}, fmt.Errorf("stuntgres: invalid ordering value")
				}
				child.OrderValues[i*n.CacheWidth+key.Cache] = value
				if err := sampleCheckpoint(ctx); err != nil {
					return Stage{}, err
				}
			}
		}
		for i := range child.Count() {
			evaluation.BindQueryRow(child.Source, child.Selection[i])
			for j, expr := range n.Outputs {
				value, err := expr.Eval(&evaluation)
				if err != nil {
					return Stage{}, err
				}
				if err := sampleCheckpoint(ctx); err != nil {
					return Stage{}, err
				}
				child.OrderValues[i*n.CacheWidth+n.CacheWidth-len(n.Outputs)+j] = value
			}
		}
	}
	if state.deferring() {
		if err := settleSortInput(ctx, state, n, &child); err != nil {
			return Stage{}, err
		}
	}
	indices := child.Selection
	if child.Permutation != nil {
		indices = child.Permutation
	}
	input := state.Input
	// This is allocation-only demand selection. State.Evaluation remains
	// the sole catalog-precedence and source-validation owner.
	active := state.RoutineInitialization.Active() || state.ClosedEvaluation != nil && state.ClosedEvaluation.Routines.owner.Active()
	var header, view, outer catalog.Read
	if state.Source != nil {
		if authority := state.Source.Authority; authority != nil {
			active = active || authority.RoutineInitialization.Active()
			header = authority.RoutineCatalog
		}
		if state.Source.View != nil {
			view = state.Source.View.Catalog()
		}
	}
	if state.Outer != nil {
		outer = state.Outer.Catalog
	}
	for _, read := range [3]catalog.Read{header, view, outer} {
		if owner := read.CatalogOwner(); owner != nil && owner.Sepgsql != nil {
			active = true
		}
	}
	if active {
		// The comparator borrows the same admitted source as expressions.
		// A bare statement environment has no actual support entry boundary.
		evaluation := state.Evaluation(ctx)
		input = evaluation.FunctionInput()
	}
	err = MergeQueryIndices(ctx, indices, func(a, b int) (int, error) {
		leftIndex, rightIndex := a, b
		var leftValues, rightValues []sqltype.Value
		if child.Permutation != nil {
			leftIndex, rightIndex = child.Selection[a], child.Selection[b]
			leftValues = child.OrderValues[a*n.CacheWidth : (a+1)*n.CacheWidth]
			rightValues = child.OrderValues[b*n.CacheWidth : (b+1)*n.CacheWidth]
		}
		return CompareQueryOrder(ctx, n.Keys, input,
			QuerySortRow{Source: child.Source, Index: leftIndex, values: leftValues},
			QuerySortRow{Source: child.Source, Index: rightIndex, values: rightValues})
	})
	transferred = err == nil
	child.Reset = nil
	// The input frontier was consumed by the blocking sort. Its records
	// must not follow the sorted output's independently demanded frontier.
	child.observations = nil
	child.physicalScan = false // Sorted occurrence replay is not another heap scan.
	child.projection = nil
	return child, err
}

// openRetainedProjectNode is the *plan.ProjectNode case of openRetainedQueryNode.
func openRetainedProjectNode(ctx context.Context, state *State, n *plan.ProjectNode) (Stage, error) {
	// Admission belongs to this synchronous root opening, not the caller lifetime.
	caller := state
	admission, root := state.associationAdmission, state.associationRoot
	defer func() {
		caller.associationAdmission, caller.associationRoot = admission, root
	}()
	state.admitAssociation(n)
	if n.RuleInvocation {
		local := *state
		local.Outer = state.Invocation
		local.inheritAsyncAdmission(state)
		state = &local
	}
	if !state.IdentityReads {
		state.IdentityReads = QueryHasIdentityReads(n)
	}
	if err := captureQueryXmax(n, state.Source); err != nil {
		return Stage{}, err
	}
	var owner *CTEInvocation
	if n.CTEOwner {
		state.membershipOwner()
		owner = &CTEInvocation{Frame: n.Frame, Parent: state.Ctes, State: *state}
		owner.State.inheritAsyncAdmission(state)
		state.Ctes = owner
	}
	if n.Frame != 0 {
		state.Frame = n.Frame
	}
	project, whole, lateral := state.project, state.whole, state.lateral
	state.openProjectDemand(n)
	defer func() { state.project, state.whole, state.lateral = project, whole, lateral }()
	child, err := OpenNode(ctx, state, n.Child)
	if err != nil {
		if owner != nil {
			_ = owner.Close()
		}
		return Stage{}, err
	}
	child.Columns = n.Schema()
	child.Expressions = n.Expressions
	child.Evaluation = state.Evaluation(nil)
	child.Evaluation.Context = nil
	if owner != nil {
		finish := child.Finish
		child.Finish = func() error {
			var first error
			if finish != nil {
				first = finish()
			}
			if failure := owner.Close(); first == nil {
				first = failure
			}
			return first
		}
	}
	return child, nil
}

func openRelationSource(ctx context.Context, state *State, n *plan.SourceNode, deferSourceRead bool) (Stage, error) {
	child, err := initializeRelationSource(ctx, state, n)
	if err != nil {
		return Stage{}, err
	}
	if !deferSourceRead || child.Source == nil || len(child.Source.Heap.BtreeXIDIndexes) == 0 && len(child.Source.Heap.BtreeLookup.Indexes) == 0 {
		child.beginRead()
	}
	return child, nil
}

// Initialization retains ordinary dispatch, identity and security setup without
// treating an unconsumed sampled source as a storage read.
func initializeRelationSource(ctx context.Context, state *State, n *plan.SourceNode) (Stage, error) {
	source := state.Source
	if source != nil && source.Sources != nil {
		if n.Occurrence < 0 || n.Occurrence >= len(source.Sources) {
			return Stage{}, fmt.Errorf("stuntgres: invalid query occurrence")
		}
		source = source.Sources[n.Occurrence]
	}
	if source == nil || source.Ref != n.Ref && (source.Manifest.Ref == (ids.ObjectRef{}) || source.Manifest.Ref != n.Ref) {
		return Stage{}, fmt.Errorf("stuntgres: invalid query source target")
	}
	EstablishSourcePresence(source, n.PresenceSlot)
	if source.Foreign != nil {
		return OpenForeignStage(ctx, state, source, n)
	}
	for _, segment := range source.Inheritance.Segments {
		if segment.Prefix.Foreign != nil {
			return openForeignHierarchy(ctx, state, source, n)
		}
	}
	if source.PGSequences != nil {
		return openPGSequencesStage(state, source, n.Schema()), nil
	}
	if source.Input != nil || source.Nested.Root != nil {
		return openSourceStage(ctx, state, source, n.Schema(), n)
	}
	if source.Anonymous == nil {
		if source.View == nil {
			return Stage{}, fmt.Errorf("stuntgres: missing query source")
		}
		data := source.View.Data()
		if source.Ref.Domain() != data.Catalog.CatalogOwner().Domain || source.Ref.Epoch != data.Catalog.Epoch() {
			return Stage{}, fmt.Errorf("stuntgres: invalid query source target")
		}
	}
	child := Stage{Source: source, Columns: n.Schema(), readSource: true, scanRange: state.ScanRange, scanStart: state.ScanStart, scanEnd: state.scanEnd}
	if source.Anonymous == nil && source.LiveHost() != nil {
		scan := RelationScan{source: source}
		scan.local = state.scanCounts
		if state.ScanRange {
			scan.rangeStart = state.ScanStart
			scan.ordinary.fetched = state.ScanStart
		}
		child.scan = &scan
	}
	child.physicalScan = source.View != nil && source.Kind != SourceMaterialized && source.Anonymous == nil
	if source.RowSecurity.Program != nil {
		child = openRowSecurityStage(ctx, state, child)
		// The wrapper retains the same physical source. Hierarchy activation
		// stays with its inner stage's reached-segment flags.
		child.readSource = source.Inheritance.Segments == nil
	}
	return child, nil
}
