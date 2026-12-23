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
	// sourceHeap is the zero value: the rows of Heap (Committed, Own and
	// Repaired, selected through Visible).
	sourceHeap         SourceKind = iota
	SourceInheritance             // The rows of the Inheritance.Segments, in order.
	SourceSingleton               // One row without columns.
	SourceAnonymous               // The rows of Anonymous.
	SourceMaterialized            // Flat.Count rows in Flat.Values, or in Anonymous when it is non-nil.
	SourceLayout                  // The rows of Input, mapped through Layout into Scratch.
	SourceWindow                  // The rows of Input extended by Window.Values.
)

// A leaf retains immutable relation-local prefixes; the first leaf also owns
// the occurrence bundle. Joined stages instead own flat admitted frames.
// A nil visible mapping preserves the allocation-free all-occurrences path.
type Source struct {
	Kind                  SourceKind
	View                  *visibility.View
	Ref                   ids.ObjectRef
	Anonymous             [][]sqltype.Value
	Sequence              bool // Anonymous is the single row of a sequence.
	PGSequences           *PGSequencesSource
	Foreign               *ForeignQuerySource
	BtreeGiSTIndexes      []CapturedBtreeGiSTIndex
	btreeGiSTFilter       *plan.FilterNode // Exact filter chosen at top-level scan admission.
	IntarrayGiSTIndexes   []CapturedIntarrayGiSTIndex
	TrigramIndexes        []CapturedTrigramIndex
	trigramScan           *trigramScan
	LtreeArrayGiSTIndexes []CapturedLtreeArrayGiSTIndex
	ltreeArrayGiSTScan    *ltreeArrayGiSTScan
	CatalogRoots          CatalogRootSet // Declared system catalog index roots for Anonymous.
	Host                  Host
	Authority             *Authority
	Sources               []*Source
	Input                 *Source
	Layout                []int
	Scratch               []sqltype.Value
	Locks                 *LockContext
	Lineage               *QueryLockLineage
	Barrier               bool                // A security_barrier view projects before outer qualification.
	deferred              *deferredProjection // Follows NestedStage.
	lent                  bool                // Unevaluated fields of readers borrow rows of Flat.
	Heap                  HeapRows
	Inheritance           InheritanceRows
	Flat                  FlatRows
	Window                WindowRows
	Nested                NestedQuery
	Identity              SourceIdentity
	Planner               SourcePlanner
	stats                 sourceStatistics
	RowSecurity           SourceRowSecurity
	Join                  SourceJoin
	Presence              SourcePresence
	Manifest              SourceManifest
}

// HeapRows holds the rows of a heap source (the zero Kind): the captured
// prefix of one relation occurrence (Committed, Own and Repaired row versions
// and their headers), the Visible selection over it, the read lease opened
// when its rows are read and the index captures a scan of it may use.
type HeapRows struct {
	ReadLease SourceReadLease
	Committed []storage.RowVersion
	Own       []storage.RowVersion
	// Headers and repaired candidates are immutable statement captures.
	Headers          *storage.HeapHeaderRoot
	Repaired         []storage.RowVersion
	PartialMask      *storage.IndexRoot
	NeedsBirthFilter bool // Current TRUNCATE vector at a retained older frontier.
	Visible          []int
	HashIndexes      []CapturedHashIndex
	BloomIndexes     []CapturedBloomIndex
	BtreeXIDIndexes  []CapturedBtreeXIDIndex
	BtreeLookup      BtreeLookupCapture
	// OwnOrdinals are the ordinals in Visible of the rows of Own, ascending.
	OwnOrdinals []int
}

// InheritanceRows holds the rows of a SourceInheritance source: the physical
// prefix of each member relation in order, the end ordinal of each segment and
// the pruner that skips members.
type InheritanceRows struct {
	// Both inheritance and partition trees use named-layout physical prefixes.
	Segments []InheritanceQuerySegment
	Ends     []int
	Pruner   QueryBranchPruner
}

// FlatRows holds the rows of a SourceMaterialized source: Count rows of Width
// values each in Values (unless the source keeps them in Anonymous), and the
// projection pending in the reserved tail of Values.
type FlatRows struct {
	Values []sqltype.Value
	Width  int
	Count  int
	// Pending projection values occupy the reserved Flat tail, never its
	// published length. The child has already returned this occurrence.
	projectionPending bool
	projectionOrdinal int
	projectionFields  int
}

// WindowRows holds what a SourceWindow source adds to the rows of Input: Count
// rows, width window values per row in Values and the Input row of each row in
// Indices.
type WindowRows struct {
	Count   int
	width   int
	Values  []sqltype.Value
	Indices []int
}

