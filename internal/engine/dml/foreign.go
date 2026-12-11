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
	// Selection and its optional EXPLAIN callback must see the same current
	// imported frame that Begin/Exec will receive. Keep this request private to
	// the modification; the real scan/source lifetime remains with Inputs.
	if err := in.Foreign.InitializeHandler(h); err != nil {
		return Outcome{}, err
	}
	target := *in.Foreign
	if !direct {
		target.Request.Parameters, err = exec.ForeignParameters(h.Context(), state, in.Foreign)
		if err != nil {
			return Outcome{}, err
		}
	}
	var m *fdw.Modification
	if in.Postgres != nil {
		m, err = fdw.PlanPostgresModification(h.Context(), &target, &in.Postgres.Spec, in.PostgresOutput)
	} else {
		m, err = fdw.PlanModification(h.Context(), &target, op, false)
	}
	if err != nil {
		return Outcome{}, err
	}
	// Planning owns the detached request snapshot, not a second scan lifetime.
	// Identity executions must register on the source that Inputs will close.
	m.Source = in.Foreign
	if err = m.Begin(h.Context(), h); err != nil {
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
	rowByRow := b.Returning != nil || b.ViewWrite != nil && len(view.ViewWriteOf(b.ViewWrite).Checks) != 0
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

func executeForeignRowMutation(h Host, rootMod *fdw.Modification, b analyze.Binding, state *exec.State, evaluation *exec.Context, in ForeignCommand, localSource **exec.Source) (outcome Outcome, err error) {
	ctx := h.Context()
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
	var count int64
	qualification := exec.NewQualification(predicate)
	runTarget := func(m *fdw.Modification, targetRef ids.ObjectRef, targetRel *catalog.Relation, layout []int, stock *PostgresForeignWrite) error {
		event := stored.TriggerDelete
		if b.Update != nil {
			event = stored.TriggerUpdate
		}
		after := HasRowTriggers(targetRel, event, stored.TriggerAfter)
		localResult := stock.localResultFrame(targetRel)
		rows, err := foreignTargetRows(ctx, h, m)
		if err != nil {
			return err
		}
		execCtx := catalog.ExternalSQLExecutionContext(ctx, m.Request.ExternalSQL)
		evaluation.Physical.Table = targetRef
		evaluation.OldPhysical.Table = targetRef
		var parentOldScratch, parentActualScratch []sqltype.Value
		if layout != nil {
			parentOldScratch = make([]sqltype.Value, len(b.Relation.Columns))
			parentActualScratch = make([]sqltype.Value, len(b.Relation.Columns))
		}
		var seen fdw.IdentitySet
		roles := exec.DMLObservationOf(execCtx)
		pairActual := roles.Role(exec.DMLCandidateJoin)
		predicateActual := roles.Role(exec.DMLPredicate)
		pairActual.BeginLoop()
		predicateActual.BeginLoop()
		for _, candidate := range rows {
			identityChecked := false
			candidateParentRow := projectChildToParent(candidate.Row, layout, parentOldScratch)
			var candidateCTID string
			if stock != nil {
				candidateCTID, _ = candidate.Identity[0].(string)
			}
			for i := range sourceCount {
				if err := execCtx.Err(); err != nil {
					return err
				}
				pairActual.StartWork()
				evaluation.Row = candidateParentRow
				if from != nil {
					copy(frame, candidateParentRow)
					copy(frame[len(b.Relation.Columns):], stage.Source.Row(stage.Index(i)))
					evaluation.Row = frame
					evaluation.BindQueryIdentity(stage.Source, stage.Index(i))
				}
				if stock != nil {
					if err := setForeignPhysicalTID(execCtx, &evaluation.Physical, candidateCTID); err != nil {
						return err
					}
					if err := setForeignPhysicalTID(execCtx, &evaluation.OldPhysical, candidateCTID); err != nil {
						return err
					}
				}
				pairActual.Emit()
				pairActual.EndWork()
				predicateActual.StartWork()
				matches, err := qualification.Matches(evaluation)
				predicateActual.EndWork()
				if err != nil {
					return err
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
				if stock == nil && !seen.Add(candidate.Identity) {
					continue
				}
				var returned catalog.ForeignRow
				var present bool
				var actual []sqltype.Value
				var returnedCTID string
				if b.Update != nil {
					parentNew, failure := EvaluateUpdateAssignments(evaluation, b.Update, b.Targets, candidateParentRow)
					if failure != nil {
						return failure
					}
					row := applyParentUpdateToChild(candidate.Row, parentNew, b.Targets, layout)
					if targetRel.HasTriggers() {
						childTargets := b.Targets
						if layout != nil {
							childTargets = make([]int, len(b.Targets))
							for k, p := range b.Targets {
								childTargets[k] = layout[p]
							}
						}
						targets := updateTargetAttributes(h, targetRef, targetRel, childTargets, nil)
						before, failure := before(h, targetRel, BeforeRow{Relation: targetRef, Event: BeforeUpdate, Old: candidate.Row, New: row, Targets: targets})
						if failure != nil {
							return failure
						}
						if !before.Proceed {
							continue
						}
						row = before.Row
					}
					if len(targetRel.ColumnMeta.Generations) != 0 {
						// Generation recipes own just the physical NEW frame.
						// Keep the matched FROM suffix and original OLD for RETURNING.
						generation := *evaluation
						if stock == nil {
							err = table.EvaluateGenerations(execCtx, targetRel, row, &generation)
						} else {
							err = table.EvaluateSelectedGenerations(execCtx, targetRel, row, &generation, stock.generationSlots)
						}
						evaluation.PreparedGenerations = generation.PreparedGenerations
						evaluation.PreparedDomainChecks = generation.PreparedDomainChecks
						evaluation.RoutineInitialization = generation.RoutineInitialization
						evaluation.Catalog = generation.Catalog
						if err != nil {
							return err
						}
					}
					if stock != nil {
						var affected int64
						affected, actual, returnedCTID, err = m.ApplyPostgres(execCtx, h, catalog.PostgresFDWModifyInput{Identity: candidate.Identity, UpdateRow: row})
						present = affected != 0
					} else {
						input, failure := m.Export(execCtx, row, h)
						if failure != nil {
							return failure
						}
						returned, present, err = m.Source.Wrapper.(catalog.ForeignUpdater).ExecForeignUpdate(
							execCtx, m.CallbackRequest(), m.State, exec.CopyForeignCells(candidate.Identity), input,
						)
					}
				} else {
					before, failure := before(h, targetRel, BeforeRow{Relation: targetRef, Event: BeforeDelete, Old: candidate.Row})
					if failure != nil {
						return failure
					}
					if !before.Proceed {
						continue
					}
					if stock != nil {
						var affected int64
						affected, actual, returnedCTID, err = m.ApplyPostgres(execCtx, h, catalog.PostgresFDWModifyInput{Identity: candidate.Identity})
						present = affected != 0
					} else {
						input, exportErr := m.Export(execCtx, candidate.Row, h)
						if exportErr != nil {
							return exportErr
						}
						returned, present, err = m.Source.Wrapper.(catalog.ForeignDeleter).ExecForeignDelete(
							execCtx, m.CallbackRequest(), m.State, exec.CopyForeignCells(candidate.Identity), input,
						)
					}
				}
				if err != nil {
					return exec.ForeignCallbackError(err)
				}
				if !present {
					continue
				}
				if stock == nil {
					actual, err = m.Returned(execCtx, returned, h)
					if err != nil {
						return err
					}
				} else {
					if actual == nil {
						actual = localResult
					}
					// Always overwrite NEW Physical TID with endpoint-returned ctid
					// (never substitute the pre-update locator for an updated tuple).
					if err := setForeignPhysicalTID(execCtx, &evaluation.Physical, returnedCTID); err != nil {
						return err
					}
					if b.Update != nil {
						// PostgreSQL 18 populates foreign UPDATE oldSlot from the wholerow
						// junk attribute, whose ItemPointer is InvalidItemPointer (4294967295,0).
						evaluation.OldPhysical.TIDBlock = 0xffffffff
						evaluation.OldPhysical.TIDOffset = 0
						evaluation.OldPhysical.ForeignTID = true
					} else {
						if err := setForeignPhysicalTID(execCtx, &evaluation.OldPhysical, returnedCTID); err != nil {
							return err
						}
					}
				}
				actualParent := projectChildToParent(actual, layout, parentActualScratch)
				if b.Update != nil {
					if err := CheckViewRow(h, &b, actualParent, evaluation); err != nil {
						return err
					}
				}
				if after {
					request := BeforeRow{Relation: targetRef, Event: BeforeDelete, Old: actual}
					if b.Update != nil {
						childTargets := b.Targets
						if layout != nil {
							childTargets = make([]int, len(b.Targets))
							for k, p := range b.Targets {
								childTargets[k] = layout[p]
							}
						}
						request.Event, request.Old, request.New = BeforeUpdate, candidate.Row, actual
						request.Targets = updateTargetAttributes(h, targetRef, targetRel, childTargets, nil)
					}
					if err := h.AfterRow(request); err != nil {
						return err
					}
				}
				oldParent := candidateParentRow
				if stock != nil && b.Update == nil {
					oldParent = actualParent
					if oldParent == nil && len(b.Relation.Columns) == 0 {
						// An affected zero-column table has a present empty OLD row.
						oldParent = candidateParentRow
					}
				}
				if err := projectReturning(h, b, output, actualParent, oldParent, evaluation); err != nil {
					return err
				}
				count++
				exec.ObserveLogicalWrite(execCtx, 1)
			}
		}
		return nil
	}

	if err := runTarget(rootMod, b.Ref, b.Relation, nil, in.Postgres); err != nil {
		return Outcome{}, err
	}
	for _, child := range in.InheritedForeign {
		if err := child.Foreign.InitializeHandler(h); err != nil {
			return Outcome{}, err
		}
		target := *child.Foreign
		target.Request.Parameters, err = exec.ForeignParameters(ctx, state, child.Foreign)
		if err != nil {
			return Outcome{}, err
		}
		var childMod *fdw.Modification
		if child.Postgres != nil {
			childMod, err = fdw.PlanPostgresModification(ctx, &target, &child.Postgres.Spec, in.PostgresOutput)
		} else {
			childMod, err = fdw.PlanModification(ctx, &target, in.Op, false)
		}
		if err != nil {
			return Outcome{}, err
		}
		childMod.Source = child.Foreign
		if err = childMod.Begin(ctx, h); err != nil {
			return Outcome{}, err
		}
		if err := runTarget(childMod, child.Ref, child.Relation, child.Layout, child.Postgres); err != nil {
			return Outcome{}, err
		}
	}
	if localSource != nil && *localSource != nil {
		src := *localSource
		var localInputs *exec.Source
		if from != nil || b.SubqueryDemand {
			localInputs = state.Source
		}
		var localOutcome Outcome
		if b.Update != nil {
			*localSource = nil // ExecuteUpdate owns closing src.
			localOutcome, err = ExecuteUpdate(h, UpdateInput{
				Context:               ctx,
				Binding:               b,
				Source:                src,
				From:                  localInputs,
				Parameters:            in.Parameters,
				Schema:                in.LocalSchema,
				DefaultOccurrence:     in.DefaultOccurrence,
				SkipStatementTriggers: true,
				BorrowInputs:          true,
			})
		} else {
			localOutcome, err = ExecuteDelete(h, DeleteInput{
				Context:               ctx,
				Binding:               b,
				Source:                src,
				Inputs:                localInputs,
				Parameters:            in.Parameters,
				SkipStatementTriggers: true,
				BorrowInputs:          true,
			})
		}
		if err != nil {
			if localOutcome.Rows != nil {
				localOutcome.Rows.Close()
			}
			return Outcome{}, err
		}
		count += localOutcome.Count
		if localOutcome.Rows != nil {
			if output != nil {
				output.Values = append(output.Values, localOutcome.Rows.Values...)
				output.Count += localOutcome.Rows.Count
			}
			localOutcome.Rows.Close()
		}
	}
	result, err := finishMutationResult(h, b, output, count)
	keep = err == nil
	return result, err
}
