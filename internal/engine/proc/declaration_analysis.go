package proc

import (
	"fmt"
	"stuntgres/internal/sqltype"
)

// DeclarationAnalysis assembles the closed released declaration inventory. It
// never accepts SQL, a serialized fragment, a byte count or an executable plan.
// The first checked-model construction failure is retained until publication.
type DeclarationAnalysis struct {
	err error
	// Types is borrowed during producer construction, never retained in a payload.
	Types func(sqltype.ID) (*sqltype.Descriptor, bool)
}

func (a *DeclarationAnalysis) Err() error { return a.err }
func (a *DeclarationAnalysis) TypeField(id uint32) sqltype.NodeTreeField {
	if id == 0 {
		return sqltype.NodeTreeUint(0)
	}
	if a.Types != nil {
		if d, ok := a.Types(sqltype.ID(id)); ok && d != nil {
			return sqltype.NodeTreeType(d)
		}
	}
	if a.err == nil {
		a.err = fmt.Errorf("stuntgres: missing declaration type identity %d", id)
	}
	return sqltype.NodeTreeType(nil)
}
func (a *DeclarationAnalysis) Node(kind sqltype.NodeTreeKind, fields ...sqltype.NodeTreeField) *sqltype.NodeTreePayload {
	if a.err != nil {
		return nil
	}
	p, err := sqltype.NewNodeTreeNode(kind, fields...)
	if err != nil {
		a.err = err
	}
	return p
}
func (a *DeclarationAnalysis) List(children ...*sqltype.NodeTreePayload) *sqltype.NodeTreePayload {
	if a.err != nil {
		return nil
	}
	p, err := sqltype.NewNodeTreeList(children...)
	if err != nil {
		a.err = err
	}
	return p
}
func (a *DeclarationAnalysis) Strings(values ...string) *sqltype.NodeTreePayload {
	children := make([]*sqltype.NodeTreePayload, len(values))
	for i, value := range values {
		p, err := sqltype.NewNodeTreeString(value)
		if err != nil && a.err == nil {
			a.err = err
		}
		children[i] = p
	}
	return a.List(children...)
}
func (a *DeclarationAnalysis) Param(slot int, typ, collation uint32) *sqltype.NodeTreePayload {
	return a.Node(sqltype.NodeTreeParam, sqltype.NodeTreeInt(0), sqltype.NodeTreeInt(int64(slot)), a.TypeField(typ), sqltype.NodeTreeInt(-1), sqltype.NodeTreeUint(uint64(collation)), sqltype.NodeTreeLocation())
}
func (a *DeclarationAnalysis) Function(id, result, collation, input uint32, format int, set bool, args ...*sqltype.NodeTreePayload) *sqltype.NodeTreePayload {
	return a.Node(sqltype.NodeTreeFuncExpr, sqltype.NodeTreeUint(uint64(id)), a.TypeField(result), sqltype.NodeTreeBool(set), sqltype.NodeTreeBool(false), sqltype.NodeTreeInt(int64(format)), sqltype.NodeTreeUint(uint64(collation)), sqltype.NodeTreeUint(uint64(input)), sqltype.NodeTreeChild(a.List(args...)), sqltype.NodeTreeLocation())
}
func (a *DeclarationAnalysis) Operator(id, implementation, result, collation, input uint32, args ...*sqltype.NodeTreePayload) *sqltype.NodeTreePayload {
	return a.Node(sqltype.NodeTreeOpExpr, sqltype.NodeTreeUint(uint64(id)), sqltype.NodeTreeUint(uint64(implementation)), a.TypeField(result), sqltype.NodeTreeBool(false), sqltype.NodeTreeUint(uint64(collation)), sqltype.NodeTreeUint(uint64(input)), sqltype.NodeTreeChild(a.List(args...)), sqltype.NodeTreeLocation())
}
func (a *DeclarationAnalysis) Relabel(value *sqltype.NodeTreePayload, typ, collation uint32, format int) *sqltype.NodeTreePayload {
	return a.Node(sqltype.NodeTreeRelabelType, sqltype.NodeTreeChild(value), a.TypeField(typ), sqltype.NodeTreeInt(-1), sqltype.NodeTreeUint(uint64(collation)), sqltype.NodeTreeInt(int64(format)), sqltype.NodeTreeLocation())
}
func (a *DeclarationAnalysis) Var(relation, attribute int, typ, collation uint32, level uint32, nulling ...uint32) *sqltype.NodeTreePayload {
	return a.Node(sqltype.NodeTreeVar, sqltype.NodeTreeInt(int64(relation)), sqltype.NodeTreeInt(int64(attribute)), a.TypeField(typ), sqltype.NodeTreeInt(-1), sqltype.NodeTreeUint(uint64(collation)), sqltype.NodeTreeChild(sqltype.NewNodeTreeBitmap(nulling...)), sqltype.NodeTreeUint(uint64(level)), sqltype.NodeTreeInt(0), sqltype.NodeTreeUint(uint64(relation)), sqltype.NodeTreeInt(int64(attribute)), sqltype.NodeTreeLocation())
}
func (a *DeclarationAnalysis) Target(value *sqltype.NodeTreePayload, number int, name string, origin uint32, attr int, sort uint32, junk bool) *sqltype.NodeTreePayload {
	token := sqltype.NodeTreeNullToken()
	if name != "" {
		token = sqltype.NodeTreeToken(name)
	}
	return a.Node(sqltype.NodeTreeTargetEntry, sqltype.NodeTreeChild(value), sqltype.NodeTreeInt(int64(number)), token, sqltype.NodeTreeUint(uint64(sort)), sqltype.NodeTreeUint(uint64(origin)), sqltype.NodeTreeInt(int64(attr)), sqltype.NodeTreeBool(junk))
}
func (a *DeclarationAnalysis) Alias(name string, columns []string) *sqltype.NodeTreePayload {
	return a.Node(sqltype.NodeTreeAlias, sqltype.NodeTreeToken(name), sqltype.NodeTreeChild(a.Strings(columns...)))
}
func (a *DeclarationAnalysis) Relation(id uint32, name, alias string, columns []string, permission uint32) *sqltype.NodeTreePayload {
	var named *sqltype.NodeTreePayload
	if alias != "" {
		named = a.Alias(alias, nil)
	} else {
		alias = name
	}
	return a.Node(sqltype.NodeTreeRelationRTE, sqltype.NodeTreeChild(named), sqltype.NodeTreeChild(a.Alias(alias, columns)), sqltype.NodeTreeInt(0), sqltype.NodeTreeUint(uint64(id)), sqltype.NodeTreeBool(true), sqltype.NodeTreeChar('r'), sqltype.NodeTreeInt(1), sqltype.NodeTreeUint(uint64(permission)), sqltype.NodeTreeChild(nil), sqltype.NodeTreeBool(false), sqltype.NodeTreeBool(true), sqltype.NodeTreeChild(nil))
}
func (a *DeclarationAnalysis) Permission(id uint32, selected ...uint32) *sqltype.NodeTreePayload {
	return a.Node(sqltype.NodeTreeRTEPermissionInfo, sqltype.NodeTreeUint(uint64(id)), sqltype.NodeTreeBool(true), sqltype.NodeTreeUint(2), sqltype.NodeTreeUint(0), sqltype.NodeTreeChild(sqltype.NewNodeTreeBitmap(selected...)), sqltype.NodeTreeChild(sqltype.NewNodeTreeBitmap()), sqltype.NodeTreeChild(sqltype.NewNodeTreeBitmap()))
}
func (a *DeclarationAnalysis) FunctionRelation(name, alias string, columns []string, function *sqltype.NodeTreePayload) *sqltype.NodeTreePayload {
	var named *sqltype.NodeTreePayload
	if alias != "" {
		named = a.Alias(alias, nil)
	} else {
		alias = name
	}
	return a.functionRelation(named, alias, columns, function, false)
}

