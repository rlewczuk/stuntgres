package dml

import (
	"context"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/fdw"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/sqltype"
)

type foreignRowMutation struct {
	h             Host
	ctx           context.Context
	b             analyze.Binding
	evaluation    *exec.Context
	from          plan.Node
	stage         *exec.Stage
	frame         []sqltype.Value
	sourceCount   int
	qualification *exec.Qualification
	output        *exec.FinalRows
	count         int64
}

type foreignTarget struct {
	m               *fdw.Modification
	ref             ids.ObjectRef
	relation        *catalog.Relation
	layout          []int
	stock           *PostgresForeignWrite
	childTargets    []int
	after           bool
	localResult     []sqltype.Value
	execCtx         context.Context
	parentOld       []sqltype.Value
	parentActual    []sqltype.Value
	seen            fdw.IdentitySet
	pairActual      *exec.DMLMeasurement
	predicateActual *exec.DMLMeasurement
}

type foreignApplied struct {
	returned catalog.ForeignRow
	actual   []sqltype.Value
	ctid     string
	present  bool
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
		state.IdentityReads = mutationReadsIdentity(&b)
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
	r := &foreignRowMutation{
		h:             h,
		ctx:           ctx,
		b:             b,
		evaluation:    evaluation,
		from:          from,
		stage:         &stage,
		frame:         frame,
		sourceCount:   sourceCount,
		qualification: exec.NewQualification(predicate),
		output:        output,
	}
	if err := r.runTarget(rootMod, b.Ref, b.Relation, nil, in.Postgres); err != nil {
		return Outcome{}, err
	}
	for _, child := range in.InheritedForeign {
		childMod, err := beginForeignModification(h, state, child.Foreign, child.Postgres, in.Op, in.PostgresOutput)
		if err != nil {
			return Outcome{}, err
		}
		if err := r.runTarget(childMod, child.Ref, child.Relation, child.Layout, child.Postgres); err != nil {
			return Outcome{}, err
		}
	}
	if err := r.runLocal(state, in, localSource); err != nil {
		return Outcome{}, err
	}
	result, err := finishMutationResult(h, b, output, r.count)
	keep = err == nil
	return result, err
}

func (r *foreignRowMutation) runTarget(m *fdw.Modification, ref ids.ObjectRef, relation *catalog.Relation, layout []int, stock *PostgresForeignWrite) error {
	b := &r.b
	event := stored.TriggerDelete
	if b.Update != nil {
		event = stored.TriggerUpdate
	}
	t := &foreignTarget{
		m:           m,
		ref:         ref,
		relation:    relation,
		layout:      layout,
		stock:       stock,
		after:       HasRowTriggers(relation, event, stored.TriggerAfter),
		localResult: stock.localResultFrame(relation),
	}
	if b.Update != nil {
		if layout == nil {
			t.childTargets = b.Targets
		} else {
			t.childTargets = make([]int, len(b.Targets))
			for k, p := range b.Targets {
				t.childTargets[k] = layout[p]
			}
		}
	}
	rows, err := foreignTargetRows(r.ctx, r.h, m)
	if err != nil {
		return err
	}
	t.execCtx = catalog.ExternalSQLExecutionContext(r.ctx, m.Request.ExternalSQL)
	r.evaluation.Physical.Table = ref
	r.evaluation.OldPhysical.Table = ref
	if layout != nil {
		t.parentOld = make([]sqltype.Value, len(b.Relation.Columns))
		t.parentActual = make([]sqltype.Value, len(b.Relation.Columns))
	}
	roles := exec.DMLObservationOf(t.execCtx)
	t.pairActual = roles.Role(exec.DMLCandidateJoin)
	t.predicateActual = roles.Role(exec.DMLPredicate)
	t.pairActual.BeginLoop()
	t.predicateActual.BeginLoop()
	for _, row := range rows {
		if err := r.candidate(t, row); err != nil {
			return err
		}
	}
	return nil
}

