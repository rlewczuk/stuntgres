package extension

import (
	"context"
	"fmt"
	"strconv"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/sqltype"
)

// declarationBodyRemapper belongs to one existing descriptor transfer. Both
// canonical installation snapshots and actual descriptors use the same memo.
// No lookup through replacement live owners, SQL or cached sizes participates.
func declarationBodyRemapper(ctx context.Context, mapping map[ids.ObjectAddress]ids.ObjectAddress, types func(*sqltype.Descriptor) *sqltype.Descriptor) func(sqltype.StructuralTree) (sqltype.StructuralTree, error) {
	memo := make(map[sqltype.StructuralTree]sqltype.StructuralTree)
	address := func(class ids.OID, id uint32) uint32 {
		if next, ok := mapping[ids.ObjectAddress{ClassID: class, ObjectID: ids.OID(id)}]; ok {
			return uint32(next.ObjectID)
		}
		return id
	}
	identity := func(_ context.Context, kind sqltype.NodeTreeIdentityKind, id uint32) (uint32, error) {
		var class ids.OID
		switch kind {
		case sqltype.NodeTreeIdentityType:
			class = ids.TypeClassID
		case sqltype.NodeTreeIdentityCollation:
			class = ids.CollationClassID
		case sqltype.NodeTreeIdentityRoutine:
			class = ids.ProcedureClassID
		case sqltype.NodeTreeIdentityOperator:
			class = ids.OperatorClassID
		case sqltype.NodeTreeIdentityOperatorFamily:
			class = ids.OperatorFamilyClassID
		case sqltype.NodeTreeIdentityOperatorClass:
			class = ids.OperatorClassCatalogID
		case sqltype.NodeTreeIdentityRelation:
			class = ids.RelationClassID
		case sqltype.NodeTreeIdentityRole:
			class = ids.RoleClassID
		case sqltype.NodeTreeIdentityConstraint:
			class = 2606
		default:
			return 0, fmt.Errorf("stuntgres: unknown declaration identity kind")
		}
		return address(class, id), nil
	}
	model := sqltype.NodeTreeRemapper{Identity: identity, Type: func(ctx context.Context, d *sqltype.Descriptor) (*sqltype.Descriptor, error) {
		return types(d), ctx.Err()
	}, Const: func(ctx context.Context, original *sqltype.NodeTreePayload, usage sqltype.Usage, value sqltype.Value) (*sqltype.NodeTreePayload, error) {
		target := types(usage.Type)
		mapped := value
		if target != usage.Type {
			var err error
			mapped, err = value.Retag(target)
			if err != nil {
				return nil, err
			}
		}
		// These declaration-only inventories contain scalar builtin literals and
		// the two genuine catalog-alias Consts. Alias identities remain typed datums.
		if !value.IsNull() {
			switch usage.Type.ID() {
			case sqltype.Regclass:
				old, err := value.ClassOID()
				if err != nil {
					return nil, err
				}
				next := address(ids.RelationClassID, old)
				if next != old {
					mapped = sqltype.String(target, strconv.FormatUint(uint64(next), 10))
				}
			case sqltype.Regnamespace:
				old, err := value.ObjectOID()
				if err != nil {
					return nil, err
				}
				next := address(ids.NamespaceClassID, old)
				if next != old {
					mapped, err = sqltype.RegObjectValue(target, next)
					if err != nil {
						return nil, err
					}
				}
			}
		}
		usage.Type = target
		usage.Collation.ID = address(ids.CollationClassID, usage.Collation.ID)
		return original.RemapConst(ctx, usage, mapped)
	}}
	return func(tree sqltype.StructuralTree) (sqltype.StructuralTree, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if tree == nil {
			return nil, nil
		}
		if _, ok := proc.RoutineDeclarationRecipe(tree); !ok {
			return nil, fmt.Errorf("stuntgres: foreign declaration owner during remap")
		}
		if next, ok := memo[tree]; ok {
			return next, nil
		}
		next, err := proc.RemapRoutineDeclaration(ctx, tree, model)
		if err != nil {
			return nil, err
		}
		memo[tree] = next
		return next, nil
	}
}

func remapDeclarationBody(d catalog.Descriptor, body func(sqltype.StructuralTree) (sqltype.StructuralTree, error)) (catalog.Descriptor, error) {
	p, ok := d.(*catalog.Procedure)
	if !ok || p.DeclarationBody == nil {
		return d, nil
	}
	tree, err := body(p.DeclarationBody)
	if err != nil {
		return nil, err
	}
	if tree == p.DeclarationBody {
		return d, nil
	}
	clone := *p
	clone.DeclarationBody = tree
	return &clone, nil
}
