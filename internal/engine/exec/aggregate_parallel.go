package exec

import (
	"context"
	"fmt"
	"sync"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/engine/statistics"
	"stuntgres/internal/sqltype"
)

type parallelOperationKey struct{}

// ParallelOperationContext covers both leader and worker execution. Worker
// identity is separate: leader combine/final support has the same effect fence.
func ParallelOperationContext(ctx context.Context) context.Context {
	if InParallelOperation(ctx) {
		return ctx
	}
	return context.WithValue(ctx, parallelOperationKey{}, true)
}

func InParallelOperation(ctx context.Context) bool {
	return ctx != nil && ctx.Value(parallelOperationKey{}) == true
}

type parallelWorkerKey struct{}

func ParallelWorkerContext(ctx context.Context) context.Context {
	if InParallelWorker(ctx) {
		return ctx
	}
	return context.WithValue(ParallelOperationContext(ctx), parallelWorkerKey{}, true)
}

func InParallelWorker(ctx context.Context) bool {
	return ctx != nil && ctx.Value(parallelWorkerKey{}) == true
}

type sqlInvocationKey struct{}

// SQLInvocationContext marks synchronous lexical SQL ownership, independently
// of parallel effect membership. A nested SELECT cannot fan out this owner.
func SQLInvocationContext(ctx context.Context) context.Context {
	if WithinSQLInvocation(ctx) {
		return ctx
	}
	return context.WithValue(ctx, sqlInvocationKey{}, true)
}

func WithinSQLInvocation(ctx context.Context) bool {
	return ctx != nil && ctx.Value(sqlInvocationKey{}) == true
}

// The worker retains immutable admission evidence, not the SQL host's lexical
// scratch, which a nested support body may replace under its invocation gate.
type parallelAggregateAdmission struct {
	access       RoutineAccess
	dependencies []catalog.ExpressionDependency
}

func (a *parallelAggregateAdmission) AdmissionAccess() RoutineAccess { return a.access }

func ParallelAggregatePlan(root plan.Node, source *Source) (*plan.AggregateNode, bool) {
	project, ok := root.(*plan.ProjectNode)
	if !ok || project.RuleInvocation {
		return nil, false
	}
	frame := project.Frame
	if frame == 0 {
		frame = 1
	}
	node := project.Child
	outer := func(e expr.Expr) bool { return parallelQueryExpression(e, frame, len(project.Child.Schema()), true) }
	for _, e := range project.Expressions {
		if !outer(e) {
			return nil, false
		}
	}
	for _, e := range project.AnalysisExpressions {
		if !outer(e) {
			return nil, false
		}
	}
	if ordered, ok := node.(*plan.SortNode); ok {
		if ordered.PresenceOnly {
			return nil, false
		}
		for _, key := range ordered.Keys {
			if !outer(key.Expression) {
				return nil, false
			}
		}
		for _, e := range ordered.Outputs {
			if !outer(e) {
				return nil, false
			}
		}
		node = ordered.Child
	}
	if having, ok := node.(*plan.FilterNode); ok {
		if !outer(having.Predicate) {
			return nil, false
		}
		node = having.Child
	}
	a, ok := node.(*plan.AggregateNode)
	if !ok || a.PresenceOnly || a.GroupingActive || len(a.Calls) == 0 {
		return nil, false
	}
	if xml2BodyInvocationRequired(root) {
		return nil, false
	}
	if a.Sets != nil {
		if len(a.Sets) != 1 || len(a.Sets[0]) != len(a.Keys) {
			return nil, false
		}
		for i, key := range a.Sets[0] {
			if i != key {
				return nil, false
			}
		}
	}
	// Reuse all incumbent physical-source and input-filter gates, without
	// interpreting aggregate output slots as physical input slots.
	shadow := *project
	shadow.Child, shadow.Expressions, shadow.AnalysisExpressions = a.Child, nil, nil
	if _, _, eligible := ParallelQueryPlan(&shadow, source); !eligible {
		return nil, false
	}
	input := func(e expr.Expr) bool { return ParallelQueryExpression(e, frame, len(a.Child.Schema())) }
	for _, key := range a.Keys {
		if !input(key) {
			return nil, false
		}
	}
	for _, dependent := range a.Dependent {
		if !input(dependent) {
			return nil, false
		}
	}
	for _, call := range a.Calls {
		partial, ok := call.Provider.(functions.PartialAggregateProvider)
		if !ok || !partial.PartialCapable() || len(call.Order) != 0 || len(call.Distinct) != 0 || len(call.Direct) != 0 {
			return nil, false
		}
		if p := call.Procedure; p != nil {
			if p.Aggregate != nil {
				if p.Aggregate.Parallel != 's' {
					return nil, false
				}
			} else if p.Builtin == nil || p.Builtin.Parallel == 'u' || p.Builtin.Parallel == 'r' {
				return nil, false
			}
		}
		if !input(call.Filter) {
			return nil, false
		}
		for _, argument := range call.Arguments {
			if !input(argument) {
				return nil, false
			}
		}
	}
	return a, true
}

