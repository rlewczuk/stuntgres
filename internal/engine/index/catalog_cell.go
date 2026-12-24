package index

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
	"stuntgres/internal/util"
)

var (
	_ exec.CatalogRootSet = (*CatalogCell)(nil)

	catalogCellGeneration atomic.Uint64
)

type catalogRootFlight struct {
	done chan struct{}
	root *CatalogRoot
	err  error
}

// catalogOIDColumn maps a non-leading oid column's values to ascending row
// ordinals. typ is nil unless every cell carries the same concrete oid type.
type catalogOIDColumn struct {
	typ     *sqltype.Descriptor
	entries []catalogOIDEntry
}

type catalogOIDEntry struct {
	key uint32
	pos int32
}

// CatalogCell owns one immutable captured row set for a declared system catalog
// and lazily builds, caches and probes its declared CatalogRoots.
//
// CatalogCell.mu is a leaf mutex: it guards only flights and is never held
// during root building, key comparison or waiting, nor acquired under Engine.Mu.
type CatalogCell struct {
	Source     *catalog.Relation
	Rows       [][]sqltype.Value
	Generation uint64
	Served     bool

	view       catalog.Read
	indexes    []*catalog.Relation
	indexSlots [][]int
	leading    []bool
	roots      []atomic.Pointer[CatalogRoot]
	mu         sync.Mutex
	flights    []*catalogRootFlight
	columns    []atomic.Pointer[catalogOIDColumn]
}

// NewCatalogCell wraps immutable captured rows for source and its declared
// index descriptors. Rows are never mutated; roots start unbuilt.
func NewCatalogCell(
	view catalog.Read,
	source *catalog.Relation,
	indexes []*catalog.Relation,
	rows [][]sqltype.Value,
	served bool,
) *CatalogCell {
	if rows == nil {
		rows = [][]sqltype.Value{}
	}
	sorted := slices.Clone(indexes)
	slices.SortFunc(sorted, func(a, b *catalog.Relation) int {
		return cmp.Compare(a.Address().ObjectID, b.Address().ObjectID)
	})
	width := 0
	if source != nil {
		width = len(source.Columns)
	} else if len(rows) > 0 {
		width = len(rows[0])
	}
	indexSlots := make([][]int, len(sorted))
	leading := make([]bool, width)
	for i, idx := range sorted {
		if source == nil || idx == nil || idx.SQLIndex == nil {
			continue
		}
		slots := make([]int, len(idx.SQLIndex.Keys))
		for k, key := range idx.SQLIndex.Keys {
			slots[k] = source.IndexForAttribute(key.Attribute)
		}
		indexSlots[i] = slots
		if len(slots) > 0 && slots[0] >= 0 && slots[0] < len(leading) {
			leading[slots[0]] = true
		}
	}
	return &CatalogCell{
		Source:     source,
		Rows:       rows,
		Generation: catalogCellGeneration.Add(1),
		Served:     served,
		view:       view,
		indexes:    sorted,
		indexSlots: indexSlots,
		leading:    leading,
		roots:      make([]atomic.Pointer[CatalogRoot], len(sorted)),
		flights:    make([]*catalogRootFlight, len(sorted)),
		columns:    make([]atomic.Pointer[catalogOIDColumn], width),
	}
}

func (c *CatalogCell) indexPosition(index ids.OID) int {
	pos, ok := slices.BinarySearchFunc(c.indexes, index, func(r *catalog.Relation, target ids.OID) int {
		return cmp.Compare(r.Address().ObjectID, target)
	})
	if !ok {
		return -1
	}
	return pos
}

