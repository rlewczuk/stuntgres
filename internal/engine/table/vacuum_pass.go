package table

import (
	"context"
	"fmt"
	"math"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/storage"
)

// VacuumCapture is the input of one VACUUM work pass, captured under
// Engine.mu: the heap's version root, end root and generation, the commit
// frontier, the freezing cutoff, whether dead heads may retire, the catalog
// state and relation, and the attached index roots.
type VacuumCapture struct {
	Rows       []storage.RowVersion
	Ends       *storage.DeletionRoot
	Retained   *storage.HeapPredecessor
	Discarded  *storage.HeapPredecessor
	Headers    *storage.HeapHeaderRoot
	Visibility *storage.VisibilityRoot
	Auxiliary  storage.AuxiliaryForks
	KeepDead   bool
	Generation uint64
	Frontier   ids.CommitSeq
	Cutoff     uint64
	Retire     bool
	Catalog    *catalog.State
	Relation   *catalog.Relation
	Indexes    map[ids.ObjectAddress]*storage.IndexRoot
	Attached   int
	IndexCount int
}

// CaptureIndexesLocked counts the indexes attached to c's relation in c's
// catalog, read through owner, and those with a root in roots; collect also
// records those roots. The final preflight counts existing roots without
// allocating a second map; only a stale capture needs a fresh manifest.
// Caller holds Engine.mu.
func (c *VacuumCapture) CaptureIndexesLocked(
	owner *catalog.Owner,
	roots map[ids.ObjectAddress]*storage.IndexRoot,
	collect bool,
	factory index.CapturedMethodFactory,
) error {
	c.Attached, c.IndexCount = 0, 0
	view := catalog.NewRead(owner, c.Catalog)
	for a, idx := range catalog.OfKind[*catalog.Relation](view.Descriptors()) {
		if idx.SQLIndex != nil && idx.SQLIndex.Parent == c.Relation.Address() {
			c.Attached++
			if root := roots[a]; root != nil {
				c.IndexCount++
				if collect {
					if factory != nil {
						method, ok := view.AccessMethod(idx.SQLIndex.MethodIdentity())
						if !ok {
							return ids.ErrCatalogReplaced
						}
						physical, err := factory.InitializeCapturedIndexMethodLocked(view, method)
						if err != nil {
							return err
						}
						switch physical {
						case catalog.HashMethod:
							if root.Hash == nil {
								return ids.ErrCatalogReplaced
							}
						case catalog.BrinMethod:
							if root.Brin == nil {
								return ids.ErrCatalogReplaced
							}
						case catalog.BloomMethod:
							if root.Bloom == nil {
								return ids.ErrCatalogReplaced
							}
						case catalog.GinMethod:
							if root.Gin == nil {
								return ids.ErrCatalogReplaced
							}
						case catalog.BtreeMethod, catalog.GistMethod, catalog.SpgistMethod:
						default:
							return fmt.Errorf("stuntgres: unavailable vacuum index operation authority")
						}
					}
					if c.Indexes == nil {
						c.Indexes = make(map[ids.ObjectAddress]*storage.IndexRoot)
					}
					c.Indexes[a] = root
				}
			}
		}
	}
	return nil
}

// SameLocked reports whether current, captured again under Engine.mu after
// c's detached pass, still matches c, so the pass may install. A pass that
// rewrites the catalog also needs the same catalog state. Caller holds
// Engine.mu.
func (c VacuumCapture) SameLocked(current VacuumCapture, store *storage.Store, rewritesCatalog bool) bool {
	same := storage.SameVersionRoot(current.Rows, c.Rows) &&
		current.Ends == c.Ends &&
		current.Retained == c.Retained &&
		current.Discarded == c.Discarded &&
		current.Headers == c.Headers &&
		current.Generation == c.Generation &&
		current.Retire == c.Retire &&
		current.Cutoff >= c.Cutoff &&
		current.Attached == c.Attached &&
		current.IndexCount == c.IndexCount &&
		store.IndexRootsCurrent(c.Indexes)
	same = same && current.Visibility == c.Visibility
	same = same && current.Auxiliary == c.Auxiliary
	if rewritesCatalog && current.Catalog != c.Catalog {
		same = false
	}
	return same
}

// VacuumPass is one detached work pass: the candidate heap, its generation,
// the remapped index roots and, when the relation lost its last index, the
// catalog state to install.
type VacuumPass struct {
	Candidate  storage.VacuumCandidate
	Generation uint64
	Roots      map[ids.ObjectAddress]*storage.IndexRoot
	Catalog    *catalog.State
	Auxiliary  storage.AuxiliaryForks
}

// VacuumProgress is a detached pass snapshot. Prefixes count completed version
// work, DeadItems describes this collection, and IndexCycles counts full loops.
type VacuumProgress struct {
	Phase                                       string
	Scanned, Vacuumed                           int
	DeadItems                                   int64
	Capacity                                    int64
	IndexesTotal, IndexesProcessed, IndexCycles int64
}

