package index

import (
	"maps"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/logical"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

// A prospective row owns separate precheck and insertion events. Exclusion
// admission may reserve its genuine identity after producing the index keys.
type WriteCandidate struct {
	Values                        []sqltype.Value
	Indexes                       map[ids.ObjectAddress]storage.IndexOutput
	Precheck                      map[ids.ObjectAddress]storage.IndexOutput
	Exclusion                     *storage.RowVersion
	Logical                       *logical.Change // Actual pre-index insertion staging, when captured.
	SharedIndexes, SharedPrecheck bool
}

// RecordExclusion records row, reserved by WriteHost.PublishExclusion, as
// c's exclusion identity; the index outputs it carries are now shared with
// the precheck outputs when precheck is set, else with Indexes.
func (c *WriteCandidate) RecordExclusion(row storage.RowVersion, precheck bool) {
	if precheck {
		c.SharedPrecheck = true
	} else {
		c.SharedIndexes = true
	}
	c.Exclusion = &row
}

// TakeExclusion clears c's exclusion identity and returns its version for
// WriteHost.DiscardExclusion; zero when there is nothing to discard.
func (c *WriteCandidate) TakeExclusion() ids.VersionID {
	if c.Exclusion == nil {
		return 0
	}
	version := c.Exclusion.Version
	c.Exclusion = nil
	return version
}

// The physical vector is also the existing SQL producer/RETURNING payload. The
// optional parallel vector preserves occurrence identity (including zero-width
// rows) without allocating index metadata on the plain-column fast path.
type WriteBatch struct {
	Values [][]sqltype.Value
	States []WriteState
	// Accepted borrows caller-owned output slots, parallel to Values. Stage
	// admission fills them before AFTER triggers; nil preserves the write fast path.
	Accepted   []storage.RowVersion
	ActionMode lock.MultiMode // Explicit accepted physical action, never inferred from grant bits.
	// PredecessorHint is a captured/current ordinal for a single replacement
	// only when PredecessorHintKnown is true. The zero value means unknown.
	// It is never authority: the owner must validate the exact VersionID.
	PredecessorHint      int
	PredecessorHintKnown bool
	// keys indexes the unique keys of Values, from the second row on; copies
	// that keep the first row share it. See unique_prefix.go.
	keys *prefixKeys
}

type WriteState struct {
	Indexes, Precheck map[ids.ObjectAddress]storage.IndexOutput
	Exclusion         *storage.RowVersion
	Logical           *logical.Change
}

func (b *WriteBatch) Append(row WriteCandidate) {
	// A single row needs no keys.
	if b.keys != nil {
		b.keys.truncate(len(b.Values))
	} else if len(b.Values) != 0 {
		b.keys = new(prefixKeys)
	}
	b.Values = append(b.Values, row.Values)
	if len(b.Values) != 1 {
		b.PredecessorHint, b.PredecessorHintKnown = 0, false
	}
	if b.Accepted != nil {
		b.Accepted = append(b.Accepted, storage.RowVersion{})
	}
	if (row.Indexes != nil || row.Precheck != nil || row.Exclusion != nil || row.Logical != nil) && b.States == nil {
		b.States = make([]WriteState, len(b.Values)-1, cap(b.Values))
	}
	if b.States != nil {
		b.States = append(b.States, WriteState{Indexes: row.Indexes, Precheck: row.Precheck, Exclusion: row.Exclusion, Logical: row.Logical})
	}
}

func (b WriteBatch) Candidate(i int) WriteCandidate {
	row := WriteCandidate{Values: b.Values[i]}
	if b.States != nil {
		state := b.States[i]
		row.Indexes, row.Precheck, row.Exclusion = state.Indexes, state.Precheck, state.Exclusion
		row.Logical = state.Logical
		row.SharedIndexes, row.SharedPrecheck = true, true
	}
	return row
}

func (b WriteBatch) Prefix(n int) WriteBatch {
	if n != 1 || len(b.Values) != 1 {
		b.PredecessorHint, b.PredecessorHintKnown = 0, false
	}
	b.Values = b.Values[:n]
	if b.Accepted != nil {
		b.Accepted = b.Accepted[:n]
	}
	if b.States != nil {
		b.States = b.States[:n]
	}
	return b
}

func (b *WriteBatch) Set(i int, row WriteCandidate) {
	if b.keys != nil {
		b.keys.truncate(i)
	}
	b.Values[i] = row.Values
	if b.Accepted != nil {
		b.Accepted[i] = storage.RowVersion{}
	}
	if (row.Indexes != nil || row.Precheck != nil || row.Exclusion != nil || row.Logical != nil) && b.States == nil {
		b.States = make([]WriteState, len(b.Values))
	}
	if b.States != nil {
		b.States[i] = WriteState{Indexes: row.Indexes, Precheck: row.Precheck, Exclusion: row.Exclusion, Logical: row.Logical}
	}
}

func (b WriteBatch) Slice(first, last int) WriteBatch {
	if first != 0 || last != 1 || len(b.Values) != 1 {
		b.PredecessorHint, b.PredecessorHintKnown = 0, false
	}
	if first != 0 {
		b.keys = nil
	}
	b.Values = b.Values[first:last]
	if b.Accepted != nil {
		b.Accepted = b.Accepted[first:last]
	}
	if b.States != nil {
		b.States = b.States[first:last]
	}
	return b
}

func OutputMatches(r storage.IndexOutput, index *catalog.Relation) bool {
	return r.Index != nil && SameIndexKeySemantics(r.Index, index)
}

func (r *WriteCandidate) UniqueOutput(bound *UniqueBoundKey, evaluation *exec.Context, precheck bool, purpose ProbePurpose) (bool, []sqltype.Value, error) {
	index := bound.Index
	if purpose == ProbeRuntime && !index.SQLIndex.HasRuntimeDomainConversion() {
		member, err := bound.Preparation.PredicateMatches(evaluation, bound.Parent, index.SQLIndex, r.Values, &bound.Ordering, nil)
		if err != nil || !member {
			return member, nil, err
		}
		key, err := bound.Load(r.Values, evaluation)
		return true, key, err
	}
	outputs := &r.Indexes
	shared := &r.SharedIndexes
	if precheck {
		outputs = &r.Precheck
		shared = &r.SharedPrecheck
	}
	if output, ok := (*outputs)[index.Address()]; ok {
		if !OutputMatches(output, index) {
			return false, nil, ids.ErrCatalogReplaced
		}
		if index.SQLIndex.Method == catalog.HashMethod && output.Member {
			bound.Scratch[0] = output.Key
			return true, bound.Scratch, nil
		}
		return output.Member, output.Keys, nil
	}
	if purpose == ProbeRevalidation {
		return false, nil, ids.ErrCatalogReplaced
	}
	member, err := bound.Preparation.PredicateMatches(evaluation, bound.Parent, index.SQLIndex, r.Values, &bound.Ordering, nil)
	if err != nil {
		return false, nil, err
	}
	output := storage.IndexOutput{Index: index, Member: member}
	if member {
		if index.SQLIndex.Method == catalog.HashMethod {
			if err := bound.FillKeys(r.Values, bound.Scratch, evaluation); err != nil {
				return false, nil, err
			}
			output.Key = bound.Scratch[0]
		} else {
			output.Keys = make([]sqltype.Value, len(bound.Ordering.Keys))
			if err := bound.FillKeys(r.Values, output.Keys, evaluation); err != nil {
				return false, nil, err
			}
		}
	}
	if *outputs == nil {
		*outputs = make(map[ids.ObjectAddress]storage.IndexOutput)
	} else if *shared {
		*outputs = maps.Clone(*outputs)
	}
	*shared = false
	(*outputs)[index.Address()] = output
	if index.SQLIndex.Method == catalog.HashMethod && member {
		return true, bound.Scratch, nil
	}
	return member, output.Keys, nil
}

func (r *WriteCandidate) MatchesUnique(bound *UniqueBoundKey, evaluation *exec.Context, key []sqltype.Value) (bool, error) {
	member, produced, err := r.producedUniqueKey(bound, evaluation)
	if err != nil || !member {
		return false, err
	}
	cmp, err := bound.Ordering.CompareKeys(evaluation.Context, storage.IndexEntry{Keys: produced}, storage.IndexEntry{Keys: key})
	return cmp == 0, err
}

// producedUniqueKey is an accepted row's membership and key on bound's index,
// computed in bound.Scratch or read from the row's produced outputs.
func (r *WriteCandidate) producedUniqueKey(bound *UniqueBoundKey, evaluation *exec.Context) (bool, []sqltype.Value, error) {
	if bound.Index.SQLIndex.HasRuntimeDomainConversion() || r.Indexes != nil {
		return r.UniqueOutput(bound, evaluation, false, ProbeRevalidation)
	}
	member, err := bound.Preparation.PredicateMatches(evaluation, bound.Parent, bound.Index.SQLIndex, r.Values, &bound.Ordering, nil)
	if err != nil || !member {
		return false, nil, err
	}
	err = bound.FillKeys(r.Values, bound.Scratch, evaluation)
	return true, bound.Scratch, err
}

func materializeIndexOutput(
	evaluation *exec.Context,
	preparation *ExecutionPreparation,
	parent, index *catalog.Relation,
	ordering *Ordering,
	hash *storage.HashBinding,
	values []sqltype.Value,
) (storage.IndexOutput, error) {
	if index.SQLIndex.Method != catalog.HashMethod {
		hash = nil
	}
	member, err := preparation.PredicateMatches(evaluation, parent, index.SQLIndex, values, ordering, hash)
	output := storage.IndexOutput{Index: index, Member: member}
	output.GinPending = member && ginFastUpdate(index)
	if err != nil || !member {
		return output, err
	}
	if index.SQLIndex.Method == catalog.HashMethod {
		err = preparation.PrepareKeys(evaluation, parent, index.SQLIndex, nil, hash)
	} else {
		err = preparation.PrepareKeys(evaluation, parent, index.SQLIndex, ordering, nil)
	}
	if err != nil {
		return output, err
	}
	if index.SQLIndex.Method == catalog.HashMethod {
		output.Key, err = preparation.ExtractKey(hash.Slot, hash.Expression, values, evaluation, parent, index.SQLIndex, 0)
	} else {
		output.Keys = make([]sqltype.Value, len(ordering.Keys))
		err = ordering.FillKeys(values, output.Keys, evaluation)
	}
	return output, err
}

// ginFastUpdate is consulted at SQL output production, never at COMMIT.
func ginFastUpdate(index *catalog.Relation) bool {
	if index == nil || index.SQLIndex == nil || index.SQLIndex.Method != catalog.GinMethod {
		return false
	}
	for _, option := range index.StorageOptions.Base {
		if option.Name == "fastupdate" {
			return option.Boolean
		}
	}
	return true
}

// A private version maintains only indexes ready when its statement accepted it.
// Nil is used by already committed/imported logical roots, not public write admission.
func RowMaintainsIndex(row storage.RowVersion, index *catalog.Relation) bool {
	if row.IndexAdmission == nil {
		return true
	}
	admitted, ok := row.IndexAdmission.Relation(index.Address())
	return ok && admitted.SQLIndex != nil && admitted.SQLIndex.Ready && admitted.SQLIndex.Live
}
