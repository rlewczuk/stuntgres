package index

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

func indexHasLtreeArrayGiST(view catalog.Read, d *catalog.IndexDefinition) bool {
	if d == nil || d.Method != catalog.GistMethod {
		return false
	}
	for _, key := range d.Keys {
		if _, ok := extension.LtreeArrayGiSTBinding(view, key.Class); ok {
			return true
		}
	}
	return false
}

func ltreeArrayGiSTEffectiveSiglen(view catalog.Read, key catalog.IndexKey) int {
	if siglen, ok := EffectiveClassSiglen(view, key); ok {
		return int(siglen)
	}
	if key.ClassOptions.Explicit && key.ClassOptions.Siglen > 0 {
		return int(key.ClassOptions.Siglen)
	}
	return 28
}

func bindLtreeArrayGiST(view catalog.Read, parent *catalog.Relation, d *catalog.IndexDefinition) ([]storage.LtreeArrayGiSTBinding, error) {
	if d == nil || d.Method != catalog.GistMethod {
		return nil, nil
	}
	program, err := bindLogicalKeys(view, parent, d)
	if err != nil {
		return nil, err
	}
	var bindings []storage.LtreeArrayGiSTBinding
	for i, key := range program.Keys {
		input, ok := extension.LtreeArrayGiSTBinding(view, key.Class)
		if !ok {
			continue
		}
		usage, err := KeyUsage(parent, key)
		if err != nil {
			return nil, err
		}
		bindings = append(bindings, storage.LtreeArrayGiSTBinding{
			Ordinal: i,
			Slot:    program.Slots[i],
			Usage:   usage,
			Input:   input,
			Class:   key.Class,
			Siglen:  ltreeArrayGiSTEffectiveSiglen(view, key),
		})
	}
	return bindings, nil
}

type ltreeArrayGiSTRootInput struct {
	View       catalog.Read
	Parent     *catalog.Relation
	Definition *catalog.IndexDefinition
	Entries    []storage.IndexEntry
	Store      *storage.Relation
	Generation uint64
	Prefix     int
	Ends       *storage.DeletionRoot
	Old        *storage.IndexRoot
}

func ltreeArrayGiSTRoot(ctx context.Context, in ltreeArrayGiSTRootInput) (*storage.IndexRoot, error) {
	bindings, err := bindLtreeArrayGiST(in.View, in.Parent, in.Definition)
	if err != nil {
		return nil, err
	}
	return ltreeArrayGiSTRootBound(ctx, in.Definition, in.Entries, in.Store, in.Generation, in.Prefix, in.Ends, in.Old, bindings)
}

