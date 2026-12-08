package pgcatalog

import (
	"context"
	"fmt"
	"slices"
	"strconv"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/sqltype"
)

// rewriteAnalysis assembles the closed released Query inventory of builtin
// return rules under genuine seed descriptors. It accepts no SQL text and no
// serialized fragment; every fact below is a released declaration fact.
type rewriteAnalysis struct {
	proc.DeclarationAnalysis
	ctx     context.Context
	read    catalog.Read
	failure error
}

func newRewriteAnalysis(ctx context.Context, read catalog.Read) *rewriteAnalysis {
	return &rewriteAnalysis{DeclarationAnalysis: proc.DeclarationAnalysis{Types: read.LookupType}, ctx: ctx, read: read}
}

func (a *rewriteAnalysis) err() error {
	if a.failure != nil {
		return a.failure
	}
	if err := a.Err(); err != nil {
		return err
	}
	return a.ctx.Err()
}

func (a *rewriteAnalysis) constant(id sqltype.ID, text string, null bool) *sqltype.NodeTreePayload {
	d, ok := a.read.LookupType(id)
	if !ok {
		a.failure = fmt.Errorf("stuntgres: missing builtin rewrite type %d", id)
		return nil
	}
	return a.Const(a.ctx, d, text, null)
}

func (a *rewriteAnalysis) text(s string) *sqltype.NodeTreePayload {
	return a.constant(sqltype.Text, s, false)
}

func (a *rewriteAnalysis) integer(n int) *sqltype.NodeTreePayload {
	return a.constant(sqltype.Int4, strconv.Itoa(n), false)
}

func (a *rewriteAnalysis) oidEqual(left, right *sqltype.NodeTreePayload) *sqltype.NodeTreePayload {
	return a.Operator(607, 184, 16, 0, 0, left, right)
}

// call is a plain non-set function call without collated inputs.
func (a *rewriteAnalysis) call(id, result uint32, args ...*sqltype.NodeTreePayload) *sqltype.NodeTreePayload {
	return a.Function(id, result, 0, 0, 0, false, args...)
}

// nullCase is CASE [test] WHEN ... ELSE NULL::text END over literal labels.
func (a *rewriteAnalysis) nullCase(test *sqltype.NodeTreePayload, arms ...*sqltype.NodeTreePayload) *sqltype.NodeTreePayload {
	return a.Case(25, 100, test, a.constant(sqltype.Text, "", true), arms...)
}

// int8Case is the searched form CASE <int8> WHEN start+i THEN labels[i].
func (a *rewriteAnalysis) int8Case(test *sqltype.NodeTreePayload, start int, labels ...string) *sqltype.NodeTreePayload {
	arms := make([]*sqltype.NodeTreePayload, len(labels))
	for i, label := range labels {
		arms[i] = a.int8Arm(start+i, a.text(label))
	}
	return a.nullCase(test, arms...)
}

func (a *rewriteAnalysis) int8Arm(n int, value *sqltype.NodeTreePayload) *sqltype.NodeTreePayload {
	return a.When(a.Operator(416, 474, 16, 0, 0, a.caseTest(20), a.integer(n)), value)
}

func (a *rewriteAnalysis) caseTest(typ uint32) *sqltype.NodeTreePayload {
	return a.Node(sqltype.NodeTreeCaseTestExpr, a.TypeField(typ), sqltype.NodeTreeInt(-1), sqltype.NodeTreeUint(0))
}

func (a *rewriteAnalysis) charEqual(left *sqltype.NodeTreePayload, letter string) *sqltype.NodeTreePayload {
	return a.Operator(92, 61, 16, 0, 0, left, a.constant(sqltype.ID(18), letter, false))
}

// concat is the C-collated text concatenation of released name columns.
func (a *rewriteAnalysis) concat(left *sqltype.NodeTreePayload, rest ...*sqltype.NodeTreePayload) *sqltype.NodeTreePayload {
	for _, right := range rest {
		left = a.Operator(654, 1258, 25, 950, 950, left, right)
	}
	return left
}

func (a *rewriteAnalysis) nameText(name *sqltype.NodeTreePayload) *sqltype.NodeTreePayload {
	return a.Function(406, 25, 950, 950, 2, false, name)
}

func (a *rewriteAnalysis) quoted(name *sqltype.NodeTreePayload) *sqltype.NodeTreePayload {
	return a.Function(1282, 25, 950, 950, 0, false, a.nameText(name))
}

type rewriteColumn struct {
	name      string
	typ, coll uint32
}

func rewriteColumns(typ uint32, names ...string) []rewriteColumn {
	columns := make([]rewriteColumn, len(names))
	for i, name := range names {
		columns[i] = rewriteColumn{name: name, typ: typ}
	}
	return columns
}

