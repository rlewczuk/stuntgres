package dml

import (
	"context"
	"errors"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/sqltype"
)

// DeleteInput is one DELETE execution: the captured target Source, the query
// sources (nil without USING or subquery demand) and the canonical
// parameters. ExecuteDelete closes Inputs; the caller closes Source.
type DeleteInput struct {
	Context               context.Context // Effective runtime context; nil uses operation authority.
	Binding               analyze.Binding
	Source                *exec.Source
	Inputs                *exec.Source
	Parameters            []sqltype.Value
	SkipStatementTriggers bool // True when an outer foreign inheritance parent owns statement triggers.
	BorrowInputs          bool // True when caller retains ownership of Inputs.
}

func deleteTupleWaitOperation(relation *catalog.Relation) TupleOperation {
	if HasRowTriggers(relation, stored.TriggerDelete, stored.TriggerBefore) {
		return TupleLock
	}
	return TupleDelete
}

// ExecuteDelete runs DELETE after the root has captured the target and its
// sources and released Engine.mu: each qualifying row takes its row lock,
// rereads its latest version, rechecks the predicate when it moved and is
// staged for deletion.
func ExecuteDelete(h Host, in DeleteInput) (outcome Outcome, err error) {
	b, source, inputs, parameters := in.Binding, in.Source, in.Inputs, in.Parameters
	source.Host = h
	roles := exec.DMLObservationOf(in.Context)
	targetActual := roles.Role(exec.DMLTargetScan)
	predicateActual := roles.Role(exec.DMLPredicate)
	if !in.SkipStatementTriggers {
		var closeInputs *exec.Source
		if !in.BorrowInputs {
			closeInputs = inputs
		}
		if err := enterMutationStatement(h, b, stored.TriggerDelete, closeInputs); err != nil {
			return Outcome{}, err
		}
		defer CompleteAfterStatement(h, b, stored.TriggerDelete, &outcome, &err)
	}
	lockedRef, lockedStorage := h.Target()
	// A partition or foreign root has command authority but no heap. Each
	// admitted local leaf still supplies its own captured generation and tuple lock authority.
	if b.Ref != lockedRef || b.Ref != source.Ref || b.Storage != lockedStorage ||
		b.Storage != source.View.Data().GenerationAt(b.Ref.Address) ||
		b.Storage == nil && b.Relation.Partition == nil && b.Relation.RelationKind != catalog.ForeignRelation {
		if inputs != nil && !in.BorrowInputs {
			inputs.Close()
		}
		return Outcome{}, ids.ErrCatalogReplaced
	}
	positioned, err := positionedMutationRow(h, b, roles)
	if err != nil {
		if inputs != nil && !in.BorrowInputs {
			inputs.Close()
		}
		return Outcome{}, err
	}
	ctx := in.Context
	input, output := h.Environments()
	evaluation := exec.Context{
		EvalStatement: exec.EvalStatement{Context: ctx, Parameters: parameters, Host: h, Input: input, Output: output},
		EvalFrame:     exec.EvalFrame{Scope: 1, Frame: 1},
	}
	if inputs != nil {
		if !in.BorrowInputs {
			if err := exec.SelectQuerySources(ctx, inputs); err != nil {
				return Outcome{}, err
			}
			inputs = view.FreezeWriteSources(inputs, b.QuerySources, h.QueryAuthority(), h)
			defer inputs.Close()
		}
		state := &exec.State{Source: inputs, SourceMode: exec.SourceReusable, Parameters: parameters, Input: input, Output: output, Locking: inputs.Locks != nil}
		state.Methods = h.AdmittedPlannerMethods()
		state.CapturePlannerAdmission()
		defer state.ReleaseMemberships()
		defer outcome.finishSources(state, &err)
		inputs.Host = h
		evaluation.Query = state
	}
	rawDemand, err := captureMutationXmax(h, b, source, inputs)
	if err != nil {
		return Outcome{}, err
	}
	evaluation.PhysicalRawXmax = source.Identity.RawXmax
	if b.Delete.Using != nil {
		return deleteUsingSource(h, b, source, &evaluation, positioned)
	}
	physicalReturning := returningHasPhysicalHeaders(b.Returning)
	var count int64
	var rows *exec.FinalRows
	keep := false
	if b.Returning != nil {
		rows = exec.NewFinalRows(b.Returning.Schema, 0)
		rows.Output = output
		defer func() {
			if !keep {
				rows.Close()
			}
		}()
	}
	if err := ctx.Err(); err != nil {
		return Outcome{}, err
	}
	targetActual.BeginLoop()
	predicateActual.BeginLoop()
	scan, err := openTargetScan(ctx, source, b.Predicate, &evaluation, targetActual)
	if err != nil {
		return Outcome{}, err
	}
deleteCandidate:
	for {
		i, ok := scan.Next()
		if !ok {
			break
		}
		if err := ctx.Err(); err != nil {
			return Outcome{}, err
		}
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
		evaluation.Physical.XmaxValid, evaluation.OldPhysical.XmaxValid = false, false
		predicateActual.StartWork()
		matches, err := mutationMatches(h, &evaluation, b.Predicate)
		predicateActual.EndWork()
		if err != nil {
			return Outcome{}, err
		}
		if !matches {
			continue
		}
		predicateActual.Emit()
		candidate := physical.Deletion()
		operation := deleteTupleWaitOperation(physical.Leaf.Relation)
		if err := h.AcquireRow(candidate, operation); err != nil {
			return Outcome{}, err
		}
		request := NewDeleteRowRequest(candidate)
		request.WaitOp = operation
		beforeDone, late := false, false
	retryDelete:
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
				continue deleteCandidate
			}
			if current.Version != candidate.Version || operation == TupleLock {
				if err := h.PhysicalRowLock(candidate.Ref, current, lock.ForUpdate); err != nil {
					return Outcome{}, err
				}
			}
			if current.Version != candidate.Version || late {
				evaluation.Row = physical.Values(current)
				evaluation.Physical.Version = current
				if err := exec.CaptureReturningXmax(&evaluation, rawDemand); err != nil {
					return Outcome{}, err
				}
				matches, err := mutationMatches(h, &evaluation, b.Predicate)
				if err != nil {
					return Outcome{}, err
				}
				if !matches {
					continue deleteCandidate
				}
			}
			if !beforeDone {
				before, failure := before(h, physical.Leaf.Relation, BeforeRow{Relation: candidate.Ref, Event: BeforeDelete, Old: current.Values})
				if failure != nil {
					return Outcome{}, failure
				}
				beforeDone = true
				if !before.Proceed {
					continue deleteCandidate
				}
			}
			if err := ClaimUniqueRow(ctx, h, candidate.Ref, current); err != nil {
				return Outcome{}, err
			}
			deleted, err := h.Delete(candidate, current)
			if errors.Is(err, ErrTupleRecheck) {
				late = true
				continue retryDelete
			}
			if err != nil {
				return Outcome{}, err
			}
			if deleted {
				if candidate.Ref != b.Ref && needsTransition(b.Relation, stored.TriggerDelete) {
					if err := captureTransition(h, b, stored.TriggerDelete, physical.Values(current), nil); err != nil {
						return Outcome{}, err
					}
				}
				count++
				if rows != nil {
					evaluation.Row = physical.Values(current)
					if physicalReturning {
						if err := captureDeletedHeader(h, candidate.Ref, current, &evaluation); err != nil {
							return Outcome{}, err
						}
					}
					if err := exec.CaptureReturningXmax(&evaluation, returningReadsXmax(b.Returning)); err != nil {
						return Outcome{}, err
					}
					for output, expr := range b.Returning.Expressions {
						value, err := expr.Eval(&evaluation)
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
