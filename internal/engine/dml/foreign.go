package dml

import (
	"context"
	"database/sql/driver"
	"errors"
	"slices"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/fdw"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/sqltype"

	"stuntgres/internal/sqlstate"
)

// ForeignInheritedTarget is one admitted foreign descendant of a foreign
// inheritance parent for UPDATE or DELETE without ONLY.
type ForeignInheritedTarget struct {
	Ref      ids.ObjectRef
	Relation *catalog.Relation
	Layout   []int // parentSlot -> childSlot, or nil when layouts match identically
	Foreign  *exec.ForeignQuerySource
	Postgres *PostgresForeignWrite
}

// ForeignCommand is one foreign-table INSERT, UPDATE or DELETE: the binding,
// the modification kind, the captured foreign target and query Inputs, the
// canonical parameters, the statement evaluation, the INSERT ... SELECT query
// root, the catalog of the command's authority and the bound VALUES rows.
type ForeignCommand struct {
	Binding           analyze.Binding
	Op                catalog.ForeignModifyOperation
	Foreign           *exec.ForeignQuerySource
	Inputs            *exec.Source
	Parameters        []sqltype.Value
	Evaluation        exec.Context
	QueryRoot         plan.Node
	Catalog           catalog.Read
	Expressions       [][]expr.Expr
	Postgres          *PostgresForeignWrite
	PostgresOutput    sqltype.OutputEnvironment
	InheritedForeign  []ForeignInheritedTarget
	LocalSource       *exec.Source
	LocalSchema       string
	DefaultOccurrence exec.DefaultOccurrence
}