type rewriteSource struct {
	columns  []rewriteColumn
	relation uint32
	selected []uint32
	nulling  []uint32
}

// rewriteJoin is one FROM item with its column frontier as (source, attribute).
type rewriteJoin struct {
	node    *sqltype.NodeTreePayload
	members []rewriteMember
}

type rewriteMember struct{ source, attribute int }

// rewriteQuery is one analyzed SELECT namespace. Range-table indexes are the
// one-based positions of sources; a join consumes a position of its own.
type rewriteQuery struct {
	*rewriteAnalysis
	rtable  []*sqltype.NodeTreePayload
	sources []*rewriteSource
	from    []*sqltype.NodeTreePayload
	targets []*sqltype.NodeTreePayload
	where   *sqltype.NodeTreePayload
}

func (a *rewriteAnalysis) query() *rewriteQuery { return &rewriteQuery{rewriteAnalysis: a} }

func (q *rewriteQuery) add(rte *sqltype.NodeTreePayload, source *rewriteSource) int {
	q.rtable = append(q.rtable, rte)
	q.sources = append(q.sources, source)
	return len(q.sources)
}

func (q *rewriteQuery) table(id uint32, alias string) int {
	d, ok := q.read.Relation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: ids.OID(id)})
	if !ok {
		q.failure = fmt.Errorf("stuntgres: missing builtin rewrite relation %d", id)
		d = &catalog.Relation{}
	}
	source := &rewriteSource{relation: id}
	names := make([]string, len(d.Columns))
	for i, c := range d.Columns {
		names[i] = c.Name
		collation := c.Usage.Collation.ID
		if collation != 0 {
			collation = 950 // Every collatable system catalog column is C-collated.
		}
		source.columns = append(source.columns, rewriteColumn{c.Name, uint32(c.Usage.Type.ID()), collation})
	}
	permission := uint32(1)
	for _, s := range q.sources {
		if s.relation != 0 {
			permission++
		}
	}
	return q.add(q.Relation(id, d.Name(), alias, names, permission), source)
}

func (q *rewriteQuery) function(alias string, columns []rewriteColumn, lateral bool, call *sqltype.NodeTreePayload) int {
	names := make([]string, len(columns))
	for i, c := range columns {
		names[i] = c.name
	}
	rte := q.FunctionRelation("", alias, names, call)
	if lateral {
		rte = q.LateralFunctionRelation(alias, names, call)
	}
	return q.add(rte, &rewriteSource{columns: columns})
}

// subquery is a derived table, or one leaf of a set operation when inFrom is false.
func (q *rewriteQuery) subquery(alias string, columns []rewriteColumn, inFrom bool, query *sqltype.NodeTreePayload) int {
	names := make([]string, len(columns))
	for i, c := range columns {
		names[i] = c.name
	}
	n, b, i := sqltype.NodeTreeChild, sqltype.NodeTreeBool, sqltype.NodeTreeInt
	rte := q.Node(sqltype.NodeTreeSubqueryRTE,
		n(q.Alias(alias, nil)), n(q.Alias(alias, names)), i(1), n(query), b(false), sqltype.NodeTreeUint(0), b(false),
		sqltype.NodeTreeChar(0), i(0), sqltype.NodeTreeUint(0), b(false), b(inFrom), n(nil))
	return q.add(rte, &rewriteSource{columns: columns})
}

// v reads one column, or the tableoid system attribute (-6), and records the
// selected permission column of its relation.
func (q *rewriteQuery) v(source, attribute int) *sqltype.NodeTreePayload {
	s := q.sources[source-1]
	column := rewriteColumn{typ: 26}
	if attribute > 0 {
		if attribute > len(s.columns) {
			if q.failure == nil {
				q.failure = fmt.Errorf("stuntgres: missing builtin rewrite attribute %d", attribute)
			}
			return nil
		}
		column = s.columns[attribute-1]
	}
	if bit := uint32(attribute + 7); s.relation != 0 && !slices.Contains(s.selected, bit) {
		s.selected = append(s.selected, bit)
	}
	return q.Var(source, attribute, column.typ, column.coll, 0, s.nulling...)
}

// item is the base FROM item of one source.
func (q *rewriteQuery) item(source int) rewriteJoin {
	s := q.sources[source-1]
	members := make([]rewriteMember, len(s.columns))
	for i := range members {
		members[i] = rewriteMember{source, i + 1}
	}
	return rewriteJoin{node: q.Reference(source), members: members}
}

