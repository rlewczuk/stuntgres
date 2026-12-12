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
	"stuntgres/internal/sqltype"
)

// evolveIndexRevision records this only for its explicit slot-only path, with
// unchanged referenced Usage. Pointer equality of remapped ASTs is not a proof.
type LayoutLineage struct {
	Source, Target             *catalog.Relation
	SourceParent, TargetParent *catalog.Relation
	Previous                   *LayoutLineage
}

func layoutInputsUnchanged(index, oldParent, parent *catalog.Relation) bool {
	if index == nil || oldParent == nil || parent == nil || oldParent.Address() != parent.Address() {
		return false
	}
	sameAttribute := func(attribute int32) bool {
		oldSlot, newSlot := slices.Index(oldParent.Attributes, attribute), slices.Index(parent.Attributes, attribute)
		return oldSlot >= 0 && newSlot >= 0 && oldParent.Columns[oldSlot].Usage == parent.Columns[newSlot].Usage
	}
	for _, key := range index.SQLIndex.Keys {
		if key.Derived == nil {
			if !sameAttribute(key.Attribute) {
				return false
			}
			continue
		}
		for _, dependency := range key.Derived.Dependencies {
			a := dependency.Address
			if a.ClassID == parent.Address().ClassID && a.ObjectID == parent.Address().ObjectID && a.SubID != 0 && !sameAttribute(a.SubID) {
				return false
			}
		}
	}
	for _, attribute := range index.SQLIndex.Include {
		if !sameAttribute(attribute) {
			return false
		}
	}
	if predicate := index.SQLIndex.Predicate; predicate != nil {
		for _, dependency := range predicate.Dependencies {
			a := dependency.Address
			if a.ClassID == parent.Address().ClassID && a.ObjectID == parent.Address().ObjectID && a.SubID != 0 && !sameAttribute(a.SubID) {
				return false
			}
		}
	}
	return true
}

// Only referenced dense slots affect index extraction authority. Dropping an
// unrelated tail or attaching metadata does not replace an immutable root.
func indexLayoutSlotsUnchanged(index, oldParent, parent *catalog.Relation) bool {
	for oldSlot, attribute := range oldParent.Attributes {
		if indexAttributeAffected(index.SQLIndex, attribute) && slices.Index(parent.Attributes, attribute) != oldSlot {
			return false
		}
	}
	return true
}

// LayoutCapture is one layout lineage of a parent and the index root it
// transports, captured under Engine.mu.
type LayoutCapture struct {
	Lineage LayoutLineage
	Root    *storage.IndexRoot
}

