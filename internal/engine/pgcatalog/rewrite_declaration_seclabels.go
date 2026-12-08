package pgcatalog

import "stuntgres/internal/sqltype"

// seclabelsArm is one UNION ALL leaf of pg_seclabels: the label relation, its
// joined object relation and the leading released targets.
type seclabelsArm struct {
	*rewriteQuery
	labels, object int
	from           rewriteJoin
	shared         bool
}

// seclabelsArm joins the label relation to the object relation it describes.
func (a *rewriteAnalysis) seclabelsArm(relation uint32, alias string, shared bool) seclabelsArm {
	q := a.query()
	labels := uint32(3596)
	if shared {
		labels = 3592
	}
	l := q.table(labels, "l")
	object := q.table(relation, alias)
	condition := a.And(a.oidEqual(q.v(l, 2), q.v(object, -6)), a.oidEqual(q.v(l, 1), q.v(object, 1)))
	arm := seclabelsArm{rewriteQuery: q, labels: l, object: object, shared: shared}
	arm.from = q.join(q.item(l), object, false, condition)
	return arm
}

// namespace joins pg_namespace nsp on the object's namespace attribute.
func (s *seclabelsArm) namespace(attribute int) int {
	nsp := s.table(2615, "nsp")
	s.from = s.join(s.from, nsp, false, s.oidEqual(s.v(s.object, attribute), s.v(nsp, 1)))
	return nsp
}

// objectName is the visibility-dependent qualified name of the object.
func (s *seclabelsArm) objectName(visible uint32, nsp int) *sqltype.NodeTreePayload {
	name := func() *sqltype.NodeTreePayload { return s.quoted(s.v(s.object, 2)) }
	return s.Case(25, 950, nil, s.concat(s.quoted(s.v(nsp, 2)), s.text("."), name()),
		s.When(s.call(visible, 16, s.v(s.object, 1)), name()))
}

// unqualified reports objsubid = 0 for per-database labels.
func (s *seclabelsArm) unqualified() *sqltype.NodeTreePayload {
	return s.Operator(96, 65, 16, 0, 0, s.v(s.labels, 3), s.integer(0))
}

// labelled finishes the eight released targets.
func (s *seclabelsArm) labelled(objectType *sqltype.NodeTreePayload, namespace func(), name *sqltype.NodeTreePayload) *sqltype.NodeTreePayload {
	s.rewriteQuery.from = []*sqltype.NodeTreePayload{s.from.node}
	s.column("objoid", s.labels, 1)
	s.column("classoid", s.labels, 2)
	provider := 4
	if s.shared {
		provider = 3
		s.target("objsubid", s.integer(0))
	} else {
		s.column("objsubid", s.labels, 3)
	}
	s.target("objtype", objectType)
	if namespace == nil {
		s.target("objnamespace", s.constant(sqltype.Oid, "", true))
	} else {
		namespace()
	}
	s.target("objname", name)
	s.column("provider", s.labels, provider)
	s.column("label", s.labels, provider+1)
	return s.finish(nil)
}

// namedObject is an arm whose object has only a quoted name.
func (a *rewriteAnalysis) namedObject(relation uint32, alias, kind string, name int, shared bool) *sqltype.NodeTreePayload {
	s := a.seclabelsArm(relation, alias, shared)
	if !shared {
		s.where = s.unqualified()
	}
	return s.labelled(a.text(kind), nil, s.quoted(s.v(s.object, name)))
}

func seclabelsQuery(a *rewriteAnalysis) *sqltype.NodeTreePayload {
	columns := []rewriteColumn{
		{"objoid", 26, 0}, {"classoid", 26, 0}, {"objsubid", 23, 0}, {"objtype", 25, 100},
		{"objnamespace", 26, 0}, {"objname", 25, 950}, {"provider", 25, 950}, {"label", 25, 950},
	}
	return a.unionAll(columns,
		a.seclabelsRelations(),
		a.seclabelsColumns(),
		a.seclabelsRoutines(),
		a.seclabelsTypes(),
		a.seclabelsLargeObjects(),
		a.namedObject(2612, "lan", "language", 2, false),
		a.seclabelsSchemas(),
		a.namedObject(3466, "evt", "event trigger", 2, false),
		a.namedObject(6104, "p", "publication", 2, false),
		a.namedObject(6100, "s", "subscription", 4, true),
		a.namedObject(1262, "dat", "database", 2, true),
		a.namedObject(1213, "spc", "tablespace", 2, true),
		a.namedObject(1260, "rol", "role", 2, true),
	)
}

func (s *seclabelsArm) namespaceColumn(attribute int) func() {
	return func() { s.column("objnamespace", s.object, attribute) }
}