func FinalizeParallelAggregate(
	ctx context.Context,
	root plan.Node,
	aggregate *plan.AggregateNode,
	source *Source,
	parameters []sqltype.Value,
	workers int,
) (RowResult, int, error) {
	defer source.Close()
	if err := captureQueryXmax(root, source); err != nil {
		return nil, 0, err
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	ctx = ParallelOperationContext(ctx)
	host := source.LiveHost()
	input, output := sqltype.InputEnvironment{}, sqltype.OutputEnvironment{}
	if host != nil {
		input, output = host.Environments()
	}
	leader := &State{
		Methods:          sourcePlannerMethods(source),
		methodsCaptured:  true,
		Source:           source,
		Parameters:       parameters,
		Input:            input,
		Output:           output,
		ExecutionContext: ctx,
	}
	leader.inheritCTEs()
	defer leader.ReleaseMemberships()
	evaluation := leader.Evaluation(ctx)
	auth, dependencies, err := RoutineAdmissionAuthority(&evaluation)
	if err != nil {
		return nil, 0, err
	}
	var admission *parallelAggregateAdmission
	if auth.Live() {
		closedAuth := auth
		if auth.CatalogOwner != nil && auth.CatalogOwner.Sepgsql != nil {
			closedAuth.Env = nil
			closedAuth.coordinatorCaptured = true
			closedAuth.Sepgsql = access.SepgsqlAuthority{}
		}
		admission = &parallelAggregateAdmission{access: closedAuth, dependencies: dependencies}
	}
	for i := range aggregate.Calls {
		call := aggregate.Calls[i]
		if err := AdmitAggregatePartialSupport(&evaluation, &call, false); err != nil {
			return nil, 0, err
		}
		if err := AdmitAggregatePartialSupport(&evaluation, &call, true); err != nil {
			return nil, 0, err
		}
		if p, ok := call.Provider.(*TransitionAggregate); ok {
			if err := p.Start(&evaluation); err != nil {
				return nil, 0, err
			}
		}
	}
	var access statistics.RelationAccess
	if host := source.LiveHost(); host != nil {
		access = host.CaptureRelationAccess(source.Ref)
	}
	// All actual coordinator support initialization above precedes proof sealing.
	newEvaluation, err := captureClosedQuery(ctx, root, source, parameters)
	if err != nil {
		return nil, 0, err
	}
	capture := newEvaluation()
	if auth.CatalogOwner != nil && auth.CatalogOwner.Sepgsql != nil {
		leader.Input, leader.Output = capture.Input, capture.Output
		leader.aggregateAdmission = admission
		evaluation.Input, evaluation.Output = capture.Input, capture.Output
		evaluation.RoutineAuthority = admission
		evaluation.RoutineRecipe, evaluation.RoutineChecks = true, dependencies
	}
	leader.ClosedEvaluation = capture
	evaluation.ClosedEvaluation = capture
	leader.routineSource = routineSourceBinding{}
	evaluation.routineSource = routineSourceBinding{}
	captures := make([]*EvaluationCapture, workers)
	for i := range captures {
		captures[i] = newEvaluation()
	}
	defer func() {
		for _, c := range captures {
			if c.FlushDiagnostics != nil {
				c.FlushDiagnostics()
			}
		}
		if capture.FlushDiagnostics != nil {
			capture.FlushDiagnostics()
		}
	}()
	workerCtx, cancel := context.WithCancel(ParallelWorkerContext(ctx))
	defer cancel()
	runs := make([][]QueryGroup, workers)
	scanCounts := make([]relationScanCounts, workers)
	workerStatistics := make([]struct {
		fact      statistics.DatabaseFact
		readLease SourceReadLease
	}, workers)
	for i := range workerStatistics {
		workerStatistics[i].readLease = captureWorkerRead(source)
	}
	var joined sync.WaitGroup
	var errorMu sync.Mutex
	var first error
	n := source.Count()
	inheritedCTEs := leader.Ctes // Capture even nil before any support body can mutate host scratch.
	methods := leader.Methods    // Capture before any sibling support changes lexical scope.
	source.prepareDatabaseStatistics()
	recordDatabaseWorkers(source, workers, workers)
	for i := range workers {
		joined.Add(1)
		go func(i int) {
			defer joined.Done()
			groups, failure := runAggregatePartition(workerCtx, runAggregatePartitionInput{
				Aggregate:  aggregate,
				Source:     source,
				Parameters: parameters,
				Start:      i * n / workers,
				End:        (i + 1) * n / workers,
				Capture:    captures[i],
				Admission:  admission,
				Ctes:       inheritedCTEs,
				Methods:    methods,
				ScanCounts: &scanCounts[i],
				Facts:      &workerStatistics[i].fact,
				ReadLease:  workerStatistics[i].readLease,
			})
			if failure != nil {
				errorMu.Lock()
				if first == nil {
					first = failure
					cancel()
				}
				errorMu.Unlock()
				return
			}
			runs[i] = groups
		}(i)
	}
	joined.Wait()
	var counts relationScanCounts
	for i := range scanCounts {
		counts.starts += scanCounts[i].starts
		counts.tuples += scanCounts[i].tuples
	}
	access.Record(counts.starts, counts.tuples, 0)
	for i := range workerStatistics {
		mergeDatabaseWorker(source, workerStatistics[i].fact)
		mergeWorkerRead(source, workerStatistics[i].readLease)
	}
	if first != nil {
		return nil, 0, first
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	rows, err := finalizeAggregatePartitions(ctx, aggregate, runs, &evaluation)
	if err != nil {
		return nil, 0, err
	}
	materialized := &Source{Anonymous: rows, Kind: SourceMaterialized, Flat: FlatRows{Count: len(rows)}, Authority: source.Authority, Host: source.Host}
	var aliases map[plan.Node]plan.Node
	if HasObservation(ctx) {
		aliases = make(map[plan.Node]plan.Node)
	}
	resultRoot := aggregateResultGraph(root, aggregate, aliases)
	if aliases != nil {
		ctx = context.WithValue(ctx, observationAliasesKey{}, aliases)
	}
	result, count, err := Finalize(ctx, resultRoot, materialized, parameters)
	if err != nil {
		return nil, 0, err
	}
	if err := ctx.Err(); err != nil {
		result.Close()
		return nil, 0, err
	}
	return result, count, nil
}

// runAggregatePartitionInput carries the arguments of runAggregatePartition.
type runAggregatePartitionInput struct {
	Aggregate  *plan.AggregateNode
	Source     *Source
	Parameters []sqltype.Value
	Start      int
	End        int
	Capture    *EvaluationCapture
	Admission  *parallelAggregateAdmission
	Ctes       *CTEInvocation
	Methods    settings.PlannerMethods
	ScanCounts *relationScanCounts
	Facts      *statistics.DatabaseFact
	ReadLease  SourceReadLease
}

func runAggregatePartition(ctx context.Context, in runAggregatePartitionInput) ([]QueryGroup, error) {
	facts := in.Facts
	if observer, _ := ctx.Value(observationKey{}).(*Observation); observer != nil && !observer.presentationOnly {
		work := observer.stage(in.Aggregate)
		work.startWork()
		defer work.end()
	}
	worker, err := ParallelQuerySource(in.Source)
	if err != nil {
		return nil, err
	}
	defer worker.Close()
	worker.Heap.ReadLease = in.ReadLease
	defer func() { *facts = worker.databaseStatistics }()
	var groups []QueryGroup
	state := &State{
		Methods:            in.Methods,
		methodsCaptured:    true,
		Source:             worker,
		Parameters:         in.Parameters,
		Input:              in.Capture.Input,
		Output:             in.Capture.Output,
		ClosedEvaluation:   in.Capture,
		ExecutionContext:   ctx,
		ScanRange:          true,
		ScanStart:          in.Start,
		scanEnd:            in.End,
		aggregatePartials:  &groups,
		aggregateAdmission: in.Admission,
		Ctes:               in.Ctes,
		asyncCaptured:      true,
	}
	state.scanCounts = in.ScanCounts
	defer state.ReleaseMemberships()
	evaluation := state.Evaluation(ctx)
	for _, call := range in.Aggregate.Calls {
		if err := AdmitAggregatePartialSupport(&evaluation, &call, true); err != nil {
			return nil, err
		}
	}
	_, err = openAggregateNode(ctx, state, in.Aggregate)
	if err != nil {
		return nil, err
	}
	// Cross the actual opaque codec boundary before releasing the worker pin.
	for i := range groups {
		for j, call := range in.Aggregate.Calls {
			if codec, ok := call.Provider.(functions.AggregateStateTransport); ok {
				data, present, err := codec.Serialize(ctx, groups[i].states[j])
				if err != nil {
					return nil, err
				}
				groups[i].states[j] = aggregateTransport{data: data, present: present}
			}
		}
	}
	return groups, ctx.Err()
}

func finalizeAggregatePartitions(ctx context.Context, aggregate *plan.AggregateNode, runs [][]QueryGroup, evaluation *Context) ([][]sqltype.Value, error) {
	if observer, _ := ctx.Value(observationKey{}).(*Observation); observer != nil && !observer.presentationOnly {
		work := observer.stage(aggregate)
		work.startWork()
		defer work.end()
	}
	groups, err := mergeAggregatePartitions(ctx, aggregate, runs, evaluation)
	if err != nil {
		return nil, err
	}
	rows := make([][]sqltype.Value, len(groups))
	for i, group := range groups {
		for j, call := range aggregate.Calls {
			var value sqltype.Value
			var err error
			if provider, ok := call.Provider.(functions.ExecutionAggregateProvider); ok {
				value, err = provider.FinalizeWithContext(ctx, group.states[j], nil, evaluation)
			} else {
				value, err = call.Provider.Finalize(ctx, group.states[j])
			}
			if err != nil {
				return nil, err
			}
			if value.Type() != call.Provider.ResultUsage().Type {
				return nil, fmt.Errorf("stuntgres: foreign partial result")
			}
			group.Keys[len(aggregate.Keys)+j] = value
		}
		rows[i] = group.Keys
	}
	return rows, nil
}

type aggregateTransport struct {
	data    []byte
	present bool
}

func mergeAggregatePartitions(ctx context.Context, n *plan.AggregateNode, runs [][]QueryGroup, evaluation *Context) ([]QueryGroup, error) {
	groups := make([]QueryGroup, 0)
	buckets := make(map[uint64][]int)
	active := make([]int, len(n.Keys))
	for i := range active {
		active[i] = i
	}
	for _, run := range runs {
		for _, incoming := range run {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			hash := uint64(14695981039346656037)
			for i, family := range n.Grouping {
				h, err := family.HashWithEvaluation(ctx, incoming.Keys[i], evaluation)
				if err != nil {
					return nil, err
				}
				hash = (hash ^ h) * 1099511628211
			}
			index, err := FindQueryGroup(ctx, n.Grouping, incoming.Keys, active, groups, buckets[hash], evaluation)
			if err != nil {
				return nil, err
			}
			if index < 0 {
				// Preserve the first incoming representative, including the
				// occurrence and non-key payload. Only key slots participate
				// in lookup and only call slots are finalized below.
				group := QueryGroup{occurrence: incoming.occurrence, Keys: append([]sqltype.Value(nil), incoming.Keys...), states: make([]any, len(n.Calls))}
				for j, call := range n.Calls {
					if provider, ok := call.Provider.(functions.ExecutionAggregateProvider); ok {
						group.states[j], err = provider.InitWithContext(ctx, evaluation)
					} else if provider, ok := call.Provider.(functions.ContextualAggregateProvider); ok {
						group.states[j], err = provider.InitWithEnvironment(ctx, evaluation.Output)
					} else {
						group.states[j], err = call.Provider.Init(ctx)
					}
					if err != nil {
						return nil, err
					}
				}
				index = len(groups)
				groups = append(groups, group)
				buckets[hash] = append(buckets[hash], index)
			}
			for j, call := range n.Calls {
				state := incoming.states[j]
				if transport, ok := state.(aggregateTransport); ok {
					state, err = call.Provider.(functions.AggregateStateTransport).Deserialize(ctx, transport.data, transport.present)
					if err != nil {
						return nil, err
					}
				}
				if err := call.Provider.(functions.PartialAggregateProvider).Combine(ctx, groups[index].states[j], state, evaluation); err != nil {
					return nil, err
				}
			}
		}
	}
	return groups, ctx.Err()
}

// Copy only the leader's small immutable wrapper path. Input and aggregate
// expressions remain original retained recipes; no per-row rebinding occurs.
func aggregateResultGraph(node plan.Node, aggregate *plan.AggregateNode, aliases map[plan.Node]plan.Node) plan.Node {
	var result plan.Node
	if node == aggregate {
		result = &plan.SourceNode{QuerySchema: aggregate.QuerySchema}
	} else {
		switch n := node.(type) {
		case *plan.ProjectNode:
			next := *n
			next.Child = aggregateResultGraph(n.Child, aggregate, aliases)
			result = &next
		case *plan.SortNode:
			next := *n
			next.Child = aggregateResultGraph(n.Child, aggregate, aliases)
			result = &next
		case *plan.FilterNode:
			next := *n
			next.Child = aggregateResultGraph(n.Child, aggregate, aliases)
			result = &next
		default:
			panic("stuntgres: unadmitted parallel aggregate wrapper")
		}
	}
	if aliases != nil {
		aliases[result] = node
	}
	return result
}