// TransportCapturedIndexLayouts moves the captured roots and private row
// outputs to the target layout. It runs without Engine.mu.
func TransportCapturedIndexLayouts(
	evaluation *exec.Context,
	changes *session.Journal,
	captures []LayoutCapture,
	sourceStore, targetStore *storage.Relation,
	sourceWrites, writes []storage.RowVersion,
) ([]storage.RowVersion, bool, error) {
	if len(captures) == 0 {
		return writes, false, nil
	}
	if sourceStore == nil || targetStore == nil || len(sourceStore.Versions) != len(targetStore.Versions) {
		return nil, false, ids.ErrCatalogReplaced
	}
	for i, row := range sourceStore.Versions {
		if err := evaluation.Context.Err(); err != nil {
			return nil, false, err
		}
		next := targetStore.Versions[i]
		if row.Row != next.Row || row.Version != next.Version {
			return nil, false, ids.ErrCatalogReplaced
		}
	}
	for _, captured := range captures {
		lineage, root := captured.Lineage, captured.Root
		if sourceStore == targetStore && SameIndexKeySemantics(lineage.Source, lineage.Target) {
			continue
		}
		if root.Brin != nil {
			if !layoutInputsUnchanged(lineage.Source, lineage.SourceParent, lineage.TargetParent) || root.Brin.Prefix != len(sourceStore.Versions) {
				return nil, false, ids.ErrCatalogReplaced
			}
			bindings, err := BindBrinIndex(evaluation.Catalog, lineage.TargetParent, lineage.Target.SQLIndex)
			if err != nil {
				return nil, false, err
			}
			next := *root.Brin
			next.Bindings, next.Storage, next.Generation = bindings, targetStore.IndexIdentity(), targetStore.Generation
			next.Prefix, next.Ends = len(targetStore.Versions), targetStore.Ends
			root = &storage.IndexRoot{Construction: transportConstruction(root, lineage.Source, lineage.Target), Brin: &next}
			RetainIndexBuild(changes, lineage.Target, targetStore, root)
			continue
		}
		if root.LtreeArrayGiST != nil {
			for _, entry := range root.Entries {
				if err := evaluation.Context.Err(); err != nil {
					return nil, false, err
				}
				if entry.Position < 0 ||
					entry.Position >= len(sourceStore.Versions) ||
					sourceStore.Versions[entry.Position].Row != entry.Row ||
					sourceStore.Versions[entry.Position].Version != entry.Version {
					return nil, false, ids.ErrCatalogReplaced
				}
			}
			next, err := ltreeArrayGiSTRoot(evaluation.Context, ltreeArrayGiSTRootInput{
				View:       evaluation.Catalog,
				Parent:     lineage.TargetParent,
				Definition: lineage.Target.SQLIndex,
				Entries:    root.Entries,
				Store:      targetStore,
				Generation: targetStore.Generation,
				Prefix:     len(targetStore.Versions),
				Ends:       targetStore.Ends,
				Old:        root,
			})
			if err != nil {
				return nil, false, err
			}
			next.Construction = transportConstruction(root, lineage.Source, lineage.Target)
			RetainIndexBuild(changes, lineage.Target, targetStore, next)
			continue
		}
		if root.Bloom != nil {
			for _, entry := range root.Entries {
				if err := evaluation.Context.Err(); err != nil {
					return nil, false, err
				}
				if entry.Position < 0 ||
					entry.Position >= len(sourceStore.Versions) ||
					sourceStore.Versions[entry.Position].Row != entry.Row ||
					sourceStore.Versions[entry.Position].Version != entry.Version {
					return nil, false, ids.ErrCatalogReplaced
				}
			}
			next, err := bloomRoot(evaluation.Context, bloomRootInput{
				View:       evaluation.Catalog,
				Parent:     lineage.TargetParent,
				Index:      lineage.Target,
				Entries:    root.Entries,
				Store:      targetStore,
				Generation: targetStore.Generation,
				Prefix:     len(targetStore.Versions),
				Ends:       targetStore.Ends,
				Old:        root,
			})
			if err != nil {
				return nil, false, err
			}
			next.Construction = transportConstruction(root, lineage.Source, lineage.Target)
			RetainIndexBuild(changes, lineage.Target, targetStore, next)
			continue
		}
		if root.Hash != nil &&
			SameIndexKeySemantics(lineage.Source, lineage.Target) &&
			root.Hash.Storage == targetStore.IndexIdentity() &&
			root.Hash.Generation == targetStore.Generation &&
			root.Hash.Ends == targetStore.Ends &&
			root.Hash.Prefix == len(targetStore.Versions) {
			RetainIndexBuild(changes, lineage.Target, targetStore, root)
			continue
		}
		if root.Hash != nil {
			for _, bucket := range root.Hash.Buckets {
				for _, entry := range bucket {
					if err := evaluation.Context.Err(); err != nil {
						return nil, false, err
					}
					if entry.Position < 0 || entry.Position >= len(sourceStore.Versions) {
						return nil, false, ids.ErrCatalogReplaced
					}
					row := sourceStore.Versions[entry.Position]
					if row.Row != entry.Row || row.Version != entry.Version {
						return nil, false, ids.ErrCatalogReplaced
					}
				}
			}
			binding, err := BindHashIndex(evaluation.Catalog, lineage.TargetParent, lineage.Target.SQLIndex)
			if err != nil {
				return nil, false, err
			}
			next := *root.Hash
			next.Binding, next.Storage, next.Generation = binding, targetStore.IndexIdentity(), targetStore.Generation
			next.Prefix, next.Ends = len(targetStore.Versions), targetStore.Ends
			if err := next.CaptureRowEntries(evaluation.Context, lineage.Target.SQLIndex); err != nil {
				return nil, false, err
			}
			root = &storage.IndexRoot{Construction: transportConstruction(root, lineage.Source, lineage.Target), Hash: &next}
		} else {
			for _, entry := range root.Entries {
				if err := evaluation.Context.Err(); err != nil {
					return nil, false, err
				}
				if entry.Position < 0 || entry.Position >= len(sourceStore.Versions) {
					return nil, false, ids.ErrCatalogReplaced
				}
				row := sourceStore.Versions[entry.Position]
				if row.Row != entry.Row || row.Version != entry.Version {
					return nil, false, ids.ErrCatalogReplaced
				}
			}
			if lineage.Target.SQLIndex.Method == catalog.GinMethod {
				bindings, err := BindGinIndex(evaluation.Catalog, lineage.TargetParent, lineage.Target.SQLIndex)
				if err != nil {
					return nil, false, err
				}
				same := root.Gin != nil && len(root.Gin.Columns) == len(bindings)
				for i, binding := range bindings {
					if !same {
						break
					}
					same = binding.Same(root.Gin.Columns[i].Binding)
				}
				next := logicalIndexRoot(lineage.Target.SQLIndex, root.Entries, transportConstruction(root, lineage.Source, lineage.Target))
				if same {
					next.Gin = root.Gin
				} else {
					next.Gin, err = storage.BuildGin(evaluation.Context, bindings, root.Entries, evaluation.FunctionInput())
					if err != nil {
						return nil, false, err
					}
				}
				RetainIndexBuild(changes, lineage.Target, targetStore, next)
				continue
			}
			if !indexLayoutSlotsUnchanged(lineage.Source, lineage.SourceParent, lineage.TargetParent) {
				root = logicalIndexRoot(lineage.Target.SQLIndex, root.Entries, transportConstruction(root, lineage.Source, lineage.Target))
			} else if !SameIndexKeySemantics(lineage.Source, lineage.Target) {
				next := *root
				next.Construction = transportConstruction(root, lineage.Source, lineage.Target)
				root = &next
			}
		}
		RetainIndexBuild(changes, lineage.Target, targetStore, root)
	}
	if len(writes) == 0 {
		return writes, false, nil
	}
	pending := false
	for _, captured := range captures {
		pending = pending || captured.Lineage.Target.SQLIndex.HasRuntimeDomainConversion()
	}
	for _, row := range sourceWrites {
		if pending {
			break
		}
		pending = len(row.IndexOutputs) != 0
		for prior := row.PrivateHistory; !pending && prior != nil; prior = prior.Next {
			pending = len(prior.Version.IndexOutputs) != 0
		}
	}
	if !pending {
		return writes, false, nil
	}
	positions := make(map[RowIdentity]int, len(sourceWrites))
	for i, row := range sourceWrites {
		positions[RowIdentity{Row: row.Row, Version: row.Version}] = i
	}
	copied := false
	for i, row := range writes {
		if err := evaluation.Context.Err(); err != nil {
			return nil, false, err
		}
		position, ok := positions[RowIdentity{Row: row.Row, Version: row.Version}]
		if !ok {
			return nil, false, ids.ErrCatalogReplaced
		}
		source := sourceWrites[position]
		mapped, changed, err := transportIndexLayoutOutputVersion(evaluation.Context, captures, source, row, true)
		if err != nil {
			return nil, false, err
		}
		prior := source.PrivateHistory
		history, err := storage.MapHeapPredecessors(mapped.PrivateHistory, func(target storage.RowVersion) (storage.RowVersion, bool, error) {
			if prior == nil {
				return storage.RowVersion{}, false, ids.ErrCatalogReplaced
			}
			original := prior.Version
			prior = prior.Next
			return transportIndexLayoutOutputVersion(evaluation.Context, captures, original, target, false)
		})
		if err != nil {
			return nil, false, err
		}
		if prior != nil {
			return nil, false, ids.ErrCatalogReplaced
		}
		if changed || history != mapped.PrivateHistory {
			if !copied {
				writes = slices.Clone(writes)
				copied = true
			}
			mapped.PrivateHistory = history
			writes[i] = mapped
		}
	}
	return writes, copied, nil
}