// join is an unnamed inner or left join; its condition was analyzed before the
// left join made the right side nullable.
func (q *rewriteQuery) join(left rewriteJoin, right int, outer bool, condition *sqltype.NodeTreePayload) rewriteJoin {
	index := len(q.sources) + 1
	kind := int64(0)
	if outer {
		kind = 1
		q.sources[right-1].nulling = append(q.sources[right-1].nulling, uint32(index))
	}
	item := q.item(right)
	members := append(slices.Clone(left.members), item.members...)
	names := make([]string, len(members))
	aliases := make([]*sqltype.NodeTreePayload, len(members))
	var leftColumns, rightColumns []int32
	for i, m := range members {
		s := q.sources[m.source-1]
		c := s.columns[m.attribute-1]
		names[i] = c.name
		aliases[i] = q.Var(m.source, m.attribute, c.typ, c.coll, 0, s.nulling...)
		if i < len(left.members) {
			leftColumns = append(leftColumns, int32(i+1))
		} else {
			rightColumns = append(rightColumns, int32(i+1-len(left.members)))
		}
	}
	n, i, b := sqltype.NodeTreeChild, sqltype.NodeTreeInt, sqltype.NodeTreeBool
	q.add(q.Node(sqltype.NodeTreeJoinRTE,
		n(nil), n(q.Alias("unnamed_join", names)), i(2), i(kind), i(0), n(q.List(aliases...)),
		n(sqltype.NewNodeTreeIntList(leftColumns...)), n(sqltype.NewNodeTreeIntList(rightColumns...)), n(nil), b(false), b(true), n(nil)),
		&rewriteSource{})
	node := q.Node(sqltype.NodeTreeJoinExpr, i(kind), b(false), n(left.node), n(item.node), n(nil), n(nil), n(condition), n(nil), i(int64(index)))
	return rewriteJoin{node: node, members: members}
}

func (q *rewriteQuery) target(name string, value *sqltype.NodeTreePayload) {
	q.targets = append(q.targets, q.Target(value, len(q.targets)+1, name, 0, 0, 0, false))
}

// column is a target that keeps its released column origin.
func (q *rewriteQuery) column(name string, source, attribute int) {
	origin, number := uint32(0), 0
	if relation := q.sources[source-1].relation; relation != 0 {
		origin, number = relation, attribute
	}
	q.targets = append(q.targets, q.Target(q.v(source, attribute), len(q.targets)+1, name, origin, number, 0, false))
}

func (q *rewriteQuery) finish(setOperations *sqltype.NodeTreePayload) *sqltype.NodeTreePayload {
	var permissions []*sqltype.NodeTreePayload
	for _, s := range q.sources {
		if s.relation != 0 {
			slices.Sort(s.selected)
			permissions = append(permissions, q.Permission(s.relation, s.selected...))
		}
	}
	list := func(children []*sqltype.NodeTreePayload) *sqltype.NodeTreePayload {
		if len(children) == 0 {
			return nil
		}
		return q.List(children...)
	}
	return q.Query(proc.DeclarationQuery{
		RTable: list(q.rtable), Permissions: list(permissions), From: list(q.from), Qual: q.where,
		Targets: q.List(q.targets...), SetOperations: setOperations,
	})
}

// unionAll joins finished arms. Its output takes the first arm's column names.
func (a *rewriteAnalysis) unionAll(columns []rewriteColumn, arms ...*sqltype.NodeTreePayload) *sqltype.NodeTreePayload {
	q := a.query()
	var types []*sqltype.Descriptor
	typmods := make([]int32, len(columns))
	collations := make([]uint32, len(columns))
	for i, c := range columns {
		d, ok := a.read.LookupType(sqltype.ID(c.typ))
		if !ok {
			a.failure = fmt.Errorf("stuntgres: missing builtin rewrite type %d", c.typ)
			return nil
		}
		types, typmods[i], collations[i] = append(types, d), -1, c.coll
	}
	typeList, err := sqltype.NewNodeTreeTypeList(types...)
	if err != nil {
		a.failure = err
		return nil
	}
	n := sqltype.NodeTreeChild
	var tree *sqltype.NodeTreePayload
	for i, arm := range arms {
		index := q.subquery("*SELECT* "+strconv.Itoa(i+1), columns, false, arm)
		if tree == nil {
			tree = q.Reference(index)
			continue
		}
		tree = a.Node(sqltype.NodeTreeSetOperationStmt, sqltype.NodeTreeInt(1), sqltype.NodeTreeBool(true), n(tree), n(q.Reference(index)),
			n(typeList), n(sqltype.NewNodeTreeIntList(typmods...)), n(sqltype.NewNodeTreeOidList(collations...)), n(nil))
	}
	for i, c := range columns {
		q.targets = append(q.targets, q.Target(q.Var(1, i+1, c.typ, c.coll, 0), i+1, c.name, 0, 0, 0, false))
	}
	return q.finish(tree)
}
