package exec

import (
	"context"
	"fmt"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

type foreignScanRun struct {
	state      *State
	source     *Source
	f          *ForeignQuerySource
	node       *plan.SourceNode
	execution  *ForeignExecution
	occurrence *Source
	started    bool
}

func (r *foreignScanRun) start(ctx context.Context) error {
	source, f, execution := r.source, r.f, r.execution
	if host := source.LiveHost(); host != nil {
		host.ReleaseReplacementRead()
	}
	if err := f.InitializeHandler(source.LiveHost()); err != nil {
		return err
	}
	parameters, err := r.startParameters(ctx)
	if err != nil {
		return err
	}
	request, err := r.startRequest(ctx, parameters)
	if err != nil {
		return err
	}
	ctx = catalog.ExternalSQLExecutionContext(ctx, request.ExternalSQL)
	execution.snapshotRequest(request)
	if execution.Scan == nil {
		parallel, err := r.beginParallel(ctx, request)
		if err != nil {
			return err
		}
		if !parallel {
			if err := r.begin(ctx, request); err != nil {
				return err
			}
		}
	} else {
		if err := execution.rescan(ctx, parameters); err != nil {
			return err
		}
	}
	r.started = true
	return nil
}

func (r *foreignScanRun) startParameters(ctx context.Context) (catalog.ForeignScanParameters, error) {
	f, execution := r.f, r.execution
	if f.Query != nil && execution.Scan == nil {
		// Discovery and explanation already exported this initial frame.
		// Only Begin reuses it; ReScan must export under current demand.
		return catalog.ForeignScanParameters{
			Values:      CopyForeignCells(f.Query.request.Parameters.Values),
			Correlation: CopyForeignCells(f.Query.request.Parameters.Correlation),
		}, nil
	}
	return ForeignParameters(ctx, r.state, f)
}

func (r *foreignScanRun) startRequest(ctx context.Context, parameters catalog.ForeignScanParameters) (catalog.ForeignRequest, error) {
	source, f, execution, state := r.source, r.f, r.execution, r.state
	request := CopyForeignRequest(f.Request)
	request.Parameters = parameters
	var err error
	if host := source.LiveHost(); host != nil {
		request.Characteristics, err = host.ForeignCharacteristics()
		if err != nil {
			return request, err
		}
	}
	marked := state.Source != nil && state.Source.Locks.RowMarked()
	if marked {
		mark := plan.RowMark{}
		for _, entry := range state.Source.Locks.Leaves {
			if entry.Source.Foreign == f {
				mark = plan.MergeQueryRowMark(mark, entry.Mark)
			}
		}
		execution.rowMark = mark
		characteristics := request.Characteristics
		request, err = PlanForeignRowMark(ctx, f.Wrapper, request, mark)
		if err != nil {
			return request, err
		}
		request.Characteristics = characteristics
	}
	if !execution.planned {
		planning := CopyForeignRequest(request)
		planning.Characteristics = nil
		planning.Transaction = nil
		planning.ExternalSQL = nil
		if err = f.Plan(ctx, planning, execution); err != nil {
			return request, err
		}
	}
	if err := observeForeignScan(ctx, state.observation, r.node, f, request, execution); err != nil {
		return request, err
	}
	if host := source.LiveHost(); host != nil {
		request.Transaction, err = host.EnlistForeign(ctx, f, &request, false)
		if err != nil {
			return request, err
		}
		if execution.async.capable {
			if err := host.TouchForeignScan(ctx, f); err != nil {
				return request, err
			}
		}
	}
	return request, nil
}

func (r *foreignScanRun) beginParallel(ctx context.Context, request catalog.ForeignRequest) (bool, error) {
	provider, ok := r.f.Wrapper.(catalog.ForeignParallelScanProvider)
	if !ok ||
		r.f.Query != nil ||
		request.RowMark != nil ||
		r.execution.async.capable ||
		r.state.foreignParallelMaximum < 2 {
		return false, nil
	}
	safe, err := provider.IsForeignScanParallelSafe(ctx, CopyForeignRequest(request), r.execution.Plan)
	if err != nil {
		return false, ForeignCallbackError(err)
	}
	if !safe {
		return false, nil
	}
	// Owner/participant mutations and every partition Begin stay on
	// this leader before any worker callback can run.
	if host := r.source.LiveHost(); host != nil {
		if err := host.TouchForeignScan(ctx, r.f); err != nil {
			return false, err
		}
	}
	parallel := newForeignParallelExecution(ctx)
	r.execution.Scan = parallel
	err = parallel.start(provider, request, r.execution.Plan, r.state.foreignParallelMaximum)
	recordDatabaseWorkers(r.source, r.state.foreignParallelMaximum, parallel.launched)
	if err != nil {
		return false, err
	}
	return true, nil
}

func (r *foreignScanRun) begin(ctx context.Context, request catalog.ForeignRequest) error {
	f, execution := r.f, r.execution
	var scan catalog.ForeignScan
	var err error
	if f.Query != nil {
		scan, err = f.Wrapper.(catalog.ForeignQueryScanProvider).BeginForeignQueryScan(
			ctx,
			f.Query.executionRequest(request),
			catalog.ForeignQueryPlan{Slots: slices.Clone(f.Query.path.Plan.Slots), Private: f.Query.path.Plan.Private},
		)
	} else {
		scan, err = f.Wrapper.BeginForeignScan(ctx, request, execution.Plan)
	}
	execution.Scan = scan
	if err != nil {
		return ForeignCallbackError(err)
	}
	if scan == nil {
		return fmt.Errorf("stuntgres: foreign-data wrapper returned a nil scan")
	}
	if request.Identity != nil {
		if _, ok := scan.(catalog.ForeignIdentityScan); !ok {
			return sqlstate.New("0A000", "foreign row mark scan does not supply row identity")
		}
	}
	if f.Wrapper == extension.StockPostgresFDW && extension.StockPostgresFDW.HandlerToken(f.Handler) {
		execution.batchScan = scan.(foreignBatchScan)
	}
	return nil
}

func (r *foreignScanRun) importRow(ctx context.Context, row catalog.ForeignRow) ([]sqltype.Value, error) {
	f, execution, state, source := r.f, r.execution, r.state, r.source
	if len(row) != len(execution.Plan.Attributes) {
		return nil, fmt.Errorf("stuntgres: foreign scan row width does not match its plan")
	}
	input, output := state.Input, state.Output
	if host := source.LiveHost(); host != nil {
		input, output = host.Environments()
	}
	if f.Query != nil {
		return r.importQueryRow(ctx, row, input, output)
	}
	return f.ImportValues(ctx, row, execution.Slots, input, output, r.node, r.occurrence)
}

func (r *foreignScanRun) importQueryRow(ctx context.Context, row catalog.ForeignRow, input sqltype.InputEnvironment, output sqltype.OutputEnvironment) ([]sqltype.Value, error) {
	f, execution, source := r.f, r.execution, r.source
	dataWidth := len(f.Columns)
	values, err := f.ImportValues(ctx, row[:dataWidth], execution.Slots[:dataWidth], input, output, nil, nil)
	if err != nil {
		return nil, err
	}
	for i, value := range values {
		column := f.Columns[i]
		if f.Query.path.Plan.Slots[i].Unused && !value.IsNull() {
			return nil, fmt.Errorf("stuntgres: foreign query returned a value for an unused padding slot")
		}
		if value.IsNull() && column.NullabilityKnown && !column.Nullable && !f.Query.path.Plan.Slots[i].Unused {
			return nil, fmt.Errorf("stuntgres: foreign query returned NULL for a nonnullable output slot")
		}
	}
	presenceStart := len(source.Presence.flat)
	for range source.Presence.Count {
		source.Presence.flat = append(source.Presence.flat, false)
	}
	for i, slot := range f.Query.path.Plan.Slots {
		if slot.Presence == 0 {
			continue
		}
		value, ok := row[i].(bool)
		if !ok {
			return nil, fmt.Errorf("stuntgres: foreign query presence cell must be a nonnull boolean")
		}
		source.Presence.flat[presenceStart+source.Presence.Slots[slot.Presence-1]-1] = value
	}
	return values, nil
}

func (r *foreignScanRun) inputError(err error) error {
	return r.f.scanDiagnostic(err, r.execution, r.node, r.occurrence)
}

func (r *foreignScanRun) produce(ctx context.Context, out *Stage) (bool, error) {
	source, f := r.source, r.f
	if host := source.LiveHost(); host != nil {
		host.ReleaseReplacementRead()
	}
	if !r.started {
		if err := r.start(ctx); err != nil {
			return false, err
		}
	}
	if host := source.LiveHost(); host != nil {
		if err := host.TouchForeignScan(ctx, f); err != nil {
			return false, err
		}
	}
	var values []sqltype.Value
	var present bool
	var err error
	if r.execution.async.capable {
		values, present, err = r.nextAsync(ctx)
	} else if r.execution.batchScan != nil {
		values, present, err = r.nextBatch(ctx)
	} else {
		values, present, err = r.nextRow(ctx)
	}
	if err != nil || !present {
		return false, err
	}
	if f.Query != nil {
		out.OrderValues = append(out.OrderValues, values[f.Query.width:]...)
		values = values[:f.Query.width]
	}
	index := len(source.Anonymous)
	source.Anonymous = append(source.Anonymous, values)
	if f.Query != nil {
		source.Flat.Count++
	}
	out.Selection = append(out.Selection, index)
	return true, nil
}

func (r *foreignScanRun) nextAsync(ctx context.Context) ([]sqltype.Value, bool, error) {
	execution := r.execution
	if err := execution.requestAsync(ctx); err != nil {
		return nil, false, err
	}
	if err := execution.settleAsync(ctx, false); err != nil {
		return nil, false, err
	}
	if execution.async.eof {
		return nil, false, nil
	}
	values := execution.async.values
	execution.async.values, execution.async.buffered = nil, false
	return values, true, nil
}

func (r *foreignScanRun) nextBatch(ctx context.Context) ([]sqltype.Value, bool, error) {
	f, execution := r.f, r.execution
	if err := ctx.Err(); err != nil {
		execution.batch, execution.batchIndex = nil, 0
		return nil, false, err
	}
	if execution.batchIndex == len(execution.batch) {
		batch := execution.batch[:0]
		var importErr error
		refill := func(row catalog.ForeignRow) error {
			values, err := r.importRow(ctx, row)
			if err != nil {
				importErr = err
				return err
			}
			batch = append(batch, values)
			return nil
		}
		err := execution.batchScan.IterateForeignBatch(ctx, refill)
		if err != nil {
			execution.batch, execution.batchIndex = nil, 0
			if importErr != nil {
				return nil, false, importErr
			}
			return nil, false, f.scanDiagnostic(err, execution, r.node, r.occurrence)
		}
		if len(batch) == 0 {
			// EOF must not discard a short first batch: a rescan can
			// still replay it without another FETCH or conversion.
			return nil, false, nil
		}
		if len(batch) < len(execution.batch) {
			clear(execution.batch[len(batch):])
		}
		execution.batch, execution.batchIndex = batch, 0
	}
	values := execution.batch[execution.batchIndex]
	execution.batchIndex++
	return values, true, nil
}

func (r *foreignScanRun) nextRow(ctx context.Context) ([]sqltype.Value, bool, error) {
	f, execution := r.f, r.execution
	var row catalog.ForeignRow
	var identity catalog.ForeignRowIdentity
	var present bool
	var err error
	if execution.request.Identity != nil {
		row, identity, present, err = execution.Scan.(catalog.ForeignIdentityScan).IterateForeignIdentity(ctx)
	} else {
		row, present, err = execution.Scan.IterateForeignScan(ctx)
	}
	if err != nil || !present {
		return nil, false, f.scanDiagnostic(err, execution, r.node, r.occurrence)
	}
	if execution.request.Identity != nil {
		if err := validateForeignIdentity(identity, execution.request.Identity); err != nil {
			return nil, false, err
		}
	}
	if execution.request.RowMark != nil {
		f.captured = append(f.captured, foreignCapturedRow{identity: CopyForeignCells(identity), request: execution.markRequest})
	}
	values, err := r.importRow(ctx, row)
	if err != nil {
		return nil, false, err
	}
	return values, true, nil
}

func (r *foreignScanRun) finish() error {
	r.execution.active = false
	return nil
}

func (r *foreignScanRun) reset(ctx context.Context, out *Stage) (bool, error) {
	f, state, execution, source := r.f, r.state, r.execution, r.source
	if host := source.LiveHost(); host != nil {
		host.ReleaseReplacementRead()
	}
	if r.started {
		if host := source.LiveHost(); host != nil {
			if err := host.TouchForeignScan(ctx, f); err != nil {
				return false, err
			}
		}
		execution.cancelAsync()
		if err := execution.closeAsync(ctx); err != nil {
			return false, err
		}
		execution.async.values, execution.async.buffered, execution.async.eof = nil, false, false
		parameters, err := ForeignParameters(ctx, state, f)
		if err != nil {
			return false, err
		}
		request := execution.request
		request.Parameters = parameters
		execution.snapshotRequest(request)
		if err = execution.rescan(ctx, parameters); err != nil {
			return false, err
		}
	}
	out.Selection = out.Selection[:0]
	out.OrderValues = out.OrderValues[:0]
	out.Done = false
	return true, nil
}
