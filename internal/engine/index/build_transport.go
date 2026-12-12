package index

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
)

type RowIdentity struct {
	Row     ids.RowID
	Version ids.VersionID
}

// A validated overlay has a compact physical layout. Baseline installation
// filters its already-produced entries and restores genuine heap positions;
// owner-invisible predecessors have no invented keys.
func (b *AlterIndexBuild) BaselineRoot(
	evaluation *exec.Context,
	index *catalog.Relation,
	baseline *storage.Relation,
	positions map[RowIdentity]int,
) (*storage.IndexRoot, error) {
	ctx := evaluation.Context
	if b == nil || b.Index == nil || !SameIndexKeySemantics(b.Index, index) || b.Store == nil || baseline == nil {
		return nil, ids.ErrCatalogReplaced
	}
	if b.Store == baseline {
		return b.Root, ctx.Err()
	}
	if b.Root.Brin != nil {
		return b.brinBaselineRoot(evaluation, index, baseline, positions)
	}
	if b.Root.Hash != nil {
		old := b.Root.Hash
		next := &storage.HashRoot{
			Buckets:    make(map[uint64][]storage.HashEntry),
			Binding:    old.Binding,
			Storage:    baseline.IndexIdentity(),
			Generation: baseline.Generation,
			Prefix:     len(baseline.Versions),
			Ends:       baseline.Ends,
		}
		for h, bucket := range old.Buckets {
			for _, entry := range bucket {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				position, ok := positions[RowIdentity{Row: entry.Row, Version: entry.Version}]
				if !ok {
					continue
				}
				entry.Position = position
				next.Buckets[h] = append(next.Buckets[h], entry)
			}
		}
		if err := next.CaptureRowEntries(ctx, index.SQLIndex); err != nil {
			return nil, err
		}
		return &storage.IndexRoot{Construction: b.Root.Construction, Hash: next}, nil
	}
	entries := make([]storage.IndexEntry, 0, len(b.Root.Entries))
	for _, entry := range b.Root.Entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		position, ok := positions[RowIdentity{Row: entry.Row, Version: entry.Version}]
		if !ok {
			continue
		}
		entry.Position = position
		entries = append(entries, entry)
	}
	if index.SQLIndex.Method == catalog.GinMethod {
		payload, err := storage.TransportGin(ctx, b.Root.Gin, func(p storage.GinPosting) (storage.GinPosting, bool, error) {
			position, ok := positions[RowIdentity{Row: p.Row, Version: p.Version}]
			if ok &&
				(position < 0 || position >= len(baseline.Versions) || baseline.Versions[position].Row != p.Row || baseline.Versions[position].Version != p.Version) {
				return p, false, ids.ErrCatalogReplaced
			}
			p.Position = position
			return p, ok, nil
		})
		if err != nil {
			return nil, err
		}
		root := logicalIndexRoot(index.SQLIndex, entries, b.Root.Construction)
		root.Gin = payload
		return root, ctx.Err()
	}
	if index.SQLIndex.Method == catalog.BloomMethod {
		parent, ok := evaluation.Catalog.Relation(index.SQLIndex.Parent)
		if !ok {
			return nil, ids.ErrCatalogReplaced
		}
		root, err := bloomRoot(ctx, bloomRootInput{
			View:       evaluation.Catalog,
			Parent:     parent,
			Index:      index,
			Entries:    entries,
			Store:      baseline,
			Generation: baseline.Generation,
			Prefix:     len(baseline.Versions),
			Ends:       baseline.Ends,
			Old:        b.Root,
		})
		if err != nil {
			return nil, err
		}
		root.Construction = b.Root.Construction
		return root, nil
	}
	if index.SQLIndex.Method == catalog.GistMethod && indexHasLtreeArrayGiST(evaluation.Catalog, index.SQLIndex) {
		parent, ok := evaluation.Catalog.Relation(index.SQLIndex.Parent)
		if !ok {
			return nil, ids.ErrCatalogReplaced
		}
		root, err := ltreeArrayGiSTRoot(ctx, ltreeArrayGiSTRootInput{
			View:       evaluation.Catalog,
			Parent:     parent,
			Definition: index.SQLIndex,
			Entries:    entries,
			Store:      baseline,
			Generation: baseline.Generation,
			Prefix:     len(baseline.Versions),
			Ends:       baseline.Ends,
			Old:        b.Root,
		})
		if err != nil {
			return nil, err
		}
		root.Construction = b.Root.Construction
		return root, nil
	}
	return logicalIndexRoot(index.SQLIndex, entries, b.Root.Construction), nil
}

func RetainIndexBuild(changes *session.Journal, index *catalog.Relation, baseline *storage.Relation, root *storage.IndexRoot) {
	if JournalIndexesOrZero(changes).UniqueRoots == nil {
		JournalIndexes(changes).UniqueRoots = make(map[ids.ObjectAddress]*storage.IndexRoot)
	}
	if JournalIndexesOrZero(changes).Candidates == nil {
		JournalIndexes(changes).Candidates = make(map[ids.ObjectAddress]RootCandidate)
	}
	JournalIndexes(changes).UniqueRoots[index.Address()] = root
	candidate := RootCandidate{
		Index:      index,
		Root:       root,
		Storage:    baseline.IndexIdentity(),
		Generation: baseline.Generation,
		Ends:       baseline.Ends,
		Length:     len(baseline.Versions),
	}
	candidate.OwnBrinIncarnation()
	JournalIndexes(changes).Candidates[index.Address()] = candidate
}

