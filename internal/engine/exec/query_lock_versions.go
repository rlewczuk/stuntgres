package exec

import "stuntgres/internal/engine/storage"

// ProjectedQueryVersions borrows an accepted rowmark frontier's exact physical
// vector. Materializing consumers may retain this immutable slice, never its
// cursor or closed Source owner. Ordinary identity-only sources return nil.
func ProjectedQueryVersions(source *Source, index int) []storage.RowVersion {
	if source == nil || index == AbsentQueryIndex {
		return nil
	}
	width := len(source.Identity.Occurrences)
	if width > 0 &&
		(index+1)*width <= len(source.Identity.Versions) &&
		(source.Identity.VersionValid == nil || index < len(source.Identity.VersionValid) && source.Identity.VersionValid[index]) {
		return source.Identity.Versions[index*width : (index+1)*width]
	}
	if source.Input != nil {
		return ProjectedQueryVersions(source.Input, source.InputIndex(index))
	}
	if source.Lineage != nil {
		if source.Lineage.Selection != nil {
			index = source.Lineage.Selection[index]
		}
		return ProjectedQueryVersions(source.Lineage.Stage, index)
	}
	return nil
}

// A materialized candidate owns version identity alongside physical provenance.
// Later explicit marks compare against the version this candidate actually
// carries, not an earlier leaf capture, so an already completed local recheck
// is not resurrected as a new replacement. Rank/cache identity remains separate.
func AppendQueryVersions(dst []storage.RowVersion, source *Source, index int, locks *LockContext) []storage.RowVersion {
	if index == AbsentQueryIndex {
		for range queryOccurrenceWidth(source) {
			dst = append(dst, storage.RowVersion{})
		}
		return dst
	}
	if width := len(source.Identity.Occurrences); width > 0 &&
		(index+1)*width <= len(source.Identity.Versions) &&
		(source.Identity.VersionValid == nil || index < len(source.Identity.VersionValid) && source.Identity.VersionValid[index]) {
		return append(dst, source.Identity.Versions[index*width:(index+1)*width]...)
	}
	if source.Input != nil {
		return AppendQueryVersions(dst, source.Input, source.InputIndex(index), locks)
	}
	if source.Lineage != nil {
		if source.Lineage.Selection != nil {
			index = source.Lineage.Selection[index]
		}
		return AppendQueryVersions(dst, source.Lineage.Stage, index, locks)
	}
	if source.Kind == SourceSingleton {
		return dst
	}
	if source.Kind == SourceMaterialized {
		width := len(source.Identity.Occurrences)
		for j, occurrence := range source.Identity.Occurrences {
			leaf := locks.Leaves[occurrence].Source
			visible := source.Identity.Provenance[index*width+j]
			if visible == AbsentQueryIndex {
				dst = append(dst, storage.RowVersion{})
				continue
			}
			if leaf.Anonymous != nil {
				dst = append(dst, storage.RowVersion{Values: leaf.Row(visible)})
			} else {
				dst = append(dst, leaf.VersionAt(leaf.RawIndex(visible)))
			}
		}
		return dst
	}
	if source.Anonymous != nil {
		return append(dst, storage.RowVersion{Values: source.Row(index)})
	}
	return append(dst, source.VersionAt(source.RawIndex(index)))
}

type QueryPair struct{ Left, Right int }

// Restore every participating view/cache identity for this frozen join
// candidate, including unmarked grouped siblings with no physical provenance.
func SetQueryLineage(source *Source, index int) {
	if source.Input != nil {
		SetQueryLineage(source.Input, source.InputIndex(index))
		return
	}
	if lineage := source.Lineage; lineage != nil {
		lineage.CurrentIndex = index
		lineage.recheckRow = nil
		if index == AbsentQueryIndex {
			lineage.CurrentOrder = nil
			SetQueryLineage(lineage.Stage, index)
			return
		}
		if lineage.CacheWidth != 0 {
			occurrence := index
			if lineage.cacheOccurrences != nil {
				occurrence = lineage.cacheOccurrences[index]
			}
			lineage.CurrentOrder = lineage.orderValues[occurrence*lineage.CacheWidth : (occurrence+1)*lineage.CacheWidth]
		}
		if lineage.Selection != nil {
			index = lineage.Selection[index]
		}
		SetQueryLineage(lineage.Stage, index)
		return
	}
	if len(source.Join.invocationLineage) != 0 {
		setQueryInvocationLineage(source, index)
		return
	}
	if source.Join.Pairs != nil {
		if index == AbsentQueryIndex {
			SetQueryLineage(source.Join.Left, index)
			SetQueryLineage(source.Join.Right, index)
			return
		}
		pair := source.Join.Pairs[index]
		SetQueryLineage(source.Join.Left, pair.Left)
		SetQueryLineage(source.Join.Right, pair.Right)
	}
}