func (a *rewriteAnalysis) seclabelsRelations() *sqltype.NodeTreePayload {
	s := a.seclabelsArm(1259, "rel", false)
	nsp := s.namespace(3)
	s.where = s.unqualified()
	letter := func(text string) *sqltype.NodeTreePayload { return a.constant(sqltype.ID(18), text, false) }
	n, u, b := sqltype.NodeTreeChild, sqltype.NodeTreeUint, sqltype.NodeTreeBool
	kinds := a.Node(sqltype.NodeTreeArrayExpr, a.TypeField(1002), u(0), a.TypeField(18), n(a.List(letter("r"), letter("p"))), b(false),
		sqltype.NodeTreeLocation(), sqltype.NodeTreeLocation(), sqltype.NodeTreeLocation())
	tables := a.Node(sqltype.NodeTreeScalarArrayOpExpr, u(92), u(61), u(0), u(0), b(true), u(0),
		n(a.List(s.v(s.object, 18), kinds)), sqltype.NodeTreeLocation())
	arms := []*sqltype.NodeTreePayload{a.When(tables, a.text("table"))}
	for _, kind := range [][2]string{{"v", "view"}, {"m", "materialized view"}, {"S", "sequence"}, {"f", "foreign table"}} {
		arms = append(arms, a.When(a.charEqual(s.v(s.object, 18), kind[0]), a.text(kind[1])))
	}
	return s.labelled(a.nullCase(nil, arms...), s.namespaceColumn(3), s.objectName(2079, nsp))
}

func (a *rewriteAnalysis) seclabelsColumns() *sqltype.NodeTreePayload {
	s := a.seclabelsArm(1259, "rel", false)
	att := s.table(1249, "att")
	s.from = s.join(s.from, att, false, a.And(
		a.oidEqual(s.v(s.object, 1), s.v(att, 1)), a.Operator(533, 159, 16, 0, 0, s.v(s.labels, 3), s.v(att, 5))))
	nsp := s.namespace(3)
	s.where = a.Operator(518, 144, 16, 0, 0, s.v(s.labels, 3), a.integer(0))
	name := a.concat(s.objectName(2079, nsp), a.text("."), a.nameText(s.v(att, 2)))
	return s.labelled(a.text("column"), s.namespaceColumn(3), name)
}

func (a *rewriteAnalysis) seclabelsRoutines() *sqltype.NodeTreePayload {
	s := a.seclabelsArm(1255, "pro", false)
	nsp := s.namespace(3)
	s.where = s.unqualified()
	var arms []*sqltype.NodeTreePayload
	for _, kind := range [][2]string{{"a", "aggregate"}, {"f", "function"}, {"p", "procedure"}, {"w", "window"}} {
		arms = append(arms, a.When(a.charEqual(a.caseTest(18), kind[0]), a.text(kind[1])))
	}
	arguments := a.Function(2162, 25, 100, 0, 0, false, s.v(s.object, 1))
	name := a.concat(s.objectName(2081, nsp), a.text("("), arguments, a.text(")"))
	return s.labelled(a.nullCase(s.v(s.object, 10), arms...), s.namespaceColumn(3), name)
}

func (a *rewriteAnalysis) seclabelsTypes() *sqltype.NodeTreePayload {
	s := a.seclabelsArm(1247, "typ", false)
	nsp := s.namespace(3)
	s.where = s.unqualified()
	kind := a.Case(25, 100, nil, a.text("type"), a.When(a.charEqual(s.v(s.object, 7), "d"), a.text("domain")))
	return s.labelled(kind, s.namespaceColumn(3), s.objectName(2080, nsp))
}

func (a *rewriteAnalysis) seclabelsLargeObjects() *sqltype.NodeTreePayload {
	q := a.query()
	l := q.table(3596, "l")
	lom := q.table(2995, "lom")
	s := seclabelsArm{rewriteQuery: q, labels: l, object: lom}
	s.from = q.join(q.item(l), lom, false, a.oidEqual(q.v(l, 1), q.v(lom, 1)))
	s.where = a.And(a.oidEqual(q.v(l, 2), a.Relabel(a.constant(sqltype.Regclass, "2613", false), 26, 0, 2)), s.unqualified())
	name := a.Node(sqltype.NodeTreeCoerceViaIO, sqltype.NodeTreeChild(q.v(l, 1)), a.TypeField(25), sqltype.NodeTreeUint(100),
		sqltype.NodeTreeInt(1), sqltype.NodeTreeLocation())
	return s.labelled(a.text("large object"), nil, name)
}

func (a *rewriteAnalysis) seclabelsSchemas() *sqltype.NodeTreePayload {
	s := a.seclabelsArm(2615, "nsp", false)
	s.where = s.unqualified()
	return s.labelled(a.text("schema"), s.namespaceColumn(1), s.quoted(s.v(s.object, 2)))
}