// ExecuteForeign runs a foreign-table INSERT, UPDATE or DELETE after the
// root has captured the foreign target and the query sources, released
// Engine.mu and the replacement read: it plans the modification, enters it,
// then sends a bounded direct update/delete, inserts evaluated rows, or mutates
// rows from the identity scan (plus any admitted inherited descendants).
// It owns Inputs and LocalSource, including any frozen-layout wrapper.
func ExecuteForeign(h Host, in ForeignCommand) (outcome Outcome, err error) {
	b, op, inputs, parameters := in.Binding, in.Op, in.Inputs, in.Parameters
	defer func() { inputs.Close() }()
	localSource := in.LocalSource
	defer func() {
		if localSource != nil {
			localSource.Close()
		}
	}()
	event := stored.TriggerInsert
	switch op {
	case catalog.ForeignUpdate:
		event = stored.TriggerUpdate
	case catalog.ForeignDelete:
		event = stored.TriggerDelete
	}
	if err := BeforeStatement(h, b, event); err != nil {
		return Outcome{}, err
	}
	if err := RegisterAfterStatement(h, b, event); err != nil {
		return Outcome{}, err
	}
	defer CompleteAfterStatement(h, b, event, &outcome, &err)
	if in.Postgres != nil && ForeignMutationPruned(&b, op) {
		var output *exec.FinalRows
		if b.Returning != nil {
			output = exec.NewFinalRows(b.Returning.Schema, 0)
			_, output.Output = h.Environments()
		}
		return finishMutationResult(h, b, output, 0)
	}
	input, output := h.Environments()
	if in.Postgres != nil {
		in.Postgres.Spec.Direct = planPostgresDirectModify(h.Context(), &b, h.Command(), &in.Postgres.Spec, exec.ForeignPlanningInput{
			Output: output, ExportValue: in.Foreign.ExportValue, Parameters: parameters,
		})
	}
	direct := in.Postgres != nil && in.Postgres.Spec.Direct != nil
	var state *exec.State
	if !direct {
		state = &exec.State{
			Source:     inputs,
			SourceMode: exec.SourceReusable,
			Parameters: parameters,
			Input:      input,
			Output:     output,
			Ctes:       h.CTEInvocation(),
			Locking:    inputs.Locks != nil,
		}
		state.Methods = h.AdmittedPlannerMethods()
		state.CapturePlannerAdmission()
		defer state.ReleaseMemberships()
		defer outcome.finishSources(state, &err)
	}
	m, err := beginForeignModification(h, state, in.Foreign, in.Postgres, op, in.PostgresOutput)
	if err != nil {
		return Outcome{}, err
	}
	if direct {
		ctx := h.Context()
		affected, _, _, err := m.ApplyPostgres(ctx, h, catalog.PostgresFDWModifyInput{DirectParameters: parameters})
		if err != nil {
			return Outcome{}, err
		}
		exec.ObserveLogicalWrite(ctx, affected)
		return finishMutationResult(h, b, nil, affected)
	}
	if err = exec.SelectQuerySources(h.Context(), inputs); err != nil {
		return Outcome{}, err
	}
	inputs = view.FreezeWriteSources(inputs, b.QuerySources, h.QueryAuthority(), h)
	state.Source = inputs
	evaluation := in.Evaluation
	evaluation.Query = state
	evaluation.Scope, evaluation.Frame = 1, 1
	evaluation.Host = h
	evaluation.Physical.Table = b.Ref    // Actual relation identity, never a fabricated row ID.
	evaluation.OldPhysical.Table = b.Ref // Same relation identity for OLD system attributes.
	localResult := in.Postgres.localResultFrame(b.Relation)
	if op == catalog.ForeignInsert {
		var stream *foreignTriggerInsert
		if HasRowTriggers(b.Relation, stored.TriggerInsert, stored.TriggerBefore) || HasRowTriggers(b.Relation, stored.TriggerInsert, stored.TriggerAfter) {
			stream = &foreignTriggerInsert{modification: m, binding: b, after: HasRowTriggers(b.Relation, stored.TriggerInsert, stored.TriggerAfter), localResult: localResult}
			if b.Returning != nil {
				stream.output = exec.NewFinalRows(b.Returning.Schema, 0)
				_, stream.output.Output = h.Environments()
			}
			command := h.Command()
			command.ForeignTriggerInsert = stream
			defer func() {
				command.ForeignTriggerInsert = nil
				if err != nil && stream.output != nil {
					stream.output.Close()
				}
			}()
		}
		var rows [][]sqltype.Value
		if b.CommandQuery {
			b.Query = &plan.Query{Root: in.QueryRoot}
			borrowed := *state
			borrowed.SourceMode = exec.SourceBorrowed
			defer borrowed.ReleaseMemberships()
			batch, err := evaluateInsertQuery(h.Context(), b, &borrowed, in.Catalog.Get(b.Relation.Namespace()).Name(), h, evaluation.DefaultOccurrence)
			if err != nil {
				return Outcome{}, err
			}
			rows = batch.Values
		} else {
			if stream == nil {
				rows = make([][]sqltype.Value, 0, len(b.Insert.Rows))
			}
			inputActual := exec.DMLObservationOf(h.Context()).Role(exec.DMLInsertInput)
			inputActual.BeginLoop()
			for i, raw := range b.Insert.Rows {
				inputActual.StartWork()
				row := make([]sqltype.Value, len(b.Relation.Columns))
				for j, c := range b.Relation.Columns {
					row[j] = sqltype.Null(c.Usage.Type)
				}
				if len(b.Insert.Projection) != 0 {
					if err := EvaluateInsertValuesRow(in.Catalog, &b, in.Expressions[i], raw, row, len(b.Insert.Rows) > 1, &evaluation); err != nil {
						inputActual.EndWork()
						return Outcome{}, err
					}
				} else {
					for j, defaultExpr := range b.Insert.Defaults {
						if defaultExpr == nil {
							continue
						}
						if !insertValuesColumnSupplied(&b, i, j) {
							row[j], err = defaultExpr.Eval(&evaluation)
							if err != nil {
								inputActual.EndWork()
								return Outcome{}, err
							}
						}
					}
					if err = applyInsertValuesAssignments(in.Catalog, &b, i, in.Expressions[i], row, &evaluation); err != nil {
						inputActual.EndWork()
						return Outcome{}, err
					}
				}
				inputActual.EndWork()
				inputActual.Emit()
				before, failure := before(h, b.Relation, BeforeRow{Relation: b.Ref, Event: BeforeInsert, New: row})
				if failure != nil {
					return Outcome{}, failure
				}
				if !before.Proceed {
					continue
				}
				row = before.Row
				if err := table.EvaluateGenerations(evaluation.Context, b.Relation, row, &evaluation); err != nil {
					return Outcome{}, err
				}
				if stream != nil {
					if err := stream.accept(h, row, &evaluation); err != nil {
						return Outcome{}, err
					}
					continue
				}
				rows = append(rows, row)
			}
		}
		if stream != nil {
			return finishMutationResult(h, b, stream.output, stream.count)
		}
		return foreignInsertResult(h, m, b, rows, localResult, &evaluation)
	}
	return executeForeignRowMutation(h, m, b, state, &evaluation, in, &localSource)
}

func foreignInsertResult(h Host, m *fdw.Modification, b analyze.Binding, rows [][]sqltype.Value, localResult []sqltype.Value, evaluation *exec.Context) (Outcome, error) {
	var output *exec.FinalRows
	if b.Returning != nil {
		output = exec.NewFinalRows(b.Returning.Schema, 0)
		_, output.Output = h.Environments()
	}
	rowByRow := b.Returning != nil || b.ViewWrite != nil && len(view.ViewWriteOf(b.ViewWrite).Checks()) != 0
	accept := func(row []sqltype.Value, ctid string) error {
		if row == nil {
			row = localResult
		}
		if err := setForeignPhysicalTID(h.Context(), &evaluation.Physical, ctid); err != nil {
			return err
		}
		if err := CheckViewRow(h, &b, row, evaluation); err != nil {
			return err
		}
		return projectReturning(h, b, output, row, nil, evaluation)
	}
	var count int64
	var err error
	if m.UsesPostgresModify() {
		count, err = m.InsertPostgresRows(h.Context(), h, rows, rowByRow, accept)
	} else {
		count, err = m.InsertRows(h.Context(), h, rows, rowByRow, func(row []sqltype.Value) error {
			return accept(row, "")
		})
	}
	if err != nil {
		if output != nil {
			output.Close()
		}
		return Outcome{}, err
	}
	return finishMutationResult(h, b, output, count)
}