func (r *foreignRowMutation) candidate(t *foreignTarget, row foreignMutationRow) error {
	b := &r.b
	evaluation := r.evaluation
	identityChecked := false
	candidateParentRow := projectChildToParent(row.Row, t.layout, t.parentOld)
	var candidateCTID string
	if t.stock != nil {
		candidateCTID, _ = row.Identity[0].(string)
	}
	for i := range r.sourceCount {
		if err := t.execCtx.Err(); err != nil {
			return err
		}
		t.pairActual.StartWork()
		evaluation.Row = candidateParentRow
		if r.from != nil {
			copy(r.frame, candidateParentRow)
			copy(r.frame[len(b.Relation.Columns):], r.stage.Source.Row(r.stage.Index(i)))
			evaluation.Row = r.frame
			evaluation.BindQueryIdentity(r.stage.Source, r.stage.Index(i))
		}
		if t.stock != nil {
			if err := setForeignPhysicalTID(t.execCtx, &evaluation.Physical, candidateCTID); err != nil {
				return err
			}
			if err := setForeignPhysicalTID(t.execCtx, &evaluation.OldPhysical, candidateCTID); err != nil {
				return err
			}
		}
		t.pairActual.Emit()
		t.pairActual.EndWork()
		t.predicateActual.StartWork()
		matches, err := r.qualification.Matches(evaluation)
		t.predicateActual.EndWork()
		if err != nil {
			return err
		}
		if r.from != nil {
			exec.KeepResolved(r.stage.Source.Row(r.stage.Index(i)), r.frame[len(b.Relation.Columns):])
		}
		if !matches {
			continue
		}
		t.predicateActual.Emit()
		if identityChecked {
			continue
		}
		identityChecked = true
		if t.stock == nil && !t.seen.Add(row.Identity) {
			continue
		}
		if err := r.mutateRow(t, row, candidateParentRow); err != nil {
			return err
		}
	}
	return nil
}

func (r *foreignRowMutation) mutateRow(t *foreignTarget, row foreignMutationRow, parentRow []sqltype.Value) error {
	var applied foreignApplied
	var ok bool
	var err error
	if r.b.Update != nil {
		applied, ok, err = r.applyUpdate(t, row, parentRow)
	} else {
		applied, ok, err = r.applyDelete(t, row)
	}
	if err != nil || !ok {
		return err
	}
	if !applied.present {
		return nil
	}
	actual, err := r.settleApplied(t, applied)
	if err != nil {
		return err
	}
	return r.afterRow(t, row, actual)
}

func (r *foreignRowMutation) applyUpdate(t *foreignTarget, row foreignMutationRow, parentRow []sqltype.Value) (applied foreignApplied, ok bool, err error) {
	b := &r.b
	evaluation := r.evaluation
	parentNew, failure := EvaluateUpdateAssignments(evaluation, b.Update, b.Targets, parentRow)
	if failure != nil {
		return applied, false, failure
	}
	newRow := applyParentUpdateToChild(row.Row, parentNew, b.Targets, t.layout)
	if t.relation.HasTriggers() {
		targets := updateTargetAttributes(r.h, t.ref, t.relation, t.childTargets, nil)
		beforeRow, failure := before(r.h, t.relation, BeforeRow{Relation: t.ref, Event: BeforeUpdate, Old: row.Row, New: newRow, Targets: targets})
		if failure != nil {
			return applied, false, failure
		}
		if !beforeRow.Proceed {
			return applied, false, nil
		}
		newRow = beforeRow.Row
	}
	if len(t.relation.ColumnMeta.Generations) != 0 {
		// Generation recipes own just the physical NEW frame.
		// Keep the matched FROM suffix and original OLD for RETURNING.
		generation := *evaluation
		if t.stock == nil {
			err = table.EvaluateGenerations(t.execCtx, t.relation, newRow, &generation)
		} else {
			err = table.EvaluateSelectedGenerations(t.execCtx, t.relation, newRow, &generation, t.stock.generationSlots)
		}
		evaluation.PreparedGenerations = generation.PreparedGenerations
		evaluation.PreparedDomainChecks = generation.PreparedDomainChecks
		evaluation.RoutineInitialization = generation.RoutineInitialization
		evaluation.Catalog = generation.Catalog
		if err != nil {
			return applied, false, err
		}
	}
	if t.stock != nil {
		var affected int64
		affected, applied.actual, applied.ctid, err = t.m.ApplyPostgres(t.execCtx, r.h, catalog.PostgresFDWModifyInput{Identity: row.Identity, UpdateRow: newRow})
		applied.present = affected != 0
	} else {
		input, failure := t.m.Export(t.execCtx, newRow, r.h)
		if failure != nil {
			return applied, false, failure
		}
		applied.returned, applied.present, err = t.m.Source.Wrapper.(catalog.ForeignUpdater).ExecForeignUpdate(
			t.execCtx, t.m.CallbackRequest(), t.m.State, exec.CopyForeignCells(row.Identity), input,
		)
	}
	if err != nil {
		return applied, false, exec.ForeignCallbackError(err)
	}
	return applied, true, nil
}