// Root returns the published CatalogRoot for index, building it lazily under
// single-flight coordination on first use. Errors and cancellations are never
// stored.
func (c *CatalogCell) Root(ctx context.Context, index ids.OID) (*CatalogRoot, error) {
	if c == nil {
		return nil, fmt.Errorf("stuntgres: nil catalog cell")
	}
	pos := c.indexPosition(index)
	if pos < 0 {
		return nil, fmt.Errorf("stuntgres: undeclared catalog index %d", index)
	}
	for {
		if root := c.roots[pos].Load(); root != nil {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return root, nil
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c.mu.Lock()
		if root := c.roots[pos].Load(); root != nil {
			c.mu.Unlock()
			return root, nil
		}
		flight := c.flights[pos]
		if flight == nil {
			flight = &catalogRootFlight{done: make(chan struct{})}
			c.flights[pos] = flight
			c.mu.Unlock()
			return c.runFlight(ctx, pos, flight)
		}
		c.mu.Unlock()
		select {
		case <-flight.done:
			if flight.err == nil {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				return flight.root, nil
			}
			// A canceled leader leaves no published root; an active waiter
			// loops to take over as the next leader.
			if (errors.Is(flight.err, context.Canceled) || errors.Is(flight.err, context.DeadlineExceeded)) && ctx.Err() == nil {
				continue
			}
			return nil, flight.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (c *CatalogCell) runFlight(ctx context.Context, pos int, flight *catalogRootFlight) (*CatalogRoot, error) {
	var root *CatalogRoot
	err := util.ErrUnwound // Waiters must not take a panicked build for a root.
	defer func() {
		flight.root, flight.err = root, err
		c.mu.Lock()
		if c.flights[pos] == flight {
			c.flights[pos] = nil
		}
		c.mu.Unlock()
		close(flight.done)
	}()
	root, err = BuildCatalogRoot(ctx, c.view, c.Source, c.indexes[pos], c.Rows, c.Generation)
	if err == nil {
		c.roots[pos].Store(root)
	}
	return root, err
}

// BuildRoots eagerly builds every declared root of c without publishing them on
// c. Used by the rebuild seam before validation and installation.
func (c *CatalogCell) BuildRoots(ctx context.Context) ([]*CatalogRoot, error) {
	if c == nil {
		return nil, fmt.Errorf("stuntgres: nil catalog cell")
	}
	roots := make([]*CatalogRoot, len(c.indexes))
	for i, idx := range c.indexes {
		root, err := BuildCatalogRoot(ctx, c.view, c.Source, idx, c.Rows, c.Generation)
		if err != nil {
			return nil, err
		}
		roots[i] = root
	}
	return roots, nil
}

// WithRoots returns a new CatalogCell sharing c's immutable rows with roots
// pre-published. It rejects missing, mismatched or foreign-generation roots.
func (c *CatalogCell) WithRoots(roots []*CatalogRoot) (*CatalogCell, error) {
	if c == nil {
		return nil, fmt.Errorf("stuntgres: nil catalog cell")
	}
	if len(roots) != len(c.indexes) {
		return nil, fmt.Errorf("stuntgres: catalog root count mismatch")
	}
	for i, r := range roots {
		if r == nil || r.Index != c.indexes[i] || r.Generation != c.Generation || len(r.Entries) != len(c.Rows) {
			return nil, fmt.Errorf("stuntgres: incompatible catalog root for cell")
		}
	}
	next := &CatalogCell{
		Source:     c.Source,
		Rows:       c.Rows,
		Generation: c.Generation,
		Served:     c.Served,
		view:       c.view,
		indexes:    c.indexes,
		indexSlots: c.indexSlots,
		leading:    c.leading,
		roots:      make([]atomic.Pointer[CatalogRoot], len(c.indexes)),
		flights:    make([]*catalogRootFlight, len(c.indexes)),
		columns:    make([]atomic.Pointer[catalogOIDColumn], len(c.columns)),
	}
	for i, r := range roots {
		next.roots[i].Store(r)
	}
	return next, nil
}

// Covers reports whether rows is the exact immutable row slice owned by c.
func (c *CatalogCell) Covers(rows [][]sqltype.Value) bool {
	if c == nil || len(rows) != len(c.Rows) {
		return false
	}
	if len(rows) == 0 {
		return rows != nil
	}
	return &rows[0] == &c.Rows[0]
}

// Probe selects matching ascending row ordinals for the conjunction of column
// equalities (slots[i] = values[i]). It chooses the declared index with the
// longest fully bound leading prefix (breaking ties by unique full key, then
// lower index OID), falling back to a per-column oid position list only for
// oid columns that lead no declared index.
func (c *CatalogCell) Probe(ctx context.Context, slots []int, values []sqltype.Value) ([]int, bool, error) {
	if c == nil || len(slots) == 0 || len(slots) != len(values) {
		return nil, false, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	bestIdx, bestLen, bestUniqueFull := -1, 0, false
	for i, idx := range c.indexes {
		keySlots := c.indexSlots[i]
		prefixLen := 0
		for _, ks := range keySlots {
			if ks < 0 || !slices.Contains(slots, ks) {
				break
			}
			prefixLen++
		}
		if prefixLen == 0 {
			continue
		}
		uniqueFull := idx.SQLIndex != nil && idx.SQLIndex.Unique && prefixLen == len(keySlots)
		if prefixLen > bestLen || (prefixLen == bestLen && uniqueFull && !bestUniqueFull) {
			bestIdx, bestLen, bestUniqueFull = i, prefixLen, uniqueFull
		}
	}
	if bestIdx >= 0 {
		prefix := make([]sqltype.Value, bestLen)
		for k, ks := range c.indexSlots[bestIdx][:bestLen] {
			found := false
			for j, slot := range slots {
				if slot != ks {
					continue
				}
				if !found || values[j].IsNull() {
					prefix[k] = values[j]
					found = true
				}
			}
		}
		root, err := c.Root(ctx, c.indexes[bestIdx].Address().ObjectID)
		if err != nil {
			return nil, false, err
		}
		positions, err := root.Lookup(ctx, prefix)
		if err != nil {
			return nil, false, err
		}
		return positions, true, nil
	}
	// Non-leading oid column fallback (D8): never answers a column that leads a
	// declared index.
	var bestCol *catalogOIDColumn
	var bestOID uint32
	bestCount := 0
	for i, slot := range slots {
		if slot < 0 || slot >= len(c.columns) || slot < len(c.leading) && c.leading[slot] {
			continue
		}
		col := c.oidColumn(slot)
		if col == nil || col.typ == nil || values[i].Type() != col.typ {
			continue
		}
		if values[i].IsNull() {
			return []int{}, true, nil
		}
		oid, err := values[i].OID()
		if err != nil {
			continue
		}
		lo, hi := col.span(oid)
		if bestCol == nil || hi-lo < bestCount {
			bestCol, bestOID, bestCount = col, oid, hi-lo
		}
	}
	if bestCol == nil {
		return nil, false, nil
	}
	return bestCol.positions(bestOID), true, nil
}

func (c *CatalogCell) oidColumn(slot int) *catalogOIDColumn {
	if slot < 0 || slot >= len(c.columns) {
		return nil
	}
	if col := c.columns[slot].Load(); col != nil {
		return col
	}
	col := buildCatalogOIDColumn(c.Rows, slot)
	if !c.columns[slot].CompareAndSwap(nil, col) {
		return c.columns[slot].Load()
	}
	return col
}

func buildCatalogOIDColumn(rows [][]sqltype.Value, slot int) *catalogOIDColumn {
	var typ *sqltype.Descriptor
	entries := make([]catalogOIDEntry, 0, len(rows))
	for i, row := range rows {
		if slot >= len(row) {
			return &catalogOIDColumn{}
		}
		v := row[slot]
		t := v.Type()
		if t == nil || t.ID() != sqltype.Oid || t.IsDomain() || !t.Concrete() || typ != nil && t != typ {
			return &catalogOIDColumn{}
		}
		typ = t
		if v.IsNull() {
			continue
		}
		key, err := v.OID()
		if err != nil {
			return &catalogOIDColumn{}
		}
		entries = append(entries, catalogOIDEntry{key: key, pos: int32(i)})
	}
	slices.SortFunc(entries, func(a, b catalogOIDEntry) int {
		return cmp.Or(cmp.Compare(a.key, b.key), cmp.Compare(a.pos, b.pos))
	})
	return &catalogOIDColumn{typ: typ, entries: entries}
}

func (c *catalogOIDColumn) span(key uint32) (int, int) {
	lo, _ := slices.BinarySearchFunc(c.entries, key, func(e catalogOIDEntry, key uint32) int {
		return cmp.Compare(e.key, key)
	})
	hi := lo
	for hi < len(c.entries) && c.entries[hi].key == key {
		hi++
	}
	return lo, hi
}

func (c *catalogOIDColumn) positions(key uint32) []int {
	lo, hi := c.span(key)
	positions := make([]int, 0, hi-lo)
	for _, e := range c.entries[lo:hi] {
		positions = append(positions, int(e.pos))
	}
	return positions
}