// LateralFunctionRelation is an aliased function item reading an earlier one.
func (a *DeclarationAnalysis) LateralFunctionRelation(alias string, columns []string, function *sqltype.NodeTreePayload) *sqltype.NodeTreePayload {
	return a.functionRelation(a.Alias(alias, nil), alias, columns, function, true)
}

func (a *DeclarationAnalysis) functionRelation(
	named *sqltype.NodeTreePayload,
	alias string,
	columns []string,
	function *sqltype.NodeTreePayload,
	lateral bool,
) *sqltype.NodeTreePayload {
	f := a.Node(sqltype.NodeTreeRangeTblFunction, sqltype.NodeTreeChild(function), sqltype.NodeTreeInt(int64(len(columns))), sqltype.NodeTreeChild(nil), sqltype.NodeTreeChild(nil), sqltype.NodeTreeChild(nil), sqltype.NodeTreeChild(nil), sqltype.NodeTreeChild(sqltype.NewNodeTreeBitmap()))
	return a.Node(sqltype.NodeTreeFunctionRTE, sqltype.NodeTreeChild(named), sqltype.NodeTreeChild(a.Alias(alias, columns)), sqltype.NodeTreeInt(3), sqltype.NodeTreeChild(a.List(f)), sqltype.NodeTreeBool(false), sqltype.NodeTreeBool(lateral), sqltype.NodeTreeBool(true), sqltype.NodeTreeChild(nil))
}

