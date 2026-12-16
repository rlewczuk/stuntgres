package index

import (
	"context"
	"fmt"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

// KeyCheck is one unique or exclusion validation request for one index.
// A nil Env marks trusted publication without a SQL disclosure principal;
// View may be nil only when Env is nil.
type KeyCheck struct {
	Parent, Index *catalog.Relation
	Schema        string
	Output        sqltype.OutputEnvironment
	View          *access.View
	Env           access.Environment
	Building      bool
	Input         sqltype.InputEnvironment
}

// Root always uses View's catalog for support binding. A nil Env, not a nil
// View, marks trusted publication without a SQL disclosure principal.
func (c KeyCheck) Root(ctx context.Context, root *storage.IndexRoot) error {
	d := c.Index.SQLIndex
	if d.HasExclusion() {
		return c.exclusionRoot(ctx, root)
	}
	if !d.Unique {
		return nil
	}
	ordering, err := BindIndexOrdering(c.View.Catalog, c.Parent, d)
	if err != nil {
		return err
	}
	if c.Env != nil && c.View.Catalog.CatalogOwner().Sepgsql != nil && c.Input.IndexSupport == nil {
		return fmt.Errorf("stuntgres: missing unique validation support owner")
	}
	ordering.input = c.Input
	return c.uniqueEntries(ctx, root.Entries, ordering)
}

func (c KeyCheck) entries(ctx context.Context, entries []storage.IndexEntry, ordering Ordering) error {
	if c.Index.SQLIndex.HasExclusion() {
		return c.exclusionEntries(ctx, entries)
	}
	return c.uniqueEntries(ctx, entries, ordering)
}

func (c KeyCheck) pair(ctx context.Context, previous, current storage.IndexEntry, ordering Ordering) error {
	if c.Index.SQLIndex.HasExclusion() {
		return c.exclusionPair(ctx, previous, current)
	}
	return c.uniquePair(ctx, previous, current, ordering)
}

func (c KeyCheck) detailAllowed() (allowed bool, read catalog.Read, err error) {
	allowed = c.Env == nil
	if c.View != nil {
		read = c.View.Catalog
		if c.Env != nil {
			ref := read.CatalogOwner().Domain.Ref(read.Epoch(), c.Parent.Address())
			allowed, err = UniqueKeyDetailAllowed(*c.View, c.Env, ref, c.Index.SQLIndex.Keys)
		}
	}
	return allowed, read, err
}
