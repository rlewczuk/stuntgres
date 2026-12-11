package core

import (
	"context"
	"errors"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

const (
	pgDatabaseOIDColumn      = 0
	pgDatabaseNameColumn     = 1
	pgDatabaseTemplateColumn = 5

	pgDatabaseDatnameIndexOID ids.OID = 2671
	pgDatabaseOIDIndexOID     ids.OID = 2672
)

// executePGDatabaseUpdateAndUnlock runs an admitted UPDATE on
// pg_catalog.pg_database (direct or via an automatically updatable view)
// targeting oid, datname, and/or datistemplate. Engine.Mu is held on entry and
// released before row evaluation and database-lock acquisition.
func (e *Engine) executePGDatabaseUpdateAndUnlock(
	scope *StatementScope,
	execution *admittedCommand,
	b analyze.Binding,
	canonical []sqltype.Value,
	ctx context.Context,
) (res Result, err error) {
	if b.CurrentOf != "" {
		e.Mu.Unlock()
		return Result{}, sqlstate.New("0A000", "catalog source mutation is unsupported")
	}
	if err := e.CaptureCommentSnapshotLocked(scope); err != nil {
		e.Mu.Unlock()
		return Result{}, err
	}
	catalogView := e.PrivateCatalogLocked(scope.PendingCatalog())
	indexes, err := e.catalogIndexesOfLocked(catalogView, ids.DatabaseClassID)
	if err != nil {
		e.Mu.Unlock()
		return Result{}, err
	}
	var datnameIdx, oidIdx *catalog.Relation
	for _, idx := range indexes {
		switch idx.Address().ObjectID {
		case pgDatabaseDatnameIndexOID:
			datnameIdx = idx
		case pgDatabaseOIDIndexOID:
			oidIdx = idx
		}
	}
	var from *exec.Source
	if b.Update.From != nil || b.SubqueryDemand {
		from, err = e.CaptureQuerySourcesRelock(scope, b.QuerySources, false)
		if err != nil {
			e.Mu.Unlock()
			return Result{}, err
		}
	}
	source, err := e.openCatalogSourceAndUnlock(scope, b.Ref, b.Relation, pgcatalog.Keep{}, nil, false, nil)
	if err != nil {
		if from != nil {
			from.Close()
		}
		return Result{}, err
	}
	defer source.Close()

	ctx = scope.ActivateRuntime(ctx)
	h := scope.WriteHost()
	source.Host = h
	inputs := source
	if from != nil {
		if err := exec.SelectQuerySources(ctx, from); err != nil {
			from.Close()
			return Result{}, err
		}
		from = view.FreezeWriteSources(from, b.QuerySources, h.QueryAuthority(), h)
		defer from.Close()
		inputs = from
	}

	inputEnv, outputEnv := h.Environments()
	state := exec.State{
		Source:     inputs,
		SourceMode: exec.SourceReusable,
		Parameters: canonical,
		Input:      inputEnv,
		Output:     outputEnv,
		Locking:    inputs.Locks != nil,
	}
	state.Methods = h.AdmittedPlannerMethods()
	state.CapturePlannerAdmission()
	defer state.ReleaseMemberships()
	defer func() {
		err = state.FinishSources(err)
		if err != nil {
			if res.Rows != nil {
				res.Rows.Close()
			}
			res = Result{}
		}
	}()

	eval := state.Evaluation(ctx)
	eval.DefaultOccurrence = execution.evaluation.DefaultOccurrence
	eval.Physical.Table = b.Ref

	var fromStage *exec.Stage
	fromRows := 1
	var joinedFrame []sqltype.Value
	if b.Update.From != nil {
		opened, err := exec.OpenNode(ctx, &state, b.Update.From)
		if err != nil {
			return Result{}, err
		}
		opened, err = exec.SettlePendingQueryMarks(ctx, &state, b.Update.From, opened)
		if err != nil {
			return Result{}, err
		}
		defer func() {
			if closeErr := opened.Close(); err == nil && closeErr != nil {
				err = closeErr
			}
			if err != nil {
				if res.Rows != nil {
					res.Rows.Close()
				}
				res = Result{}
			}
		}()
		if err := opened.Drain(ctx); err != nil {
			return Result{}, err
		}
		fromStage = &opened
		fromRows = fromStage.Count()
		if fromRows != 0 {
			joinedFrame = make([]sqltype.Value, len(b.Relation.Columns)+b.Update.SourceWidth)
		}
	}

	var output *exec.FinalRows
	keepOutput := false
	if b.Returning != nil {
		output = exec.NewFinalRows(b.Returning.Schema, 0)
		output.Output = outputEnv
		defer func() {
			if !keepOutput {
				output.Close()
			}
		}()
	}

	rowCount := source.Count()
	liveByOID := make(map[uint32]int, rowCount)
	liveByName := make(map[string]int, rowCount)
	for i := range rowCount {
		row := source.Row(i)
		rowOID, err := row[pgDatabaseOIDColumn].OID()
		if err != nil {
			return Result{}, err
		}
		rowName, err := row[pgDatabaseNameColumn].Text()
		if err != nil {
			return Result{}, err
		}
		liveByOID[rowOID] = i
		liveByName[rowName] = i
	}

	predicate := exec.NewQualification(b.Update.Predicate)
	seen := make(map[uint32]bool)
	var mutations []pgDatabaseMutation
	var count int64

	scan := exec.NewRelationScan(source)
	scan.Reach(0)
	for i := range rowCount {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		scan.Reach(i)
		scan.Fetch(i)
		if fromRows == 0 {
			continue
		}
		oldRow := source.Row(i)
		oldOID, err := oldRow[pgDatabaseOIDColumn].OID()
		if err != nil {
			return Result{}, err
		}
		oldName, err := oldRow[pgDatabaseNameColumn].Text()
		if err != nil {
			return Result{}, err
		}
		oldTemplate, err := oldRow[pgDatabaseTemplateColumn].Boolean()
		if err != nil {
			return Result{}, err
		}
		for j := range fromRows {
			if err := ctx.Err(); err != nil {
				return Result{}, err
			}
			if seen[oldOID] {
				break
			}
			eval.Physical.Table = b.Ref
			if fromStage == nil {
				eval.Row = oldRow
			} else {
				copy(joinedFrame, oldRow)
				copy(joinedFrame[len(b.Relation.Columns):], fromStage.Source.Row(fromStage.Index(j)))
				eval.Row = joinedFrame
				eval.BindQueryIdentity(fromStage.Source, fromStage.Index(j))
			}
			matches, err := predicate.Matches(&eval)
			if err != nil {
				return Result{}, err
			}
			if !matches {
				continue
			}
			seen[oldOID] = true
			newRow, err := dml.EvaluateUpdateAssignments(&eval, b.Update, b.Targets, oldRow)
			if err != nil {
				return Result{}, err
			}
			if err := e.checkPGDatabaseNotNull(scope, &b, newRow); err != nil {
				return Result{}, err
			}
			if err := dml.CheckViewRow(h, &b, newRow, &eval); err != nil {
				return Result{}, err
			}
			newOID, err := newRow[pgDatabaseOIDColumn].OID()
			if err != nil {
				return Result{}, err
			}
			newName, err := newRow[pgDatabaseNameColumn].Text()
			if err != nil {
				return Result{}, err
			}
			newTemplate, err := newRow[pgDatabaseTemplateColumn].Boolean()
			if err != nil {
				return Result{}, err
			}
			if newName != oldName {
				if other, exists := liveByName[newName]; exists && other != i {
					return Result{}, index.UniqueDiagnostic(ctx, b.Relation, datnameIdx, []sqltype.Value{newRow[pgDatabaseNameColumn]}, "pg_catalog", outputEnv, true, false, catalogView)
				}
			}
			if newOID != oldOID {
				if other, exists := liveByOID[newOID]; exists && other != i {
					return Result{}, index.UniqueDiagnostic(ctx, b.Relation, oidIdx, []sqltype.Value{newRow[pgDatabaseOIDColumn]}, "pg_catalog", outputEnv, true, false, catalogView)
				}
			}
			if newOID != oldOID {
				delete(liveByOID, oldOID)
				liveByOID[newOID] = i
			}
			if newName != oldName {
				delete(liveByName, oldName)
				liveByName[newName] = i
			}
			if newOID != oldOID || newName != oldName || newTemplate != oldTemplate {
				mutations = append(mutations, pgDatabaseMutation{
					oldOID:      ids.OID(oldOID),
					oldName:     oldName,
					newOID:      ids.OID(newOID),
					newName:     newName,
					newTemplate: newTemplate,
				})
			}
			if output != nil {
				retEval := eval
				retEval.Scope, retEval.Frame = 1, 1
				retEval.Row, retEval.OldRow = newRow, oldRow
				if fromStage != nil {
					copy(joinedFrame, newRow)
					retEval.Row = joinedFrame
				}
				for k, expression := range b.Returning.Expressions {
					value, err := expression.Eval(&retEval)
					if err != nil {
						return Result{}, err
					}
					if value.Type() == nil || value.Type() != output.Columns[k].Usage.Type {
						return Result{}, errors.New("stuntgres: invalid finalized RETURNING value")
					}
					output.Values = append(output.Values, value)
				}
				output.Count++
				if err := h.Command().CapturedRow(); err != nil {
					return Result{}, err
				}
			}
			count++
		}
	}

	if output != nil && b.Returning.RegclassOutput && output.Count != 0 {
		if err := h.CaptureRegclassOutput(output); err != nil {
			return Result{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if len(mutations) > 0 {
		if err := e.stagePGDatabaseMutations(ctx, scope, mutations); err != nil {
			return Result{}, err
		}
	}
	keepOutput = true
	return outcomeResult(dml.Outcome{Count: count, Rows: output}), nil
}

func (e *Engine) checkPGDatabaseNotNull(scope *StatementScope, b *analyze.Binding, row []sqltype.Value) error {
	for _, check := range []struct {
		slot int
		name string
	}{
		{pgDatabaseOIDColumn, "oid"},
		{pgDatabaseNameColumn, "datname"},
		{pgDatabaseTemplateColumn, "datistemplate"},
	} {
		if row[check.slot].IsNull() {
			detail, err := e.rowConstraintDetail(scope, b, row)
			if err != nil {
				return err
			}
			return table.NotNullDetailError("pg_catalog", "pg_database", check.name, detail)
		}
	}
	return nil
}
