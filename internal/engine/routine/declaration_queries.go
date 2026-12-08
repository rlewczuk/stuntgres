package routine

import (
	"fmt"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/sqltype"
)

func (c *builtinDeclarationCapture) relation(id uint32, alias string) *sqltype.NodeTreePayload {
	d, ok := c.read.Relation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: ids.OID(id)})
	if !ok {
		c.failure = fmt.Errorf("missing declaration relation %d", id)
		return nil
	}
	columns := make([]string, len(d.Columns))
	for i, col := range d.Columns {
		columns[i] = col.Name
	}
	return c.Relation(id, d.Name(), alias, columns, 1)
}
func (c *builtinDeclarationCapture) description(owner uint32) *sqltype.NodeTreePayload {
	v := func(attr int, typ, coll uint32) *sqltype.NodeTreePayload { return c.Var(1, attr, typ, coll, 0) }
	relation, attr := uint32(2609), 4
	selected := []uint32{8, 9, 10, 11}
	if owner == 1348 {
		selected = []uint32{8, 10, 11}
	}
	if owner == 1993 {
		relation, attr, selected = 2396, 3, []uint32{8, 9, 10}
	}
	clauses := []*sqltype.NodeTreePayload{c.Operator(607, 184, 16, 0, 0, v(1, 26, 0), c.Param(1, 26, 0))}
	sublinks := owner == 1215 || owner == 1993
	if sublinks {
		namespace := c.Relabel(c.alias(sqltype.Regnamespace, 11), 26, 0, 2)
		qual := c.And(c.Operator(93, 62, 16, 0, 950, v(2, 19, 950), c.Param(2, 19, 950)), c.Operator(607, 184, 16, 0, 0, v(3, 26, 0), namespace))
		query := c.Query(proc.DeclarationQuery{RTable: c.List(c.relation(1259, "")), Permissions: c.List(c.Permission(1259, 8, 9, 10)), From: c.List(c.Reference(1)), Qual: qual, Targets: c.List(c.Target(v(1, 26, 0), 1, "oid", 1259, 1, 0, false))})
		clauses = append(clauses, c.Operator(607, 184, 16, 0, 0, v(2, 26, 0), c.SubLink(4, query)))
	} else if owner == 1216 {
		clauses = append(clauses, c.Operator(607, 184, 16, 0, 0, v(2, 26, 0), c.Relabel(c.alias(sqltype.Regclass, 1259), 26, 0, 2)))
	}
	if owner != 1993 {
		right := c.literal(sqltype.Int4, "0")
		if owner == 1216 {
			right = c.Param(2, 23, 0)
		}
		clauses = append(clauses, c.Operator(96, 65, 16, 0, 0, v(3, 23, 0), right))
	}
	query := c.Query(proc.DeclarationQuery{SubLinks: sublinks, RTable: c.List(c.relation(relation, "")), Permissions: c.List(c.Permission(relation, selected...)), From: c.List(c.Reference(1)), Qual: c.And(clauses...), Targets: c.List(c.Target(v(attr, 25, 950), 1, "description", relation, attr, 0, false))})
	return c.List(c.List(query))
}