// Heads and genuine predecessors share the captured descriptor transport.
// Historical outputs may predate this recipe; retain those records as stale,
// while keeping the ordinary live-head required-output checks strict.
func transportIndexLayoutOutputVersion(
	ctx context.Context,
	captures []LayoutCapture,
	source, target storage.RowVersion,
	liveHead bool,
) (storage.RowVersion, bool, error) {
	if err := ctx.Err(); err != nil {
		return storage.RowVersion{}, false, err
	}
	if source.Row != target.Row || source.Version != target.Version {
		return storage.RowVersion{}, false, ids.ErrCatalogReplaced
	}
	var outputs map[ids.ObjectAddress]storage.IndexOutput
	for _, captured := range captures {
		lineage := captured.Lineage
		output, ok := source.IndexOutputs[lineage.Source.Address()]
		if !ok {
			if liveHead && lineage.Target.SQLIndex.HasRuntimeDomainConversion() {
				return storage.RowVersion{}, false, fmt.Errorf("stuntgres: layout projection is missing produced private index data")
			}
			continue
		}
		if OutputMatches(output, lineage.Source) || OutputMatches(output, lineage.Target) {
			output.Index = lineage.Target
		} else if liveHead {
			return storage.RowVersion{}, false, fmt.Errorf("stuntgres: layout projection is missing produced private index data")
		}
		if outputs == nil {
			outputs = maps.Clone(target.IndexOutputs)
			if outputs == nil {
				outputs = make(map[ids.ObjectAddress]storage.IndexOutput)
			}
		}
		outputs[lineage.Target.Address()] = output
	}
	if outputs == nil {
		return target, false, nil
	}
	target.IndexOutputs = outputs
	return target, true, nil
}

