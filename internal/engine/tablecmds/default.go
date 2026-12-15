package tablecmds

import (
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/engine/stored"
)

// bindingRoles is the binding host's captured role read of an authority, for
// the ACL output of a rendered column default.
type bindingRoles interface {
	Roles(analyze.Authority) authorization.Read
}

var _ bindingRoles = (*core.BindingHost)(nil)

func bindCreateDefaults(b *analyze.Binder, columns []catalog.Column, declarations []analyze.ColumnDeclaration) (map[int32]catalog.ColumnDefault, error) {
	var defaults map[int32]catalog.ColumnDefault
	auth, err := b.BindingAuthorization()
	if err != nil {
		return nil, err
	}
	view := auth.ReadCatalog()
	for slot := range declarations {
		raw := declarations[slot].DefaultExpr
		if raw == nil {
			continue
		}
		node, err := b.BindColumnDefault(raw, columns[slot])
		if err != nil {
			return nil, err
		}
		if stored.OmitColumnDefault(view, node, columns[slot].Usage) {
			continue
		}
		definition := catalog.ColumnDefault{Expression: node}
		_, err = (stored.ScalarRenderer{
			Definition:             b.DefinitionReader(),
			ACLOutput:              regobj.ACLItemOutput{CatalogOwner: b.Host.CatalogOwner(), Roles: b.Host.(bindingRoles).Roles(auth)},
			Dependencies:           &definition.Dependencies,
			CommentSnapshot:        &definition.CatalogSnapshot,
			CatalogAliasReferences: &definition.CatalogAliasReferences,
		}).SQL(
			b.Ctx,
			view,
			node,
		)
		if err != nil {
			return nil, err
		}
		if defaults == nil {
			defaults = make(map[int32]catalog.ColumnDefault)
		}
		defaults[int32(slot+1)] = definition
	}
	return defaults, nil
}
