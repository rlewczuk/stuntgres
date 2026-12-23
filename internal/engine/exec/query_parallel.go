package exec

import (
	"context"
	"fmt"
	"runtime"
	"sync"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/engine/statistics"
	"stuntgres/internal/sqltype"
)

// Positive permission belongs only to the eager top-level SELECT entry. Generic
// finalization remains serial for writes, cursors, nested queries and controls.
func FinalizeSelect(ctx context.Context, root plan.Node, source *Source, parameters []sqltype.Value, ceiling int) (RowResult, int, error) {
	// A support body borrows synchronous invocation ownership. Its nonterminal
	// SELECT must not fan out that lexical gate token to other goroutines.
	if ceiling < 2 || InParallelOperation(ctx) || WithinSQLInvocation(ctx) {
		return Finalize(ctx, root, source, parameters)
	}
	// Trusted routine overrides are physical-session lexical state. Select the
	// existing serial owner before any aggregate/foreign/query fanout captures.
	if source != nil {
		if source.View != nil {
			if owner := source.View.Catalog().CatalogOwner(); owner != nil &&
				owner.Sepgsql != nil &&
				(owner.Sepgsql.AnyTrustedTransitions() || nativeBodyInitializationRequired(root)) {
				return Finalize(ctx, root, source, parameters)
			}
		} else if host := source.LiveHost(); host != nil {
			auth, _, err := host.RoutineAdmission()
			if err != nil {
				return nil, 0, err
			}
			if auth.CatalogOwner != nil &&
				auth.CatalogOwner.Sepgsql != nil &&
				(auth.CatalogOwner.Sepgsql.AnyTrustedTransitions() || nativeBodyInitializationRequired(root)) {
				return Finalize(ctx, root, source, parameters)
			}
		}
	}
	// Worker sources cannot open GiST candidates. Use the same admission for
	// the worker gate and the serial producer, not just the presence of a root.
	AdmitScan(root, source)
	workers := QueryParallelWorkers(ceiling, source.Count())
	methods := sourcePlannerMethods(source)
	if queryUsesBtreeLookup(root, source, methods) {
		return finalizeAdmittedQuery(ctx, root, source, parameters, 0)
	}
	if aggregate, eligible := ParallelAggregatePlan(root, source); !methods.NoHashAgg &&
		eligible &&
		workers >= 2 &&
		plan.LocalParallelCheaper(source.Planner.Costs, source.Planner.Rows, source.Planner.Columns, workers) {
		return FinalizeParallelAggregate(ctx, root, aggregate, source, parameters, workers)
	}
	if source != nil && source.Foreign != nil && source.Anonymous != nil && len(source.Anonymous) == 0 {
		if _, ok := source.Foreign.Wrapper.(catalog.ForeignParallelScanProvider); ok {
			if _, _, eligible := parallelQueryGraph(root, source); eligible {
				return finalizeAdmittedQuery(ctx, root, source, parameters, min(ceiling, max(2, runtime.GOMAXPROCS(0))))
			}
		}
	}
	project, ordered, eligible := ParallelQueryPlan(root, source)
	if !eligible ||
		workers < 2 ||
		ordered != nil && methods.NoGatherMerge ||
		source.Foreign == nil && !plan.LocalParallelCheaper(source.Planner.Costs, source.Planner.Rows, source.Planner.Columns, workers) {
		return finalizeAdmittedQuery(ctx, root, source, parameters, 0)
	}
	return FinalizeParallelQuery(ctx, project, ordered, source, parameters, workers)
}

func QueryParallelWorkers(ceiling, count int) int {
	return min(ceiling, count, max(2, runtime.GOMAXPROCS(0)))
}

func ParallelQueryPlan(root plan.Node, source *Source) (*plan.ProjectNode, *plan.SortNode, bool) {
	if source == nil || source.View == nil || source.Foreign != nil || source.Anonymous != nil {
		return nil, nil, false
	}
	view := source.View.Catalog()
	d, ok := view.Descriptor(source.Ref.Address)
	relation, table := d.(*catalog.Relation)
	if !ok || !table || relation.RelationKind != catalog.TableRelation {
		return nil, nil, false
	}
	ns, ok := view.Descriptor(relation.Namespace())
	namespace, namespaceOK := ns.(*catalog.Namespace)
	if !ok || !namespaceOK || namespace.Temporary != (ids.SessionToken{}) {
		return nil, nil, false
	}
	return parallelQueryGraph(root, source)
}