// A real whole-storage deletion has no SQL index inputs. Rebind its empty
// physical artifacts to the new incarnation rather than retaining old pins or
// evaluating declarations during publication. record, when set, receives each
// retained candidate for the catalog stage.
func TransportEmptyIndexStorage(
	ctx context.Context,
	view catalog.Read,
	changes *session.Journal,
	record func(ids.ObjectAddress, RootCandidate),
	address ids.ObjectAddress,
	store *storage.Relation,
) error {
	snapshot := view.State()
	parent, ok := snapshot.Relation(address)
	if !ok || store == nil || len(store.Versions) != 0 {
		return ids.ErrCatalogReplaced
	}
	for _, index := range catalog.OfKind[*catalog.Relation](snapshot.Descriptors()) {
		if index.SQLIndex == nil || index.SQLIndex.Parent != address {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !index.SQLIndex.Ready || !index.SQLIndex.Live || parent.RelationKind == catalog.PartitionedRelation {
			JournalOf(changes.Indexes).Forget(index.Address())
			continue
		}
		root, err := emptyIndexRoot(ctx, view, parent, index, store)
		if err != nil {
			return err
		}
		RetainIndexBuild(changes, index, store, root)
		if record != nil {
			record(index.Address(), JournalIndexesOrZero(changes).Candidates[index.Address()])
		}
	}
	return ctx.Err()
}

// emptyIndexRoot rebinds an empty private incarnation without evaluating SQL
// keys. Whole-storage deletion and detached template metadata share this path;
// method/provider declarations are still bound and validated normally.
func emptyIndexRoot(ctx context.Context, view catalog.Read, parent, index *catalog.Relation, store *storage.Relation) (*storage.IndexRoot, error) {
	if store == nil || len(store.Versions) != 0 {
		return nil, ids.ErrCatalogReplaced
	}
	switch index.SQLIndex.Method {
	case catalog.HashMethod:
		binding, err := BindHashIndex(view, parent, index.SQLIndex)
		if err != nil {
			return nil, err
		}
		return &storage.IndexRoot{
			Construction: newConstruction(index.SQLIndex),
			Hash: &storage.HashRoot{
				Buckets:    make(map[uint64][]storage.HashEntry),
				Binding:    binding,
				Storage:    store.IndexIdentity(),
				Generation: store.Generation,
				Ends:       store.Ends,
			},
		}, nil
	case catalog.BrinMethod:
		bindings, err := BindBrinIndex(view, parent, index.SQLIndex)
		if err != nil {
			return nil, err
		}
		width, _ := brinOptions(index)
		return &storage.IndexRoot{
			Construction: newConstruction(index.SQLIndex),
			Brin: &storage.BrinRoot{
				EffectivePagesPerRange: width,
				Bindings:               bindings,
				Storage:                store.IndexIdentity(),
				Generation:             store.Generation,
				Ends:                   store.Ends,
			},
		}, nil
	case catalog.BloomMethod:
		return bloomRoot(ctx, bloomRootInput{
			View:       view,
			Parent:     parent,
			Index:      index,
			Entries:    nil,
			Store:      store,
			Generation: store.Generation,
			Prefix:     0,
			Ends:       store.Ends,
			Old:        nil,
		})
	case catalog.GinMethod:
		return ginRoot(ctx, view, parent, index.SQLIndex, nil, newConstruction(index.SQLIndex), sqltype.InputEnvironment{})
	default:
		if index.SQLIndex.Method == catalog.GistMethod && indexHasLtreeArrayGiST(view, index.SQLIndex) {
			return ltreeArrayGiSTRoot(ctx, ltreeArrayGiSTRootInput{
				View:       view,
				Parent:     parent,
				Definition: index.SQLIndex,
				Entries:    nil,
				Store:      store,
				Generation: store.Generation,
				Prefix:     0,
				Ends:       store.Ends,
				Old:        nil,
			})
		}
		if err := bindIndexProvider(view, parent, index.SQLIndex); err != nil {
			return nil, err
		}
		return NewLogicalIndexRoot(index.SQLIndex, nil), nil
	}
}
