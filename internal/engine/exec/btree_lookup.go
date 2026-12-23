package exec

import (
	"context"
	"slices"
	"sort"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/engine/statistics"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

// BtreeLookupCapture is the B-tree indexes of a heap source whose roots cover
// all its committed rows. The statement's own rows are in none of them.
type BtreeLookupCapture struct {
	Relation   *catalog.Relation
	Statistics *storage.RelationStatistics
	Indexes    []CapturedBtreeLookupIndex
}

type CapturedBtreeLookupIndex struct {
	Relation  *catalog.Relation
	Root      *storage.IndexRoot
	ReadLease SourceReadLease
}

// Table gives plan the facts of the capture.
func (c *BtreeLookupCapture) Table(view catalog.Read, planner SourcePlanner, methods settings.PlannerMethods) plan.BtreeLookupTable {
	table := plan.BtreeLookupTable{
		Catalog: view, Relation: c.Relation, Statistics: c.Statistics,
		Rows: planner.Rows, Fraction: planner.ScanFraction, Costs: planner.Costs, Methods: methods,
	}
	for _, index := range c.Indexes {
		table.Indexes = append(table.Indexes, index.Relation)
	}
	return table
}

// chooseBtreeLookup decides without evaluating anything. A method that
// AdmitScan chose for the source comes first.
func chooseBtreeLookup(source *Source, filter *plan.FilterNode, methods settings.PlannerMethods, scope, frame uint32) (plan.BtreeLookup, bool) {
	node, ok := filter.Child.(*plan.SourceNode)
	if !ok || node.Sample != nil || source == nil || source.Ref != node.Ref || source.Identity.Occurrence != node.Occurrence {
		return plan.BtreeLookup{}, false
	}
	return source.chooseBtreeLookup(filter.Predicate, methods, scope, frame)
}

// chooseBtreeLookup holds the conditions on the source that a query and the
// target of a mutation share.
func (s *Source) chooseBtreeLookup(predicate expr.Expr, methods settings.PlannerMethods, scope, frame uint32) (plan.BtreeLookup, bool) {
	if len(s.Heap.BtreeLookup.Indexes) == 0 || methods.NoIndexScan ||
		s.Kind != sourceHeap || s.Input != nil || s.View == nil ||
		s.RowSecurity.Program != nil || s.RowSecurity.Denied || s.Inheritance.Segments != nil ||
		s.Planner.ScanDecision.Method != plan.FullScan {
		return plan.BtreeLookup{}, false
	}
	table := s.Heap.BtreeLookup.Table(s.View.Catalog(), s.Planner, methods)
	return table.Choose(predicate, s.Ref, scope, frame)
}

// queryUsesBtreeLookup reports whether the single source of root is read
// through a B-tree lookup, which only the serial producer can do.
func queryUsesBtreeLookup(root plan.Node, source *Source, methods settings.PlannerMethods) bool {
	if source == nil || source.Sources != nil || len(source.Heap.BtreeLookup.Indexes) == 0 {
		return false
	}
	frame := uint32(1)
	for {
		switch node := root.(type) {
		case *plan.ProjectNode:
			if node.Frame != 0 {
				frame = node.Frame
			}
			root = node.Child
		case *plan.SortNode:
			root = node.Child
		case *plan.EvaluationNode:
			root = node.Child
		case *plan.LimitNode:
			root = node.Child
		case *plan.DistinctNode:
			root = node.Child
		case *plan.AggregateNode:
			root = node.Child
		case *plan.FilterNode:
			if _, ok := node.Child.(*plan.SourceNode); ok {
				_, chosen := chooseBtreeLookup(source, node, methods, 1, frame)
				return chosen
			}
			root = node.Child
		default:
			return false
		}
	}
}

// btreeLookupPlan chooses the lookup of an opened filter over its own source.
func btreeLookupPlan(state *State, filter *plan.FilterNode, child *Stage, evaluation *Context) (plan.BtreeLookup, bool) {
	if !child.physicalScan || child.Source == nil || len(child.Source.Heap.BtreeLookup.Indexes) == 0 || child.Source.Lineage != nil ||
		child.scanRange || child.Selection != nil || child.Produce != nil || evaluation.routineSourceError != nil {
		return plan.BtreeLookup{}, false
	}
	state.CapturePlannerAdmission()
	return chooseBtreeLookup(child.Source, filter, state.Methods, evaluation.Scope, evaluation.Frame)
}

// btreeProbe is the result of one B-tree lookup in a source.
type btreeProbe struct {
	name     string
	ordinals []int // Ascending ordinals of the source, its own rows included.
	access   statistics.IndexAccess
	ref      ids.ObjectRef
	lease    SourceReadLease // Nil if the index was not searched.
}

// btreeLookupCandidates searches the index for a filter.
func btreeLookupCandidates(ctx context.Context, source *Source, lookup plan.BtreeLookup, evaluation *Context) (*candidateSelection, error) {
	probe, err := probeBtreeLookup(ctx, source, lookup, evaluation)
	if probe == nil {
		return nil, err
	}
	if probe.lease != nil {
		probe.lease.Open()
	}
	return &candidateSelection{BtreeRangeName: probe.name, Simple: true, Occurrences: probe.ordinals, Index: probe.ref, Access: probe.access}, err
}

// probeBtreeLookup evaluates the probes and searches the index. A nil result
// asks for a full scan, which then raises any error of a probe. The caller
// opens the read lease. Admission of the statement has already checked EXECUTE
// on the operators' functions.
func probeBtreeLookup(ctx context.Context, source *Source, lookup plan.BtreeLookup, evaluation *Context) (*btreeProbe, error) {
	at := slices.IndexFunc(source.Heap.BtreeLookup.Indexes, func(index CapturedBtreeLookupIndex) bool { return index.Relation == lookup.Index })
	if at < 0 {
		return nil, ctx.Err()
	}
	index := &source.Heap.BtreeLookup.Indexes[at]
	selected := &btreeProbe{
		name: lookup.Index.Name(), ordinals: []int{},
		ref: source.Ref.Domain().Ref(source.Ref.Epoch, lookup.Index.Address()),
	}
	probe := btreeLookupProbe{keys: lookup.Index.SQLIndex.Keys}
	searchable, absent := true, false
	for i, condition := range lookup.Conditions {
		value, err := condition.Probe.Eval(evaluation)
		if err != nil {
			return nil, ctx.Err()
		}
		if value.IsNull() {
			searchable = false // PostgreSQL does not start such a search either.
			continue
		}
		value, fits, err := btreeLookupValue(condition.Key.Type, value)
		if err != nil {
			return nil, ctx.Err()
		}
		absent = absent || !fits
		ordering, err := routine.BindIndexOrdering(source.View.Catalog(), condition.Key, probe.keys[i].Class)
		if err != nil {
			return nil, ctx.Err()
		}
		probe.values, probe.orderings = append(probe.values, value), append(probe.orderings, ordering)
	}
	entries := 0
	if searchable && !absent {
		ordinals, count, err := probe.occurrences(ctx, source, index.Root)
		if err != nil || ordinals == nil {
			return nil, ctx.Err()
		}
		selected.ordinals, entries = ordinals, count
	}
	if searchable {
		if host := source.LiveHost(); host != nil {
			selected.access = host.CaptureIndexAccess(selected.ref)
		}
		selected.lease = index.ReadLease
		selected.access.Record(1, int64(entries), 0)
	}
	return selected, ctx.Err()
}

// btreeLookupValue gives value the type of the key. An integer outside the
// range of the key fits no entry.
func btreeLookupValue(key *sqltype.Descriptor, value sqltype.Value) (converted sqltype.Value, fits bool, err error) {
	switch {
	case value.Type() == key:
		return value, true, nil
	case plan.BtreeLookupInteger(key):
		n, err := value.Integer()
		if err != nil {
			return sqltype.Value{}, false, err
		}
		converted, err = sqltype.Integer(key, n)
		return converted, err == nil, nil
	}
	text, err := value.Text()
	if err != nil {
		return sqltype.Value{}, false, err
	}
	return sqltype.String(key, text), true, nil
}

// btreeLookupProbe is the wanted values of the first keys, none of them NULL.
type btreeLookupProbe struct {
	keys      []catalog.IndexKey
	values    []sqltype.Value
	orderings []sqltype.IndexComparison
}

// compare orders entry against the probe; false means an unusable entry.
func (p *btreeLookupProbe) compare(ctx context.Context, entry *storage.IndexEntry) (int, bool, error) {
	if len(entry.Keys) != len(p.keys) {
		return 0, false, nil
	}
	for i, want := range p.values {
		key := entry.Keys[i]
		if key.Type() != want.Type() {
			return 0, false, nil
		}
		if key.IsNull() {
			if p.keys[i].NullsFirst {
				return -1, true, nil
			}
			return 1, true, nil
		}
		c, err := p.orderings[i].Compare(ctx, key, want, sqltype.InputEnvironment{})
		if err != nil {
			return 0, false, err
		}
		if c != 0 {
			if p.keys[i].Desc {
				c = -c
			}
			return c, true, nil
		}
	}
	return 0, true, nil
}

// search returns the first entry from lo that is not before the probe, or not
// equal to it when after is set.
func (p *btreeLookupProbe) search(ctx context.Context, entries []storage.IndexEntry, lo int, after bool) (int, bool, error) {
	hi := len(entries)
	for lo < hi {
		if err := ctx.Err(); err != nil {
			return 0, false, err
		}
		mid := lo + (hi-lo)/2
		c, ok, err := p.compare(ctx, &entries[mid])
		if err != nil || !ok {
			return 0, false, err
		}
		if c < 0 || after && c == 0 {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo, true, nil
}

// occurrences returns the visible ordinals of the equal entries and all of the
// statement's own rows, in source order, and the number of equal entries. Nil
// ordinals mean that the root does not describe the source.
func (p *btreeLookupProbe) occurrences(ctx context.Context, source *Source, root *storage.IndexRoot) ([]int, int, error) {
	lo, ok, err := p.search(ctx, root.Entries, 0, false)
	if err != nil || !ok {
		return nil, 0, err
	}
	hi, ok, err := p.search(ctx, root.Entries, lo, true)
	if err != nil || !ok {
		return nil, 0, err
	}
	own := source.ownOrdinals()
	ordinals := make([]int, 0, hi-lo+len(own))
	for i := lo; i < hi; i++ {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		entry := &root.Entries[i]
		if entry.Position < 0 || entry.Position >= len(source.Heap.Committed) {
			return nil, 0, nil
		}
		if row := &source.Heap.Committed[entry.Position]; row.Row != entry.Row || row.Version != entry.Version {
			return nil, 0, nil
		}
		if ordinal, visible := source.committedOrdinal(entry.Position, own); visible {
			ordinals = append(ordinals, ordinal)
		}
	}
	ordinals = append(ordinals, own...)
	slices.Sort(ordinals)
	return ordinals, hi - lo, nil
}

// inIndexRoots reports whether published index roots may hold the row. The
// statement's own rows are in none of them, so they are no index fetches.
func (s *Source) inIndexRoots(ordinal int) bool {
	return s.RawIndex(ordinal) < len(s.Heap.Committed)
}

// ownOrdinals returns the ordinals of the statement's own rows, ascending.
func (s *Source) ownOrdinals() []int {
	if s.Heap.Visible != nil || len(s.Heap.Own) == 0 {
		return s.Heap.OwnOrdinals
	}
	ordinals := make([]int, len(s.Heap.Own))
	for i := range ordinals {
		ordinals[i] = len(s.Heap.Committed) + i
	}
	return ordinals
}

// committedOrdinal finds the ordinal of a committed row version. An own row
// takes the place of the version it replaces, so Visible ascends only without
// the own ordinals.
func (s *Source) committedOrdinal(raw int, own []int) (int, bool) {
	visible := s.Heap.Visible
	if visible == nil {
		return raw, true
	}
	at := func(k int) int { // The ordinal of the k-th committed row.
		return k + sort.Search(len(own), func(j int) bool { return own[j]-j > k })
	}
	n := len(visible) - len(own)
	k := sort.Search(n, func(k int) bool { return visible[at(k)] >= raw })
	if k == n || visible[at(k)] != raw {
		return 0, false
	}
	return at(k), true
}
