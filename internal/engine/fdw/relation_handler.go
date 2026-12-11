package fdw

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/settings"
)

// RelationIsPostgresFDW reports whether relation's wrapper declares the stock
// postgres_fdw handler without raising a missing-handler error.
func RelationIsPostgresFDW(read catalog.Read, relation *catalog.Relation) (bool, error) {
	if relation.Foreign == nil {
		return false, ids.ErrCatalogReplaced
	}
	server, ok := read.Foreign(relation.Foreign.Server)
	if !ok {
		return false, ids.ErrCatalogReplaced
	}
	wrapper, ok := read.Foreign(server.Wrapper)
	if !ok {
		return false, ids.ErrCatalogReplaced
	}
	if wrapper.Handler == (ids.ObjectAddress{}) {
		return false, nil
	}
	procedure, ok := read.Procedure(wrapper.Handler)
	if !ok {
		return false, ids.ErrCatalogReplaced
	}
	return extension.StockPostgresFDW.SupportsHandler(procedure), nil
}

// RelationHandler admits an actual foreign occurrence without entering a provider.
// Capability inquiries and executable ACL fences share HandlerFor's policy.
func RelationHandler(read catalog.Read, relation *catalog.Relation, restricted settings.RestrictedRelationKinds) (*catalog.ForeignProcedure, error) {
	if relation.Foreign == nil {
		return nil, ids.ErrCatalogReplaced
	}
	server, ok := read.Foreign(relation.Foreign.Server)
	if !ok {
		return nil, ids.ErrCatalogReplaced
	}
	wrapper, ok := read.Foreign(server.Wrapper)
	if !ok {
		return nil, ids.ErrCatalogReplaced
	}
	return HandlerFor(read, wrapper, restricted)
}
