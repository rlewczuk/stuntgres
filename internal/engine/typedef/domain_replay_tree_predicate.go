package typedef

import (
	"context"

	"stuntgres/internal/engine/ids"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func restoreTreePredicate(env *DomainReplayEnv, owner string, p *DomainReplayPredicate, root *sqltype.NodeTreePayload) (sqltype.StructuralTree, error) {
	if env.Predicate == nil {
		return nil, badDomainReplayTree()
	}
	address, err := p.Relation.resolve(env.Catalog, env.Roles, ids.RelationClassID)
	if err != nil {
		return nil, err
	}
	relation, ok := env.Catalog.Relation(address)
	if !ok {
		return nil, badDomainReplayTree()
	}
	statements, err := parser.ParseWithOptions("SELECT "+p.Expression, parser.Options{Context: env.Context, StandardConformingStrings: true})
	if err != nil {
		return nil, err
	}
	if len(statements) != 1 {
		return nil, badDomainReplayTree()
	}
	selectStmt, ok := statements[0].(*parser.Select)
	if !ok || !domainReplayScalarSelect(selectStmt) {
		return nil, badDomainReplayTree()
	}
	carrier, err := env.Predicate(owner, relation, p.Event, selectStmt.Targets[0], root)
	if err != nil {
		return nil, err
	}
	if carrier == nil {
		return nil, badDomainReplayTree()
	}
	return carrier, env.Context.Err()
}

// ReownDomainReplayTree joins transport-owned nested values to the published
// destination. It never rewrites an ordinary acquired tree or grouping key.
func ReownDomainReplayTree(ctx context.Context, value sqltype.Value, reown func(*sqltype.NodeTreePayload, sqltype.StructuralTree) (*sqltype.NodeTreePayload, sqltype.StructuralTree, error)) (sqltype.Value, error) {
	if err := ctx.Err(); err != nil {
		return sqltype.Value{}, err
	}
	d := value.Type()
	if value.IsNull() || d == nil {
		return value, nil
	}
	if d.IsDomain() {
		if !DomainReplayTreeType(d) {
			return value, nil
		}
		base, err := value.BaseValue()
		if err != nil {
			return sqltype.Value{}, err
		}
		mapped, err := ReownDomainReplayTree(ctx, base, reown)
		if err != nil || mapped == base {
			return value, err
		}
		return d.Wrap(mapped)
	}
	if d.ID() == sqltype.PgNodeTree {
		if value.ExactNodeTree() == nil {
			return value, nil
		}
		tree, err := value.Tree()
		if err != nil {
			return sqltype.Value{}, err
		}
		carrier, ok := tree.(replayedDomainTree)
		if !ok {
			return value, nil
		}
		root, contextual, err := reown(carrier.root, carrier.presentation.Contextual)
		if err != nil {
			return sqltype.Value{}, err
		}
		if root == carrier.root && carrier.presentation.Contextual == nil && contextual == nil {
			return value, nil
		}
		carrier.root, carrier.presentation.Contextual = root, contextual
		return sqltype.Tree(d, carrier)
	}
	if !DomainReplayTreeType(d) {
		return value, nil
	}
	mapValue := func(v sqltype.Value, _ *sqltype.Descriptor) (sqltype.Value, error) {
		return ReownDomainReplayTree(ctx, v, reown)
	}
	if d.IsArray() {
		return value.MapArray(d, mapValue)
	}
	return value.MapComposite(d, mapValue)
}

// DomainReplayTreeType is a descriptor-only test for array/composite walks.
func DomainReplayTreeType(d *sqltype.Descriptor) bool {
	if d == nil {
		return false
	}
	d = d.BaseType()
	if d.ID() == sqltype.PgNodeTree {
		return true
	}
	if d.IsArray() {
		return DomainReplayTreeType(d.Element())
	}
	for i := range d.CompositeLen() {
		if DomainReplayTreeType(d.CompositeMember(i).Usage.Type) {
			return true
		}
	}
	return false
}
