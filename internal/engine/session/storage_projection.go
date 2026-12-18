package session

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
	"stuntgres/internal/sqltype"
)

// ColumnProjection maps row values from an old column shape to a new one,
// filling added attributes.
type ColumnProjection struct {
	width int
	slots []int
	fills []sqltype.Value
}

// NewColumnProjection builds the projection from old to next; every added
// attribute needs a fill of the new column's type.
func NewColumnProjection(old, next *catalog.Relation, fills map[int32]sqltype.Value) (ColumnProjection, error) {
	p := ColumnProjection{width: len(old.Columns), slots: make([]int, len(next.Attributes))}
	source := 0
	for j, attribute := range next.Attributes {
		for source < len(old.Attributes) && old.Attributes[source] < attribute {
			source++
		}
		if source < len(old.Attributes) && old.Attributes[source] == attribute {
			p.slots[j] = source
			source++
		} else {
			value, ok := fills[attribute]
			if !ok || value.Type() != next.Columns[j].Usage.Type {
				return ColumnProjection{}, fmt.Errorf("stuntgres: invalid added column projection")
			}
			p.slots[j] = -1
			if p.fills == nil {
				p.fills = make([]sqltype.Value, len(next.Attributes))
			}
			p.fills[j] = value
		}
	}
	return p, nil
}

// ProjectVersions projects rows from old to next.
func ProjectVersions(ctx context.Context, rows []storage.RowVersion, old, next *catalog.Relation, fills map[int32]sqltype.Value) ([]storage.RowVersion, error) {
	if len(rows) == 0 {
		return rows, nil
	}
	p, err := NewColumnProjection(old, next, fills)
	if err != nil {
		return nil, err
	}
	return p.Versions(ctx, rows)
}

// Versions returns projected copies of rows; it checks ctx per row.
func (p ColumnProjection) Versions(ctx context.Context, rows []storage.RowVersion) ([]storage.RowVersion, error) {
	if len(rows) == 0 {
		return rows, nil
	}
	projected := make([]storage.RowVersion, len(rows))
	for i, row := range rows {
		var err error
		row, err = p.version(ctx, row)
		if err != nil {
			return nil, err
		}
		row.PrivateHistory, err = p.Predecessors(ctx, row.PrivateHistory)
		if err != nil {
			return nil, err
		}
		projected[i] = row
	}
	return projected, nil
}

func (p ColumnProjection) version(ctx context.Context, row storage.RowVersion) (storage.RowVersion, error) {
	if err := ctx.Err(); err != nil {
		return storage.RowVersion{}, err
	}
	if len(row.Values) != p.width {
		return storage.RowVersion{}, fmt.Errorf("stuntgres: invalid original row width")
	}
	values := make([]sqltype.Value, len(p.slots))
	for j, slot := range p.slots {
		if slot >= 0 {
			values[j] = row.Values[slot]
		} else {
			values[j] = p.fills[j]
		}
	}
	row.Values = values
	row.IndexOutputs = nil
	return row, nil
}

// Predecessors transforms fresh headers/payload vectors without changing an
// earlier savepoint, row capture or committed physical root.
func (p ColumnProjection) Predecessors(ctx context.Context, root *storage.HeapPredecessor) (*storage.HeapPredecessor, error) {
	var next *storage.HeapPredecessor
	tail := &next
	for prior := root; prior != nil; prior = prior.Next {
		row, err := p.version(ctx, prior.Version)
		if err != nil {
			return nil, err
		}
		*tail = &storage.HeapPredecessor{Version: row, End: prior.End, EndFullXID: prior.EndFullXID}
		tail = &(*tail).Next
	}
	return next, nil
}

// ProjectDeletions points a private delete root at store.
func ProjectDeletions(root *visibility.PrivateDeletes, store *storage.Relation) *visibility.PrivateDeletes {
	if root == nil {
		return nil
	}
	next := &visibility.PrivateDeletes{}
	for _, candidate := range root.All() {
		candidate.Storage = store
		next.Set(candidate)
	}
	return next
}

