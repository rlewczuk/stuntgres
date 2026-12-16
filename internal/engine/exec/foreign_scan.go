package exec

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"math"
	"slices"
	"stuntgres/internal/engine/catalog"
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

func exportForeignParameter(ctx context.Context, f *ForeignQuerySource, output sqltype.OutputEnvironment, values []sqltype.Value) ([]driver.Value, error) {
	out := make([]driver.Value, len(values))
	for i, value := range values {
		cell, err := f.ExportValue(ctx, value, output)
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

func ForeignParameters(ctx context.Context, state *State, f *ForeignQuerySource) (catalog.ForeignScanParameters, error) {
	var parameters catalog.ForeignScanParameters
	var err error
	parameters.Values, err = exportForeignParameter(ctx, f, state.Output, state.Parameters)
	if err != nil {
		return parameters, err
	}
	correlation := state.Invocation
	if correlation == nil {
		correlation = state.Outer
	}
	if correlation != nil {
		parameters.Correlation, err = exportForeignParameter(ctx, f, state.Output, correlation.Row)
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
	run := &foreignScanRun{state: state, source: source, f: f, node: node, execution: execution}
	if node != nil && state.Source != nil {
		run.occurrence = QuerySourceAt(state.Source, node.Occurrence)
	}
	if execution.async.capable {
		execution.async.start = run.start
		execution.async.importRow = run.importRow
		execution.async.inputError = run.inputError
		state.asyncFrontier.executions = append(state.asyncFrontier.executions, execution)
	}
	out.Produce = run.produce
	out.Finish = run.finish
	out.Reset = run.reset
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