// One audited local expression/shape gate is shared by physical and foreign
// dispatch. A captured foreign source has no physical View and starts empty.
func parallelQueryGraph(root plan.Node, source *Source) (*plan.ProjectNode, *plan.SortNode, bool) {
	project, ok := root.(*plan.ProjectNode)
	if !ok ||
		source == nil ||
		project.CTEOwner ||
		project.HasTargetSet ||
		project.FrozenValues ||
		source.Sources != nil ||
		source.Manifest.Ref != (ids.ObjectRef{}) ||
		source.Locks != nil ||
		source.Lineage != nil ||
		source.Nested.Inherited.Mode != 0 ||
		source.Heap.HashIndexes != nil ||
		source.Heap.BloomIndexes != nil ||
		source.IntarrayGiSTIndexes != nil ||
		source.TrigramIndexes != nil ||
		source.LtreeArrayGiSTIndexes != nil ||
		source.Planner.ScanDecision.Method == plan.BtreeGiSTCandidates ||
		source.Heap.PartialMask != nil ||
		source.Inheritance.Segments != nil ||
		source.Kind == SourceSingleton ||
		source.RowSecurity.Denied ||
		source.RowSecurity.Program != nil ||
		source.PGSequences != nil ||
		source.Kind == SourceMaterialized ||
		source.Input != nil ||
		source.Nested.Root != nil ||
		source.Nested.Inputs != nil ||
		source.Nested.Stage != nil ||
		source.Kind == SourceWindow ||
		source.Join.Left != nil ||
		source.Join.Right != nil ||
		source.Scratch != nil ||
		source.Layout != nil ||
		source.Identity.Versions != nil ||
		source.Join.invocationLineage != nil ||
		(source.Anonymous != nil && (source.Foreign == nil || len(source.Anonymous) != 0)) {
		return nil, nil, false
	}
	frame := project.Frame
	if frame == 0 {
		frame = 1
	}
	safe := func(expr expr.Expr) bool { return ParallelQueryExpression(expr, frame, len(project.Child.Schema())) }
	for _, expr := range project.Expressions {
		if !safe(expr) {
			return nil, nil, false
		}
	}
	for _, expr := range project.AnalysisExpressions {
		if !safe(expr) {
			return nil, nil, false
		}
	}
	node := project.Child
	var ordered *plan.SortNode
	if sort, ok := node.(*plan.SortNode); ok {
		if sort.PresenceOnly {
			return nil, nil, false
		}
		ordered, node = sort, sort.Child
		for _, key := range sort.Keys {
			if !safe(key.Expression) {
				return nil, nil, false
			}
		}
		for _, expr := range sort.Outputs {
			if !safe(expr) {
				return nil, nil, false
			}
		}
	}
	if filter, ok := node.(*plan.FilterNode); ok {
		if !safe(filter.Predicate) {
			return nil, nil, false
		}
		node = filter.Child
	}
	leaf, ok := node.(*plan.SourceNode)
	if !ok || leaf.Sample != nil || leaf.Ref != source.Ref || leaf.Occurrence != source.Identity.Occurrence {
		return nil, nil, false
	}
	return project, ordered, true
}

// This is deliberately not a volatility classifier. Unknown evaluators, virtual
// recipes, subqueries and session/sequence functions fall back to serial. Basic
// scalar providers below operate on immutable datums and worker-local frames.
func ParallelQueryExpression(bound expr.Expr, frame uint32, width int) bool {
	return parallelQueryExpression(bound, frame, width, false)
}

func parallelQueryExpression(bound expr.Expr, frame uint32, width int, grouped bool) bool {
	if bound == nil {
		return true
	}
	switch e := bound.(type) {
	case plan.LiteralExpr, plan.ParameterExpr, plan.CachedOrderExpr:
		return true
	case plan.ColumnExpr:
		return e.Virtual == nil && !e.MergeSource && e.Scope == 1 && e.Frame == frame && e.Slot >= 0 && e.Slot < width
	case plan.GroupExpr:
		return grouped && e.Frame == frame && e.Slot >= 0 && e.Slot < width
	case plan.CoercionExpr:
		if !parallelScalarType(e.ResultUsage().Type) || !parallelScalarType(e.Child.ResultUsage().Type) {
			return false
		}
	case plan.SelectedOperatorExpr,
		plan.ArithmeticExpr,
		plan.ComparisonExpr,
		plan.LogicalExpr,
		plan.DistinctExpr,
		plan.NullTestExpr,
		plan.TruthTestExpr,
		plan.CaseExpr,
		plan.CollationExpr:
	default:
		return false
	}
	if bound.Properties().Volatility == expr.Volatile {
		return false
	}
	safe := true
	plan.ExpressionChildren(bound, func(child expr.Expr) { safe = safe && parallelQueryExpression(child, frame, width, grouped) })
	return safe
}