// Savepoint marks may predate first snapshot establishment. Clone only the
// immutable shape map when attaching the matching projection to such a mark.
func ProjectPrivateSnapshotRoots(ctx context.Context, catalog *Journal, roots map[ids.ObjectAddress]visibility.Root) (*Journal, error) {
	var next *Journal
	for address, shape := range catalog.Storage {
		root, exists := roots[address]
		if !exists || shape.Shape.Rewritten || shape.HasSnapshot || slices.Equal(root.Relation.Attributes, shape.Relation.Attributes) {
			continue
		}
		versions := shape.Shape.Replacement.Versions
		if root.Storage != shape.Shape.Original || root.Ends != shape.Shape.ObservedEnds || !storage.SameVersionRoot(root.Versions, shape.Shape.Root) {
			var err error
			versions, err = ProjectVersions(ctx, root.Versions, root.Relation, shape.Relation, shape.Shape.Fills)
			if err != nil {
				return nil, err
			}
		}
		if next == nil {
			copy := *catalog
			next = &copy
			next.Storage = make(map[ids.ObjectAddress]StorageChange, len(catalog.Storage))
			for a, entry := range catalog.Storage {
				next.Storage[a] = entry
			}
		}
		shape.Snapshot, shape.HasSnapshot = versions, true
		next.Storage[address] = shape
	}
	if next == nil {
		return catalog, nil
	}
	return next, nil
}

// ProjectColumnShapeRootsInput carries the arguments of ProjectColumnShapeRoots.
type ProjectColumnShapeRootsInput struct {
	Stable         bool
	Old            *catalog.Relation
	Next           *catalog.Relation
	Store          *storage.Relation
	Shape          StorageChange
	Snapshot       visibility.Root
	SnapshotExists bool
	Writes         []storage.RowVersion
	Deletes        *visibility.PrivateDeletes
}

// ProjectColumnShapeRoots projects a column shape change through committed
// storage, the statement's private writes and deletes and, for a stable
// snapshot, the retained snapshot root.
func ProjectColumnShapeRoots(ctx context.Context, in ProjectColumnShapeRootsInput) (StorageChange, []storage.RowVersion, *visibility.PrivateDeletes, error) {
	shape := in.Shape
	writes := in.Writes
	deletes := in.Deletes
	if slices.Equal(in.Old.Attributes, in.Next.Attributes) {
		shape.Relation = in.Next
		return shape, writes, deletes, nil
	}
	if in.Store.Generation == ^uint64(0) {
		return shape, nil, nil, fmt.Errorf("stuntgres: storage generation exhausted")
	}
	shape.Shape.Fills = maps.Clone(shape.Shape.Fills)
	for attribute := range shape.Shape.Fills {
		if !in.Next.HasAttribute(attribute) {
			delete(shape.Shape.Fills, attribute)
		}
	}
	projection, err := NewColumnProjection(in.Old, in.Next, shape.Shape.Fills)
	if err != nil {
		return shape, nil, nil, err
	}
	versions, err := projection.Versions(ctx, in.Store.Versions)
	if err != nil {
		return shape, nil, nil, err
	}
	retained, err := projection.Predecessors(ctx, in.Store.Retained)
	if err != nil {
		return shape, nil, nil, err
	}
	discarded, err := projection.Predecessors(ctx, in.Store.Discarded)
	if err != nil {
		return shape, nil, nil, err
	}
	headers, err := storage.MapHeapHeaderRows(in.Store.Headers, func(row storage.RowVersion) (storage.RowVersion, bool, error) {
		mapped, err := projection.version(ctx, row)
		return mapped, true, err
	})
	if err != nil {
		return shape, nil, nil, err
	}
	replacement := *in.Store
	// Only consecutive TRUNCATE replacements share their bounded lineage.
	// Transporting physical tuple history does not preserve that authority.
	replacement.TruncateLineage = nil
	// A physical shape rewrite starts its own modeled visibility incarnation.
	replacement.Visibility = nil
	shape.Shape.PreservesVisibility = false
	replacement.Versions, replacement.Retained, replacement.Discarded, replacement.Headers = versions, retained, discarded, headers
	replacement.Generation++
	shape.Shape.Replacement = &replacement
	shape.Truncated = false
	writes, err = projection.Versions(ctx, writes)
	if err != nil {
		return shape, nil, nil, err
	}
	deletes = ProjectDeletions(deletes, shape.Shape.Replacement)
	if in.Stable && in.SnapshotExists && !shape.Shape.Rewritten {
		if slices.Equal(in.Snapshot.Relation.Attributes, in.Old.Attributes) {
			shape.Snapshot, err = projection.Versions(ctx, in.Snapshot.Versions)
		} else {
			shape.Snapshot, err = ProjectVersions(ctx, in.Snapshot.Versions, in.Snapshot.Relation, in.Next, shape.Shape.Fills)
		}
		if err != nil {
			return shape, nil, nil, err
		}
		shape.HasSnapshot = true
	}
	shape.Relation = in.Next
	return shape, writes, deletes, nil
}
