package exec

import (
	"context"

	"stuntgres/internal/engine/expr"
)

// TargetScan visits the target rows that an UPDATE or DELETE considers, in
// source order: all of them, or those that a B-tree lookup proposes. The
// caller evaluates row security and the whole predicate on every one.
type TargetScan struct {
	source   *Source
	full     RelationScan // Unused by a lookup, which is no sequential scan.
	probe    *btreeProbe
	position int
}

// OpenTargetScan chooses the rows for the whole statement, before its first row
// wait. A nil predicate asks for all rows. The methods come from the source's
// host, the probe values from evaluation.
func OpenTargetScan(ctx context.Context, source *Source, predicate expr.Expr, evaluation *Context) (TargetScan, error) {
	scan := TargetScan{source: source, full: NewRelationScan(source)}
	host := source.LiveHost()
	if predicate == nil || host == nil || evaluation.routineSourceError != nil {
		return scan, ctx.Err()
	}
	lookup, ok := source.chooseBtreeLookup(predicate, host.AdmittedPlannerMethods(), evaluation.Scope, evaluation.Frame)
	if !ok {
		return scan, ctx.Err()
	}
	probe, err := probeBtreeLookup(ctx, source, lookup, evaluation)
	if err != nil || probe == nil {
		return scan, err
	}
	scan.probe = probe
	var heap SourceReadLease
	if len(probe.ordinals) != 0 {
		heap = source.Heap.ReadLease
	}
	probe.openSearches(heap)
	return scan, nil
}

// Index names the index that proposes the rows; it is empty for a full scan.
func (s *TargetScan) Index() string {
	if s.probe == nil {
		return ""
	}
	return s.probe.name
}

// Next returns the ordinal of the next row to consider.
func (s *TargetScan) Next() (int, bool) {
	if s.probe != nil {
		if s.position == len(s.probe.ordinals) {
			return 0, false
		}
		s.position++
		return s.probe.ordinals[s.position-1], true
	}
	s.full.Reach(s.position)
	if s.position == s.source.Count() {
		return 0, false
	}
	s.position++
	return s.position - 1, true
}

// Fetch counts the read of the row that Next returned.
func (s *TargetScan) Fetch(ordinal int) {
	if s.probe == nil {
		s.full.Fetch(ordinal)
		return
	}
	if s.source.inIndexRoots(ordinal) {
		s.probe.access.Record(0, 0, 1)
	}
	s.source.countIndexedFetch()
}
