package analyze

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func (b *Binder) releaseSubLinkParam(index int, usage sqltype.Usage) (*sqltype.NodeTreePayload, error) {
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeParam, sqltype.NodeTreeInt(2), sqltype.NodeTreeInt(int64(index)),
		sqltype.NodeTreeType(usage.Type), sqltype.NodeTreeInt(int64(usage.Typmod)), sqltype.NodeTreeUint(uint64(usage.Collation.ID)), sqltype.NodeTreeLocation())
}

func (b *Binder) releaseSubLink(raw parser.SubqueryExpr, query *sqltype.NodeTreePayload, comparisons []plan.ComparisonExpr) (*sqltype.NodeTreePayload, error) {
	if query == nil {
		return nil, nil
	}
	kind := [...]int64{4, 0, 2, 1, 3, 6}[raw.Kind]
	var test, name *sqltype.NodeTreePayload
	if len(comparisons) != 0 {
		var err error
		name, err = releaseNames(raw.Operator.Parts)
		if err != nil {
			return nil, err
		}
		test, err = b.releaseRowComparison(raw.Operator.Parts[len(raw.Operator.Parts)-1].Text, comparisons)
		if err != nil || test == nil {
			return nil, err
		}
	}
	root, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeSubLink, sqltype.NodeTreeInt(kind), sqltype.NodeTreeInt(0),
		sqltype.NodeTreeChild(test), sqltype.NodeTreeChild(name), sqltype.NodeTreeChild(query), sqltype.NodeTreeLocation())
	if err != nil || !raw.Negate {
		return root, err
	}
	return releaseBoolean(2, root)
}

func releaseNames(names []parser.Identifier) (*sqltype.NodeTreePayload, error) {
	roots := make([]*sqltype.NodeTreePayload, len(names))
	for i, name := range names {
		var err error
		roots[i], err = sqltype.NewNodeTreeString(name.Text)
		if err != nil {
			return nil, err
		}
	}
	return sqltype.NewNodeTreeList(roots...)
}

func releaseBoolean(op uint8, roots ...*sqltype.NodeTreePayload) (*sqltype.NodeTreePayload, error) {
	for _, root := range roots {
		if root == nil {
			return nil, nil
		}
	}
	list, err := sqltype.NewNodeTreeList(roots...)
	if err != nil {
		return nil, err
	}
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeBoolExpr, sqltype.NodeTreeBoolOperator(op), sqltype.NodeTreeChild(list), sqltype.NodeTreeLocation())
}

func (b *Binder) releaseRowComparison(name string, pairs []plan.ComparisonExpr) (*sqltype.NodeTreePayload, error) {
	switch len(pairs) {
	case 0:
		typ := b.Type(sqltype.Bool)
		return sqltype.NewNodeTreeConst(b.Ctx, typ.Usage(), sqltype.Boolean(typ, name == "IS NOT DISTINCT FROM"))
	case 1:
		if name != "IS DISTINCT FROM" && name != "IS NOT DISTINCT FROM" {
			return pairs[0].Info.ReleaseTree, nil
		}
	}
	switch name {
	case "=", "<>", "!=", "IS DISTINCT FROM", "IS NOT DISTINCT FROM":
		roots := make([]*sqltype.NodeTreePayload, len(pairs))
		for i, pair := range pairs {
			root := pair.Info.ReleaseTree
			if name == "IS DISTINCT FROM" || name == "IS NOT DISTINCT FROM" {
				var err error
				procedure, _ := pair.Info.RoutineReference.(*catalog.Procedure)
				collation, conflict := pair.Predicate.InputCollation()
				if conflict {
					collation.ID = 0
				}
				root, err = b.captureSelectedOperator(sqltype.NodeTreeDistinctExpr, pair.Info, procedure, "=", collation.ID, pair.Left, pair.Right)
				if err != nil {
					return nil, err
				}
			}
			roots[i] = root
		}
		var root *sqltype.NodeTreePayload
		var err error
		if len(roots) == 1 {
			root = roots[0]
		} else {
			var op uint8
			if name != "=" {
				op = 1
			}
			root, err = releaseBoolean(op, roots...)
		}
		if err != nil || name != "IS NOT DISTINCT FROM" {
			return root, err
		}
		return releaseBoolean(2, root)
	}
	var strategy int16
	switch name {
	case "<":
		strategy = 1
	case "<=":
		strategy = 2
	case ">=":
		strategy = 4
	case ">":
		strategy = 5
	}
	operators := make([]uint32, len(pairs))
	families := make([]uint32, len(pairs))
	collations := make([]uint32, len(pairs))
	left := make([]*sqltype.NodeTreePayload, len(pairs))
	right := make([]*sqltype.NodeTreePayload, len(pairs))
	view := b.BindingCatalog()
	for i, pair := range pairs {
		left[i], right[i] = plan.ExpressionNodeTree(pair.Left), plan.ExpressionNodeTree(pair.Right)
		if left[i] == nil || right[i] == nil || strategy == 0 {
			return nil, nil
		}
		procedure, _ := pair.Info.RoutineReference.(*catalog.Procedure)
		operator, err := b.selectedOperatorForRoutine(procedure, name)
		if err != nil {
			return nil, err
		}
		if operator == nil {
			return nil, nil
		}
		operators[i] = uint32(operator.Address().ObjectID)
		for address, descriptor := range view.Descriptors() {
			if address.ClassID != ids.AccessMethodOperatorClassID {
				continue
			}
			member, ok := descriptor.(*catalog.OperatorFamilyOperator)
			// get_op_btree_interpretation reads the family-sorted operator
			// membership index; make_row_comparison_op uses the first match.
			if ok && member.Operator == operator.Address().ObjectID && member.Method == 403 && member.Number == strategy &&
				(families[i] == 0 || uint32(member.Family) < families[i]) {
				families[i] = uint32(member.Family)
			}
		}
		if families[i] == 0 {
			return nil, nil
		}
		if collation, conflict := pair.Predicate.InputCollation(); !conflict {
			collations[i] = collation.ID
		}
	}
	largs, err := sqltype.NewNodeTreeList(left...)
	if err != nil {
		return nil, err
	}
	rargs, err := sqltype.NewNodeTreeList(right...)
	if err != nil {
		return nil, err
	}
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeRowCompareExpr, sqltype.NodeTreeInt(int64(strategy)),
		sqltype.NodeTreeChild(sqltype.NewNodeTreeOidList(operators...)), sqltype.NodeTreeChild(sqltype.NewNodeTreeOidList(families...)),
		sqltype.NodeTreeChild(sqltype.NewNodeTreeOidList(collations...)), sqltype.NodeTreeChild(largs), sqltype.NodeTreeChild(rargs))
}

