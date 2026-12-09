package core

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core/catalogrt"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/storage"
)

var errCatalogIndexRebuildUsed = errors.New("stuntgres: catalog index rebuild cannot be installed")

type catalogIndexRebuildState uint32

const (
	catalogIndexRebuildPrepared catalogIndexRebuildState = iota
	catalogIndexRebuildValidated
	catalogIndexRebuildInstalled
	catalogIndexRebuildDiscarded
)

// CatalogIndexRebuild is a single-use, frontier-fenced rebuild candidate for
// every declared index of one system catalog on the published frontier.
type CatalogIndexRebuild struct {
	engine *Engine
	oid    ids.OID
	key    catalogrt.FrontierKey
	peers  []catalogrt.PeerState
	stats  []*storage.RelationMetadata
	cell   *index.CatalogCell
	roots  []*index.CatalogRoot
	state  atomic.Uint32
}

type rebuildCapture struct {
	key       catalogrt.FrontierKey
	view      catalog.Read
	source    *catalog.Relation
	indexes   []*catalog.Relation
	peers     []catalogrt.PeerState
	stats     []*storage.RelationMetadata
	sharedDBs []catalogrt.SharedDependencyDatabase
	in        pgcatalog.Input
	captured  *exec.Source
}

// PrepareCatalogIndexRebuild pins the engine's current published frontier,
// captures fresh canonical rows for catalogOID, and builds every declared index
// root off-lock from authority without inspecting any predecessor root.
func (e *Engine) PrepareCatalogIndexRebuild(ctx context.Context, catalogOID ids.OID) (*CatalogIndexRebuild, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if e == nil {
		return nil, fmt.Errorf("stuntgres: nil engine")
	}
	produce, registered := pgcatalog.ProducerFor(catalogOID)
	if !registered || !pgcatalog.HasCatalogIndexes(catalogOID) {
		return nil, fmt.Errorf("stuntgres: undeclared catalog index target %d", catalogOID)
	}
	e.Mu.Lock()
	cap, err := e.prepareCatalogIndexRebuildCaptureLocked(ctx, catalogOID, produce)
	e.Mu.Unlock()
	if err != nil {
		return nil, err
	}
	captured := cap.captured
	if catalogOID == pgcatalog.ShdependOID {
		cap.in.SharedDependencies, err = catalogrt.ClassifySharedDependencies(ctx, cap.view, cap.in.Roles, cap.sharedDBs)
		if err != nil {
			return nil, err
		}
		captured, err = catalogrt.CaptureRows(cap.in, produce)
		if err != nil {
			return nil, err
		}
	}
	rawCell := index.NewCatalogCell(cap.view, cap.source, cap.indexes, captured.Anonymous, !catalogIndexKeyOnly(catalogOID))
	roots, err := rawCell.BuildRoots(ctx)
	if err != nil {
		return nil, err
	}
	cell, err := rawCell.WithRoots(roots)
	if err != nil {
		return nil, err
	}
	return &CatalogIndexRebuild{
		engine: e,
		oid:    catalogOID,
		key:    cap.key,
		peers:  cap.peers,
		stats:  cap.stats,
		cell:   cell,
		roots:  roots,
	}, nil
}

func (e *Engine) prepareCatalogIndexRebuildCaptureLocked(
	ctx context.Context,
	oid ids.OID,
	produce pgcatalog.Producer,
) (rebuildCapture, error) {
	if e.retired {
		return rebuildCapture{}, ids.ErrCatalogReplaced
	}
	view := e.Catalog.Current()
	roles := e.RoleStore.Published
	if view.State() == nil || roles == nil {
		return rebuildCapture{}, ids.ErrCatalogReplaced
	}
	source, ok := view.Relation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: oid})
	if !ok || !catalog.IsCatalogIndexParent(source) {
		return rebuildCapture{}, fmt.Errorf("stuntgres: missing catalog index parent %d", oid)
	}
	indexes, err := e.catalogIndexesOfLocked(view, oid)
	if err != nil {
		return rebuildCapture{}, err
	}
	peers, stats, sharedDBs, err := e.catalogFrontierExtraLocked(ctx, nil, view, oid)
	if err != nil {
		return rebuildCapture{}, err
	}
	in, err := e.catalogRootInputLocked(ctx, view, roles, source)
	if err != nil {
		return rebuildCapture{}, err
	}
	var captured *exec.Source
	if oid != pgcatalog.ShdependOID {
		captured, err = catalogrt.CaptureRows(in, produce)
		if err != nil {
			return rebuildCapture{}, err
		}
	}
	return rebuildCapture{
		key:       catalogrt.FrontierKey{State: view.State(), Roles: roles},
		view:      view,
		source:    source,
		indexes:   indexes,
		peers:     peers,
		stats:     stats,
		sharedDBs: sharedDBs,
		in:        in,
		captured:  captured,
	}, nil
}

