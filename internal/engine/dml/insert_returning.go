package dml

import (
	"context"
	"errors"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/sqltype"
)

// BeginInsertReturning installs the active command's incremental INSERT stage
// and optional RETURNING output. Triggers require accepted rows to be visible
// to later invocations even without a RETURNING clause.
func BeginInsertReturning(h Host, b analyze.Binding) {
	if b.Returning == nil {
		beforeInsert := false
		if state := h.Command().PartitionInsert; state != nil {
			beforeInsert = state.BeforeInsert || state.AfterInsert
		} else {
			for _, definition := range stored.TriggersOf(b.Relation) {
				if p := definition.Parts(); p.Level == stored.TriggerRow && definition.Fires(stored.TriggerInsert, nil) {
					beforeInsert = true
					break
				}
			}
		}
		if !beforeInsert {
			return
		}
	}
	var schema []catalog.Column
	if b.Returning != nil {
		schema = b.Returning.Schema
	}
	rows := exec.NewFinalRows(schema, 0)
	_, rows.Output = h.Environments()
	h.Command().InsertReturning = &InsertReturningOutput{Binding: b, Rows: rows}
}
func projectInsertReturning(h Host, row, old []sqltype.Value, c *exec.Context) error {
	output := h.Command().InsertReturning
	if output == nil {
		return nil
	}
	if output.Binding.Returning == nil {
		output.Rows.Count++
		return nil
	}
	evaluation := *c
	evaluation.Scope, evaluation.Frame = 1, 1
	evaluation.Row, evaluation.OldRow = row, old
	if err := exec.CaptureReturningXmax(&evaluation, returningReadsXmax(output.Binding.Returning)); err != nil {
		return err
	}
	for i, expr := range output.Binding.Returning.Expressions {
		value, err := expr.Eval(&evaluation)
		if err != nil {
			return err
		}
		if value.Type() == nil || !value.Type().Concrete() || value.Type() != output.Rows.Columns[i].Usage.Type {
			return errors.New("stuntgres: invalid finalized INSERT value")
		}
		output.Rows.Values = append(output.Rows.Values, value)
	}
	output.Rows.Count++
	return h.Command().CapturedRow()
}
func finishInsertReturning(h Host) (Outcome, error) {
	output := h.Command().InsertReturning
	if output.Binding.Returning != nil && output.Binding.Returning.RegclassOutput && output.Rows.Count != 0 {
		if err := h.CaptureRegclassOutput(output.Rows); err != nil {
			return Outcome{}, err
		}
	}
	if err := h.Context().Err(); err != nil {
		return Outcome{}, err
	}
	if output.Binding.Returning == nil {
		count := output.Rows.Count
		output.Rows.Close()
		return Outcome{Count: int64(count)}, nil
	}
	return Outcome{Count: int64(output.Rows.Count), Rows: output.Rows}, nil
}

