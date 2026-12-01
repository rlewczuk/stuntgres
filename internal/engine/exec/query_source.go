package exec

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/engine/statistics"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/sqltype"
)

// SourceKind says which payload of a Source holds its rows. It is set where
// the source is built, and Count and Row switch on it.
type SourceKind uint8

const (
	// sourceHeap is the zero value: the rows of Committed, Own and Repaired,
	// selected through Visible.
	sourceHeap         SourceKind = iota
	SourceInheritance             // The rows of the Inheritance segments, in order.
	SourceSingleton               // One row without columns.
	SourceAnonymous               // The rows of Anonymous.
	SourceMaterialized            // FlatCount rows in Flat, or in Anonymous when it is non-nil.
	SourceLayout                  // The rows of Input, mapped through Layout into Scratch.
	SourceWindow                  // The rows of Input extended by WindowValues.
)

// A leaf retains immutable relation-local prefixes; the first leaf also owns
// the occurrence bundle. Joined stages instead own flat admitted frames.
// A nil visible mapping preserves the allocation-free all-occurrences path.
type Source struct {
	Kind      SourceKind
	View      *visibility.View
	Ref       ids.ObjectRef
	ReadLease SourceReadLease
	// A frozen-view occurrence may carry an older immutable manifest ref.
	// Set only after contextual owner/provider proof at source capture.
	StoredRef      ids.ObjectRef
	PhysicalRefs   []ids.ObjectRef // Materialized mixed-hierarchy row identities.
	Committed, Own []storage.RowVersion
	// Headers and repaired candidates are immutable statement captures.
	Headers          *storage.HeapHeaderRoot
	Repaired         []storage.RowVersion
	RawXmax          map[ids.VersionID]uint32 // Immutable demand-only presentation capture.
	PartialMask      *storage.IndexRoot
	RlsDenied        bool
	RLS              *RLSProgram // Borrowed statement-owned per-occurrence USING program.
	NeedsBirthFilter bool        // Current TRUNCATE vector at a retained older frontier.
	Anonymous        [][]sqltype.Value
	PGSequences      *PGSequencesSource
	Foreign          *ForeignQuerySource
	Visible          []int
	HashIndexes      []CapturedHashIndex
	BloomIndexes     []CapturedBloomIndex
	BtreeGiSTIndexes []CapturedBtreeGiSTIndex
	btreeGiSTFilter  *plan.FilterNode // Exact filter chosen at top-level scan admission.
	PlannerCosts     settings.PlannerCosts
	PlannerRows      float64 // Detached maintenance estimate, or the logical default.
	PlannerColumns   int
	ScanFraction     float64 // Declaration-captured cursor fraction; ordinary sources use 1.
	ScanDecision     plan.ScanDecision
	CatalogKeys      *CatalogKeyIndex // Indexes Anonymous of a shared catalog capture.
	Host             Host
	Authority        *Authority
	// Borrowed only by an opaque stored-source execution root after original
	// view lifetime/provider validation. This immutable definition supplies its
	// original manifest, never current rights or relation-owner substitution.
	RoutineRecipe *catalog.Relation
	// RoutineChecks borrows a stored view or validated frozen SQL action's
	// original manifest; a nil consumer does not turn an action into fresh SQL.
	RoutineChecks []catalog.ExpressionDependency
	Sources       []*Source
	// Both inheritance and partition trees use named-layout physical prefixes.
	Inheritance          []InheritanceQuerySegment
	InheritanceEnds      []int
	BranchPruner         QueryBranchPruner
	Flat                 []sqltype.Value
	FlatWidth, FlatCount int
	Input                *Source
	Layout               []int
	Scratch              []sqltype.Value
	Locks                *LockContext
	Lineage              *QueryLockLineage
	NestedRoot           plan.Node
	NestedInputs         *Source
	NestedStage          *Stage
	Barrier              bool                // A security_barrier view projects before outer qualification.
	deferred             *deferredProjection // Follows NestedStage.
	lent                 bool                // Unevaluated fields of readers borrow rows of Flat.
	Inherited            plan.RowMark        // Execution-only mark crossing this view boundary.
	// Pending projection values occupy the reserved Flat tail, never its
	// published length. The child has already returned this occurrence.
	projectionPending bool
	projectionOrdinal int
	projectionFields  int
	// Locking and lazy virtual reads retain physical SQL occurrence identity.
	Occurrence               int
	Occurrences              []int
	Provenance               []int
	Versions                 []storage.RowVersion
	VersionValid             []bool // Nil: complete sequential cache; nonnil: sparse frontier.
	JoinLeft, JoinRight      *Source
	JoinPairs                []QueryPair
	invocationLineage        []queryInvocationLineage
	WindowCount, windowWidth int
	WindowValues             []sqltype.Value
	WindowIndices            []int
	// Presence uses packed flags only for demanded null-extended namespaces.
	// Slot lookup is immutable per source; emitted join rows own flat flags.
	PresenceSlots                                           []int
	PresenceCount                                           int
	PresenceConstant, presenceFlat                          []bool
	databaseStatistics                                      statistics.DatabaseFact
	statsInitialized, statsCounts, statsTiming, statsWorker bool
}

func (s *Source) Count() int {
	switch s.Kind {
	case SourceWindow:
		return s.WindowCount
	case SourceMaterialized:
		return s.FlatCount
	case SourceLayout:
		return s.Input.Count()
	case SourceAnonymous:
		return len(s.Anonymous)
	case SourceSingleton:
		return 1
	case SourceInheritance:
		if len(s.InheritanceEnds) == 0 {
			return 0
		}
		return s.InheritanceEnds[len(s.InheritanceEnds)-1]
	}
	if s.Visible != nil {
		return len(s.Visible)
	}
	return len(s.Committed) + len(s.Own) + len(s.Repaired)
}

