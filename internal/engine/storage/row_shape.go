package storage

import (
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// RowShape is a catalog stage's planned heap replacement for one relation:
// the observed predecessor, its row root and the private replacement store.
// Publication fences on the observation and installs Replacement.
type RowShape struct {
	Original           *Relation
	Root               []RowVersion
	Replacement        *Relation
	ObservedLength     int
	ObservedEnds       *DeletionRoot
	ObservedVisibility *VisibilityRoot
	ObservedAuxiliary  AuxiliaryForks
	// PreservesVisibility is minted only by a codec-only copy, never inferred
	// from equal generations. Destructive replacements break this provenance.
	PreservesVisibility bool
	Generation          uint64
	// Typed evolution has already transformed its own rows alongside the heap.
	OwnProjected bool
	Rewritten    bool
	Frontier     ids.CommitSeq
	Fills        map[int32]sqltype.Value
}

// Matches reports whether current is still the observed predecessor: the same
// store, generation and row count. Only a genuine preserving codec copy also
// fences its observed VM root and auxiliary facts. Ends fence publication.
func (s RowShape) Matches(current *Relation) bool {
	return current == s.Original &&
		s.Original.Generation == s.Generation &&
		len(s.Original.Versions) == s.ObservedLength &&
		!(s.PreservesVisibility &&
			!s.Rewritten &&
			s.Replacement != nil &&
			s.Replacement != s.Original &&
			s.Replacement.Generation == s.Generation &&
			(s.Original.Visibility != s.ObservedVisibility || s.Original.Auxiliary != s.ObservedAuxiliary))
}

// MatchesWithEnds is Matches plus the observed deletion ends: the
// publication fence, where any delete since the observation is a conflict.
func (s RowShape) MatchesWithEnds(current *Relation) bool {
	return s.Matches(current) && s.Original.Ends == s.ObservedEnds
}

// VisibilityPreflight reports whether current still satisfies the observed
// predecessor fence of a physical preserving-copy publication. Only a first
// actual codec copy fences its observed VM root and auxiliary facts; every
// other change accepts current.
func (s RowShape) VisibilityPreflight(current *Relation) bool {
	if !(s.PreservesVisibility &&
		!s.Rewritten &&
		s.Original != nil &&
		s.Replacement != nil &&
		s.Replacement != s.Original &&
		s.Replacement.Generation == s.Generation) {
		return true
	}
	return current == s.Original &&
		current.Visibility == s.ObservedVisibility &&
		current.Auxiliary == s.ObservedAuxiliary
}

// MatchesJournal reports whether current is still the observed predecessor
// under the temporary-session and prepare fences: the same store, generation,
// deletion ends and row root, plus the preserving-copy visibility fence.
func (s RowShape) MatchesJournal(current *Relation) bool {
	return current == s.Original &&
		current != nil &&
		current.Generation == s.Generation &&
		current.Ends == s.ObservedEnds &&
		!(s.PreservesVisibility &&
			!s.Rewritten &&
			s.Replacement != nil &&
			s.Replacement != s.Original &&
			s.Replacement.Generation == s.Generation &&
			(current.Visibility != s.ObservedVisibility || current.Auxiliary != s.ObservedAuxiliary)) &&
		SameVersionRoot(current.Versions, s.Root)
}

// MatchesPredecessor reports whether current is still the observed
// predecessor for catalog preflight: same store, generation, deletion ends and
// row root. It accepts an absent predecessor, where a new relation has neither
// original nor store, and omits the physical-publication visibility fence.
func (s RowShape) MatchesPredecessor(current *Relation) bool {
	return current == s.Original &&
		(current == nil ||
			(current.Generation == s.Generation &&
				current.Ends == s.ObservedEnds &&
				SameVersionRoot(current.Versions, s.Root)))
}
