package exec

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"math"
	"slices"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// The root adapter supplies its existing parameter/result codec bridges. These
// are internal engine inputs, not application callbacks or alternate codecs.
type ForeignValueImporter func(context.Context, driver.Value, sqltype.Usage, sqltype.InputEnvironment) (sqltype.Value, error)

type ForeignValueExporter func(context.Context, sqltype.Value, sqltype.OutputEnvironment) (driver.Value, error)

type ForeignQuerySource struct {
	Wrapper        catalog.ForeignDataWrapper
	Handler        *catalog.ForeignProcedure // Captured authentic installation, never name/OID rediscovery.
	Selection      ForeignHandlerSelection
	methodsReady   bool
	Request        catalog.ForeignRequest
	Columns        []catalog.Column
	ImportValue    ForeignValueImporter
	ExportValue    ForeignValueExporter
	Executions     []*ForeignExecution
	lifetimeHolder *ForeignScanHolder
	LifetimeClosed bool
	Query          *foreignComposite
	closeError     error
	captured       []foreignCapturedRow
}

// Only the authentic stock base scan uses this synchronous protocol.
type foreignBatchScan interface {
	IterateForeignBatch(ctx context.Context, consume func(catalog.ForeignRow) error) error
	ReScanForeignBatch(ctx context.Context, params catalog.ForeignScanParameters) (reuse bool, err error)
}

type ForeignExecution struct {
	owner         any
	active, ended bool
	Scan          catalog.ForeignScan
	Plan          catalog.ForeignPlan
	Size          catalog.ForeignRelSize
	Path          catalog.ForeignPath
	Slots         []int
	planned       bool
	closeError    error
	asyncProbe    bool
	async         foreignAsyncState
	batchScan     foreignBatchScan
	batch         [][]sqltype.Value
	batchIndex    int
	rowMark       plan.RowMark
	request       catalog.ForeignRequest
	markRequest   *catalog.ForeignRowMarkRequest
}

func CopyForeignRequest(request catalog.ForeignRequest) catalog.ForeignRequest {
	request.Columns = slices.Clone(request.Columns)
	for i := range request.Columns {
		request.Columns[i].Options = slices.Clone(request.Columns[i].Options)
	}
	request.RequiredAttributes = slices.Clone(request.RequiredAttributes)
	request.WrapperOptions = slices.Clone(request.WrapperOptions)
	request.ServerOptions = slices.Clone(request.ServerOptions)
	request.TableOptions = slices.Clone(request.TableOptions)
	request.MappingOptions = slices.Clone(request.MappingOptions)
	request.Parameters.Values = CopyForeignCells(request.Parameters.Values)
	request.Parameters.Correlation = CopyForeignCells(request.Parameters.Correlation)
	if request.Identity != nil {
		targets := *request.Identity
		targets.Names = slices.Clone(targets.Names)
		request.Identity = &targets
	}
	if request.RowMark != nil {
		selected := *request.RowMark
		selected.Identity.Names = slices.Clone(selected.Identity.Names)
		request.RowMark = &selected
	}
	if request.Characteristics != nil {
		modes := *request.Characteristics
		request.Characteristics = &modes
	}
	return request
}

func CopyForeignCells(cells []driver.Value) []driver.Value {
	out := slices.Clone(cells)
	for i, value := range out {
		if bytes, ok := value.([]byte); ok {
			out[i] = slices.Clone(bytes)
		}
	}
	return out
}

func finiteForeignNumber(n float64) bool { return n >= 0 && !math.IsNaN(n) && !math.IsInf(n, 0) }

func foreignLayout(request catalog.ForeignRequest, attributes []int32) error {
	for i, attribute := range attributes {
		valid := false
		for _, column := range request.Columns {
			if column.Attribute == attribute {
				valid = true
				break
			}
		}
		if !valid {
			return fmt.Errorf("stuntgres: invalid foreign scan attribute layout")
		}
		for _, prior := range attributes[:i] {
			if prior == attribute {
				return fmt.Errorf("stuntgres: invalid foreign scan attribute layout")
			}
		}
	}
	for _, attribute := range request.RequiredAttributes {
		if !slices.Contains(attributes, attribute) {
			return fmt.Errorf("stuntgres: foreign scan plan omits a required local attribute")
		}
	}
	return nil
}

