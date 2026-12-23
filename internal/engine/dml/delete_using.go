package dml

import (
	"errors"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/sqltype"
)

// The source stage owns immutable joined frames. Only qualifying identities and
// occurrence indexes are retained, before any target row arbitration can wait.
func deleteUsingSource(h Host, b analyze.Binding, source *exec.Source, evaluation *exec.Context, positioned MutationRowIdentity) (outcome Outcome, err error) {
	ctx := evaluation.Context
	evaluation.Query.IdentityReads = mutationReadsIdentity(&b)
	// PostgreSQL's plan decides whether a function in the query runs before or
	// after a target row is deleted: commands of the selection are followed.
	selection := CommandWindow{After: h.LastCommand()}
	stage, err := exec.OpenNode(ctx, evaluation.Query, b.Delete.Using)
	if err != nil {
		return Outcome{}, err
	}
	stage, err = exec.SettlePendingQueryMarks(ctx, evaluation.Query, b.Delete.Using, stage)
	if err != nil {
		return Outcome{}, err
	}
	defer outcome.finishQueryStage(&stage, &err)
	if err := stage.Drain(ctx); err != nil {
		return Outcome{}, err
	}
	var frame []sqltype.Value
	sourceCount := stage.Count()
	targetCount := 0
	if sourceCount != 0 {
		frame = make([]sqltype.Value, len(b.Relation.Columns)+b.Delete.SourceWidth)
		targetCount = source.Count()
	}
	var candidates []deleteUsingCandidate
	roles := exec.DMLObservationOf(ctx)
	targetActual := roles.Role(exec.DMLTargetScan)
	pairActual := roles.Role(exec.DMLCandidateJoin)
	predicateActual := roles.Role(exec.DMLPredicate)
	pairActual.BeginLoop()
	predicateActual.BeginLoop()
	qualification := exec.NewQualification(b.Predicate)
	scan := exec.NewRelationScan(source)
	if err := ctx.Err(); err != nil {
		return Outcome{}, err
	}
	if sourceCount != 0 {
		scan.Reach(0)
	}
	if sourceCount != 0 {
		targetActual.BeginLoop()
	}
	for i := range targetCount {
		if err := ctx.Err(); err != nil {
			return Outcome{}, err
		}
		scan.Reach(i)
		targetActual.StartWork()
		scan.Fetch(i)
		physical := MutationPhysicalRow(source, i, b)
		exec.ObserveLogicalAccess(ctx)
		targetActual.Emit()
		targetActual.EndWork()
		version := physical.Version
		if b.CurrentOf != "" && !mutationPositionMatches(positioned, physical, source) {
			continue
		}
		evaluation.Row = physical.Values(version)
		evaluation.Physical.Table, evaluation.Physical.Version = physical.Leaf.Ref, version
		visible, _, err := exec.EvaluateRowSecurity(h.Command().RLS.Old, evaluation, evaluation.Row)
		if err != nil {
			return Outcome{}, err
		}
		if !visible {
			continue
		}
		candidate := physical.Deletion()
		for j := range sourceCount {
			if err := ctx.Err(); err != nil {
				return Outcome{}, err
			}
			pairActual.StartWork()
			copy(frame, physical.Values(version))
			copy(frame[len(b.Relation.Columns):], stage.Source.Row(stage.Index(j)))
			evaluation.Row = frame
			evaluation.BindQueryIdentity(stage.Source, stage.Index(j))
			evaluation.Physical.Table, evaluation.Physical.Version = physical.Leaf.Ref, version
			pairActual.Emit()
			pairActual.EndWork()
			predicateActual.StartWork()
			matches, err := qualification.Matches(evaluation)
			predicateActual.EndWork()
			if err != nil {
				return Outcome{}, err
			}
			exec.KeepResolved(stage.Source.Row(stage.Index(j)), frame[len(b.Relation.Columns):])
			if matches {
				predicateActual.Emit()
				candidates = append(candidates, deleteUsingCandidate{DeleteCandidate: candidate, SourceIndex: j, Physical: physical})
			}
		}
	}
	if sourceCount != 0 {
		scan.Reach(source.Count())
	}
	var deletedIDs map[MutationRowIdentity]bool
	if len(candidates) != 0 {
		deletedIDs = make(map[MutationRowIdentity]bool, min(len(candidates), source.Count()))
	}
	var rows *exec.FinalRows
	keep := false
	if b.Returning != nil {
		rows = exec.NewFinalRows(b.Returning.Schema, 0)
		rows.Output = evaluation.Output
		defer func() {
			if !keep {
				rows.Close()
			}
		}()
	}
	physicalReturning := returningHasPhysicalHeaders(b.Returning)
	selection.Until = h.LastCommand()
	var count int64
usingCandidate:
	for _, pair := range candidates {
		if err := ctx.Err(); err != nil {
			return Outcome{}, err
		}
		candidate := pair.DeleteCandidate
		identity := MutationRowIdentity{Ref: candidate.Ref, Row: candidate.Row, Version: candidate.Version}
		if deletedIDs[identity] {
			continue
		}
		operation := deleteTupleWaitOperation(pair.Physical.Leaf.Relation)
		if err := h.AcquireRow(candidate, operation); err != nil {
			return Outcome{}, err
		}
		request := NewDeleteRowRequest(candidate)
		request.WaitOp, request.Selection = operation, selection
		beforeDone, late := false, false
	retryUsing:
		for {
			latest, err := h.LatestDeleteRow(request)
			current, live := latest.Version, latest.Live
			if err != nil {
				return Outcome{}, err
			}
			if latest.Triggered {
				return Outcome{}, TriggeredDeleteError(operation, beforeDone)
			}
			if !live {
				continue usingCandidate
			}
			copy(frame, pair.Physical.Values(current))
			copy(frame[len(b.Relation.Columns):], stage.Source.Row(stage.Index(pair.SourceIndex)))
			evaluation.Row = frame
			evaluation.BindQueryIdentity(stage.Source, stage.Index(pair.SourceIndex))
			evaluation.Physical.Table, evaluation.Physical.Version = candidate.Ref, current
			evaluation.Physical.XmaxValid, evaluation.OldPhysical.XmaxValid = false, false
			if current.Version != candidate.Version || operation == TupleLock {
				if err := h.PhysicalRowLock(candidate.Ref, current, lock.ForUpdate); err != nil {
					return Outcome{}, err
				}
			}
			if current.Version != candidate.Version || late {
				if err := exec.CaptureReturningXmax(evaluation, evaluation.PhysicalRawXmax != nil); err != nil {
					return Outcome{}, err
				}
				matches, err := mutationMatches(h, evaluation, b.Predicate)
				if err != nil {
					return Outcome{}, err
				}
				if !matches {
					continue usingCandidate
				}
			}
			if !beforeDone {
				before, failure := before(h, pair.Physical.Leaf.Relation, BeforeRow{Relation: candidate.Ref, Event: BeforeDelete, Old: current.Values})
				if failure != nil {
					return Outcome{}, failure
				}
				beforeDone = true
				if !before.Proceed {
					continue usingCandidate
				}
			}
			if err := ClaimUniqueRow(ctx, h, candidate.Ref, current); err != nil {
				return Outcome{}, err
			}
			deleted, err := h.Delete(candidate, current)
			if errors.Is(err, ErrTupleRecheck) {
				late = true
				continue retryUsing
			}
			if err != nil {
				return Outcome{}, err
			}
			if !deleted {
				continue usingCandidate
			}
			if candidate.Ref != b.Ref && needsTransition(b.Relation, stored.TriggerDelete) {
				if err := captureTransition(h, b, stored.TriggerDelete, pair.Physical.Values(current), nil); err != nil {
					return Outcome{}, err
				}
			}
			deletedIDs[identity] = true
			count++
			if rows != nil {
				if physicalReturning {
					if err := captureDeletedHeader(h, candidate.Ref, current, evaluation); err != nil {
						return Outcome{}, err
					}
				}
				if err := exec.CaptureReturningXmax(evaluation, returningReadsXmax(b.Returning)); err != nil {
					return Outcome{}, err
				}
				for output, expr := range b.Returning.Expressions {
					value, err := expr.Eval(evaluation)
					if err != nil {
						return Outcome{}, err
					}
					if value.Type() == nil || !value.Type().Concrete() || value.Type() != rows.Columns[output].Usage.Type {
						return Outcome{}, errors.New("stuntgres: invalid finalized DELETE value")
					}
					rows.Values = append(rows.Values, value)
				}
				rows.Count++
				if err := h.Command().CapturedRow(); err != nil {
					return Outcome{}, err
				}
			}
			break
		}
	}
	if rows != nil && b.Returning.RegclassOutput && count != 0 {
		if err := h.CaptureRegclassOutput(rows); err != nil {
			return Outcome{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return Outcome{}, err
	}
	keep = true
	if rows != nil {
		return Outcome{Count: count, Rows: rows}, nil
	}
	return Outcome{Count: count}, nil
}
