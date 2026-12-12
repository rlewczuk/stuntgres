package index

import (
	"fmt"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/storage"
)

// MaintainBrin builds a detached immutable successor. Every retained authoritative
// slot participates, including ended versions: a shared summary must remain safe
// for older snapshots and for a transaction which subsequently undoes a delete.
// The caller fences and publishes the successor; errors never mutate old.
func MaintainBrin(evaluation *exec.Context, parent, descriptor *catalog.Relation, store *storage.Relation, old *storage.IndexRoot, operation functions.BrinMaintenanceKind, block int64) (*storage.IndexRoot, int64, error) {
	if old == nil || old.Brin == nil || store == nil || old.Brin.EffectivePagesPerRange < 1 {
		return nil, 0, fmt.Errorf("stuntgres: missing BRIN maintenance root")
	}
	if err := evaluation.Context.Err(); err != nil {
		return nil, 0, err
	}
	root := old.Brin
	width := root.EffectivePagesPerRange
	first, end := 0, (len(store.Versions)+width-1)/width
	if operation != functions.BrinSummarizeNew && !(operation == functions.BrinSummarizeRange && block == 4294967295) {
		ordinal := block / int64(width)
		if ordinal >= int64(end) {
			return old, 0, nil
		}
		first, end = int(ordinal), int(ordinal)+1
	}
	var next *storage.BrinRoot
	var changed int64
	var preparation ExecutionPreparation
	var o Ordering
	for ordinal := first; ordinal < end; ordinal++ {
		if err := evaluation.Context.Err(); err != nil {
			return nil, 0, err
		}
		var previous storage.BrinRange
		if ordinal < len(root.Ranges) {
			previous = root.Ranges[ordinal]
		}
		if operation == functions.BrinDesummarizeRange && !previous.Summarized || operation != functions.BrinDesummarizeRange && previous.Summarized {
			continue
		}
		if next == nil {
			copy := *root
			copy.Ranges = slices.Clone(root.Ranges)
			if len(copy.Ranges) < (len(store.Versions)+width-1)/width {
				copy.Ranges = append(copy.Ranges, make([]storage.BrinRange, (len(store.Versions)+width-1)/width-len(copy.Ranges))...)
			}
			next = &copy
		}
		if operation == functions.BrinDesummarizeRange {
			next.Ranges[ordinal] = storage.BrinRange{}
			continue
		}
		if o.Slots == nil {
			o = brinKeyProgram(root.Bindings, descriptor.SQLIndex)
		}
		rangeSummary := storage.BrinRange{Summarized: true, Keys: make([]storage.BrinSummary, len(root.Bindings))}
		for position := ordinal * width; position < min((ordinal+1)*width, len(store.Versions)); position++ {
			if err := evaluation.Context.Err(); err != nil {
				return nil, 0, err
			}
			row := store.Versions[position]
			matches, err := preparation.PredicateMatches(evaluation, parent, descriptor.SQLIndex, row.Values, &o, nil)
			if err != nil {
				return nil, 0, err
			}
			if !matches {
				continue
			}
			if err := preparation.PrepareKeys(evaluation, parent, descriptor.SQLIndex, &o, nil); err != nil {
				return nil, 0, err
			}
			for key, binding := range root.Bindings {
				var program expr.Expr
				if o.Derived != nil {
					program = o.Derived[key]
				}
				value, err := preparation.ExtractKey(binding.Slot, program, row.Values, evaluation, parent, descriptor.SQLIndex, key)
				if err != nil {
					return nil, 0, err
				}
				if err := extendBrinSummary(evaluation, &rangeSummary.Keys[key], binding, value); err != nil {
					return nil, 0, err
				}
			}
		}
		next.Ranges[ordinal] = rangeSummary
		changed++
	}
	if next == nil {
		return old, 0, nil
	}
	return &storage.IndexRoot{Brin: next}, changed, evaluation.Context.Err()
}