func (c *builtinDeclarationCapture) debug(explicit bool) *sqltype.NodeTreePayload {
	v := func(r, a int, t, coll uint32) *sqltype.NodeTreePayload { return c.Var(r, a, t, coll, 0) }
	columns := []string{"alias", "description", "token", "dictionaries", "dictionary", "lexemes"}
	if !explicit {
		types := []uint32{25, 25, 25, 3770, 3769, 1009}
		collations := []uint32{100, 100, 100, 0, 0, 100}
		targets := make([]*sqltype.NodeTreePayload, 6)
		for i := range targets {
			targets[i] = c.Target(v(1, i+1, types[i], collations[i]), i+1, columns[i], 0, 0, 0, false)
		}
		function := c.Function(6183, 2249, 0, 100, 0, true, c.call(3759, 3734, 0, 0), c.Param(1, 25, 100))
		query := c.Query(proc.DeclarationQuery{RTable: c.List(c.FunctionRelation("ts_debug", "", columns, function)), From: c.List(c.Reference(1)), Targets: c.List(targets...)})
		return c.List(c.List(query))
	}
	config := c.Relabel(c.Param(1, 3734, 0), 26, 0, 2)
	parserQuery := c.Query(proc.DeclarationQuery{RTable: c.List(c.relation(3602, "")), Permissions: c.List(c.Permission(3602, 8, 12)), From: c.List(c.Reference(1)), Qual: c.Operator(607, 184, 16, 0, 0, v(1, 1, 26, 0), config), Targets: c.List(c.Target(v(1, 5, 26, 0), 1, "cfgparser", 3602, 5, 0, false))})
	parse := c.FunctionRelation("", "parse", []string{"tokid", "token"}, c.Function(3715, 2249, 0, 100, 0, true, c.SubLink(4, parserQuery), c.Param(2, 25, 100)))
	tt := c.FunctionRelation("", "tt", []string{"tokid", "alias", "description"}, c.Function(3713, 2249, 0, 0, 0, true, c.SubLink(4, parserQuery)))
	mapping := func(kind int) *sqltype.NodeTreePayload {
		qual := c.And(c.Operator(607, 184, 16, 0, 0, v(1, 1, 26, 0), config), c.Operator(96, 65, 16, 0, 0, v(1, 2, 23, 0), c.Var(1, 1, 23, 0, 1)))
		dictionary := c.Relabel(v(1, 4, 26, 0), 3769, 0, 1)
		lex := c.call(3723, 1009, 100, 0, c.Relabel(v(1, 4, 26, 0), 3769, 0, 2), c.Var(1, 2, 25, 100, 1))
		first, name := dictionary, "mapdict"
		if kind == 2 {
			first, name = lex, "ts_lexize"
		}
		targets := []*sqltype.NodeTreePayload{c.Target(first, 1, name, 0, 0, 0, false)}
		var sort, limit *sqltype.NodeTreePayload
		if kind == 0 {
			targets = append(targets, c.Target(v(1, 3, 23, 0), 2, "", 0, 0, 1, true))
			sort = c.List(c.Sort(1, 96, 97))
		} else {
			null := c.Node(sqltype.NodeTreeNullTest, sqltype.NodeTreeChild(lex), sqltype.NodeTreeInt(0), sqltype.NodeTreeBool(false), sqltype.NodeTreeLocation())
			targets = append(targets, c.Target(null, 2, "", 0, 0, 1, true), c.Target(v(1, 3, 23, 0), 3, "", 0, 0, 2, true))
			sort = c.List(c.Sort(1, 91, 58), c.Sort(2, 96, 97))
			limit = c.call(481, 20, 0, 2, c.literal(sqltype.Int4, "1"))
		}
		return c.Query(proc.DeclarationQuery{RTable: c.List(c.relation(3603, "m")), Permissions: c.List(c.Permission(3603, 8, 9, 10, 11)), From: c.List(c.Reference(1)), Qual: qual, Targets: c.List(targets...), Sort: sort, Limit: limit})
	}
	targets := []*sqltype.NodeTreePayload{
		c.Target(v(2, 2, 25, 100), 1, "alias", 0, 0, 0, false), c.Target(v(2, 3, 25, 100), 2, "description", 0, 0, 0, false), c.Target(v(1, 2, 25, 100), 3, "token", 0, 0, 0, false),
		c.Target(c.SubLink(6, mapping(0)), 4, "dictionaries", 0, 0, 0, false), c.Target(c.SubLink(4, mapping(1)), 5, "dictionary", 0, 0, 0, false), c.Target(c.SubLink(4, mapping(2)), 6, "lexemes", 0, 0, 0, false),
	}
	query := c.Query(proc.DeclarationQuery{SubLinks: true, RTable: c.List(parse, tt), From: c.List(c.Reference(1), c.Reference(2)), Qual: c.Operator(96, 65, 16, 0, 0, v(2, 1, 23, 0), v(1, 1, 23, 0)), Targets: c.List(targets...)})
	return c.List(c.List(query))
}
