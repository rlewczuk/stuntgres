package dml

import (
	"context"
	"errors"

	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/storage"
)

// revalidateIndexRows rebinds after a stale unique binding, readmits the
// statement's programs and reprobes every row of batch.
func revalidateIndexRows(
	ctx context.Context,
	h Host,
	ref ids.ObjectRef,
	old []storage.RowVersion,
	batch *index.WriteBatch,
	binding *index.UniqueWriteBinding,
) (*index.UniqueWriteBinding, error) {
	c := h.Command()
	prior := c.IndexBindings[ref.Address]
	next, err := bindUniqueWrite(h, ref, binding)
	if err != nil {
		return binding, err
	}
	binding = next
	purpose := index.ProbeRuntime
	if binding.Checked || prior != nil && prior.Checked {
		purpose = index.ProbeRevalidation
		if prior != nil && !index.SameRelationRowShape(prior.Parent, binding.Parent) {
			return binding, ids.ErrCatalogReplaced
		}
	}
	if prior != nil {
		if err := h.ReadmitRevalidation(prior, binding); err != nil {
			return binding, err
		}
	}
	for i := range batch.Values {
		candidate := batch.Candidate(i)
		var excluded []storage.RowVersion
		if old != nil {
			excluded = old[:i+1]
		}
		conflict, next, err := probeUniqueRowWithBinding(ctx, h, ref, &candidate, excluded, batch.Prefix(i), nil, purpose, binding)
		if next != nil {
			binding = next
		}
		if err != nil {
			return binding, err
		}
		if conflict.Index != nil {
			return binding, conflict.Diagnostic(h, ref)
		}
		batch.Set(i, candidate)
	}
	return binding, nil
}

// ApplyValidated stages a validated insert batch: SQL producers validate
// each accepted prefix before demanding the next row, and only this loop
// transfers the completed immutable batch, through the StageInsert window.
// After a stale unique binding it revalidates the batch and retries.
func ApplyValidated(ctx context.Context, h Host, ref ids.ObjectRef, batch index.WriteBatch) error {
	_, _, err := applyValidatedWithBinding(ctx, h, ref, batch, nil)
	return err
}

// applyValidatedWithBinding is ApplyValidated returning the batch actually
// staged and the active binding: a stale DO NOTHING revalidation may drop
// rows that conflict under the new binding, and partition groups must retain
// the binding they used.
func applyValidatedWithBinding(
	ctx context.Context,
	h Host,
	ref ids.ObjectRef,
	batch index.WriteBatch,
	binding *index.UniqueWriteBinding,
) (index.WriteBatch, *index.UniqueWriteBinding, error) {
	if err := h.Active(); err != nil {
		return index.WriteBatch{}, binding, err
	}
	for {
		var err error
		binding, err = validateIndexCandidatesWithBinding(h, ref, &batch, binding)
		if err != nil {
			return index.WriteBatch{}, binding, err
		}
		stale, err := h.StageInsert(ref, batch)
		if err != nil {
			return index.WriteBatch{}, binding, err
		}
		if !stale {
			return batch, binding, nil
		}
		if c := h.Command(); c.InsertConflict != nil && c.InsertConflict.Update == nil {
			batch, binding, err = revalidateConflictRows(ctx, h, ref, batch, binding)
			if err != nil {
				return index.WriteBatch{}, binding, err
			}
		} else {
			binding, err = revalidateIndexRows(ctx, h, ref, nil, &batch, binding)
			if err != nil {
				return index.WriteBatch{}, binding, err
			}
		}
	}
}

// ReplaceRows stages the successors of old in lane: it classifies key
// changes, takes the row grants and validates the index candidates around
// the StageReplacement window, revalidating and retrying after a stale
// unique binding. ReplaceAppend is for ordinary UPDATE, which proves each
// accepted physical target distinct through its frozen scan / FROM winner
// gate and excludes existing staged RowIDs; ReplaceConflict is for ON
// CONFLICT DO UPDATE, which proves cardinality through its affected-row set
// and uses ReplaceMerge for a row that is staged already.
func ReplaceRows(ctx context.Context, h Host, ref ids.ObjectRef, old []storage.RowVersion, batch index.WriteBatch, lane ReplaceLane) (int, error) {
	rows := batch.Values
	if err := h.PrepareReplacement(ref, old); err != nil {
		return -1, err
	}
	if len(old) != len(rows) {
		return -1, errors.New("stuntgres: invalid replacement shape")
	}
	// Production callers always give an ActionMode; only the per-row
	// fallback allocates, because modes escapes through the host.
	var modes []lock.MultiMode
	if batch.ActionMode == 0 {
		modes = make([]lock.MultiMode, len(old))
	}
	wait := TupleWait{Operation: lane.TupleOperation()}
	for i, predecessor := range old {
		mode := batch.ActionMode
		if mode == 0 {
			changed, failure := UniqueKeyChanged(h, ref, predecessor.Values, rows[i])
			if failure != nil {
				return -1, failure
			}
			mode = lock.MultiNoKeyAction
			if changed {
				mode = lock.MultiUpdateAction
			}
			modes[i] = mode
		}
		if mode != lock.MultiNoKeyAction && mode != lock.MultiUpdateAction {
			return -1, errors.New("stuntgres: invalid replacement action intent")
		}
		grant := lock.ForNoKeyUpdate
		if mode == lock.MultiUpdateAction {
			grant = lock.ForUpdate
		}
		if err := h.AcquireUpdateRow(ref, predecessor, grant, wait); err != nil {
			return -1, err
		}
	}
	var binding *index.UniqueWriteBinding
	for {
		var err error
		binding, err = validateIndexCandidatesWithBinding(h, ref, &batch, binding)
		if err != nil {
			return -1, err
		}
		result, err := h.StageReplacement(ref, old, batch, modes, lane)
		if err != nil {
			return -1, err
		}
		if result.RecheckIndex >= 0 {
			return result.RecheckIndex, ErrTupleRecheck
		}
		if !result.IndexStale {
			return -1, nil
		}
		binding, err = revalidateIndexRows(ctx, h, ref, old, &batch, binding)
		if err != nil {
			return -1, err
		}
	}
}
