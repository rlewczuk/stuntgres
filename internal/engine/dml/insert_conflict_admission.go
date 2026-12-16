package dml

import (
	"context"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/storage"

	"stuntgres/internal/sqlstate"
)

// admitInsertConflictRow admits candidate under ON CONFLICT DO NOTHING: it
// reports false (and releases the row's claims) when an arbiter conflicts,
// and fails with the violation of any other index. It may wait; the caller
// holds nothing.
func admitInsertConflictRow(
	ctx context.Context,
	h Host,
	ref ids.ObjectRef,
	candidate *index.WriteCandidate,
	prefix index.WriteBatch,
	purpose index.ProbePurpose,
	binding *index.UniqueWriteBinding,
) (bool, *index.UniqueWriteBinding, error) {
	c := h.Command()
	action := c.InsertConflict
	journal := h.UniqueJournal()
	if action.StatementKeys == nil {
		action.StatementKeys = journal.Checkpoint(nil)
	}
	action.Checkpoint = journal.Checkpoint(action.Checkpoint)
	for {
		conflict, next, err := probeUniqueRowWithBinding(ctx, h, ref, candidate, nil, prefix, action, purpose, binding)
		if next != nil {
			binding = next
		}
		if err != nil {
			return false, binding, err
		}
		if conflict.Index != nil {
			if err := InsertConflictVisible(h, conflict.Row, conflict.Committed); err != nil {
				return false, binding, err
			}
			journal.Restore(action.Checkpoint)
			discardExclusion(h, candidate)
			return false, binding, nil
		}
		other, next, err := probeUniqueRowWithBinding(ctx, h, ref, candidate, nil, prefix, nil, purpose, binding)
		if next != nil {
			binding = next
		}
		if err != nil {
			return false, binding, err
		}
		// A provider publication during the unselected probe invalidates the first
		// pass; recapture selected arbiters before treating any hit as a violation.
		if binding != nil && action.Catalog != binding.Catalog {
			continue
		}
		if other.Index != nil {
			return false, binding, other.Diagnostic(h, ref)
		}
		return true, binding, nil
	}
}

// InsertConflictVisible fails with a serialization error when a committed
// conflicting row is newer than a stable snapshot.
func InsertConflictVisible(h Host, row storage.RowVersion, committed bool) error {
	if !committed {
		return nil
	}
	if stable, frontier := h.Snapshot(); stable && row.Born > frontier {
		return sqlstate.New("40001", "could not serialize access due to concurrent update")
	}
	return nil
}

func revalidateConflictRows(
	ctx context.Context,
	h Host,
	ref ids.ObjectRef,
	rows index.WriteBatch,
	binding *index.UniqueWriteBinding,
) (index.WriteBatch, *index.UniqueWriteBinding, error) {
	c := h.Command()
	prior := c.IndexBindings[ref.Address]
	// Partitioned DO NOTHING admits rows of all leaf groups interleaved, so the
	// statement checkpoint would also drop other groups' claims; re-admission
	// reuses the claims still held instead (a dropped row's claim stays held).
	if c.PartitionInsert == nil {
		h.UniqueJournal().Restore(c.InsertConflict.StatementKeys)
	}
	next, err := bindUniqueWrite(h, ref, binding)
	if err != nil {
		return index.WriteBatch{}, binding, err
	}
	binding = next
	purpose := index.ProbeRuntime
	if binding.Checked || prior != nil && prior.Checked {
		purpose = index.ProbeRevalidation
		if prior != nil && !index.SameRelationRowShape(prior.Parent, binding.Parent) {
			return index.WriteBatch{}, binding, ids.ErrCatalogReplaced
		}
	}
	input, output := h.Environments()
	view := h.CatalogRead(binding.Catalog)
	evaluation := exec.Context{EvalStatement: exec.EvalStatement{Context: ctx, Input: input, Output: output, Catalog: view}}
	if err := c.InsertConflict.ReselectArbiters(&evaluation, view); err != nil {
		return index.WriteBatch{}, binding, err
	}
	accepted := rows.Prefix(0)
	for i := range rows.Values {
		row := rows.Candidate(i)
		admitted, next, err := admitInsertConflictRow(ctx, h, ref, &row, accepted, purpose, binding)
		if next != nil {
			binding = next
		}
		if err != nil {
			return index.WriteBatch{}, binding, err
		}
		if admitted {
			accepted.Append(row)
		}
	}
	clear(rows.Values[len(accepted.Values):])
	if rows.States != nil {
		clear(rows.States[len(accepted.Values):])
	}
	return accepted, binding, nil
}
