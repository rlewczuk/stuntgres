package core

import (
	"database/sql/driver"
	"fmt"
	"slices"
	"time"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core/explain"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func explainChild(statement *parser.Explain) parser.Statement {
	return statement.Statement
}

func explainChildPosition(statement parser.Statement) parser.Position {
	switch child := statement.(type) {
	case *parser.CreateQueryTable:
		return child.Pos
	case *parser.DeclareCursor:
		return child.Pos
	case *parser.ExecuteSQL:
		return child.Pos
	}
	return parser.Position{}
}

func explainSupportedChild(statement parser.Statement) bool {
	switch statement.(type) {
	case *parser.Select, *parser.Insert, *parser.Update, *parser.Delete, *parser.Merge:
		return true
	}
	return false
}

// newExplainRenderer starts a renderer over scope's statement host.
func newExplainRenderer(scope *StatementScope, auth AuthorizationView, options explain.Options) (*explain.Renderer, error) {
	return explain.NewRenderer((*statementHost)(scope), auth, options)
}

func (e *Engine) explainSchemaLocked(format string) []catalog.Column {
	id := sqltype.Text
	if format == "json" {
		id = sqltype.JSON
	} else if format == "xml" {
		id = sqltype.XML
	}
	typ, _ := e.Catalog.Current().LookupType(id)
	return []catalog.Column{{Name: "QUERY PLAN", Usage: typ.Usage()}}
}

func (e *Engine) describeExplain(scope *StatementScope, statement *parser.Explain) (Description, error) {
	child := explainChild(statement)
	if !explainSupportedChild(child) {
		return Description{}, explain.Error("0A000", "EXPLAIN for this statement is not supported", explainChildPosition(child))
	}
	e.Mu.Lock()
	defer e.Mu.Unlock()
	if err := scope.RefreshRelationGrantsLocked(); err != nil {
		return Description{}, err
	}
	auth, err := scope.statementAuthorizationLocked(child)
	if err != nil {
		return Description{}, err
	}
	var bound explain.Bound
	description, err := e.describeBoundOperationRelock(scope, child, auth, &bound)
	if err != nil {
		return Description{}, err
	}
	format, err := explain.DescribeFormat(statement)
	if err != nil {
		return Description{}, err
	}
	description.Results = e.explainSchemaLocked(format)
	return description, nil
}

func (e *Engine) executeExplain(scope *StatementScope, statement *parser.Explain, count int, importFrame FrameImporter) (Result, error) {
	child := explainChild(statement)
	if !explainSupportedChild(child) {
		return Result{}, explain.Error("0A000", "EXPLAIN for this statement is not supported", explainChildPosition(child))
	}
	options, optionErr := explain.Options{}, error(nil)
	if admission := scope.explainAdmission; admission != nil {
		options, optionErr = admission.options, admission.err
	} else {
		options, optionErr = explain.ValidateOptions(statement, scope.Op.EffectiveSettings().OverexplainLoaded())
	}
	if optionErr == nil && options.Analyze {
		return e.executeExplainAnalyze(scope, statement, count, importFrame, options)
	}
	var planningStart time.Time
	if options.Summary {
		planningStart = time.Now()
	}
	e.Mu.Lock()
	err := scope.RefreshRelationGrantsLocked()
	var auth AuthorizationView
	if err == nil {
		auth, err = scope.statementAuthorizationLocked(child)
	}
	var bound explain.Bound
	var description Description
	if err == nil {
		description, err = e.describeBoundOperationRelock(scope, child, auth, &bound)
	}
	if err == nil {
		err = scope.beginBoundStatementStatsLocked(statement, &bound.Binding, uint32(auth.State.CurrentUser.ID()))
		if err == nil {
			err = optionErr
		}
	}
	if err == nil && count != description.Parameters.Count {
		err = fmt.Errorf("stuntgres: got %d arguments, want %d", count, description.Parameters.Count)
	}
	var rendering explainRendering
	if err == nil {
		rendering, err = e.beginExplainRenderingLocked(scope, auth, options)
	}
	e.Mu.Unlock()
	if err != nil {
		return Result{}, err
	}
	schema, renderer, captured, exportValue := rendering.schema, rendering.renderer, rendering.captured, rendering.exportValue
	scope.ReleaseReplacementRead()
	// Import arguments before provider planning, without evaluating expressions.
	frame := make([]sqltype.Value, description.Parameters.Count)
	if importFrame != nil {
		environment, captureErr := scope.borrowParameterInput(description.Parameters.Types)
		if captureErr != nil {
			return Result{}, captureErr
		}
		if err := importFrame(scope.executionContext(), description.Parameters, frame, environment); err != nil {
			return Result{}, err
		}
	}
	var values []driver.Value
	if exportValue != nil {
		for _, value := range frame {
			cell, err := exportValue(scope.executionContext(), value, scope.Output)
			if err != nil {
				return Result{}, err
			}
			if bytes, ok := cell.([]byte); ok {
				cell = slices.Clone(bytes)
			}
			values = append(values, cell)
		}
	}
	renderer.SetForeignParameters(exportValue, frame, values)
	e.Mu.Lock()
	err = renderer.ForeignFence(captured)
	var lines []string
	if err == nil {
		lines, err = renderer.Command(child, bound)
	}
	if err == nil {
		err = renderer.ForeignFence(captured)
	}
	if err == nil {
		err = scope.RefreshRelationGrantsLocked()
	}
	if err == nil {
		current, authorityErr := scope.statementAuthorizationLocked(child)
		err = authorityErr
		if err == nil {
			var finalBound explain.Bound
			_, err = e.describeBoundOperationRelock(scope, child, current, &finalBound)
		}
	}
	var rows [][]sqltype.Value
	if err == nil {
		var summaries explain.Summaries
		if options.Summary {
			planning := time.Since(planningStart)
			summaries.Planning = &planning
		}
		rows, err = explain.Output(scope.executionContext(), schema, options, []*explain.Renderer{renderer}, lines, summaries)
	}
	if err == nil {
		err = renderer.ForeignFence(captured)
	}
	e.Mu.Unlock()
	if err != nil {
		return Result{}, err
	}
	if err := scope.beginProtocolSimplePortal(); err != nil {
		return Result{}, err
	}
	scope.CompleteUtility()
	return anonymousResult(schema, rows, 0)
}

// explainRendering is what the planning window of EXPLAIN leaves for the
// unlocked parameter import and the rendering window.
type explainRendering struct {
	schema      []catalog.Column
	renderer    *explain.Renderer
	captured    *catalog.State
	exportValue exec.ForeignValueExporter
}

// beginExplainRenderingLocked builds the renderer. Rendering holds the catalog
// ownership window, but never captures rows or invokes expression providers,
// defaults, triggers, or fold publication.
func (e *Engine) beginExplainRenderingLocked(scope *StatementScope, auth AuthorizationView, options explain.Options) (explainRendering, error) {
	schema := e.explainSchemaLocked(options.Format)
	renderer, err := newExplainRenderer(scope, auth, options)
	if err != nil {
		return explainRendering{}, err
	}
	captured := auth.Catalog.State()
	_, exportValue, _ := e.Foreign.Codecs()
	return explainRendering{schema: schema, renderer: renderer, captured: captured, exportValue: exportValue}, nil
}
