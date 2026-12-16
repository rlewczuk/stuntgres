package dml

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

// The insertion producer has already materialized every checked index in order.
// Staging validates exact produced-data authority and never invokes index SQL.
func validateIndexCandidates(h Host, ref ids.ObjectRef, batch *index.WriteBatch) error {
	_, err := validateIndexCandidatesWithBinding(h, ref, batch, nil)
	return err
}

// validateIndexCandidatesWithBinding validates the batch against the active
// binding, keeping an explicit same-ref binding (even a stale one) so the
// stage window can report it stale, and syncing the active binding into the
// per-address cache.
func validateIndexCandidatesWithBinding(
	h Host,
	ref ids.ObjectRef,
	batch *index.WriteBatch,
	binding *index.UniqueWriteBinding,
) (*index.UniqueWriteBinding, error) {
	if len(batch.Values) == 0 {
		storeUniqueBinding(h.Command(), ref, binding)
		return binding, nil
	}
	if binding == nil {
		binding = h.Command().IndexBindings[ref.Address]
	}
	if binding == nil || binding.Ref != ref {
		var err error
		binding, err = BindUniqueWrite(h, ref)
		if err != nil {
			return nil, err
		}
	}
	storeUniqueBinding(h.Command(), ref, binding)
	if !binding.Checked {
		return binding, nil
	}
	for i := range batch.Values {
		outputs := batch.Candidate(i).Indexes
		for j := range binding.Keys {
			idx := binding.Keys[j].Index
			if output, exists := outputs[idx.Address()]; !exists || !index.OutputMatches(output, idx) {
				return binding, ids.ErrCatalogReplaced
			}
		}
		for j := range binding.Insertion {
			insertion := &binding.Insertion[j]
			if insertion.Unique == nil {
				if output, exists := outputs[insertion.Index.Address()]; !exists || !index.OutputMatches(output, insertion.Index) {
					return binding, ids.ErrCatalogReplaced
				}
			}
		}
	}
	return binding, nil
}

// ExistingUniqueOutput is an existing row's membership and key on bound's
// index: its recorded output, the statement's retained output, or one
// computed now (and retained) or read from the index root.
func ExistingUniqueOutput(
	h Host,
	bound *index.UniqueBoundKey,
	row storage.RowVersion,
	evaluation *exec.Context,
	purpose index.ProbePurpose,
) (bool, []sqltype.Value, error) {
	idx := bound.Index
	read := func(output storage.IndexOutput) (bool, []sqltype.Value, error) {
		if !index.OutputMatches(output, idx) {
			return false, nil, ids.ErrCatalogReplaced
		}
		if idx.SQLIndex.Method == catalog.HashMethod && output.Member {
			bound.Scratch[0] = output.Key
			return true, bound.Scratch, nil
		}
		return output.Member, output.Keys, nil
	}
	if output, exists := row.IndexOutputs[idx.Address()]; exists {
		return read(output)
	}
	if scope := h.IndexScope(false); scope != nil {
		identity := index.RowIdentity{Row: row.Row, Version: row.Version}
		if output, exists := scope.ExistingOutputs[idx.Address()][identity]; exists {
			return read(output)
		}
	}
	if !idx.SQLIndex.HasRuntimeDomainConversion() && purpose != index.ProbeRevalidation {
		member, err := bound.Preparation.PredicateMatches(evaluation, bound.Parent, idx.SQLIndex, row.Values, &bound.Ordering, nil)
		if err != nil {
			return false, nil, err
		}
		if purpose == index.ProbeRuntime {
			if !member {
				return false, nil, nil
			}
			// The active proposal owns bound.key throughout this probe.
			// Existing-row bucket population must not overwrite that key.
			err := bound.FillKeys(row.Values, bound.Scratch, evaluation)
			return true, bound.Scratch, err
		}
		output := storage.IndexOutput{Index: idx, Member: member}
		if member {
			if idx.SQLIndex.Method == catalog.HashMethod {
				if err := bound.FillKeys(row.Values, bound.Scratch, evaluation); err != nil {
					return false, nil, err
				}
				output.Key = bound.Scratch[0]
			} else {
				output.Keys = make([]sqltype.Value, len(bound.Ordering.Keys))
				if err := bound.FillKeys(row.Values, output.Keys, evaluation); err != nil {
					return false, nil, err
				}
			}
		}
		h.IndexScope(true).RetainExistingOutput(idx, row, output)
		return read(output)
	}
	if purpose == index.ProbeRevalidation && row.Born == 0 {
		return false, nil, ids.ErrCatalogReplaced
	}
	root, err := h.ExistingIndexRoot(idx)
	if err != nil {
		return false, nil, err
	}
	return index.ExistingRootOutput(bound, root, row, evaluation, purpose)
}

func matchesExistingUnique(
	h Host,
	bound *index.UniqueBoundKey,
	row storage.RowVersion,
	evaluation *exec.Context,
	key []sqltype.Value,
	purpose index.ProbePurpose,
) (bool, error) {
	if purpose == index.ProbeRuntime && !bound.Index.SQLIndex.HasRuntimeDomainConversion() && row.IndexOutputs == nil {
		return bound.Matches(evaluation, row.Values, key)
	}
	member, produced, err := ExistingUniqueOutput(h, bound, row, evaluation, purpose)
	if err != nil || !member {
		return false, err
	}
	cmp, err := bound.Ordering.CompareKeys(evaluation.Context, storage.IndexEntry{Keys: produced}, storage.IndexEntry{Keys: key})
	return cmp == 0, err
}
