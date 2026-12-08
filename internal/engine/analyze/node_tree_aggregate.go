package analyze

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func (b *Binder) releaseAggregate(raw parser.AggregateExpr, call plan.AggregateCall, usage sqltype.Usage) (*sqltype.NodeTreePayload, error) {
	if call.Procedure == nil {
		return nil, nil
	}
	targets := make([]releaseTarget, len(call.Arguments))
	types := make([]*sqltype.Descriptor, 0, len(call.Direct)+len(call.Arguments))
	for _, argument := range call.Direct {
		if plan.ExpressionNodeTree(argument) == nil {
			return nil, nil
		}
		types = append(types, argument.ResultUsage().Type)
	}
	arguments := call.Arguments
	if call.Operation.Hypothetical() {
		arguments = make([]expr.Expr, len(call.Order))
		for i, key := range call.Order {
			arguments[i] = key.Expression
		}
		targets = make([]releaseTarget, len(arguments))
	}
	for i, argument := range arguments {
		root := plan.ExpressionNodeTree(argument)
		if root == nil {
			return nil, nil
		}
		if usage := argument.ResultUsage(); call.Operation.Hypothetical() && usage.Collation.ID != root.ResultCollation() && usage.Collation.ID != 0 {
			// Only the ordered input exposes the collation its pair selected.
			var err error
			if root, err = releaseDatumCast(root, usage, 2, 'b'); err != nil {
				return nil, err
			}
		}
		types = append(types, argument.ResultUsage().Type)
		targets[i] = releaseTarget{expression: argument, root: root}
	}
	order, targets, err := b.releaseSortClause(call.Order, targets)
	if err != nil {
		return nil, err
	}
	var distinct *sqltype.NodeTreePayload
	if raw.Distinct {
		keys := make([]plan.SortKey, 0, len(targets))
		keys = append(keys, call.Order...)
		for i, argument := range call.Arguments {
			keys = append(keys, plan.SortKey{Expression: argument, OutputOrdinal: i + 1})
		}
		distinct, targets, err = b.releaseSortClause(keys, targets)
		if err != nil {
			return nil, err
		}
	}
	args, err := freezeReleaseTargets(targets)
	if err != nil {
		return nil, err
	}
	direct, err := releaseArguments(call.Direct...)
	if err != nil || direct == nil {
		return nil, err
	}
	argtypes, err := sqltype.NewNodeTreeTypeList(types...)
	if err != nil {
		return nil, err
	}
	filter := plan.ExpressionNodeTree(call.Filter)
	if call.Filter != nil && filter == nil {
		return nil, nil
	}
	kind := byte('n')
	if definition := call.Procedure.Aggregate; definition != nil && definition.Definition.Kind != "" {
		kind = definition.Definition.Kind[0]
	} else if raw.Within {
		kind = 'o'
		if functions.HypotheticalSetName(raw.Name) {
			kind = 'h'
		}
	}
	owner, _ := b.Query.argumentQueryOwner(func(visit func(expr.Expr)) {
		inputs := call
		inputs.Direct = nil
		inputs.Expressions(func(child expr.Expr) { WalkQueryArgumentExpression(child, visit) })
	})
	_, level := b.QueryVarAt(QueryColumn{}, owner)
	inputCollation := b.releaseArgumentCollation(call.Arguments)
	return releaseAggref(uint32(call.Procedure.Address().ObjectID), usage, inputCollation, argtypes, direct, args, order, distinct, filter, raw.Star, raw.Variadic, kind, level)
}

func releaseAggref(oid uint32, usage sqltype.Usage, inputCollation uint32, argtypes, direct, args, order, distinct, filter *sqltype.NodeTreePayload, star, variadic bool, kind byte, level uint64) (*sqltype.NodeTreePayload, error) {
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeAggref, sqltype.NodeTreeUint(uint64(oid)), sqltype.NodeTreeType(usage.Type),
		sqltype.NodeTreeUint(uint64(usage.Collation.ID)), sqltype.NodeTreeUint(uint64(inputCollation)), sqltype.NodeTreeUint(0),
		sqltype.NodeTreeChild(argtypes), sqltype.NodeTreeChild(direct), sqltype.NodeTreeChild(args), sqltype.NodeTreeChild(order),
		sqltype.NodeTreeChild(distinct), sqltype.NodeTreeChild(filter), sqltype.NodeTreeBool(star), sqltype.NodeTreeBool(variadic),
		sqltype.NodeTreeChar(kind), sqltype.NodeTreeBool(false), sqltype.NodeTreeUint(level), sqltype.NodeTreeInt(0),
		sqltype.NodeTreeInt(-1), sqltype.NodeTreeInt(-1), sqltype.NodeTreeLocation())
}

func (b *Binder) releaseWindow(raw parser.AggregateExpr, call plan.WindowCall, usage sqltype.Usage, aggregate bool) (*sqltype.NodeTreePayload, error) {
	if call.Procedure == nil {
		return nil, nil
	}
	args := call.Arguments
	if len(args) == 0 && len(raw.Args) != 0 {
		actual := [...]expr.Expr{call.Argument, call.Ordinal, call.DefaultValue}
		args = actual[:len(raw.Args)]
	}
	list, err := releaseArguments(args...)
	if err != nil || list == nil {
		return nil, err
	}
	filter, err := b.releaseQueryScalar(call.Filter)
	if err != nil {
		return nil, err
	}
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeWindowFunc,
		sqltype.NodeTreeUint(uint64(call.Procedure.Address().ObjectID)), sqltype.NodeTreeType(usage.Type),
		sqltype.NodeTreeUint(uint64(usage.Collation.ID)), sqltype.NodeTreeUint(uint64(b.releaseArgumentCollation(args))),
		sqltype.NodeTreeChild(list), sqltype.NodeTreeChild(filter), sqltype.NodeTreeChild(nil),
		sqltype.NodeTreeUint(b.queryReleaseWindowRef(raw.Window)), sqltype.NodeTreeBool(raw.Star), sqltype.NodeTreeBool(aggregate), sqltype.NodeTreeLocation())
}

func (b *Binder) releaseGrouping(args []expr.Expr, refs []int32, owner uint32) (*sqltype.NodeTreePayload, error) {
	list, err := releaseArguments(args...)
	if err != nil || list == nil {
		return nil, err
	}
	_, level := b.QueryVarAt(QueryColumn{}, owner)
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeGroupingFunc, sqltype.NodeTreeChild(list), sqltype.NodeTreeChild(sqltype.NewNodeTreeIntList(refs...)),
		sqltype.NodeTreeChild(nil), sqltype.NodeTreeUint(level), sqltype.NodeTreeLocation())
}