// Revalidate the proposal before output, never output before possible filtering.
func acceptInsertReturning(ctx context.Context, h Host, ref ids.ObjectRef, candidate *index.WriteCandidate, evaluation *exec.Context) (bool, error) {
	command := h.Command()
	named := ref
	row := candidate.Values
	if command.InsertConflict != nil && command.InsertConflict.Update != nil {
		return false, admitInsertConflictUpdate(h, ref, candidate, evaluation)
	}
	proposal := *candidate
	var group *partition.InsertGroup
	var binding *index.UniqueWriteBinding
	if command.PartitionInsert != nil {
		state := command.PartitionInsert
		destination := state.Destination
		ref = partitionLeafRef(named, destination)
		proposal.Values = partitionAdmittedRow(state, destination, row)
		group = state.Groups[destination.Address()]
		if group != nil {
			binding = group.Unique
		}
		if destination.RelationKind == catalog.ForeignRelation {
			// Foreign leaves have no arbiter indexes: nothing to probe.
			modification, err := partitionForeignModification(ctx, h, ref)
			if err != nil {
				if group != nil && binding != nil {
					group.Unique = binding
				}
				return false, err
			}
			values := [1][]sqltype.Value{proposal.Values}
			count, err := modification.InsertRows(ctx, h, values[:], true, func(actual []sqltype.Value) error {
				if segment := state.Layouts[ref.Address]; segment != nil {
					for physicalSlot, namedSlot := range segment.Layout {
						row[namedSlot] = actual[physicalSlot]
					}
				} else {
					copy(row, actual)
				}
				if err := h.AfterRow(BeforeRow{Relation: ref, Event: BeforeInsert, New: actual}); err != nil {
					return err
				}
				if named != ref && needsTransition(command.InsertReturning.Binding.Relation, stored.TriggerInsert) {
					return captureTransition(h, command.InsertReturning.Binding, stored.TriggerInsert, nil, row)
				}
				return nil
			})
			if err == nil && count != 0 {
				if group == nil {
					group = command.partitionInsertionGroup(named)
				}
				if binding != nil {
					group.Unique = binding
				}
			}
			return count != 0, err
		}
	}
	for {
		admitted := true
		var err error
		if command.PartitionInsert != nil {
			if command.InsertConflict != nil {
				admitted, binding, err = admitInsertConflictRow(ctx, h, ref, &proposal, index.WriteBatch{}, index.ProbeRuntime, binding)
			} else {
				binding, err = checkUniqueRowWithBinding(ctx, h, ref, &proposal, nil, index.WriteBatch{}, binding)
			}
		} else {
			admitted, err = AdmitInsertRow(ctx, h, ref, &proposal, index.WriteBatch{}, evaluation)
		}
		if err != nil || !admitted {
			if group != nil && binding != nil {
				group.Unique = binding
			}
			return false, err
		}
		accepted, retry, physical, err := AppendAcceptedInsert(h, ref, &proposal)
		if err != nil {
			if group != nil && binding != nil {
				group.Unique = binding
			}
			return false, err
		}
		if retry {
			continue
		}
		if command.PartitionInsert != nil {
			if accepted || group != nil {
				if group == nil {
					group = command.partitionInsertionGroup(named)
				}
				if binding != nil {
					group.Unique = binding
				}
			}
		}
		if accepted {
			evaluation.Physical.Table, evaluation.Physical.Version = ref, physical
		}
		if accepted && command.PartitionInsert != nil && named != ref && needsTransition(command.InsertReturning.Binding.Relation, stored.TriggerInsert) {
			if err := captureTransition(h, command.InsertReturning.Binding, stored.TriggerInsert, nil, row); err != nil {
				return false, err
			}
		}
		return accepted, nil
	}
}

// AppendAcceptedInsert stages one validated RETURNING row under the same
// catalog and index authority as canonical batch staging, which performs
// the final gate. stale reports a moved unique binding: the caller
// revalidates and retries.
func AppendAcceptedInsert(h Host, ref ids.ObjectRef, candidate *index.WriteCandidate) (accepted, stale bool, physical storage.RowVersion, err error) {
	row := candidate.Values
	if err := h.Active(); err != nil {
		return false, false, storage.RowVersion{}, err
	}
	values := [1][]sqltype.Value{row}
	states := [1]index.WriteState{{Indexes: candidate.Indexes, Precheck: candidate.Precheck, Exclusion: candidate.Exclusion, Logical: candidate.Logical}}
	batch := index.WriteBatch{Values: values[:]}
	if candidate.Indexes != nil || candidate.Precheck != nil || candidate.Exclusion != nil || candidate.Logical != nil {
		batch.States = states[:]
	}
	if err := validateIndexCandidates(h, ref, &batch); err != nil {
		return false, false, storage.RowVersion{}, err
	}
	*candidate = batch.Candidate(0)
	return h.AppendAcceptedInsert(ref, *candidate)
}

// AdmitInsertProducer admits one produced INSERT row. Returning actions own
// their immutable payload in the write stage, so callers must not retain a
// duplicate producer prefix (it reports false); upsert projects at its action
// seam.
func AdmitInsertProducer(
	ctx context.Context,
	h Host,
	b analyze.Binding,
	candidate *index.WriteCandidate,
	prefix index.WriteBatch,
	c *exec.Context,
) (bool, error) {
	command := h.Command()
	row := candidate.Values
	if command.InsertReturning == nil {
		return AdmitInsertRow(ctx, h, b.Ref, candidate, prefix, c)
	}
	if command.InsertConflict == nil || command.InsertConflict.Update == nil {
		if err := CheckViewRow(h, &b, row, c); err != nil {
			return false, err
		}
	}
	accepted, err := acceptInsertReturning(ctx, h, b.Ref, candidate, c)
	if err != nil || !accepted {
		return false, err
	}
	err = projectInsertReturning(h, row, nil, c)
	if err == nil && command.CopyFrom != nil {
		command.CopyFrom.completed(1)
	}
	return false, err
}