// NestedQuery is the nested view query a SourceMaterialized bridge source
// runs: its plan root, its input sources, the stage that produces its rows and
// the row mark inherited across the view boundary.
type NestedQuery struct {
	Root      plan.Node
	Inputs    *Source
	Stage     *Stage
	Inherited plan.RowMark // Execution-only mark crossing this view boundary.
}

// SourceIdentity is the row identity a source presents to locking, cursors and
// system columns: the occurrence of a leaf, the occurrence bundle, provenance
// and versions of materialized rows, the physical refs of a mixed hierarchy
// and the raw xmax capture.
type SourceIdentity struct {
	PhysicalRefs []ids.ObjectRef          // Materialized mixed-hierarchy row identities.
	RawXmax      map[ids.VersionID]uint32 // Immutable demand-only presentation capture.
	// Locking and lazy virtual reads retain physical SQL occurrence identity.
	Occurrence   int
	Occurrences  []int
	Provenance   []int
	Versions     []storage.RowVersion
	VersionValid []bool // Nil: complete sequential cache; nonnil: sparse frontier.
}

// SourcePlanner holds the planner inputs of a scan: the cost settings, the
// estimated rows and columns, the cursor fraction and the scan decision that
// AdmitScan takes.
type SourcePlanner struct {
	Costs        settings.PlannerCosts
	Rows         float64 // Detached maintenance estimate, or the logical default.
	Columns      int
	ScanFraction float64 // Declaration-captured cursor fraction; ordinary sources use 1.
	ScanDecision plan.ScanDecision
}

// sourceStatistics holds the database statistics a source accumulates while
// its rows are read and reports when it closes.
type sourceStatistics struct {
	database    statistics.DatabaseFact
	initialized bool
	counts      bool
	timing      bool
	worker      bool
}

// SourceRowSecurity is the row security of one occurrence: the borrowed USING
// program, or the denial of every row.
type SourceRowSecurity struct {
	Denied  bool
	Program *RLSProgram // Borrowed statement-owned per-occurrence USING program.
}

// SourceJoin holds the inputs of a joined source: the left and right sources,
// the pair of input rows behind each row and the invocation lineage of each
// pair.
type SourceJoin struct {
	Left              *Source
	Right             *Source
	Pairs             []QueryPair
	invocationLineage []queryInvocationLineage
}

// SourcePresence holds the presence flags of the null-extended namespaces in
// the rows of a source: the slot of each demanded namespace, the number of
// flags per row, constant flags and the flat flags of emitted rows.
type SourcePresence struct {
	// Presence uses packed flags only for demanded null-extended namespaces.
	// Slot lookup is immutable per source; emitted join rows own flat flags.
	Slots    []int
	Count    int
	Constant []bool
	flat     []bool
}

// SourceManifest holds the original stored manifest a source borrows: the
// older manifest ref of a frozen view occurrence, and the recipe and checks of
// a stored source execution root.
type SourceManifest struct {
	// A frozen-view occurrence may carry an older immutable manifest ref.
	// Set only after contextual owner/provider proof at source capture.
	Ref ids.ObjectRef
	// Borrowed only by an opaque stored-source execution root after original
	// view lifetime/provider validation. This immutable definition supplies its
	// original manifest, never current rights or relation-owner substitution.
	Recipe *catalog.Relation
	// Checks borrows a stored view or validated frozen SQL action's
	// original manifest; a nil consumer does not turn an action into fresh SQL.
	Checks []catalog.ExpressionDependency
}

func (s *Source) Count() int {
	switch s.Kind {
	case SourceWindow:
		return s.Window.Count
	case SourceMaterialized:
		return s.Flat.Count
	case SourceLayout:
		return s.Input.Count()
	case SourceAnonymous:
		return len(s.Anonymous)
	case SourceSingleton:
		return 1
	case SourceInheritance:
		if len(s.Inheritance.Ends) == 0 {
			return 0
		}
		return s.Inheritance.Ends[len(s.Inheritance.Ends)-1]
	}
	if s.Heap.Visible != nil {
		return len(s.Heap.Visible)
	}
	return len(s.Heap.Committed) + len(s.Heap.Own) + len(s.Heap.Repaired)
}

