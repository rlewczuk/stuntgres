package fdw

import (
	"context"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/settings"
)

func IsPostgresFDWHandler(handler *catalog.ForeignProcedure) bool {
	return extension.StockPostgresFDW.HandlerToken(handler)
}

func postgresUpdatable(view catalog.Read, relation *catalog.Relation) (bool, error) {
	server, ok := view.Foreign(relation.Foreign.Server)
	if !ok {
		return false, ids.ErrCatalogReplaced
	}
	for _, options := range [2][]catalog.ForeignOption{relation.Foreign.Options, server.Options} {
		for _, option := range options {
			if option.Name == "updatable" {
				return !strings.EqualFold(option.Value, "false") && !strings.EqualFold(option.Value, "off"), nil
			}
		}
	}
	return true, nil
}

// ViewModifyEvents reports the operations that an ordinary bound write could
// use. Neither the installed handler nor its options guarantee a connection.
func ViewModifyEvents(view catalog.Read, relation *catalog.Relation, restricted settings.RestrictedRelationKinds) (insert, update, remove bool, err error) {
	handler, err := RelationHandler(view, relation, restricted)
	if err != nil {
		return false, false, false, err
	}
	if IsPostgresFDWHandler(handler) {
		ok, err := postgresUpdatable(view, relation)
		return ok, ok, ok, err
	}
	_, insert = handler.Wrapper.(catalog.ForeignInserter)
	_, update = handler.Wrapper.(catalog.ForeignUpdater)
	_, remove = handler.Wrapper.(catalog.ForeignDeleter)
	return insert, update, remove, nil
}

// UpdatableEvents inspects actual registered capabilities without planning,
// opening a scan, checking row identity or calling application code.
func UpdatableEvents(ctx context.Context, view catalog.Read, relation *catalog.Relation, restricted settings.RestrictedRelationKinds) (bool, bool, error) {
	if err := ctx.Err(); err != nil {
		return false, false, err
	}
	if relation == nil || view.Get(relation.Address()) != relation || relation.Foreign == nil {
		return false, false, ids.ErrCatalogReplaced
	}
	_, update, remove, err := ViewModifyEvents(view, relation, restricted)
	if err != nil {
		return false, false, err
	}
	return update, remove, nil
}
