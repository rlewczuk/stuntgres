package view

import (
	"fmt"
	"slices"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"

	"stuntgres/internal/sqlstate"
)

func MaterializedRefreshAccess(view access.View, env access.Environment, ref ids.ObjectRef) error {
	d, ok := view.Catalog.Relation(ref.Address)
	if !ok || ref.Domain() != view.CatalogOwner.Domain || ref.Epoch != view.Catalog.Epoch() {
		return ids.ErrCatalogReplaced
	}
	if d.RelationKind != catalog.TableRelation && d.RelationKind != catalog.PartitionedRelation && d.RelationKind != catalog.MaterializedViewRelation {
		return sqlstate.New("42809", fmt.Sprintf(`"%s" is not a table or materialized view`, d.Name()))
	}
	if err := view.Check(env, access.Requirement{Object: ref, Privileges: authorization.MaintainPrivilege}); err != nil {
		return err
	}
	if d.RelationKind != catalog.MaterializedViewRelation {
		return sqlstate.New("0A000", fmt.Sprintf(`"%s" is not a materialized view`, d.Name()))
	}
	return nil
}

// A preceding refresh changes rows/population/revision, not defining authority.
// Capture its new store only at target grant; never retry name resolution.
func MaterializedRefreshCompatible(old, current *catalog.Relation) bool {
	return current != nil && current.RelationKind == catalog.MaterializedViewRelation &&
		catalog.RelationDefiningAuthorityCompatible(old, current)
}

type MaterializedReplacement struct {
	Original    *catalog.Relation
	Predecessor *storage.Relation
	Storage     *storage.Relation
	Generation  uint64
	Length      int
	Descriptor  *catalog.Relation
	Ends        *storage.DeletionRoot
	Concurrent  bool
	IndexCount  int
}

// MaterializedRefreshScope is the statement's REFRESH MATERIALIZED VIEW slot:
// the refresh flag, the captured source descriptors and their visibility data.
type MaterializedRefreshScope struct {
	Refresh bool
	// Definition pairs pre-cut export demand with the defining authority
	// checked at target grant. It is not a source/data authorization.
	Definition  *catalog.Relation
	ExportRoots bool
	Sources     []catalog.Descriptor
	SourceView  *visibility.Data
}

// Clone returns an independent copy for a PL/pgSQL exception checkpoint.
func (s *MaterializedRefreshScope) Clone() *MaterializedRefreshScope {
	if s == nil {
		return nil
	}
	owned := *s
	owned.Sources = slices.Clone(owned.Sources)
	return &owned
}
