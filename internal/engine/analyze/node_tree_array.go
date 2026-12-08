package analyze

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

func releaseArray(usage sqltype.Usage, multidimensional bool, elements ...expr.Expr) (*sqltype.NodeTreePayload, error) {
	list, err := releaseArguments(elements...)
	if err != nil || list == nil {
		return nil, err
	}
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeArrayExpr, sqltype.NodeTreeType(usage.Type),
		sqltype.NodeTreeUint(uint64(usage.Collation.ID)), sqltype.NodeTreeType(usage.Type.Element()),
		sqltype.NodeTreeChild(list), sqltype.NodeTreeBool(multidimensional),
		sqltype.NodeTreeLocation(), sqltype.NodeTreeLocation(), sqltype.NodeTreeLocation())
}

// releaseCommonArray builds an IN list over its common element type and
// coerces the whole array to the selected operator's input.
func (b *Binder) releaseCommonArray(usage sqltype.Usage, element *sqltype.Descriptor, items []expr.Expr) (*sqltype.NodeTreePayload, error) {
	array, ok := b.ArrayType(element)
	if !ok || array == usage.Type {
		return releaseArray(usage, false, items...)
	}
	source := usage
	source.Type = array
	root, err := releaseArray(source, false, items...)
	if err != nil || root == nil {
		return nil, err
	}
	selected, err := sqltype.PlanCoercion(source, usage, sqltype.Implicit)
	if err != nil {
		return nil, err
	}
	return b.releaseNativeCast(root, source, usage, selected, sqltype.Implicit)
}

func (b *Binder) releaseSubscript(container, result sqltype.Usage, base, assigned *sqltype.NodeTreePayload, subs []plan.BoundArraySubscript, slice bool) (*sqltype.NodeTreePayload, error) {
	if base == nil {
		return nil, nil
	}
	upper := make([]*sqltype.NodeTreePayload, len(subs))
	var lower []*sqltype.NodeTreePayload
	if slice {
		lower = make([]*sqltype.NodeTreePayload, len(subs))
	}
	var implicitLower *sqltype.NodeTreePayload
	for i, subscript := range subs {
		if upper[i] = plan.ExpressionNodeTree(subscript.Upper); subscript.Upper != nil && upper[i] == nil {
			return nil, nil
		}
		if !slice {
			continue
		}
		if subscript.Slice {
			if lower[i] = plan.ExpressionNodeTree(subscript.Lower); subscript.Lower != nil && lower[i] == nil {
				return nil, nil
			}
			continue
		}
		if implicitLower == nil {
			var err error
			implicitLower, err = b.releaseInteger(sqltype.Int4, 1)
			if err != nil {
				return nil, err
			}
		}
		lower[i] = implicitLower
	}
	upperList, err := sqltype.NewNodeTreeList(upper...)
	if err != nil {
		return nil, err
	}
	lowerList, err := sqltype.NewNodeTreeList(lower...)
	if err != nil {
		return nil, err
	}
	element := sqltype.NodeTreeUint(0) // Only a type with an element type records one.
	if typ := container.Type.SubscriptElement(); typ != nil {
		element = sqltype.NodeTreeType(typ)
	}
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeSubscriptingRef, sqltype.NodeTreeType(container.Type),
		element, sqltype.NodeTreeType(result.Type),
		sqltype.NodeTreeInt(int64(result.Typmod)), sqltype.NodeTreeUint(uint64(result.Collation.ID)),
		sqltype.NodeTreeChild(upperList), sqltype.NodeTreeChild(lowerList), sqltype.NodeTreeChild(base), sqltype.NodeTreeChild(assigned))
}

func (b *Binder) releaseScalarArrayComparison(procedure *catalog.Procedure, name string, useOr bool, collation uint32, left expr.Expr, array *sqltype.NodeTreePayload) (*sqltype.NodeTreePayload, error) {
	if left := plan.ExpressionNodeTree(left); left != nil && array != nil {
		selected, err := b.selectedOperatorForRoutine(procedure, name)
		if err != nil {
			return nil, err
		}
		if selected == nil {
			return nil, nil
		}
		args, err := sqltype.NewNodeTreeList(left, array)
		if err != nil {
			return nil, err
		}
		return sqltype.NewNodeTreeNode(sqltype.NodeTreeScalarArrayOpExpr,
			sqltype.NodeTreeUint(uint64(selected.Address().ObjectID)), sqltype.NodeTreeUint(uint64(selected.Function)),
			sqltype.NodeTreeUint(0), sqltype.NodeTreeUint(0), sqltype.NodeTreeBool(useOr), sqltype.NodeTreeUint(uint64(collation)),
			sqltype.NodeTreeChild(args), sqltype.NodeTreeLocation())
	}
	return nil, nil
}

func (b *Binder) releaseInteger(id sqltype.ID, n int64) (*sqltype.NodeTreePayload, error) {
	typ := b.Type(id)
	value, err := sqltype.Integer(typ, n)
	if err != nil {
		return nil, err
	}
	return sqltype.NewNodeTreeConst(b.Ctx, typ.Usage(), value)
}