func parallelScalarType(t *sqltype.Descriptor) bool {
	if t == nil {
		return false
	}
	switch t.ID() {
	case sqltype.Int2, sqltype.Int4, sqltype.Int8, sqltype.Text, sqltype.Bool:
		return true
	default:
		return false
	}
}

// A worker gets an independent release handle and only audited immutable source
// fields. In particular no scratch, presence, ownership maps or child graph is
// shallow-copied from the admitted source.
func ParallelQuerySource(source *Source) (*Source, error) {
	pin := source.View.Retain()
	if pin == nil {
		return nil, fmt.Errorf("stuntgres: visibility view is released")
	}
	authority, host := source.Authority, source.Host
	if owner := source.View.Catalog().CatalogOwner(); owner != nil && owner.Sepgsql != nil {
		host = nil
		if source.Authority != nil {
			authority = &Authority{
				PreserveParameterDemand: source.Authority.PreserveParameterDemand,
				RoutineInitialization:   source.Authority.RoutineInitialization,
				RoutineCatalog:          source.Authority.RoutineCatalog,
			}
		}
	}
	return &Source{View: pin, Ref: source.Ref, Heap: HeapRows{
		Committed:        source.Heap.Committed,
		Own:              source.Heap.Own,
		Visible:          source.Heap.Visible,
		Headers:          source.Heap.Headers,
		Repaired:         source.Heap.Repaired,
		NeedsBirthFilter: source.Heap.NeedsBirthFilter,
	}, Identity: SourceIdentity{
		RawXmax:    source.Identity.RawXmax,
		Occurrence: source.Identity.Occurrence,
	},
		Planner: SourcePlanner{
			Costs:        source.Planner.Costs,
			Rows:         source.Planner.Rows,
			Columns:      source.Planner.Columns,
			ScanFraction: source.Planner.ScanFraction,
		},
		Authority: authority, Host: host,
		stats: sourceStatistics{
			worker:      true,
			initialized: true,
			counts:      source.stats.counts,
			timing:      source.stats.timing,
		}}, nil
}

type QueryParallelRun struct {
	indices     []int
	values      []sqltype.Value
	orderValues []sqltype.Value
	permutation []int
	cacheWidth  int
	count       int
	start       int // Allocation-free contiguous run when indices is nil.
	scanCounts  relationScanCounts
	statistics  statistics.DatabaseFact
	readLease   SourceReadLease
}

func (r *QueryParallelRun) index(ordinal int) int {
	if r.permutation != nil {
		ordinal = r.permutation[ordinal]
	}
	if r.indices != nil {
		return r.indices[ordinal]
	}
	return r.start + ordinal
}

func (r *QueryParallelRun) sortRow(source *Source, ordinal int) QuerySortRow {
	row := QuerySortRow{Source: source, Index: r.index(ordinal)}
	if r.cacheWidth != 0 {
		cache := ordinal
		if r.permutation != nil {
			cache = r.permutation[ordinal]
		}
		row.values = r.orderValues[cache*r.cacheWidth : (cache+1)*r.cacheWidth]
	}
	return row
}

func parallelProjectionSlots(project *plan.ProjectNode) ([]int, bool) {
	for _, expr := range project.Expressions {
		column, ok := expr.(plan.ColumnExpr)
		if !ok || column.Virtual != nil {
			return nil, false
		}
	}
	slots := make([]int, len(project.Expressions))
	for i, expr := range project.Expressions {
		slots[i] = expr.(plan.ColumnExpr).Slot
	}
	return slots, true
}