func (s *Source) Row(i int) []sqltype.Value {
	if i == AbsentQueryIndex {
		return nil
	}
	switch s.Kind {
	case SourceWindow:
		row := s.Input.Row(s.InputIndex(i))
		copy(s.Scratch, row)
		copy(s.Scratch[len(s.Scratch)-s.Window.width:], s.Window.Values[i*s.Window.width:(i+1)*s.Window.width])
		return s.Scratch
	case SourceMaterialized:
		if s.Anonymous != nil {
			return s.Anonymous[i]
		}
		return s.Flat.Values[i*s.Flat.Width : (i+1)*s.Flat.Width]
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
	if s.Heap.Visible != nil {
		return s.Heap.Visible[i]
	}
	return i
}

// computedVersion returns the identity system columns show for a row the source
// computed instead of capturing it from a heap: the ctid names the row's index
// and xmin follows the kind of relation. A foreign row has version 0, because
// only its remote server knows its ctid. It reports false for a heap row.
func (s *Source) computedVersion(index int) (storage.RowVersion, bool) {
	if s.Inheritance.Segments != nil {
		segment, child := s.inheritanceSegment(index)
		return segment.Prefix.computedVersion(child)
	}
	if s.Anonymous == nil {
		return storage.RowVersion{}, false
	}
	if s.Foreign != nil { // No transaction of this server inserted it.
		return storage.RowVersion{}, true
	}
	row := storage.RowVersion{Version: ids.VersionID(index + 1), InsertFullXID: 1} // Bootstrap.
	if s.Sequence {
		row.InsertFullXID = 2 // Frozen.
	}
	return row, true
}

// VersionAt returns the version stored at the raw index i. Outside the stored
// versions, as everywhere in a source of computed rows, and for
// AbsentQueryIndex it returns the zero RowVersion.
func (s *Source) VersionAt(i int) storage.RowVersion {
	if i < 0 {
		return storage.RowVersion{}
	}
	if s.Inheritance.Segments != nil {
		if ends := s.Inheritance.Ends; len(ends) == 0 || i >= ends[len(ends)-1] {
			return storage.RowVersion{}
		}
		segment, index := s.inheritanceSegment(i)
		return segment.Prefix.VersionAt(segment.Prefix.RawIndex(index))
	}
	var row storage.RowVersion
	switch {
	case i >= len(s.Heap.Committed)+len(s.Heap.Own)+len(s.Heap.Repaired):
		return row
	case i < len(s.Heap.Committed):
		row = s.Heap.Committed[i]
	case i < len(s.Heap.Committed)+len(s.Heap.Own):
		row = s.Heap.Own[i-len(s.Heap.Committed)]
	default:
		row = s.Heap.Repaired[i-len(s.Heap.Committed)-len(s.Heap.Own)]
	}
	return s.Heap.Headers.Apply(row)
}

func (s *Source) Close() {
	s.discardProjection()
	s.finishReadLeases()
	s.Heap.ReadLease = nil
	s.reportDatabaseStatistics()
	s.RowSecurity.Program = nil // The statement, not this borrowed occurrence, owns the program.
	s.PGSequences = nil
	sources := s.Sources
	s.Sources = nil
	s.Heap.HashIndexes = nil
	s.Heap.BloomIndexes = nil
	s.Heap.BtreeXIDIndexes = nil
	s.Heap.BtreeLookup = BtreeLookupCapture{}
	s.BtreeGiSTIndexes = nil
	s.btreeGiSTFilter = nil
	s.IntarrayGiSTIndexes = nil
	s.TrigramIndexes = nil
	s.trigramScan = nil
	s.LtreeArrayGiSTIndexes = nil
	s.ltreeArrayGiSTScan = nil
	s.CatalogRoots = nil
	s.Inheritance.Pruner = nil
	if s.Nested.Stage != nil {
		s.Nested.Stage.Close()
		s.Nested.Stage = nil
	}
	s.Nested.Root = nil
	if s.Nested.Inputs != nil {
		s.Nested.Inputs.Close()
		s.Nested.Inputs = nil
	}
	for _, child := range sources {
		if child != nil && child != s {
			child.Close()
		}
	}
	for _, segment := range s.Inheritance.Segments {
		segment.Prefix.Close()
	}
	s.Inheritance.Segments, s.Inheritance.Ends = nil, nil
	s.Identity.PhysicalRefs = nil
	s.Flat.Values = nil
	s.Window.Values, s.Window.Indices = nil, nil
	s.Presence.Slots, s.Presence.Constant, s.Presence.flat = nil, nil, nil
	s.Presence.Count = 0
	s.Window.Count, s.Window.width = 0, 0
	s.Identity.Occurrences = nil
	s.Identity.Provenance = nil
	s.Identity.Versions = nil
	s.Identity.VersionValid = nil
	s.Join.Left, s.Join.Right, s.Join.Pairs = nil, nil, nil
	s.Join.invocationLineage = nil
	s.Flat.Count = 0
	s.Flat.Width = 0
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
	s.Heap.Committed, s.Heap.Own = nil, nil
	s.Heap.Headers, s.Heap.Repaired = nil, nil
	s.Identity.RawXmax = nil
	s.Authority, s.Host = nil, nil
	s.Heap.PartialMask = nil
	s.Anonymous = nil
	s.Heap.Visible = nil
	s.Manifest.Recipe, s.Manifest.Checks = nil, nil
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
		s.Flat.Values, s.lent = nil, false
	}
	s.Flat.Values, s.Flat.Count = s.Flat.Values[:0], 0
}
