package analyze

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// releaseConst captures an analyzed Const. A reg* leaf that names no object of
// the binding catalog is recorded as a plain number, so that no later replay or
// remap can take an equal destination OID for the object it never named.
func (b *Binder) releaseConst(usage sqltype.Usage, value sqltype.Value) (*sqltype.NodeTreePayload, error) {
	if !b.capturesReleaseScalar() {
		return nil, nil
	}
	root, err := sqltype.NewNodeTreeConst(b.Ctx, usage, value)
	if err != nil || !catalog.ContainsAliasLeaf(usage.Type) {
		return root, err
	}
	auth, err := b.BindingAuthorization()
	if err != nil {
		return nil, err
	}
	var role func(ids.OID) bool
	if roles, ok := auth.(interface{ RoleExists(ids.OID) bool }); ok {
		role = roles.RoleExists
	}
	unowned, err := catalog.UnownedAliasLeaves(auth.ReadCatalog(), b.Host.BindingDefinition(auth), role, value)
	if err != nil {
		return nil, err
	}
	return root.WithUnownedAliases(unowned...)
}

// releaseParam captures a declared input of a stored routine body.
func (b *Binder) releaseParam(usage sqltype.Usage, number int) (*sqltype.NodeTreePayload, error) {
	if !b.capturesReleaseScalar() {
		return nil, nil
	}
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeParam,
		sqltype.NodeTreeInt(0), sqltype.NodeTreeInt(int64(number)), sqltype.NodeTreeType(usage.Type),
		sqltype.NodeTreeInt(int64(usage.Typmod)), sqltype.NodeTreeUint(uint64(usage.Collation.ID)), sqltype.NodeTreeLocation())
}
