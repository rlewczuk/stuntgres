package core

import (
	"context"
	"errors"
	"math"
	"slices"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

const (
	pgDatabaseOIDColumn      = 0
	pgDatabaseTemplateColumn = 5
)

// executePGDatabaseUpdateAndUnlock runs an admitted UPDATE pg_database SET
// datistemplate = ... statement. Engine.Mu is held on entry and released before
// row evaluation and database-lock acquisition. Matched template flag changes
// are staged into scope.Catalog so StatementScope.Finish publishes them
// atomically across the cluster or merges them into the active transaction.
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
	var from *exec.Source
	if b.Update.From != nil || b.SubqueryDemand {
		var err error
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

	predicate := exec.NewQualification(b.Update.Predicate)
	seen := make(map[uint32]bool)
	changes := make(map[ids.OID]bool)
	var count int64

	scan := exec.NewRelationScan(source)
	scan.Reach(0)
	for i := range source.Count() {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		scan.Reach(i)
		scan.Fetch(i)
		if fromRows == 0 {
			continue
		}
		oldRow := source.Row(i)
		oid, err := oldRow[pgDatabaseOIDColumn].OID()
		if err != nil {
			return Result{}, err
		}
		for j := range fromRows {
			if err := ctx.Err(); err != nil {
				return Result{}, err
			}
			if seen[oid] {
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
			seen[oid] = true
			newRow, err := dml.EvaluateUpdateAssignments(&eval, b.Update, b.Targets, oldRow)
			if err != nil {
				return Result{}, err
			}
			if newRow[pgDatabaseTemplateColumn].IsNull() {
				detail, err := e.rowConstraintDetail(scope, &b, newRow)
				if err != nil {
					return Result{}, err
				}
				return Result{}, table.NotNullDetailError("pg_catalog", "pg_database", "datistemplate", detail)
			}
			oldTemplate, err := oldRow[pgDatabaseTemplateColumn].Boolean()
			if err != nil {
				return Result{}, err
			}
			newTemplate, err := newRow[pgDatabaseTemplateColumn].Boolean()
			if err != nil {
				return Result{}, err
			}
			if newTemplate != oldTemplate {
				changes[ids.OID(oid)] = newTemplate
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
	if len(changes) > 0 {
		if err := e.stagePGDatabaseTemplateChanges(ctx, scope, changes); err != nil {
			return Result{}, err
		}
	}
	keepOutput = true
	return outcomeResult(dml.Outcome{Count: count, Rows: output}), nil
}

// stagePGDatabaseTemplateChanges acquires database locks in ascending ObjectID
// order (without holding Engine.Mu) and stages updated catalog.Database
// descriptors into the statement's catalog overlay.
func (e *Engine) stagePGDatabaseTemplateChanges(
	ctx context.Context,
	scope *StatementScope,
	changes map[ids.OID]bool,
) error {
	oids := make([]ids.OID, 0, len(changes))
	for oid := range changes {
		oids = append(oids, oid)
	}
	slices.Sort(oids)

	for _, oid := range oids {
		if err := scope.AcquireDatabase(ids.ObjectAddress{ClassID: ids.DatabaseClassID, ObjectID: oid}); err != nil {
			return err
		}
	}

	e.Mu.Lock()
	auth, err := e.AuthorizationLocked(scope.Op)
	if err != nil {
		e.Mu.Unlock()
		return err
	}
	auth.Catalog = e.PrivateCatalogLocked(scope.PendingCatalog())
	auth.Recapture(auth.Catalog)
	stage := OwnershipStage(e, auth, scope.Op)
	for _, oid := range oids {
		address := ids.ObjectAddress{ClassID: ids.DatabaseClassID, ObjectID: oid}
		current, ok := auth.Catalog.Database(address)
		if !ok || e.Cluster.DatabaseTargetLocked(address) == nil {
			e.Mu.Unlock()
			e.DiscardCatalogStage(stage)
			return catalog.Conflict{}
		}
		want := changes[oid]
		if current.IsTemplate == want {
			continue
		}
		if current.Revision() == ids.DefinitionRevision(math.MaxUint64) {
			e.Mu.Unlock()
			e.DiscardCatalogStage(stage)
			return errors.New("stuntgres: database revision overflow")
		}
		next := *current
		next.IsTemplate = want
		next.ObjectRevision = current.Revision() + 1
		if err := stage.Replace(&next); err != nil {
			e.Mu.Unlock()
			e.DiscardCatalogStage(stage)
			return err
		}
	}
	e.Mu.Unlock()
	defer e.DiscardCatalogStage(stage)

	if stage.DescriptorCount() == 0 {
		return nil
	}
	if _, err := e.ValidateCatalogStage(ctx, stage); err != nil {
		return err
	}
	if err := scope.acquireCatalogStageAdmissions(stage); err != nil {
		return err
	}
	return e.StageCatalogOverlay(scope, stage, scope.PendingCatalog().Clone())
}