// PrepareVacuumPass runs detached work with nothing held. progress publishes
// complete value snapshots outside engine/session/install locks.
func PrepareVacuumPass(ctx context.Context, c VacuumCapture, store *storage.Relation, progress func(VacuumProgress)) (VacuumPass, error) {
	if int64(len(c.Rows)) > math.MaxInt64/8 {
		return VacuumPass{}, fmt.Errorf("stuntgres: vacuum collection capacity exceeds bigint range")
	}
	state := VacuumProgress{Phase: "scanning heap", Capacity: int64(len(c.Rows)) * 8}
	progress(state)
	rows := storage.EffectiveHeapRows(c.Rows, c.Headers)
	candidate, err := storage.InspectVacuum(ctx, rows, c.Ends, c.Frontier, c.Cutoff, c.Retire, storage.VacuumProgress{Completed: func(completed int, dead int64) {
		state.Scanned, state.DeadItems = completed, dead
		progress(state)
	}})
	if err != nil {
		return VacuumPass{}, err
	}
	if candidate.Removed != 0 || candidate.Frozen != 0 {
		state.Phase = "vacuuming heap"
		progress(state)
		candidate, err = storage.MaterializeVacuum(ctx, rows, c.Ends, c.Frontier, c.Cutoff, candidate, func(completed int) {
			state.Vacuumed = completed
			progress(state)
		})
		if err != nil {
			return VacuumPass{}, err
		}
	}
	candidate, err = storage.MaintainHeapHistory(
		ctx,
		candidate,
		storage.Relation{Versions: c.Rows, Ends: c.Ends, Retained: c.Retained, Discarded: c.Discarded, Headers: c.Headers},
		c.Frontier,
		c.Retire,
		c.Attached != 0,
		c.KeepDead,
	)
	if err != nil {
		return VacuumPass{}, err
	}
	changed := !storage.SameVersionRoot(candidate.Versions, c.Rows) ||
		candidate.Ends != c.Ends ||
		candidate.Retained != c.Retained ||
		candidate.Discarded != c.Discarded ||
		candidate.Headers != c.Headers
	auxiliary, err := storage.VacuumForks(ctx, c.Auxiliary, candidate.Versions)
	if err != nil {
		return VacuumPass{}, err
	}
	pass := VacuumPass{Candidate: candidate, Generation: c.Generation, Auxiliary: auxiliary}
	if changed {
		if pass.Generation == ^uint64(0) {
			return VacuumPass{}, fmt.Errorf("stuntgres: storage generation exhausted")
		}
		pass.Generation++
	}
	indexWork := 0
	for _, root := range c.Indexes {
		if changed && (candidate.Positions != nil || root.Hash != nil || root.Brin != nil || root.Bloom != nil || root.LtreeArrayGiST != nil) {
			indexWork++
		}
	}
	if indexWork != 0 {
		state.Phase, state.IndexesTotal = "vacuuming indexes", int64(indexWork)
		progress(state)
		pass.Roots = make(map[ids.ObjectAddress]*storage.IndexRoot, indexWork)
		for address, root := range c.Indexes {
			if !(changed && (candidate.Positions != nil || root.Hash != nil || root.Brin != nil || root.Bloom != nil || root.LtreeArrayGiST != nil)) {
				continue
			}
			var remapped *storage.IndexRoot
			if root.Brin != nil {
				descriptor, ok := c.Catalog.Relation(address)
				if !ok {
					return VacuumPass{}, ids.ErrCatalogReplaced
				}
				remapped, err = index.RebuildBrinVacuumRoot(ctx, descriptor, root, c.Rows, candidate, store, pass.Generation)
			} else {
				remapped, err = storage.RemapVacuumIndex(ctx, root, c.Rows, candidate, store, pass.Generation)
			}
			if err != nil {
				return VacuumPass{}, err
			}
			pass.Roots[address] = remapped
			state.IndexesProcessed++
			progress(state)
		}
		state.IndexCycles++
	}
	state.Phase = "performing final cleanup"
	state.IndexesTotal, state.IndexesProcessed, state.DeadItems = 0, 0, 0
	progress(state)
	if c.Relation.History.HasIndexes && c.Attached == 0 {
		pass.Catalog = catalog.CloneState(c.Catalog)
		d := *c.Relation
		d.History.HasIndexes = false
		pass.Catalog.SetDescriptor(d.Address(), &d)
	}
	return pass, nil
}

// VacuumReport is the VERBOSE INFO message for relation d of view after a pass
// that produced c.
func VacuumReport(view catalog.Read, d *catalog.Relation, c storage.VacuumCandidate) string {
	ns, _ := view.Namespace(d.Namespace())
	qualified := catalog.QuoteIdentifier(ns.Name()) + "." + catalog.QuoteIdentifier(d.Name())
	return fmt.Sprintf(
		"vacuuming %s (native logical storage): %d live rows, %d retained dead versions, %d dead versions removed, %d versions frozen",
		qualified,
		c.Live,
		c.Dead,
		c.Removed,
		c.Frozen,
	)
}

// VacuumFullReport reports genuine native rewrite facts, not physical file I/O.
func VacuumFullReport(view catalog.Read, d *catalog.Relation, c storage.VacuumCandidate, indexes int64) string {
	ns, _ := view.Namespace(d.Namespace())
	qualified := catalog.QuoteIdentifier(ns.Name()) + "." + catalog.QuoteIdentifier(d.Name())
	return fmt.Sprintf(
		"rewriting %s (native logical storage): %d live rows, %d retained dead versions, %d dead versions removed, %d versions frozen, %d indexes rebuilt",
		qualified,
		c.Live,
		c.Dead,
		c.Removed,
		c.Frozen,
		indexes,
	)
}

// DatabaseFrozenXIDLocked is the database frozen-XID bound: cutoff clamped by
// the bound of every heap of state in relations. It reports false while any
// such bound is unknown. Caller holds Engine.mu.
func DatabaseFrozenXIDLocked(state *catalog.State, relations map[ids.ObjectAddress]*storage.Relation, cutoff uint64) (uint64, bool) {
	next := cutoff
	for address, store := range relations {
		d, ok := state.Relation(address)
		if !ok || !VacuumHeap(d) {
			continue
		}
		bound := store.Maintenance.FrozenXID
		if bound == 0 {
			return 0, false
		}
		if bound < next {
			next = bound
		}
	}
	return next, true
}
