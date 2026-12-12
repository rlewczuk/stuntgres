package index

import (
	"maps"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
)

// ValidatePrivateExpressions checks derived keys, predicates and checked leaves
// before the staged private rows are installed rather than at COMMIT. Checked
// leaves, runtime domain conversions and GIN retain actual insertion outputs.
// The rows that gain outputs are cloned and written back into staged. Admission
// owns the rows; view and the execution trees are immutable.
func ValidatePrivateExpressions(
	evaluation *exec.Context,
	view catalog.Read,
	staged map[ids.ObjectAddress][]storage.RowVersion,
	deletes map[ids.ObjectAddress]*visibility.PrivateDeletes,
) error {
	for _, idx := range catalog.OfKind[*catalog.Relation](view.Descriptors()) {
		if idx.SQLIndex == nil || !idx.SQLIndex.Ready || !idx.SQLIndex.Live {
			continue
		}
		rows := staged[idx.SQLIndex.Parent]
		if len(rows) == 0 {
			continue
		}
		retainOutputs := idx.SQLIndex.CheckedGiSTLeaf || idx.SQLIndex.Method == catalog.GinMethod || indexHasLtreeArrayGiST(view, idx.SQLIndex)
		if idx.SQLIndex.Predicate == nil && !retainOutputs {
			derived := false
			for _, key := range idx.SQLIndex.Keys {
				derived = derived || key.Derived != nil
			}
			if !derived {
				continue
			}
		}
		retainOutputs = retainOutputs || idx.SQLIndex.HasRuntimeDomainConversion()
		var ordering Ordering
		var hash storage.HashBinding
		var preparation ExecutionPreparation
		parent, ok := view.Relation(idx.SQLIndex.Parent)
		if !ok {
			return ids.ErrCatalogReplaced
		}
		copied := false
		for i, row := range rows {
			if !RowMaintainsIndex(row, idx) {
				continue
			}
			if !visibility.LiveVersion(row, ids.CommitSeq(^uint64(0)), nil, deletes[idx.SQLIndex.Parent]) {
				continue
			}
			if output, ok := row.IndexOutputs[idx.Address()]; ok && OutputMatches(output, idx) {
				// The SQL producer already materialized this exact version's
				// membership/key under the captured index semantics.
				continue
			}
			if retainOutputs {
				if !copied {
					// The statement's own outputs can satisfy the entire
					// batch without binding a second key program.
					var err error
					if idx.SQLIndex.Method == catalog.HashMethod {
						hash, err = BindHashIndex(view, parent, idx.SQLIndex)
					} else {
						ordering, err = bindIndexKeys(view, parent, idx.SQLIndex)
					}
					if err != nil {
						return err
					}
				}
				output, err := materializeIndexOutput(evaluation, &preparation, parent, idx, &ordering, &hash, row.Values)
				if err != nil {
					return err
				}
				outputs := maps.Clone(row.IndexOutputs)
				if outputs == nil {
					outputs = make(map[ids.ObjectAddress]storage.IndexOutput)
				}
				outputs[idx.Address()] = output
				if !copied {
					rows = slices.Clone(rows)
					copied = true
				}
				rows[i].IndexOutputs = outputs
				continue
			}
			matches, err := preparation.PredicateMatches(evaluation, parent, idx.SQLIndex, row.Values, nil, nil)
			if err != nil {
				return err
			}
			if !matches {
				continue
			}
			if err := preparation.PrepareOrdinaryKeys(evaluation, parent, idx.SQLIndex); err != nil {
				return err
			}
			evaluation.Row = row.Values
			for keyIndex, key := range idx.SQLIndex.Keys {
				if key.Derived == nil {
					continue
				}
				if _, err := preparation.Ordinary[keyIndex].Eval(evaluation); err != nil {
					return err
				}
			}
		}
		if copied {
			staged[idx.SQLIndex.Parent] = rows
		}
	}
	return nil
}