// Only pending executable index data needs row-coupled outputs. Plain rows keep
// their existing headers/maps and all outputs are frozen before staging.
func AttachIndexBuildOutputs(ctx context.Context, rows []storage.RowVersion, builds map[string]*AlterIndexBuild) ([]storage.RowVersion, bool, error) {
	if len(rows) == 0 {
		return rows, false, nil
	}
	var source *storage.Relation
	for _, build := range builds {
		if len(build.Outputs) != 0 {
			source = build.Store
			break
		}
	}
	if source == nil {
		return rows, false, nil
	}
	positions := make(map[RowIdentity]int, len(source.Versions))
	for i, row := range source.Versions {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		positions[RowIdentity{Row: row.Row, Version: row.Version}] = i
	}
	copied := false
	for i, row := range rows {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		position, ok := positions[RowIdentity{Row: row.Row, Version: row.Version}]
		if !ok {
			continue
		}
		var outputs map[ids.ObjectAddress]storage.IndexOutput
		for _, build := range builds {
			if len(build.Outputs) == 0 {
				continue
			}
			if build.Store != source || len(build.Outputs) != len(source.Versions) {
				return nil, false, fmt.Errorf("stuntgres: index build output layout changed")
			}
			output := build.Outputs[position]
			if output.Index == nil {
				continue
			}
			if !OutputMatches(output, build.Index) {
				return nil, false, ids.ErrCatalogReplaced
			}
			if outputs == nil {
				outputs = maps.Clone(row.IndexOutputs)
				if outputs == nil {
					outputs = make(map[ids.ObjectAddress]storage.IndexOutput)
				}
			}
			outputs[build.Index.Address()] = output
		}
		if outputs != nil {
			if !copied {
				rows = slices.Clone(rows)
				copied = true
			}
			rows[i].IndexOutputs = outputs
		}
	}
	return rows, copied, nil
}

func BuildPositions(ctx context.Context, store *storage.Relation) (map[RowIdentity]int, error) {
	positions := make(map[RowIdentity]int, len(store.Versions))
	for i, row := range store.Versions {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		positions[RowIdentity{Row: row.Row, Version: row.Version}] = i
	}
	return positions, nil
}

func BuildVisibleStore(
	ctx context.Context,
	store *storage.Relation,
	writes []storage.RowVersion,
	deletes *visibility.PrivateDeletes,
) (*storage.Relation, error) {
	additional := store.RepairedVersions()
	if len(writes) == 0 && deletes.Len() == 0 && len(additional) == 0 {
		return store, nil
	}
	type replacement struct {
		stamp uint64
		exact bool
	}
	replaced := make(map[ids.VersionID]replacement, len(writes))
	markPredecessor := func(version ids.VersionID, stamp uint64) {
		prior, exists := replaced[version]
		if !prior.exact && (!exists || prior.stamp < stamp) {
			replaced[version] = replacement{stamp: stamp}
		}
	}
	for _, row := range writes {
		replaced[row.Version] = replacement{exact: true}
		if row.Base != 0 {
			markPredecessor(row.Base, row.BaseHeaderStamp())
		}
		for prior := row.PrivateHistory; prior != nil; prior = prior.Next {
			markPredecessor(prior.Version.Version, prior.Version.RepairStamp)
		}
	}
	var live []storage.RowVersion
	var seen map[ids.VersionID]bool
	if len(additional) != 0 {
		seen = make(map[ids.VersionID]bool, len(store.Versions)+len(additional))
	}
	for _, row := range store.Versions {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if seen != nil {
			seen[row.Version] = true
		}
		row = store.Headers.Apply(row)
		prior, replaced := replaced[row.Version]
		shadowed := replaced && (prior.exact || !row.ForcedFrozen || prior.stamp == row.RepairStamp)
		if !shadowed && visibility.LiveVersion(row, ids.CommitSeq(^uint64(0)), store.Ends, deletes) {
			live = append(live, row)
		}
	}
	for _, row := range additional {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if seen[row.Version] {
			continue
		}
		seen[row.Version] = true
		row = store.Headers.Apply(row)
		prior, replaced := replaced[row.Version]
		shadowed := replaced && (prior.exact || !row.ForcedFrozen || prior.stamp == row.RepairStamp)
		if !shadowed && visibility.LiveVersion(row, ids.CommitSeq(^uint64(0)), store.Ends, deletes) {
			live = append(live, row)
		}
	}
	for _, row := range writes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		row = store.Headers.Apply(row)
		if visibility.LiveVersion(row, ids.CommitSeq(^uint64(0)), store.Ends, deletes) {
			live = append(live, row)
		}
	}
	return &storage.Relation{Versions: live}, nil
}