func (f *ForeignQuerySource) Plan(ctx context.Context, request catalog.ForeignRequest, execution *ForeignExecution) error {
	if f.Query != nil {
		execution.Plan.Attributes = make([]int32, len(f.Query.path.Plan.Slots))
		execution.Slots = make([]int, len(f.Query.path.Plan.Slots))
		for i := range execution.Slots {
			execution.Slots[i] = i
			execution.Plan.Attributes[i] = int32(i)
		}
		execution.planned = true
		return nil
	}
	size, err := f.Wrapper.GetForeignRelSize(ctx, CopyForeignRequest(request))
	if err != nil {
		return ForeignCallbackError(err)
	}
	if !finiteForeignNumber(size.Rows) || !finiteForeignNumber(size.Width) {
		return fmt.Errorf("stuntgres: invalid foreign relation size")
	}
	paths, err := f.Wrapper.GetForeignPaths(ctx, CopyForeignRequest(request), size)
	if err != nil {
		return ForeignCallbackError(err)
	}
	if len(paths) == 0 {
		return fmt.Errorf("stuntgres: foreign-data wrapper returned no scan paths")
	}
	selected := 0
	for i, path := range paths {
		if !finiteForeignNumber(path.StartupCost) || !finiteForeignNumber(path.TotalCost) || path.TotalCost < path.StartupCost {
			return fmt.Errorf("stuntgres: invalid foreign path cost")
		}
		if err = foreignLayout(request, path.Attributes); err != nil {
			return err
		}
		if path.TotalCost < paths[selected].TotalCost {
			selected = i
		}
	}
	// Own the selected layout before another callback can reuse provider memory.
	path := paths[selected]
	path.Attributes = slices.Clone(path.Attributes)
	if execution.asyncProbe {
		if provider, ok := f.Wrapper.(catalog.ForeignAsyncScanProvider); ok {
			probe := path
			probe.Attributes = slices.Clone(path.Attributes)
			capable, err := provider.IsForeignPathAsyncCapable(ctx, CopyForeignRequest(request), probe)
			if err != nil {
				return ForeignCallbackError(err)
			}
			execution.async.capable = capable
		}
	}
	plannedPath := path
	plannedPath.Attributes = slices.Clone(path.Attributes)
	plan, err := f.Wrapper.GetForeignPlan(ctx, CopyForeignRequest(request), plannedPath)
	if err != nil {
		return ForeignCallbackError(err)
	}
	if err = foreignLayout(request, plan.Attributes); err != nil {
		return err
	}
	plan.Attributes = slices.Clone(plan.Attributes)
	execution.Plan = plan
	execution.Size = size
	execution.Path = path
	execution.planned = true
	execution.Slots = make([]int, len(plan.Attributes))
	for i, attribute := range plan.Attributes {
		for slot, column := range request.Columns {
			if column.Attribute == attribute {
				execution.Slots[i] = slot
				break
			}
		}
	}
	return nil
}

func ForeignParameters(ctx context.Context, state *State, f *ForeignQuerySource) (catalog.ForeignScanParameters, error) {
	var parameters catalog.ForeignScanParameters
	export := func(values []sqltype.Value) ([]driver.Value, error) {
		out := make([]driver.Value, len(values))
		for i, value := range values {
			cell, err := f.ExportValue(ctx, value, state.Output)
			if err != nil {
				return nil, err
			}
			if bytes, ok := cell.([]byte); ok {
				cell = slices.Clone(bytes)
			}
			out[i] = cell
		}
		return out, nil
	}
	var err error
	parameters.Values, err = export(state.Parameters)
	if err != nil {
		return parameters, err
	}
	correlation := state.Invocation
	if correlation == nil {
		correlation = state.Outer
	}
	if correlation != nil {
		parameters.Correlation, err = export(correlation.Row)
	}
	return parameters, err
}

func (execution *ForeignExecution) rescan(ctx context.Context, parameters catalog.ForeignScanParameters) error {
	if execution.batchScan == nil {
		return ForeignCallbackError(execution.Scan.ReScanForeignScan(ctx, parameters))
	}
	reuse, err := execution.batchScan.ReScanForeignBatch(ctx, parameters)
	execution.batchIndex = 0
	if err != nil {
		execution.batch = nil
	} else if !reuse {
		clear(execution.batch)
		execution.batch = execution.batch[:0]
	}
	return ForeignCallbackError(err)
}

func (execution *ForeignExecution) end(ctx context.Context) error {
	if execution.ended {
		return execution.closeError
	}
	execution.ended = true
	execution.active = false
	if execution.Scan != nil {
		execution.closeError = ForeignCallbackError(execution.Scan.EndForeignScan(context.WithoutCancel(ctx)))
		execution.Scan = nil
	}
	execution.Plan = catalog.ForeignPlan{}
	execution.Path = catalog.ForeignPath{}
	execution.Size = catalog.ForeignRelSize{}
	execution.Slots = nil
	execution.owner = nil
	execution.async = foreignAsyncState{}
	execution.batchScan, execution.batch, execution.batchIndex = nil, nil, 0
	return execution.closeError
}