func RunParallelQuery(
	ctx context.Context,
	project *plan.ProjectNode,
	source *Source,
	parameters []sqltype.Value,
	start, end int,
	input sqltype.InputEnvironment,
	output sqltype.OutputEnvironment,
	direct bool,
	methods settings.PlannerMethods,
	capture *EvaluationCapture,
	readLease SourceReadLease,
) (run QueryParallelRun, err error) {
	worker, err := ParallelQuerySource(source)
	if err != nil {
		return run, err
	}
	defer worker.Close()
	worker.Heap.ReadLease = readLease
	run.readLease = readLease
	defer func() { run.statistics = worker.stats.database }()
	state := &State{
		Methods:          methods,
		methodsCaptured:  true,
		Source:           worker,
		Parameters:       parameters,
		Input:            input,
		Output:           output,
		ClosedEvaluation: capture,
		ExecutionContext: ctx,
		ScanRange:        true,
		ScanStart:        start,
		scanEnd:          end,
	}
	state.scanCounts = &run.scanCounts
	defer state.ReleaseMemberships()
	stage, err := OpenQueryProjectStage(ctx, state, project)
	if err != nil {
		return run, err
	}
	defer func() {
		if closeErr := stage.Close(); err == nil {
			err = closeErr
		}
	}()
	if err = stage.Drain(ctx); err != nil {
		return run, err
	}
	run.count = stage.Count()
	width := len(project.Schema())
	if !direct {
		run.values = make([]sqltype.Value, run.count*width)
	}
	for i := range run.count {
		var dst []sqltype.Value
		if !direct {
			dst = run.values[i*width : (i+1)*width]
		}
		var present bool
		present, err = stage.ProjectOrdinal(ctx, i, dst)
		if err != nil {
			return run, err
		}
		if !present {
			return run, fmt.Errorf("stuntgres: early parallel projection EOF")
		}
	}
	// Reuse sorted physical selections when possible; cache permutations retain
	// their separate sort-key identity until the leader finishes the real merge.
	run.indices, run.start = stage.Selection, stage.scanStart
	run.orderValues, run.permutation, run.cacheWidth = stage.OrderValues, stage.Permutation, stage.CacheWidth
	return run, ctx.Err()
}