func (a *DeclarationAnalysis) Reference(index int) *sqltype.NodeTreePayload {
	return a.Node(sqltype.NodeTreeRangeTblRef, sqltype.NodeTreeInt(int64(index)))
}
func (a *DeclarationAnalysis) And(args ...*sqltype.NodeTreePayload) *sqltype.NodeTreePayload {
	return a.Node(sqltype.NodeTreeBoolExpr, sqltype.NodeTreeBoolOperator(0), sqltype.NodeTreeChild(a.List(args...)), sqltype.NodeTreeLocation())
}
func (a *DeclarationAnalysis) SubLink(kind int, query *sqltype.NodeTreePayload) *sqltype.NodeTreePayload {
	return a.Node(sqltype.NodeTreeSubLink, sqltype.NodeTreeInt(int64(kind)), sqltype.NodeTreeInt(0), sqltype.NodeTreeChild(nil), sqltype.NodeTreeChild(nil), sqltype.NodeTreeChild(query), sqltype.NodeTreeLocation())
}
func (a *DeclarationAnalysis) Sort(ref, equality, order uint32) *sqltype.NodeTreePayload {
	return a.Node(sqltype.NodeTreeSortGroupClause, sqltype.NodeTreeUint(uint64(ref)), sqltype.NodeTreeUint(uint64(equality)), sqltype.NodeTreeUint(uint64(order)), sqltype.NodeTreeBool(false), sqltype.NodeTreeBool(false), sqltype.NodeTreeBool(true))
}
func (a *DeclarationAnalysis) When(test, result *sqltype.NodeTreePayload) *sqltype.NodeTreePayload {
	return a.Node(sqltype.NodeTreeCaseWhen, sqltype.NodeTreeChild(test), sqltype.NodeTreeChild(result), sqltype.NodeTreeLocation())
}
func (a *DeclarationAnalysis) Case(typ, collation uint32, test, otherwise *sqltype.NodeTreePayload, arms ...*sqltype.NodeTreePayload) *sqltype.NodeTreePayload {
	return a.Node(sqltype.NodeTreeCaseExpr, a.TypeField(typ), sqltype.NodeTreeUint(uint64(collation)), sqltype.NodeTreeChild(test), sqltype.NodeTreeChild(a.List(arms...)), sqltype.NodeTreeChild(otherwise), sqltype.NodeTreeLocation())
}

// DeclarationQuery contains analysis facts of these fixed SELECT declarations,
// not general SQL binding state. Every inactive released field is still emitted.
type DeclarationQuery struct {
	Return, TargetSRFs, SubLinks                          bool
	RTable, Permissions, From, Qual, Targets, Sort, Limit *sqltype.NodeTreePayload
	SetOperations                                         *sqltype.NodeTreePayload
}

func (a *DeclarationAnalysis) Query(q DeclarationQuery) *sqltype.NodeTreePayload {
	n, i, b := sqltype.NodeTreeChild, sqltype.NodeTreeInt, sqltype.NodeTreeBool
	jointree := a.Node(sqltype.NodeTreeFromExpr, n(q.From), n(q.Qual))
	return a.Node(sqltype.NodeTreeQuery,
		i(1), i(0), b(true), n(nil), i(0), b(false), b(false), b(q.TargetSRFs), b(q.SubLinks), b(false), b(false), b(false), b(false), b(false), b(false), b(q.Return),
		n(nil), n(q.RTable), n(q.Permissions), n(jointree), n(nil), i(0), n(nil), n(q.Targets), i(0), n(nil), sqltype.NodeTreeNullToken(), sqltype.NodeTreeNullToken(), n(nil), n(nil), b(false), n(nil), n(nil), n(nil), n(nil), n(q.Sort), n(nil), n(q.Limit), i(0), n(nil), n(q.SetOperations), n(nil), n(nil), sqltype.NodeTreeLocation(), sqltype.NodeTreeLocation())
}
func (a *DeclarationAnalysis) Return(value *sqltype.NodeTreePayload, set bool) *sqltype.NodeTreePayload {
	return a.Query(DeclarationQuery{Return: true, TargetSRFs: set, Targets: a.List(a.Target(value, 1, "", 0, 0, 0, false))})
}