func foreignTargetRows(ctx context.Context, h Host, m *fdw.Modification) ([]foreignMutationRow, error) {
	f := m.Source
	r := exec.CopyForeignRequest(m.Request.ForeignRequest)
	r.Identity = &m.Request.Targets
	execution := &exec.ForeignExecution{}
	planning := exec.CopyForeignRequest(r)
	planning.Transaction = nil
	planning.Characteristics = nil
	planning.ExternalSQL = nil
	if err := f.Plan(ctx, planning, execution); err != nil {
		return nil, err
	}
	f.Executions = append(f.Executions, execution)
	ctx = catalog.ExternalSQLExecutionContext(ctx, r.ExternalSQL)
	scan, err := f.Wrapper.BeginForeignScan(ctx, exec.CopyForeignRequest(r), execution.Plan)
	execution.Scan = scan
	if err != nil {
		return nil, exec.ForeignCallbackError(err)
	}
	identityScan, ok := scan.(catalog.ForeignIdentityScan)
	if !ok {
		return nil, sqlstate.New("0A000", "foreign modification scan does not supply row identity")
	}
	var rows []foreignMutationRow
	targetActual := exec.DMLObservationOf(ctx).Role(exec.DMLTargetScan)
	stock := m.UsesPostgresModify()
	var physicalIdentities map[string]struct{}
	if stock {
		physicalIdentities = make(map[string]struct{})
	}
	input, output := h.Environments()
	targetActual.BeginLoop()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		targetActual.StartWork()
		row, identity, present, err := identityScan.IterateForeignIdentity(ctx)
		targetActual.EndWork()
		if err != nil {
			if stock {
				return nil, f.IdentityScanDiagnostic(err, execution)
			}
			return nil, exec.ForeignCallbackError(err)
		}
		if !present {
			break
		}
		exec.ObserveLogicalAccess(ctx)
		targetActual.Emit()
		if len(identity) != len(m.Request.Targets.Names) {
			return nil, errors.New("stuntgres: foreign row identity width does not match its descriptor")
		}
		if stock {
			if len(identity) != 1 {
				return nil, errors.New("stuntgres: stock foreign row identity must have one attribute")
			}
			token, ok := identity[0].(string)
			if !ok || token == "" {
				return nil, errors.New("stuntgres: invalid stock foreign row identity")
			}
			if _, exists := physicalIdentities[token]; exists {
				return nil, errors.New("stuntgres: ambiguous stock foreign row identity")
			}
			physicalIdentities[token] = struct{}{}
		}
		for _, cell := range identity {
			if !driver.IsValue(cell) {
				return nil, errors.New("stuntgres: foreign row identity contains a non-driver value")
			}
			if !fdw.IdentityComparable(cell) {
				return nil, errors.New("stuntgres: foreign row identity contains a noncomparable driver value")
			}
		}
		var values []sqltype.Value
		if stock {
			values, err = f.ImportModifyValues(ctx, row, execution.Slots, input, output)
		} else {
			values, err = f.ImportValues(ctx, row, execution.Slots, input, output, nil, nil)
		}
		if err != nil {
			return nil, err
		}
		rows = append(rows, foreignMutationRow{Row: values, Identity: exec.CopyForeignCells(identity)})
	}
	return rows, nil
}
func projectChildToParent(childRow []sqltype.Value, layout []int, scratch []sqltype.Value) []sqltype.Value {
	if layout == nil || childRow == nil {
		return childRow
	}
	for i, slot := range layout {
		scratch[i] = childRow[slot]
	}
	return scratch
}

func applyParentUpdateToChild(childOld, parentNew []sqltype.Value, targets []int, layout []int) []sqltype.Value {
	if layout == nil {
		return parentNew
	}
	childNew := slices.Clone(childOld)
	for _, p := range targets {
		childNew[layout[p]] = parentNew[p]
	}
	return childNew
}

func beginForeignModification(h Host, state *exec.State, foreign *exec.ForeignQuerySource, postgres *PostgresForeignWrite, op catalog.ForeignModifyOperation, postgresOutput sqltype.OutputEnvironment) (*fdw.Modification, error) {
	// Selection and its optional EXPLAIN callback must see the same current
	// imported frame that Begin/Exec will receive. Keep this request private to
	// the modification; the real scan/source lifetime remains with Inputs.
	if err := foreign.InitializeHandler(h); err != nil {
		return nil, err
	}
	target := *foreign
	if state != nil {
		var err error
		target.Request.Parameters, err = exec.ForeignParameters(h.Context(), state, foreign)
		if err != nil {
			return nil, err
		}
	}
	var m *fdw.Modification
	var err error
	if postgres != nil {
		m, err = fdw.PlanPostgresModification(h.Context(), &target, &postgres.Spec, postgresOutput)
	} else {
		m, err = fdw.PlanModification(h.Context(), &target, op, false)
	}
	if err != nil {
		return nil, err
	}
	// Planning owns the detached request snapshot, not a second scan lifetime.
	// Identity executions must register on the source that Inputs will close.
	m.Source = foreign
	if err = m.Begin(h.Context(), h); err != nil {
		return nil, err
	}
	return m, nil
}