func ltreeArrayGiSTRootBound(
	ctx context.Context,
	d *catalog.IndexDefinition,
	entries []storage.IndexEntry,
	store *storage.Relation,
	generation uint64,
	prefix int,
	ends *storage.DeletionRoot,
	old *storage.IndexRoot,
	bindings []storage.LtreeArrayGiSTBinding,
) (*storage.IndexRoot, error) {
	var history any
	if old == nil {
		history = newConstruction(d)
	} else {
		history = old.Construction
	}
	if len(bindings) == 0 {
		return logicalIndexRoot(d, entries, history), ctx.Err()
	}
	cols := make([]storage.LtreeArrayGiSTColumn, len(bindings))
	for cIdx, binding := range bindings {
		sigs := make([][]byte, len(entries))
		share := old != nil && old.LtreeArrayGiST != nil && cIdx < len(old.LtreeArrayGiST.Columns)
		var priorCol storage.LtreeArrayGiSTColumn
		if share {
			priorCol = old.LtreeArrayGiST.Columns[cIdx]
			share = priorCol.Binding.Ordinal == binding.Ordinal &&
				priorCol.Binding.Slot == binding.Slot &&
				priorCol.Binding.Usage == binding.Usage &&
				priorCol.Binding.Input == binding.Input &&
				priorCol.Binding.Class.SameIdentity(binding.Class) &&
				priorCol.Binding.Siglen == binding.Siglen &&
				len(priorCol.Signatures) == len(old.Entries)
		}
		needCount, prior := 0, 0
		for i, entry := range entries {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if binding.Ordinal >= len(entry.Keys) {
				return nil, fmt.Errorf("stuntgres: invalid ltree array GiST membership")
			}
			if entry.Keys[binding.Ordinal].IsNull() {
				continue // Whole SQL NULL has nil signature backing.
			}
			if share {
				for prior < len(old.Entries) {
					if err := ctx.Err(); err != nil {
						return nil, err
					}
					candidate := old.Entries[prior]
					prior++
					if candidate.Row == entry.Row && candidate.Version == entry.Version {
						sigs[i] = priorCol.Signatures[prior-1]
						break
					}
				}
			}
			if sigs[i] == nil {
				needCount++
			}
		}
		buf := make([]byte, needCount*binding.Siglen)
		at := 0
		for i, entry := range entries {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			val := entry.Keys[binding.Ordinal]
			if val.IsNull() || sigs[i] != nil {
				continue
			}
			sig := buf[at : at+binding.Siglen : at+binding.Siglen]
			at += binding.Siglen
			if err := sqltype.AddLtreeArraySignature(ctx, sig, val, binding.Input); err != nil {
				return nil, err
			}
			sigs[i] = sig
		}
		cols[cIdx] = storage.LtreeArrayGiSTColumn{
			Binding:    binding,
			Signatures: sigs,
		}
	}
	next := logicalIndexRoot(d, entries, history)
	next.LtreeArrayGiST = &storage.LtreeArrayGiSTRoot{
		Columns:    cols,
		Storage:    store.IndexIdentity(),
		Generation: generation,
		Prefix:     prefix,
		Ends:       ends,
	}
	return next, ctx.Err()
}

func BuildLtreeArrayGiSTIndexRoot(
	evaluation *exec.Context,
	parent, index *catalog.Relation,
	store *storage.Relation,
	materialize bool,
	capture *BuildCapture,
) (*storage.IndexRoot, error) {
	bindings, err := bindLtreeArrayGiST(evaluation.Catalog, parent, index.SQLIndex)
	if err != nil {
		return nil, err
	}
	entries, err := BuildIndexEntries(evaluation, parent, index.SQLIndex, store, capture)
	if err != nil {
		return nil, err
	}
	if !materialize {
		return nil, evaluation.Context.Err()
	}
	return ltreeArrayGiSTRootBound(evaluation.Context, index.SQLIndex, entries, store, store.Generation, len(store.Versions), store.Ends, nil, bindings)
}

func MergeLtreeArrayGiSTIndexRoot(
	evaluation *exec.Context,
	parent, index *catalog.Relation,
	old *storage.IndexRoot,
	p *RowPublish,
	reconstruct, materialize bool,
) (*storage.IndexRoot, error) {
	var entries []storage.IndexEntry
	if old != nil {
		entries = old.Entries
	}
	merged, err := MergeIndexRoot(evaluation, parent, index, entries, p, reconstruct, materialize, false, "", sqltype.OutputEnvironment{}, nil, nil)
	if err != nil || !materialize {
		return nil, err
	}
	if merged != nil {
		entries = merged.Entries
	}
	ends := p.Ends
	if p.NextEnds != nil {
		ends = p.NextEnds
	}
	return ltreeArrayGiSTRoot(evaluation.Context, ltreeArrayGiSTRootInput{
		View:       evaluation.Catalog,
		Parent:     parent,
		Definition: index.SQLIndex,
		Entries:    entries,
		Store:      p.Store,
		Generation: p.Generation + 1,
		Prefix:     len(p.Next),
		Ends:       ends,
		Old:        old,
	})
}