func OpenForeignStage(ctx context.Context, state *State, source *Source, node *plan.SourceNode) (Stage, error) {
	return openForeignStage(ctx, state, source, node, node.Schema())
}

func openForeignStage(ctx context.Context, state *State, source *Source, node *plan.SourceNode, columns []catalog.Column) (Stage, error) {
	f := source.Foreign
	if f.LifetimeClosed {
		return Stage{}, fmt.Errorf("stuntgres: foreign scan owner has ended")
	}
	var execution *ForeignExecution
	if state.asyncAppendEligible() && state.asyncFrontier != nil {
		execution = state.asyncFrontier.admitted[node]
	}
	if execution != nil {
		f.Executions = append(f.Executions, execution)
	} else {
		for _, candidate := range f.Executions {
			if candidate.owner == state.foreignOwner && !candidate.active && !candidate.ended {
				execution = candidate
				break
			}
		}
	}
	if execution == nil {
		execution = &ForeignExecution{owner: state.foreignOwner}
		f.Executions = append(f.Executions, execution)
	}
	execution.active = true
	out := Stage{Source: source, Columns: columns, Selection: []int{}}
	if f.Query != nil {
		out.CacheWidth = f.Query.cache
	}
	started := false
	start := func(ctx context.Context) error {
		if host := source.LiveHost(); host != nil {
			host.ReleaseReplacementRead()
		}
		if err := f.InitializeHandler(source.LiveHost()); err != nil {
			return err
		}
		var parameters catalog.ForeignScanParameters
		var err error
		if f.Query != nil && execution.Scan == nil {
			// Discovery and explanation already exported this initial frame.
			// Only Begin reuses it; ReScan must export under current demand.
			parameters = catalog.ForeignScanParameters{
				Values:      CopyForeignCells(f.Query.request.Parameters.Values),
				Correlation: CopyForeignCells(f.Query.request.Parameters.Correlation),
			}
		} else {
			parameters, err = ForeignParameters(ctx, state, f)
		}
		if err != nil {
			return err
		}
		request := CopyForeignRequest(f.Request)
		request.Parameters = parameters
		if host := source.LiveHost(); host != nil {
			request.Characteristics, err = host.ForeignCharacteristics()
			if err != nil {
				return err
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
				return err
			}
			request.Characteristics = characteristics
		}
		if !execution.planned {
			planning := CopyForeignRequest(request)
			planning.Characteristics = nil
			planning.Transaction = nil
			planning.ExternalSQL = nil
			if err = f.Plan(ctx, planning, execution); err != nil {
				return err
			}
		}
		if err := observeForeignScan(ctx, state.observation, node, f, request, execution); err != nil {
			return err
		}
		if host := source.LiveHost(); host != nil {
			request.Transaction, err = host.EnlistForeign(ctx, f, &request, false)
			if err != nil {
				return err
			}
			if execution.async.capable {
				if err := host.TouchForeignScan(ctx, f); err != nil {
					return err
				}
			}
		}
		ctx = catalog.ExternalSQLExecutionContext(ctx, request.ExternalSQL)
		execution.snapshotRequest(request)
		if execution.Scan == nil {
			if provider, ok := f.Wrapper.(catalog.ForeignParallelScanProvider); ok &&
				f.Query == nil &&
				request.RowMark == nil &&
				!execution.async.capable &&
				state.foreignParallelMaximum >= 2 {
				safe, err := provider.IsForeignScanParallelSafe(ctx, CopyForeignRequest(request), execution.Plan)
				if err != nil {
					return ForeignCallbackError(err)
				}
				if safe {
					// Owner/participant mutations and every partition Begin stay on
					// this leader before any worker callback can run.
					if host := source.LiveHost(); host != nil {
						if err := host.TouchForeignScan(ctx, f); err != nil {
							return err
						}
					}
					parallel := newForeignParallelExecution(ctx)
					execution.Scan = parallel
					err := parallel.start(provider, request, execution.Plan, state.foreignParallelMaximum)
					recordDatabaseWorkers(source, state.foreignParallelMaximum, parallel.launched)
					if err != nil {
						return err
					}
					started = true
					return nil
				}
			}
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
		} else {
			if err = execution.rescan(ctx, parameters); err != nil {
				return err
			}
		}
		started = true
		return nil
	}
	var occurrence *Source
	if node != nil && state.Source != nil {
		occurrence = QuerySourceAt(state.Source, node.Occurrence)
	}
	importRow := func(ctx context.Context, row catalog.ForeignRow) ([]sqltype.Value, error) {
		if len(row) != len(execution.Plan.Attributes) {
			return nil, fmt.Errorf("stuntgres: foreign scan row width does not match its plan")
		}
		input, output := state.Input, state.Output
		if host := source.LiveHost(); host != nil {
			input, output = host.Environments()
		}
		if f.Query != nil {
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
		return f.ImportValues(ctx, row, execution.Slots, input, output, node, occurrence)
	}
	if execution.async.capable {
		execution.async.start = start
		execution.async.importRow = importRow
		execution.async.inputError = func(err error) error { return f.scanDiagnostic(err, execution, node, occurrence) }
		state.asyncFrontier.executions = append(state.asyncFrontier.executions, execution)
	}
	out.Produce = func(ctx context.Context, out *Stage) (bool, error) {
		if host := source.LiveHost(); host != nil {
			host.ReleaseReplacementRead()
		}
		if !started {
			if err := start(ctx); err != nil {
				return false, err
			}
		}
		if host := source.LiveHost(); host != nil {
			if err := host.TouchForeignScan(ctx, f); err != nil {
				return false, err
			}
		}
		var values []sqltype.Value
		if execution.async.capable {
			if err := execution.requestAsync(ctx); err != nil {
				return false, err
			}
			if err := execution.settleAsync(ctx, false); err != nil {
				return false, err
			}
			if execution.async.eof {
				return false, nil
			}
			values = execution.async.values
			execution.async.values, execution.async.buffered = nil, false
		} else if execution.batchScan != nil {
			if err := ctx.Err(); err != nil {
				execution.batch, execution.batchIndex = nil, 0
				return false, err
			}
			if execution.batchIndex == len(execution.batch) {
				batch := execution.batch[:0]
				var importErr error
				err := execution.batchScan.IterateForeignBatch(ctx, func(row catalog.ForeignRow) error {
					values, err := importRow(ctx, row)
					if err != nil {
						importErr = err
						return err
					}
					batch = append(batch, values)
					return nil
				})
				if err != nil {
					execution.batch, execution.batchIndex = nil, 0
					if importErr != nil {
						return false, importErr
					}
					return false, f.scanDiagnostic(err, execution, node, occurrence)
				}
				if len(batch) == 0 {
					// EOF must not discard a short first batch: a rescan can
					// still replay it without another FETCH or conversion.
					return false, nil
				}
				if len(batch) < len(execution.batch) {
					clear(execution.batch[len(batch):])
				}
				execution.batch, execution.batchIndex = batch, 0
			}
			values = execution.batch[execution.batchIndex]
			execution.batchIndex++
		} else {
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
				return false, f.scanDiagnostic(err, execution, node, occurrence)
			}
			if execution.request.Identity != nil {
				if err := validateForeignIdentity(identity, execution.request.Identity); err != nil {
					return false, err
				}
			}
			if execution.request.RowMark != nil {
				f.captured = append(f.captured, foreignCapturedRow{identity: CopyForeignCells(identity), request: execution.markRequest})
			}
			values, err = importRow(ctx, row)
			if err != nil {
				return false, err
			}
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
	out.Finish = func() error { execution.active = false; return nil }
	out.Reset = func(ctx context.Context, out *Stage) (bool, error) {
		if host := source.LiveHost(); host != nil {
			host.ReleaseReplacementRead()
		}
		if started {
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
	return out, nil
}

// The eager execution owner calls this before successful publication. Failure
// paths call it before releasing sources but preserve the primary failure.
func FinishForeignSources(ctx context.Context, source *Source) error {
	if source == nil {
		return nil
	}
	var failure error
	if source.Foreign != nil {
		if host := source.LiveHost(); host != nil {
			host.ReleaseReplacementRead()
		}
		if err := source.Foreign.lifetimeHolder.finishSource(ctx, source.Foreign); failure == nil {
			failure = err
		}
	}
	for _, child := range source.Sources {
		if child != source {
			if err := FinishForeignSources(ctx, child); failure == nil {
				failure = err
			}
		}
	}
	for _, segment := range source.Inheritance.Segments {
		if err := FinishForeignSources(ctx, segment.Prefix); failure == nil {
			failure = err
		}
	}
	for _, child := range []*Source{source.Nested.Inputs, source.Input} {
		if err := FinishForeignSources(ctx, child); failure == nil {
			failure = err
		}
	}
	return failure
}

// Local input happens inside some providers before ImportValues. Resolve its
// stable attribute through this execution's owned projection, then let the same
// retained alias/layout owner format the diagnostic. Other callbacks are intact.
func (f *ForeignQuerySource) scanDiagnostic(err error, execution *ForeignExecution, node *plan.SourceNode, source *Source) error {
	return f.scanInputDiagnostic(err, execution, node, source, node != nil)
}

func (f *ForeignQuerySource) IdentityScanDiagnostic(err error, execution *ForeignExecution) error {
	return f.scanInputDiagnostic(err, execution, nil, nil, true)
}

func (f *ForeignQuerySource) ModifyDiagnostic(err error, columns []catalog.PostgresFDWModifyColumn) error {
	var input *catalog.ForeignColumnInputError
	if !errors.As(err, &input) {
		return err
	}
	if input != nil && input.Err != nil {
		for _, column := range columns {
			if column.Attribute == input.Attribute && column.Slot >= 0 && column.Slot < len(f.Columns) {
				return f.columnDiagnostic(err, nil, nil, column.Slot)
			}
		}
	}
	return errors.New("stuntgres: invalid foreign column input attribute")
}

func (f *ForeignQuerySource) scanInputDiagnostic(err error, execution *ForeignExecution, node *plan.SourceNode, source *Source, diagnose bool) error {
	if err == nil {
		return nil
	}
	var input *catalog.ForeignColumnInputError
	if !errors.As(err, &input) {
		return ForeignCallbackError(err)
	}
	if input != nil && input.Err != nil && diagnose {
		for i, attribute := range execution.Plan.Attributes {
			if attribute != input.Attribute {
				continue
			}
			if i < len(execution.Slots) {
				slot := execution.Slots[i]
				if slot >= 0 && slot < len(f.Columns) {
					return ForeignCallbackError(f.columnDiagnostic(err, node, source, slot))
				}
			}
			break
		}
	}
	return errors.New("stuntgres: invalid foreign column input attribute")
}

func (f *ForeignQuerySource) columnDiagnostic(err error, node *plan.SourceNode, source *Source, slot int) error {
	var record *sqlstate.Error
	if !errors.As(err, &record) {
		return err
	}
	column := f.Columns[slot].Name
	relation := f.Request.Table
	if node != nil {
		// Layout bridges retained alias slots to the live physical import slots.
		aliasSlot := foreignAliasSlot(source, slot)
		if aliasSlot >= 0 && aliasSlot < len(node.ColumnAliases) {
			column = node.ColumnAliases[aliasSlot]
		}
		if node.RangeName != "" {
			relation = node.RangeName
		}
	}
	result := *record
	line := fmt.Sprintf("column \"%s\" of foreign table \"%s\"", column, relation)
	if result.Context != "" {
		result.Context += "\n"
	}
	result.Context += line
	return sqlstate.WithDiagnostic(err, &result)
}

func foreignAliasSlot(source *Source, slot int) int {
	if source == nil || source.Input == nil {
		return slot
	}
	input := foreignAliasSlot(source.Input, slot)
	if input < 0 {
		return -1
	}
	for retained, live := range source.Layout {
		if live == input {
			return retained
		}
	}
	return -1
}

// One statement or logical SQL cursor owns each captured foreign source. A
// finalizer can finish one completed entry early; Finish drains the remaining
// entries through this same authority, never through a second cleanup list.
type ForeignScanHolder struct {
	sources    []*ForeignQuerySource
	closeError error
}

func (owner *ForeignScanHolder) Add(source *ForeignQuerySource) {
	source.lifetimeHolder = owner
	owner.sources = append(owner.sources, source)
}

func (owner *ForeignScanHolder) finishSource(ctx context.Context, source *ForeignQuerySource) error {
	if source.LifetimeClosed {
		return source.closeError
	}
	source.LifetimeClosed = true
	if err := owner.finishRequests(ctx); source.closeError == nil {
		source.closeError = err
	}
	for _, execution := range source.Executions {
		if err := execution.end(ctx); source.closeError == nil {
			source.closeError = err
		}
	}
	if owner.closeError == nil {
		owner.closeError = source.closeError
	}
	return source.closeError
}

func (owner *ForeignScanHolder) Finish(ctx context.Context) error {
	if owner == nil {
		return nil
	}
	for _, source := range owner.sources {
		owner.finishSource(ctx, source)
	}
	return owner.closeError
}