func (s *Source) Row(i int) []sqltype.Value {
	if i == AbsentQueryIndex {
		return nil
	}
	switch s.Kind {
	case SourceWindow:
		row := s.Input.Row(s.InputIndex(i))
		copy(s.Scratch, row)
		copy(s.Scratch[len(s.Scratch)-s.windowWidth:], s.WindowValues[i*s.windowWidth:(i+1)*s.windowWidth])
		return s.Scratch
	case SourceMaterialized:
		if s.Anonymous != nil {
			return s.Anonymous[i]
		}
		return s.Flat[i*s.FlatWidth : (i+1)*s.FlatWidth]
	case SourceLayout:
		row := s.Input.Row(s.InputIndex(i))
		for j, slot := range s.Layout {
			if slot >= 0 {
				s.Scratch[j] = row[slot]
			}
		}
		return s.Scratch
	case SourceAnonymous:
		return s.Anonymous[i]
	case SourceSingleton:
		return nil
	case SourceInheritance:
		segment, index := s.inheritanceSegment(i)
		return segment.MapValues(segment.Prefix.Row(index))
	}
	start := s.startDatabaseRead()
	defer s.finishDatabaseRead(start)
	return s.VersionAt(s.RawIndex(i)).Values
}

func (s *Source) RawIndex(i int) int {
	if i == AbsentQueryIndex {
		return i
	}
	if s.Visible != nil {
		return s.Visible[i]
	}
	return i
}

func (s *Source) VersionAt(i int) storage.RowVersion {
	if i == AbsentQueryIndex {
		return storage.RowVersion{}
	}
	if s.Inheritance != nil {
		segment, index := s.inheritanceSegment(i)
		return segment.Prefix.VersionAt(segment.Prefix.RawIndex(index))
	}
	var row storage.RowVersion
	switch {
	case i < len(s.Committed):
		row = s.Committed[i]
	case i < len(s.Committed)+len(s.Own):
		row = s.Own[i-len(s.Committed)]
	default:
		row = s.Repaired[i-len(s.Committed)-len(s.Own)]
	}
	return s.Headers.Apply(row)
}

func (s *Source) Close() {
	s.discardProjection()
	s.finishReadLeases()
	s.ReadLease = nil
	s.reportDatabaseStatistics()
	s.RLS = nil // The statement, not this borrowed occurrence, owns the program.
	s.PGSequences = nil
	sources := s.Sources
	s.Sources = nil
	s.HashIndexes = nil
	s.BloomIndexes = nil
	s.BtreeGiSTIndexes = nil
	s.btreeGiSTFilter = nil
	s.CatalogKeys = nil
	s.BranchPruner = nil
	if s.NestedStage != nil {
		s.NestedStage.Close()
		s.NestedStage = nil
	}
	s.NestedRoot = nil
	if s.NestedInputs != nil {
		s.NestedInputs.Close()
		s.NestedInputs = nil
	}
	for _, child := range sources {
		if child != nil && child != s {
			child.Close()
		}
	}
	for _, segment := range s.Inheritance {
		segment.Prefix.Close()
	}
	s.Inheritance, s.InheritanceEnds = nil, nil
	s.PhysicalRefs = nil
	s.Flat = nil
	s.WindowValues, s.WindowIndices = nil, nil
	s.PresenceSlots, s.PresenceConstant, s.presenceFlat = nil, nil, nil
	s.PresenceCount = 0
	s.WindowCount, s.windowWidth = 0, 0
	s.Occurrences = nil
	s.Provenance = nil
	s.Versions = nil
	s.VersionValid = nil
	s.JoinLeft, s.JoinRight, s.JoinPairs = nil, nil, nil
	s.invocationLineage = nil
	s.FlatCount = 0
	s.FlatWidth = 0
	// A closed singleton source still counts one row.
	if s.Kind != SourceSingleton {
		s.Kind = sourceHeap
	}
	lineage := s.Lineage
	s.Lineage = nil
	if lineage != nil {
		lineage.Stage.Close()
		if lineage.Inputs != lineage.Stage {
			lineage.Inputs.Close()
		}
	}
	s.Locks = nil
	if s.Input != nil {
		s.Input.Close()
		s.Input = nil
	}
	s.Scratch, s.Layout = nil, nil
	if s.View != nil {
		s.View.Release()
	}
	s.View = nil
	s.Committed, s.Own = nil, nil
	s.Headers, s.Repaired = nil, nil
	s.RawXmax = nil
	s.Authority, s.Host = nil, nil
	s.PartialMask = nil
	s.Anonymous = nil
	s.Visible = nil
	s.RoutineRecipe, s.RoutineChecks = nil, nil
}

// SourceMode separates one-shot owners, rowstream capture owners whose scalar
// invocations borrow, and those borrowed invocations themselves. It is not the
// scroll/rewind lifetime of Stage.Retain.
type SourceMode uint8

const (
	SourceOwned SourceMode = iota
	SourceReusable
	SourceBorrowed
)

// resetFlat empties a producer's captured rows for a new population. Readers
// may still hold rows of the last one whose fields borrow its storage.
func (s *Source) resetFlat() {
	if s.lent {
		s.Flat, s.lent = nil, false
	}
	s.Flat, s.FlatCount = s.Flat[:0], 0
}
