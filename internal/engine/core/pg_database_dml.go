package core

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core/catalogrt"
	"stuntgres/internal/engine/dml"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

type pgDatabaseMutation struct {
	oldOID      ids.OID
	oldName     string
	deleted     bool
	newOID      ids.OID
	newName     string
	newTemplate bool
}

// executePGDatabaseDeleteAndUnlock runs an admitted DELETE FROM
// pg_catalog.pg_database (direct or via an automatically updatable view).
// Engine.Mu is held on entry and released before row evaluation and
// database-lock acquisition.
func (e *Engine) executePGDatabaseDeleteAndUnlock(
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
	var using *exec.Source
	if b.Delete.Using != nil || b.SubqueryDemand {
		using, err = e.CaptureQuerySourcesRelock(scope, b.QuerySources, false)
		if err != nil {
			e.Mu.Unlock()
			return Result{}, err
		}
	}
	source, err := e.openCatalogSourceAndUnlock(scope, b.Ref, b.Relation, pgcatalog.Keep{}, nil, false, nil)
	if err != nil {
		if using != nil {
			using.Close()
		}
		return Result{}, err
	}
	defer source.Close()

	ctx = scope.ActivateRuntime(ctx)
	h := scope.WriteHost()
	source.Host = h
	inputs := source
	if using != nil {
		if err := exec.SelectQuerySources(ctx, using); err != nil {
			using.Close()
			return Result{}, err
		}
		using = view.FreezeWriteSources(using, b.QuerySources, h.QueryAuthority(), h)
		defer using.Close()
		inputs = using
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

	var usingStage *exec.Stage
	usingRows := 1
	var joinedFrame []sqltype.Value
	if b.Delete.Using != nil {
		opened, err := exec.OpenNode(ctx, &state, b.Delete.Using)
		if err != nil {
			return Result{}, err
		}
		opened, err = exec.SettlePendingQueryMarks(ctx, &state, b.Delete.Using, opened)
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
		usingStage = &opened
		usingRows = usingStage.Count()
		if usingRows != 0 {
			joinedFrame = make([]sqltype.Value, len(b.Relation.Columns)+b.Delete.SourceWidth)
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

	predicate := exec.NewQualification(b.Predicate)
	seen := make(map[uint32]bool)
	var mutations []pgDatabaseMutation
	var count int64

	scan := exec.NewRelationScan(source)
	scan.Reach(0)
	for i := range source.Count() {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		scan.Reach(i)
		scan.Fetch(i)
		if usingRows == 0 {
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
		for j := range usingRows {
			if err := ctx.Err(); err != nil {
				return Result{}, err
			}
			if seen[oldOID] {
				break
			}
			eval.Physical.Table = b.Ref
			if usingStage == nil {
				eval.Row = oldRow
			} else {
				copy(joinedFrame, oldRow)
				copy(joinedFrame[len(b.Relation.Columns):], usingStage.Source.Row(usingStage.Index(j)))
				eval.Row = joinedFrame
				eval.BindQueryIdentity(usingStage.Source, usingStage.Index(j))
			}
			matches, err := predicate.Matches(&eval)
			if err != nil {
				return Result{}, err
			}
			if !matches {
				continue
			}
			seen[oldOID] = true
			mutations = append(mutations, pgDatabaseMutation{
				oldOID:  ids.OID(oldOID),
				oldName: oldName,
				deleted: true,
			})
			if output != nil {
				retEval := eval
				retEval.Scope, retEval.Frame = 1, 1
				retEval.Row = oldRow
				if usingStage != nil {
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

// stagePGDatabaseMutations acquires database OID locks then database name locks
// in deterministic ascending order (without holding Engine.Mu), stages raw
// pg_database descriptor changes with RawDatabaseDML=true, validates the
// candidate catalog and both pg_database unique system-index roots (2671 and
// 2672) off-lock, and installs the overlay into the statement's catalog journal.
func (e *Engine) stagePGDatabaseMutations(
	ctx context.Context,
	scope *StatementScope,
	mutations []pgDatabaseMutation,
) error {
	oidSet := make(map[ids.OID]struct{}, len(mutations)*2)
	nameSet := make(map[string]struct{}, len(mutations)*2)
	for _, m := range mutations {
		oidSet[m.oldOID] = struct{}{}
		nameSet[m.oldName] = struct{}{}
		if !m.deleted {
			oidSet[m.newOID] = struct{}{}
			nameSet[m.newName] = struct{}{}
		}
	}
	oids := make([]ids.OID, 0, len(oidSet))
	for oid := range oidSet {
		oids = append(oids, oid)
	}
	slices.Sort(oids)
	for _, oid := range oids {
		if oid == 0 {
			continue
		}
		if err := scope.AcquireDatabase(ids.ObjectAddress{ClassID: ids.DatabaseClassID, ObjectID: oid}); err != nil {
			return err
		}
	}
	names := make([]string, 0, len(nameSet))
	for name := range nameSet {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if err := scope.AcquireDatabaseName(name); err != nil {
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
	stage.RawDatabaseDML = true

	currents := make([]*catalog.Database, len(mutations))
	for i, m := range mutations {
		address := ids.ObjectAddress{ClassID: ids.DatabaseClassID, ObjectID: m.oldOID}
		current, ok := auth.Catalog.Database(address)
		if !ok || current.Name() != m.oldName {
			e.Mu.Unlock()
			e.DiscardCatalogStage(stage)
			return catalog.Conflict{}
		}
		currents[i] = current
	}
	for i, m := range mutations {
		if m.deleted || m.newOID != m.oldOID {
			ref := auth.Catalog.CatalogOwner().Domain.Ref(auth.Catalog.Epoch(), currents[i].Address())
			stage.RecordRawRemoval(ref, currents[i])
		}
	}
	for i, m := range mutations {
		if m.deleted {
			continue
		}
		current := currents[i]
		if current.Revision() == ids.DefinitionRevision(math.MaxUint64) {
			e.Mu.Unlock()
			e.DiscardCatalogStage(stage)
			return errors.New("stuntgres: database revision overflow")
		}
		next := *current
		next.ObjectName = m.newName
		next.IsTemplate = m.newTemplate
		next.ObjectRevision = current.Revision() + 1
		if m.newOID == m.oldOID {
			if err := stage.Replace(&next); err != nil {
				e.Mu.Unlock()
				e.DiscardCatalogStage(stage)
				return err
			}
			continue
		}
		next.ObjectAddress = ids.ObjectAddress{ClassID: ids.DatabaseClassID, ObjectID: m.newOID}
		if err := stage.Create(&next); err != nil {
			e.Mu.Unlock()
			e.DiscardCatalogStage(stage)
			return err
		}
	}

	candidateView := catalog.NewRead(&e.Catalog.Owner, stage.State())
	pgDBRel, ok := candidateView.Relation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: ids.DatabaseClassID})
	if !ok {
		e.Mu.Unlock()
		e.DiscardCatalogStage(stage)
		return fmt.Errorf("stuntgres: missing pg_database catalog relation")
	}
	indexes, err := e.catalogIndexesOfLocked(candidateView, ids.DatabaseClassID)
	if err != nil {
		e.Mu.Unlock()
		e.DiscardCatalogStage(stage)
		return err
	}
	candidateRoles := e.RoleStore.Read(&e.Catalog.Owner, candidateView, auth.RoleRecord)
	e.Mu.Unlock()
	defer e.DiscardCatalogStage(stage)

	if stage.DescriptorCount() == 0 && stage.RemovalCount() == 0 {
		return nil
	}
	if _, err := e.ValidateCatalogStage(ctx, stage); err != nil {
		return err
	}
	produce, ok := pgcatalog.ProducerFor(ids.DatabaseClassID)
	if !ok {
		return fmt.Errorf("stuntgres: missing pg_database catalog producer")
	}
	in := pgcatalog.Input{
		Context:      ctx,
		Catalog:      candidateView,
		Roles:        candidateRoles,
		CatalogOwner: &e.Catalog.Owner,
		Ref:          e.Catalog.Domain.Ref(candidateView.Epoch(), pgDBRel.Address()),
		Source:       pgDBRel,
	}
	captured, err := catalogrt.CaptureRows(in, produce)
	if err != nil {
		return err
	}
	for _, idx := range indexes {
		if _, err := index.BuildCatalogRoot(ctx, candidateView, pgDBRel, idx, captured.Anonymous, 0); err != nil {
			return err
		}
	}
	if err := scope.acquireCatalogStageAdmissions(stage); err != nil {
		return err
	}
	return e.StageCatalogOverlay(scope, stage, scope.PendingCatalog().Clone())
}