// LtreeArrayGiSTRootCompatible checks captured operation metadata without
// evaluating a datum. Stale authority or options always fall back to heap scan.
func LtreeArrayGiSTRootCompatible(view catalog.Read, parent, idx *catalog.Relation, carrier *storage.IndexRoot) bool {
	if carrier == nil || carrier.LtreeArrayGiST == nil || idx.SQLIndex == nil {
		return false
	}
	definition, root := idx.SQLIndex, carrier.LtreeArrayGiST
	if definition.Method != catalog.GistMethod ||
		!definition.Ready ||
		!definition.Valid ||
		!definition.Live ||
		definition.Predicate != nil ||
		len(root.Columns) == 0 {
		return false
	}
	for _, col := range root.Columns {
		b := col.Binding
		if len(col.Signatures) != len(carrier.Entries) || b.Ordinal < 0 || b.Ordinal >= len(definition.Keys) {
			return false
		}
		key := definition.Keys[b.Ordinal]
		usage, err := KeyUsage(parent, key)
		if err != nil || usage != b.Usage {
			return false
		}
		input, ok := extension.LtreeArrayGiSTBinding(view, key.Class)
		if !ok || input != b.Input {
			return false
		}
		class, err := routine.BindClassSupport(view, key.Class)
		if err != nil || !class.SameIdentity(b.Class) {
			return false
		}
		if ltreeArrayGiSTEffectiveSiglen(view, key) != b.Siglen {
			return false
		}
		slot := -1
		if key.Derived == nil {
			slot = slices.Index(parent.Attributes, key.Attribute)
		}
		if slot != b.Slot {
			return false
		}
	}
	return true
}

// CaptureLtreeArrayGiSTIndexesLocked captures authenticated gist__ltree_ops
// roots under the same published frontier and mutex window as Bloom capture.
func CaptureLtreeArrayGiSTIndexesLocked(in HashCapture, leaf exec.Leaf, source *exec.Source, mark plan.RowMark) error {
	if !in.Eligible ||
		mark.Mode != 0 ||
		source == nil ||
		source.View == nil ||
		source.Inheritance.Segments != nil ||
		len(source.Heap.Own) != 0 ||
		source.RowSecurity.Program != nil ||
		source.RowSecurity.Denied {
		return nil
	}
	data := source.View.Data()
	if data.Catalog.State() != in.Live {
		return nil
	}
	address := leaf.Ref.Address
	store := data.GenerationAt(address)
	if store == nil ||
		store != in.Relations[address] ||
		data.FrontierAt(address) != in.Commit ||
		data.Deleted[address] != nil ||
		len(source.Heap.Committed) != len(store.Versions) ||
		data.Ends[address] != store.Ends {
		return nil
	}
	for indexAddress, carrier := range in.Roots {
		idx, ok := data.Catalog.Relation(indexAddress)
		if !ok || idx.SQLIndex == nil || idx.SQLIndex.Parent != address || !LtreeArrayGiSTRootCompatible(data.Catalog, leaf.Relation, idx, carrier) {
			continue
		}
		live, ok := in.Live.Relation(indexAddress)
		if !ok || !SameIndexKeySemantics(idx, live) {
			continue
		}
		root := carrier.LtreeArrayGiST
		if root.Storage != store || root.Generation != store.Generation || root.Prefix != len(source.Heap.Committed) || root.Ends != data.Ends[address] {
			continue
		}
		if in.Factory != nil {
			method, ok := data.Catalog.AccessMethod(idx.SQLIndex.MethodIdentity())
			if !ok {
				return ids.ErrCatalogReplaced
			}
			physical, err := in.Factory.InitializeCapturedIndexMethodLocked(data.Catalog, method)
			if err != nil {
				return err
			}
			if physical != catalog.GistMethod {
				return ids.ErrCatalogReplaced
			}
		} else if owner := data.Catalog.CatalogOwner(); owner != nil && owner.Sepgsql != nil {
			return fmt.Errorf("stuntgres: missing captured index method factory")
		}
		source.LtreeArrayGiSTIndexes = append(source.LtreeArrayGiSTIndexes, exec.CapturedLtreeArrayGiSTIndex{
			Address: indexAddress, Name: idx.Name(), Definition: idx.SQLIndex, Root: carrier,
		})
	}
	slices.SortFunc(source.LtreeArrayGiSTIndexes, func(a, b exec.CapturedLtreeArrayGiSTIndex) int {
		return cmp.Compare(a.Address.ObjectID, b.Address.ObjectID)
	})
	return nil
}