// Validate checks off-lock that every declared root was built against the
// prepared cell's rows and generation, and marks r ready for Install.
func (r *CatalogIndexRebuild) Validate(ctx context.Context) error {
	if r == nil {
		return errCatalogIndexRebuildUsed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if catalogIndexRebuildState(r.state.Load()) != catalogIndexRebuildPrepared {
		return errCatalogIndexRebuildUsed
	}
	if r.cell == nil || r.cell.Source == nil {
		return fmt.Errorf("stuntgres: invalid catalog index rebuild candidate")
	}
	defs := pgcatalog.CatalogIndexesOf(r.oid)
	if len(defs) == 0 || len(r.roots) != len(defs) {
		return fmt.Errorf("stuntgres: incomplete catalog index rebuild roots")
	}
	expected := make([]ids.OID, len(defs))
	for i, d := range defs {
		expected[i] = d.IndexOID
	}
	slices.SortFunc(expected, cmp.Compare)
	rowCount := len(r.cell.Rows)
	for i, root := range r.roots {
		if err := ctx.Err(); err != nil {
			return err
		}
		if root == nil ||
			root.Index == nil ||
			root.Index.Address().ObjectID != expected[i] ||
			root.Generation != r.cell.Generation ||
			len(root.Entries) != rowCount {
			return fmt.Errorf("stuntgres: mismatched catalog index rebuild root")
		}
		loaded, err := r.cell.Root(ctx, expected[i])
		if err != nil {
			return err
		}
		if loaded != root {
			return fmt.Errorf("stuntgres: catalog index rebuild root not published on candidate cell")
		}
		for j, entry := range root.Entries {
			if j&255 == 0 {
				if err := ctx.Err(); err != nil {
					return err
				}
			}
			if entry.Position < 0 || entry.Position >= rowCount {
				return fmt.Errorf("stuntgres: catalog index rebuild entry position out of range")
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !r.state.CompareAndSwap(uint32(catalogIndexRebuildPrepared), uint32(catalogIndexRebuildValidated)) {
		return errCatalogIndexRebuildUsed
	}
	return nil
}

// Install fences the engine's current published frontier under Engine.Mu and
// installs the validated cell. Once the fence succeeds there is no fallible
// work, and context cancellation is never consulted.
func (r *CatalogIndexRebuild) Install() error {
	if r == nil {
		return errCatalogIndexRebuildUsed
	}
	if !r.state.CompareAndSwap(uint32(catalogIndexRebuildValidated), uint32(catalogIndexRebuildInstalled)) {
		return errCatalogIndexRebuildUsed
	}
	r.engine.Mu.Lock()
	err := r.installLocked()
	r.engine.Mu.Unlock()
	return err
}

func (r *CatalogIndexRebuild) installLocked() error {
	if r.engine.retired {
		return ids.ErrCatalogReplaced
	}
	view := r.engine.Catalog.Current()
	roles := r.engine.RoleStore.Published
	if view.State() != r.key.State || roles != r.key.Roles {
		return ids.ErrCatalogReplaced
	}
	peers, stats, _, err := r.engine.catalogFrontierExtraLocked(context.Background(), nil, view, r.oid)
	if err != nil || !slices.Equal(peers, r.peers) || !slices.Equal(stats, r.stats) {
		return ids.ErrCatalogReplaced
	}
	f := r.engine.catalogFrontierLocked(nil, view, roles)
	if f == nil {
		return ids.ErrCatalogReplaced
	}
	f.StoreLocked(r.cell, r.peers, r.stats)
	return nil
}

// Discard retires the rebuild candidate so it can never be installed.
func (r *CatalogIndexRebuild) Discard() {
	if r == nil {
		return
	}
	r.state.Store(uint32(catalogIndexRebuildDiscarded))
}

// Cell returns the read-only prepared cell with pre-published roots.
func (r *CatalogIndexRebuild) Cell() *index.CatalogCell {
	if r == nil {
		return nil
	}
	return r.cell
}
