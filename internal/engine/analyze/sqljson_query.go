package analyze

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func (b *Binder) bindSQLJSONArrayQuery(raw parser.SQLJSONExpr) (expr.Expr, error) {
	if raw.Kind != parser.SQLJSONExprKindJSONArray {
		return nil, expr.ErrorAt("42601", "syntax error at or near \"SELECT\"", raw.Pos)
	}
	bound, err := b.bindSubquery(parser.SubqueryExpr{Kind: parser.SubqueryScalar, Query: raw.Query, Pos: raw.Pos})
	if err != nil {
		return nil, err
	}
	query := bound.(plan.SubqueryExpr)
	project := query.QueryPlan.Root.(*plan.ProjectNode)
	column := b.Info(query.Usage, raw.Pos, expr.Properties{RowDependent: true})
	column.ReleaseTree, err = releaseRangeVar(1, 1, query.Usage)
	if err != nil {
		return nil, err
	}
	arg := expr.Expr(plan.ColumnExpr{Info: column, Scope: 1, Frame: project.Frame, Slot: 0})
	input := arg
	var format *parser.JSONFormat
	if len(raw.Formats) > 0 {
		format = raw.Formats[0]
	}
	arg, err = functions.SQLJSONInput(b, arg, format, false, false)
	if err != nil {
		return nil, err
	}
	id := sqltype.JSON
	if arg.ResultUsage().Type.ID() == sqltype.JSONB {
		id = sqltype.JSONB
	}
	var returning sqltype.Usage
	if raw.Returning != nil {
		returning, err = functions.SQLJSONReturningType(b, *raw.Returning)
		if err != nil {
			return nil, err
		}
		id = sqltype.JSON
		if returning.Type.ID() == sqltype.JSONB {
			id = sqltype.JSONB
		}
	}
	if raw.Output != nil {
		id = sqltype.JSON
	}
	if err := functions.ValidateJSONOutputFormat(returning, raw.Output); err != nil {
		return nil, err
	}
	usage := b.Type(id).Usage()
	jsonArrayAggregatePlan, err := sqltype.BindJSONArrayAggregate(arg.ResultUsage(), usage, true)
	if err != nil {
		return nil, err
	}
	query.JSONArray = &plan.SQLJSONArrayQuery{Raw: raw, Input: arg, Plan: jsonArrayAggregatePlan}
	query.Usage = usage
	query.Info.ReleaseTree, err = b.releaseJSONArrayQuery(raw, query.QueryPlan.ReleaseTree, input, arg, usage, returning, format)
	if err != nil {
		return nil, err
	}
	if returning.Type == nil {
		return query, nil
	}
	coercion, err := functions.JSONReturningCoercion(usage, returning, raw.Output)
	if err != nil {
		return nil, err
	}
	info, err := b.coercionInfo(b.Info(returning, raw.Pos, CoercionProperties(query, coercion)), query)
	if err != nil {
		return nil, err
	}
	info.ReleaseTree = query.Info.ReleaseTree
	return plan.CoercionExpr{Info: info, Child: query, Plan: coercion, Mode: sqltype.Assignment}, nil
}

// JSON_ARRAY(query) analyzes as a scalar SubLink whose synthetic SELECT
// aggregates the checked query through a single q(a) range table entry.
func (b *Binder) releaseJSONArrayQuery(raw parser.SQLJSONExpr, source *sqltype.NodeTreePayload, input, argument expr.Expr, usage, returning sqltype.Usage, format *parser.JSONFormat) (*sqltype.NodeTreePayload, error) {
	if source == nil {
		return nil, nil
	}
	source, err := sqltype.InsertNodeTreeQueryLevel(b.Ctx, source)
	if err != nil {
		return nil, err
	}
	root := plan.ExpressionNodeTree(input)
	argumentUsage := argument.ResultUsage()
	if format != nil && input.ResultUsage().Type != argumentUsage.Type {
		root, err = functions.CaptureFormattedJSONArgument(b, input, argumentUsage, format)
		if err != nil {
			return nil, err
		}
	}
	args, err := freezeReleaseTargets([]releaseTarget{{root: root, expression: input}})
	if err != nil {
		return nil, err
	}
	types, err := sqltype.NewNodeTreeTypeList(argumentUsage.Type)
	if err != nil {
		return nil, err
	}
	oid := uint32(3175) // json_agg
	if raw.Absent {
		oid = 6276 // json_agg_strict
	}
	if usage.Type.ID() == sqltype.JSONB {
		oid = 3267 // jsonb_agg
		if raw.Absent {
			oid = 6284 // jsonb_agg_strict
		}
	}
	agg, err := releaseAggref(oid, usage, argumentUsage.Collation.ID, types, nil, args, nil, nil, nil, false, false, 'n', 0)
	if err != nil {
		return nil, err
	}
	constructor, err := functions.CaptureJSONConstructor(b, 4, nil, agg, usage, returning, raw.Output, raw.Absent, false)
	if err != nil {
		return nil, err
	}
	target, err := freezeReleaseTargets([]releaseTarget{{root: constructor, name: "json_arrayagg"}})
	if err != nil {
		return nil, err
	}
	aliased := queryReleaseRTE{kind: sqltype.NodeTreeSubqueryRTE, name: "q", alias: "q", columns: []string{"a"}, aliasColumns: []string{"a"}, subquery: source, inFrom: true}
	rte, err := aliased.freeze(0)
	if err != nil {
		return nil, err
	}
	table, err := sqltype.NewNodeTreeList(rte)
	if err != nil {
		return nil, err
	}
	ref, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeRangeTblRef, sqltype.NodeTreeInt(1))
	if err != nil {
		return nil, err
	}
	from, err := sqltype.NewNodeTreeList(ref)
	if err != nil {
		return nil, err
	}
	join, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeFromExpr, sqltype.NodeTreeChild(from), sqltype.NodeTreeChild(nil))
	if err != nil {
		return nil, err
	}
	query, err := (sqltype.NodeTreeQueryFields{CommandType: 1, CanSetTag: true, HasAggs: true, RTable: table, JoinTree: join, TargetList: target}).Freeze()
	if err != nil {
		return nil, err
	}
	return b.releaseSubLink(parser.SubqueryExpr{Kind: parser.SubqueryScalar}, query, nil)
}