func FinalizeParallelQuery(
	ctx context.Context,
	project *plan.ProjectNode,
	ordered *plan.SortNode,
	source *Source,
	parameters []sqltype.Value,
	workers int,
) (RowResult, int, error) {
	keep := false
	defer func() {
		if !keep {
			source.Close()
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	if err := captureQueryXmax(project, source); err != nil {
		return nil, 0, err
	}
	input, output := sqltype.InputEnvironment{}, sqltype.OutputEnvironment{}
	if host := source.LiveHost(); host != nil {
		input, output = host.Environments()
	}
	factory, err := captureClosedQuery(ctx, project, source, parameters)
	if err != nil {
		return nil, 0, err
	}
	captures := make([]*EvaluationCapture, workers)
	for i := range captures {
		captures[i] = factory()
	}
	defer func() {
		for _, capture := range captures {
			if capture.FlushDiagnostics != nil {
				capture.FlushDiagnostics()
			}
		}
	}()
	methods := sourcePlannerMethods(source)
	slots, direct := parallelProjectionSlots(project)
	var access statistics.RelationAccess
	if host := source.LiveHost(); host != nil {
		access = host.CaptureRelationAccess(source.Ref)
	}
	workerCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	runs := make([]QueryParallelRun, workers)
	for i := range runs {
		runs[i].readLease = captureWorkerRead(source)
	}
	var joined sync.WaitGroup
	var errorMu sync.Mutex
	var first error
	n := source.Count()
	source.prepareDatabaseStatistics()
	recordDatabaseWorkers(source, workers, workers)
	for i := range workers {
		joined.Add(1)
		go func(i int) {
			defer joined.Done()
			lease := runs[i].readLease
			run, err := RunParallelQuery(
				workerCtx,
				project,
				source,
				parameters,
				i*n/workers,
				(i+1)*n/workers,
				captures[i].Input,
				captures[i].Output,
				direct,
				methods,
				captures[i],
				lease,
			)
			run.readLease = lease // Retain even if worker-source construction failed.
			runs[i] = run         // Failed output still owns its actual fetched prefix.
			if err != nil {
				errorMu.Lock()
				if first == nil {
					first = err
					cancel()
				}
				errorMu.Unlock()
				return
			}
		}(i)
	}
	joined.Wait() // No authority or input pin can outlive statement finalization.
	var counts relationScanCounts
	for i := range runs {
		counts.starts += runs[i].scanCounts.starts
		counts.tuples += runs[i].scanCounts.tuples
	}
	access.Record(counts.starts, counts.tuples, 0)
	for i := range runs {
		mergeDatabaseWorker(source, runs[i].statistics)
		mergeWorkerRead(source, runs[i].readLease)
	}
	if first != nil {
		return nil, 0, first
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	// Gather Merge is also an actual selected comparator kernel. Borrow the
	// coordinator's immutable proof after all workers join rather than passing a
	// bare host environment that silently drops installed support ownership.
	if ordered != nil {
		if owner := source.View.Catalog().CatalogOwner(); owner != nil && owner.Sepgsql != nil {
			mergeState := State{Source: source, Parameters: parameters, Input: input, Output: output, ClosedEvaluation: captures[0]}
			mergeEvaluation := mergeState.Evaluation(ctx)
			input = mergeEvaluation.FunctionInput()
		}
	}
	result, err := GatherQueryRuns(ctx, project, ordered, source, runs, slots, direct, input, output)
	if err != nil {
		return nil, 0, err
	}
	if err := ctx.Err(); err != nil {
		result.Close()
		return nil, 0, err
	}
	if direct && result.Count > 0 {
		keep = true
		// Workers never borrowed an index lease; retire the unused captures
		// before detaching, just as serial producer completion does.
		source.finishBtreeReadLeases()
		detachQuerySource(source)
	}
	return result, result.Count, nil
}

// Gather concatenates occurrences without an SQL order promise. Gather Merge
// selects sorted run heads with the exact same fallible comparator as serial
// sort. It never concatenates then globally sorts and never evaluates targets.
func GatherQueryRuns(
	ctx context.Context,
	project *plan.ProjectNode,
	ordered *plan.SortNode,
	source *Source,
	runs []QueryParallelRun,
	slots []int,
	direct bool,
	input sqltype.InputEnvironment,
	output sqltype.OutputEnvironment,
) (*FinalRows, error) {
	count := 0
	for i := range runs {
		count += runs[i].count
	}
	r := NewFinalRows(project.Schema(), count)
	r.Output = output
	width := len(r.Columns)
	if direct {
		r.Selection, r.Slots = make([]int, count), slots
	} else {
		r.Values = make([]sqltype.Value, count*width)
	}
	if ordered == nil {
		position := 0
		for i := range runs {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			next := position + runs[i].count
			if direct {
				if runs[i].indices != nil {
					copy(r.Selection[position:next], runs[i].indices)
				} else {
					for j := range runs[i].count {
						r.Selection[position+j] = runs[i].index(j)
					}
				}
			} else {
				copy(r.Values[position*width:next*width], runs[i].values)
			}
			position = next
		}
	} else {
		positions := make([]int, len(runs))
		for i := range count {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			best := -1
			for j := range runs {
				if positions[j] == runs[j].count {
					continue
				}
				if best < 0 {
					best = j
					continue
				}
				sign, err := CompareQueryOrder(ctx, ordered.Keys, input, runs[j].sortRow(source, positions[j]), runs[best].sortRow(source, positions[best]))
				if err != nil {
					return nil, err
				}
				if sign < 0 {
					best = j
				}
			}
			if best < 0 {
				return nil, fmt.Errorf("stuntgres: early parallel merge EOF")
			}
			position := positions[best]
			if direct {
				r.Selection[i] = runs[best].index(position)
			} else {
				copy(r.Values[i*width:(i+1)*width], runs[best].values[position*width:(position+1)*width])
			}
			positions[best]++
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if direct && count > 0 {
		r.Source = source
	}
	return r, nil
}

type QuerySortRow struct {
	Source *Source
	Index  int
	values []sqltype.Value
}

func (r QuerySortRow) value(key plan.SortKey) sqltype.Value {
	if key.Cache >= 0 {
		return r.values[key.Cache]
	}
	return r.Source.Row(r.Index)[key.Slot]
}

func CompareQueryOrder(ctx context.Context, keys []plan.SortKey, input sqltype.InputEnvironment, a, b QuerySortRow) (int, error) {
	for _, key := range keys {
		if err := sampleCheckpoint(ctx); err != nil {
			return 0, err
		}
		// Preserve borrowed-source ordering: capture left before asking for right.
		left, right := a.value(key), b.value(key)
		if left.IsNull() && right.IsNull() {
			continue
		}
		if left.IsNull() || right.IsNull() {
			if err := sampleCheckpoint(ctx); err != nil {
				return 0, err
			}
			if left.IsNull() == key.NullsFirst {
				return -1, nil
			}
			return 1, nil
		}
		sign, err := key.Comparison.Compare(ctx, left, right, input)
		if err != nil {
			return 0, err
		}
		if err := sampleCheckpoint(ctx); err != nil {
			return 0, err
		}
		if sign != 0 {
			if key.Desc {
				sign = -sign
			}
			return sign, nil
		}
	}
	return 0, sampleCheckpoint(ctx)
}