func (r *foreignRowMutation) applyDelete(t *foreignTarget, row foreignMutationRow) (applied foreignApplied, ok bool, err error) {
	beforeRow, failure := before(r.h, t.relation, BeforeRow{Relation: t.ref, Event: BeforeDelete, Old: row.Row})
	if failure != nil {
		return applied, false, failure
	}
	if !beforeRow.Proceed {
		return applied, false, nil
	}
	if t.stock != nil {
		var affected int64
		affected, applied.actual, applied.ctid, err = t.m.ApplyPostgres(t.execCtx, r.h, catalog.PostgresFDWModifyInput{Identity: row.Identity})
		applied.present = affected != 0
	} else {
		input, exportErr := t.m.Export(t.execCtx, row.Row, r.h)
		if exportErr != nil {
			return applied, false, exportErr
		}
		applied.returned, applied.present, err = t.m.Source.Wrapper.(catalog.ForeignDeleter).ExecForeignDelete(
			t.execCtx, t.m.CallbackRequest(), t.m.State, exec.CopyForeignCells(row.Identity), input,
		)
	}
	if err != nil {
		return applied, false, exec.ForeignCallbackError(err)
	}
	return applied, true, nil
}

func (r *foreignRowMutation) settleApplied(t *foreignTarget, applied foreignApplied) ([]sqltype.Value, error) {
	if t.stock == nil {
		actual, err := t.m.Returned(t.execCtx, applied.returned, r.h)
		if err != nil {
			return nil, err
		}
		return actual, nil
	}
	actual := applied.actual
	if actual == nil {
		actual = t.localResult
	}
	// Always overwrite NEW Physical TID with endpoint-returned ctid
	// (never substitute the pre-update locator for an updated tuple).
	if err := setForeignPhysicalTID(t.execCtx, &r.evaluation.Physical, applied.ctid); err != nil {
		return nil, err
	}
	if r.b.Update != nil {
		// PostgreSQL 18 populates foreign UPDATE oldSlot from the wholerow
		// junk attribute, whose ItemPointer is InvalidItemPointer (4294967295,0).
		r.evaluation.OldPhysical.TIDBlock = 0xffffffff
		r.evaluation.OldPhysical.TIDOffset = 0
		r.evaluation.OldPhysical.ForeignTID = true
	} else {
		if err := setForeignPhysicalTID(t.execCtx, &r.evaluation.OldPhysical, applied.ctid); err != nil {
			return nil, err
		}
	}
	return actual, nil
}

func (r *foreignRowMutation) afterRow(t *foreignTarget, row foreignMutationRow, actual []sqltype.Value) error {
	actualParent := projectChildToParent(actual, t.layout, t.parentActual)
	if r.b.Update != nil {
		if err := CheckViewRow(r.h, &r.b, actualParent, r.evaluation); err != nil {
			return err
		}
	}
	if t.after {
		request := BeforeRow{Relation: t.ref, Event: BeforeDelete, Old: actual}
		if r.b.Update != nil {
			request.Event, request.Old, request.New = BeforeUpdate, row.Row, actual
			request.Targets = updateTargetAttributes(r.h, t.ref, t.relation, t.childTargets, nil)
		}
		if err := r.h.AfterRow(request); err != nil {
			return err
		}
	}
	oldParent := projectChildToParent(row.Row, t.layout, t.parentOld)
	if t.stock != nil && r.b.Update == nil {
		oldParent = actualParent
		if oldParent == nil && len(r.b.Relation.Columns) == 0 {
			// An affected zero-column table has a present empty OLD row.
			oldParent = projectChildToParent(row.Row, t.layout, t.parentOld)
		}
	}
	if err := projectReturning(r.h, r.b, r.output, actualParent, oldParent, r.evaluation); err != nil {
		return err
	}
	r.count++
	exec.ObserveLogicalWrite(t.execCtx, 1)
	return nil
}

func (r *foreignRowMutation) runLocal(state *exec.State, in ForeignCommand, localSource **exec.Source) error {
	if localSource == nil || *localSource == nil {
		return nil
	}
	b := &r.b
	src := *localSource
	var localInputs *exec.Source
	if r.from != nil || b.SubqueryDemand {
		localInputs = state.Source
	}
	var localOutcome Outcome
	var err error
	if b.Update != nil {
		*localSource = nil // ExecuteUpdate owns closing src.
		localOutcome, err = ExecuteUpdate(r.h, UpdateInput{
			Context:               r.ctx,
			Binding:               r.b,
			Source:                src,
			From:                  localInputs,
			Parameters:            in.Parameters,
			Schema:                in.LocalSchema,
			DefaultOccurrence:     in.DefaultOccurrence,
			SkipStatementTriggers: true,
			BorrowInputs:          true,
		})
	} else {
		localOutcome, err = ExecuteDelete(r.h, DeleteInput{
			Context:               r.ctx,
			Binding:               r.b,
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
		return err
	}
	r.count += localOutcome.Count
	if localOutcome.Rows != nil {
		if r.output != nil {
			r.output.Values = append(r.output.Values, localOutcome.Rows.Values...)
			r.output.Count += localOutcome.Rows.Count
		}
		localOutcome.Rows.Close()
	}
	return nil
}
