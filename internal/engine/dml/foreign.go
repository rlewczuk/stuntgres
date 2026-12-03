package dml

import (
	"context"
	"database/sql/driver"
	"errors"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/fdw"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/sqltype"

	"stuntgres/internal/sqlstate"
)

// ForeignCommand is one foreign-table INSERT, UPDATE or DELETE: the binding,
// the modification kind, the captured foreign target and query Inputs, the
// canonical parameters, the statement evaluation, the INSERT ... SELECT query
// root, the catalog of the command's authority and the bound VALUES rows.
type ForeignCommand struct {
	Binding     analyze.Binding
	Op          catalog.ForeignModifyOperation
	Foreign     *exec.ForeignQuerySource
	Inputs      *exec.Source
	Parameters  []sqltype.Value
	Evaluation  exec.Context
	QueryRoot   plan.Node
	Catalog     catalog.Read
	Expressions [][]expr.Expr
}

// ExecuteForeign runs a foreign-table INSERT, UPDATE or DELETE after the
// root has captured the foreign target and the query sources, released
// Engine.mu and the replacement read: it plans the modification, enters it,
// then inserts the evaluated rows or updates and deletes the rows the
// identity scan returns. It owns Inputs, including any frozen-layout wrapper.
func ExecuteForeign(h Host, in ForeignCommand) (outcome Outcome, err error) {
	b, op, inputs, parameters := in.Binding, in.Op, in.Inputs, in.Parameters
	defer func() { inputs.Close() }()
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
	input, output := h.Environments()
	state := &exec.State{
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
	// Selection and its optional EXPLAIN callback must see the same current
	// imported frame that Begin/Exec will receive. Keep this request private to
	// the modification; the real scan/source lifetime remains with Inputs.
	if err := in.Foreign.InitializeHandler(h); err != nil {
		return Outcome{}, err
	}
	target := *in.Foreign
	target.Request.Parameters, err = exec.ForeignParameters(h.Context(), state, in.Foreign)
	if err != nil {
		return Outcome{}, err
	}
	m, err := fdw.PlanModification(h.Context(), &target, op, false)
	if err != nil {
		return Outcome{}, err
	}
	// Planning owns the detached request snapshot, not a second scan lifetime.
	// Identity executions must register on the source that Inputs will close.
	m.Source = in.Foreign
	if err = m.Begin(h.Context(), h); err != nil {
		return Outcome{}, err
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
	evaluation.Physical.Table = b.Ref // Actual relation identity, never a fabricated row ID.
	if op == catalog.ForeignInsert {
		var stream *foreignTriggerInsert
		if HasRowTriggers(b.Relation, stored.TriggerInsert, stored.TriggerBefore) || HasRowTriggers(b.Relation, stored.TriggerInsert, stored.TriggerAfter) {
			stream = &foreignTriggerInsert{modification: m, binding: b, after: HasRowTriggers(b.Relation, stored.TriggerInsert, stored.TriggerAfter)}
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
						supplied := false
						for k, target := range b.Targets {
							if target == j && b.Expressions[i][k] != nil && (len(b.ArrayTargets) == 0 || b.ArrayTargets[k] == nil) {
								supplied = true
								break
							}
						}
						if !supplied {
							row[j], err = defaultExpr.Eval(&evaluation)
							if err != nil {
								inputActual.EndWork()
								return Outcome{}, err
							}
						}
					}
					for j, rawValue := range raw {
						if b.Expressions[i][j] == nil {
							continue
						}
						target := b.Targets[j]
						if len(b.ArrayTargets) != 0 && b.ArrayTargets[j] != nil {
							row[target], err = b.ArrayTargets[j].ApplyExpression(&evaluation, row[target], in.Expressions[i][j])
						} else {
							row[target], err = in.Expressions[i][j].Eval(&evaluation)
						}
						if err != nil {
							inputActual.EndWork()
							return Outcome{}, analyze.InsertValueError(in.Catalog, err, b.Relation.Columns[target], rawValue, nil)
						}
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
		return foreignInsertResult(h, m, b, rows, &evaluation)
	}
	return executeForeignRowMutation(h, m, b, state, &evaluation)
}

func foreignInsertResult(h Host, m *fdw.Modification, b analyze.Binding, rows [][]sqltype.Value, evaluation *exec.Context) (Outcome, error) {
	var output *exec.FinalRows
	if b.Returning != nil {
		output = exec.NewFinalRows(b.Returning.Schema, 0)
		_, output.Output = h.Environments()
	}
	rowByRow := b.Returning != nil || b.ViewWrite != nil && len(view.ViewWriteOf(b.ViewWrite).Checks) != 0
	count, err := m.InsertRows(h.Context(), h, rows, rowByRow, func(row []sqltype.Value) error {
		if err := CheckViewRow(h, &b, row, evaluation); err != nil {
			return err
		}
		return projectReturning(h, b, output, row, nil, evaluation)
	})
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
	targetActual.BeginLoop()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		targetActual.StartWork()
		row, identity, present, err := identityScan.IterateForeignIdentity(ctx)
		targetActual.EndWork()
		if err != nil {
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
		for _, cell := range identity {
			if !driver.IsValue(cell) {
				return nil, errors.New("stuntgres: foreign row identity contains a non-driver value")
			}
			if !fdw.IdentityComparable(cell) {
				return nil, errors.New("stuntgres: foreign row identity contains a noncomparable driver value")
			}
		}
		input, output := h.Environments()
		values, err := f.ImportValues(ctx, row, execution.Slots, input, output, nil, nil)
		if err != nil {
			return nil, err
		}
		rows = append(rows, foreignMutationRow{Row: values, Identity: exec.CopyForeignCells(identity)})
	}
	return rows, nil
}
func executeForeignRowMutation(h Host, m *fdw.Modification, b analyze.Binding, state *exec.State, evaluation *exec.Context) (outcome Outcome, err error) {
	ctx := h.Context()
	event := stored.TriggerDelete
	if b.Update != nil {
		event = stored.TriggerUpdate
	}
	after := HasRowTriggers(b.Relation, event, stored.TriggerAfter)
	rows, err := foreignTargetRows(ctx, h, m)
	if err != nil {
		return Outcome{}, err
	}
	ctx = catalog.ExternalSQLExecutionContext(ctx, m.Request.ExternalSQL)
	var from plan.Node
	predicate := b.Predicate
	sourceWidth := b.Delete.SourceWidth
	if b.Update != nil {
		from, predicate, sourceWidth = b.Update.From, b.Update.Predicate, b.Update.SourceWidth
	} else {
		from = b.Delete.Using
	}
	var stage exec.Stage
	var frame []sqltype.Value
	sourceCount := 1
	if from != nil {
		state.IdentityReads = exec.QueryHasIdentityReads(from) || exec.BoundHasIdentityReads(predicate)
		if b.Update != nil {
			for _, expression := range b.Update.Assignments {
				state.IdentityReads = state.IdentityReads || exec.BoundHasIdentityReads(expression)
			}
			for _, target := range b.Update.ArrayTargets {
				state.IdentityReads = state.IdentityReads || exec.AssignmentTargetHasIdentityReads(target)
			}
		}
		if b.Returning != nil {
			for _, expression := range b.Returning.Expressions {
				state.IdentityReads = state.IdentityReads || exec.BoundHasIdentityReads(expression)
			}
		}
		stage, err = exec.OpenNode(ctx, state, from)
		if err != nil {
			return Outcome{}, err
		}
		defer outcome.finishQueryStage(&stage, &err)
		if err := stage.Drain(ctx); err != nil {
			return Outcome{}, err
		}
		sourceCount = stage.Count()
		if sourceCount != 0 {
			frame = make([]sqltype.Value, len(b.Relation.Columns)+sourceWidth)
		}
	}
	var output *exec.FinalRows
	keep := false
	if b.Returning != nil {
		output = exec.NewFinalRows(b.Returning.Schema, 0)
		_, output.Output = h.Environments()
		defer func() {
			if !keep {
				output.Close()
			}
		}()
	}
	var seen fdw.IdentitySet
	var count int64
	roles := exec.DMLObservationOf(ctx)
	pairActual := roles.Role(exec.DMLCandidateJoin)
	predicateActual := roles.Role(exec.DMLPredicate)
	pairActual.BeginLoop()
	predicateActual.BeginLoop()
	qualification := exec.NewQualification(predicate)
	for _, candidate := range rows {
		identityChecked := false
		for i := range sourceCount {
			if err := ctx.Err(); err != nil {
				return Outcome{}, err
			}
			pairActual.StartWork()
			evaluation.Row = candidate.Row
			if from != nil {
				copy(frame, candidate.Row)
				copy(frame[len(b.Relation.Columns):], stage.Source.Row(stage.Index(i)))
				evaluation.Row = frame
				evaluation.BindQueryIdentity(stage.Source, stage.Index(i))
			}
			pairActual.Emit()
			pairActual.EndWork()
			predicateActual.StartWork()
			matches, err := qualification.Matches(evaluation)
			predicateActual.EndWork()
			if err != nil {
				return Outcome{}, err
			}
			if from != nil {
				exec.KeepResolved(stage.Source.Row(stage.Index(i)), frame[len(b.Relation.Columns):])
			}
			if !matches {
				continue
			}
			predicateActual.Emit()
			if identityChecked {
				continue
			}
			identityChecked = true
			if !seen.Add(candidate.Identity) {
				continue
			}
			var returned catalog.ForeignRow
			var present bool
			if b.Update != nil {
				row, err := EvaluateUpdateAssignments(evaluation, b.Update, b.Targets, candidate.Row)
				if err != nil {
					return Outcome{}, err
				}
				if b.Relation.HasTriggers() {
					targets := updateTargetAttributes(h, b.Ref, b.Relation, b.Targets, nil)
					before, failure := before(h, b.Relation, BeforeRow{Relation: b.Ref, Event: BeforeUpdate, Old: candidate.Row, New: row, Targets: targets})
					if failure != nil {
						return Outcome{}, failure
					}
					if !before.Proceed {
						continue
					}
					row = before.Row
				}
				if err := table.EvaluateGenerations(ctx, b.Relation, row, evaluation); err != nil {
					return Outcome{}, err
				}
				input, err := m.Export(ctx, row, h)
				if err != nil {
					return Outcome{}, err
				}
				returned, present, err = m.Source.Wrapper.(catalog.ForeignUpdater).ExecForeignUpdate(
					ctx,
					m.CallbackRequest(),
					m.State,
					exec.CopyForeignCells(candidate.Identity),
					input,
				)
				if err != nil {
					return Outcome{}, exec.ForeignCallbackError(err)
				}
			} else {
				before, failure := before(h, b.Relation, BeforeRow{Relation: b.Ref, Event: BeforeDelete, Old: candidate.Row})
				if failure != nil {
					return Outcome{}, failure
				}
				if !before.Proceed {
					continue
				}
				input, exportErr := m.Export(ctx, candidate.Row, h)
				if exportErr != nil {
					return Outcome{}, exportErr
				}
				returned, present, err = m.Source.Wrapper.(catalog.ForeignDeleter).ExecForeignDelete(
					ctx,
					m.CallbackRequest(),
					m.State,
					exec.CopyForeignCells(candidate.Identity),
					input,
				)
			}
			if err != nil {
				return Outcome{}, exec.ForeignCallbackError(err)
			}
			if !present {
				continue
			}
			actual, err := m.Returned(ctx, returned, h)
			if err != nil {
				return Outcome{}, err
			}
			if b.Update != nil {
				if err := CheckViewRow(h, &b, actual, evaluation); err != nil {
					return Outcome{}, err
				}
			}
			if after {
				request := BeforeRow{Relation: b.Ref, Event: BeforeDelete, Old: actual}
				if b.Update != nil {
					request.Event, request.Old, request.New = BeforeUpdate, candidate.Row, actual
					request.Targets = updateTargetAttributes(h, b.Ref, b.Relation, b.Targets, nil)
				}
				if err := h.AfterRow(request); err != nil {
					return Outcome{}, err
				}
			}
			if err := projectReturning(h, b, output, actual, candidate.Row, evaluation); err != nil {
				return Outcome{}, err
			}
			count++
			exec.ObserveLogicalWrite(ctx, 1)
		}
	}
	result, err := finishMutationResult(h, b, output, count)
	keep = err == nil
	return result, err
}