func (b *Binder) releaseConditional(kind parser.ConditionalKind, info expr.Info, routine *catalog.Procedure, args []expr.Expr) (*sqltype.NodeTreePayload, error) {
	if !b.capturesReleaseScalar() {
		return nil, nil
	}
	list, err := releaseArguments(args...)
	if err != nil || list == nil {
		return nil, err
	}
	collation := sqltype.NodeTreeUint(uint64(releaseInputCollation(info)))
	switch kind {
	case parser.Coalesce:
		return sqltype.NewNodeTreeNode(sqltype.NodeTreeCoalesceExpr, sqltype.NodeTreeType(info.Usage.Type), collation,
			sqltype.NodeTreeChild(list), sqltype.NodeTreeLocation())
	case parser.Greatest, parser.Least:
		var op int64
		if kind == parser.Least {
			op = 1
		}
		return sqltype.NewNodeTreeNode(sqltype.NodeTreeMinMaxExpr, sqltype.NodeTreeType(info.Usage.Type), collation,
			collation, sqltype.NodeTreeInt(op), sqltype.NodeTreeChild(list), sqltype.NodeTreeLocation())
	case parser.NullIf:
		operator, err := b.selectedOperatorForRoutine(routine, "=")
		if err != nil {
			return nil, err
		}
		return releaseOperator(sqltype.NodeTreeNullIfExpr, info, operator, b.releaseArgumentCollation(args), list)
	}
	return nil, nil
}

func (b *Binder) releaseCase(info expr.Info, test, otherwise expr.Expr, arms []plan.CaseBranch) (*sqltype.NodeTreePayload, error) {
	testRoot, otherwiseRoot := plan.ExpressionNodeTree(test), plan.ExpressionNodeTree(otherwise)
	if otherwiseRoot == nil || test != nil && testRoot == nil {
		return nil, nil
	}
	released := make([]*sqltype.NodeTreePayload, len(arms))
	for i, arm := range arms {
		condition := plan.ExpressionNodeTree(arm.Condition)
		result := plan.ExpressionNodeTree(arm.Result)
		if condition == nil || result == nil {
			return nil, nil
		}
		var err error
		if test != nil {
			collation, conflict := arm.Equality.InputCollation()
			if conflict {
				collation.ID = 0
			}
			condition, err = b.captureSelectedOperator(sqltype.NodeTreeOpExpr, expr.Info{Usage: b.Type(sqltype.Bool).Usage()},
				arm.Routine, "=", collation.ID, arm.Test, arm.Condition)
			if err != nil || condition == nil {
				return nil, err
			}
		}
		released[i], err = sqltype.NewNodeTreeNode(sqltype.NodeTreeCaseWhen, sqltype.NodeTreeChild(condition), sqltype.NodeTreeChild(result), sqltype.NodeTreeLocation())
		if err != nil {
			return nil, err
		}
	}
	list, err := sqltype.NewNodeTreeList(released...)
	if err != nil {
		return nil, err
	}
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeCaseExpr, sqltype.NodeTreeType(info.Usage.Type), sqltype.NodeTreeUint(uint64(releaseInputCollation(info))),
		sqltype.NodeTreeChild(testRoot), sqltype.NodeTreeChild(list), sqltype.NodeTreeChild(otherwiseRoot), sqltype.NodeTreeLocation())
}
