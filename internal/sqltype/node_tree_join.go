package sqltype

import (
	"context"
	"slices"
)

// FlattenNodeTreeJoinAliases replaces each Var of a join's range-table entry by
// the expression the join gives that column, as released analysis does for the
// target list, grouping expressions and HAVING clause of an aggregated query.
// alias returns nil for a Var that names no join column.
func FlattenNodeTreeJoinAliases(root *NodeTreePayload, alias func(varno, varattno int32) *NodeTreePayload) (*NodeTreePayload, error) {
	return nodeTreeVarRewrite{query: true, variable: func(root *NodeTreePayload, depth uint64) (*NodeTreePayload, error) {
		const varno, varattno, varnullingrels, varlevelsup = 0, 1, 5, 6
		if root.fields[varlevelsup].number != depth {
			return root, nil
		}
		column := alias(int32(root.fields[varno].number), int32(root.fields[varattno].number))
		if column == nil {
			return root, nil
		}
		column, err := FlattenNodeTreeJoinAliases(column, alias)
		if err != nil {
			return nil, err
		}
		var nulling []int64
		if rels := root.fields[varnullingrels].node; rels != nil {
			nulling = rels.numbers
		}
		if depth == 0 && len(nulling) == 0 {
			return column, nil
		}
		// The replacement is a Var or coalesced and coerced Vars of this level.
		return nodeTreeVarRewrite{variable: func(v *NodeTreePayload, _ uint64) (*NodeTreePayload, error) {
			next := *v
			next.fields = slices.Clone(v.fields)
			next.fields[varlevelsup].number += depth
			if len(nulling) != 0 {
				all := slices.Clone(nulling)
				if rels := v.fields[varnullingrels].node; rels != nil {
					all = append(all, rels.numbers...)
				}
				slices.Sort(all)
				next.fields[varnullingrels].node = &NodeTreePayload{form: nodeTreeBitmap, numbers: slices.Compact(all)}
			}
			return &next, nil
		}}.node(column, 0)
	}}.node(root, 0)
}

// RetagNodeTreeJoinOutputs updates only relation Vars in a query's join alias
// list. The callback authorizes each change using the local relation and its
// stable attribute number. Executable uses of a Var are outside this walk.
func RetagNodeTreeJoinOutputs(ctx context.Context, root *NodeTreePayload, usage func(uint32, int32, *Descriptor, int32) (Usage, bool)) (*NodeTreePayload, error) {
	return nodeTreeVarRewrite{query: true, record: func(root *NodeTreePayload) (*NodeTreePayload, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if root.kind != NodeTreeQuery {
			return root, nil
		}
		for i, field := range nodeTreeSchemas[NodeTreeQuery].fields {
			if field != "rtable" {
				continue
			}
			old := root.fields[i].node
			next := retagJoinRangeTable(old, usage)
			if next != old {
				fields := slices.Clone(root.fields)
				fields[i].node = next
				return NewNodeTreeNode(root.kind, fields...)
			}
			break
		}
		return root, nil
	}}.node(root, 0)
}

func retagJoinRangeTable(table *NodeTreePayload, usage func(uint32, int32, *Descriptor, int32) (Usage, bool)) *NodeTreePayload {
	if table == nil || table.form != nodeTreeList {
		return table
	}
	const joinAliasVars, relationOID = 5, 3
	var entries []*NodeTreePayload
	for i, rte := range table.children {
		if !nodeTreeTag(rte, NodeTreeJoinRTE) {
			continue
		}
		aliases := rte.fields[joinAliasVars].node
		if aliases == nil || aliases.form != nodeTreeList {
			continue
		}
		var rewritten []*NodeTreePayload
		for j, alias := range aliases.children {
			coords, ok := alias.VarCoordinates()
			if !ok || coords.LevelsUp != 0 || coords.VarNo <= 0 || coords.AttNo <= 0 {
				continue
			}
			relation := table.ListChild(int(coords.VarNo) - 1)
			if !nodeTreeTag(relation, NodeTreeRelationRTE) {
				continue
			}
			const varType, varTypmod, varCollation = 2, 3, 4
			target, ok := usage(uint32(relation.fields[relationOID].number), coords.AttNo, alias.fields[varType].descriptor, int32(alias.fields[varTypmod].number))
			if !ok {
				continue
			}
			if rewritten == nil {
				rewritten = slices.Clone(aliases.children)
			}
			next := *alias
			next.fields = slices.Clone(alias.fields)
			next.fields[varType] = NodeTreeType(target.Type)
			next.fields[varTypmod] = NodeTreeInt(int64(target.Typmod))
			next.fields[varCollation] = NodeTreeUint(uint64(target.Collation.ID))
			rewritten[j] = &next
		}
		if rewritten != nil {
			if entries == nil {
				entries = slices.Clone(table.children)
			}
			nextAliases, nextRTE := *aliases, *rte
			nextAliases.children = rewritten
			nextRTE.fields = slices.Clone(rte.fields)
			nextRTE.fields[joinAliasVars].node = &nextAliases
			entries[i] = &nextRTE
		}
	}
	if entries == nil {
		return table
	}
	next := *table
	next.children = entries
	return &next
}

// nodeTreeVarRewrite rewrites Vars copy-on-write, tracking the query depth.
type nodeTreeVarRewrite struct {
	query    bool // Subqueries are entered.
	record   func(root *NodeTreePayload) (*NodeTreePayload, error)
	variable func(root *NodeTreePayload, depth uint64) (*NodeTreePayload, error)
}

func (r nodeTreeVarRewrite) node(root *NodeTreePayload, depth uint64) (*NodeTreePayload, error) {
	if root == nil {
		return nil, nil
	}
	switch root.form {
	case nodeTreeRecord:
		if r.record != nil {
			var err error
			root, err = r.record(root)
			if err != nil {
				return nil, err
			}
		}
		if root.kind == NodeTreeVar && r.variable != nil {
			return r.variable(root, depth)
		}
		if root.kind == NodeTreeQuery {
			if !r.query {
				return nil, errNodeTreeShape
			}
			depth++
		}
		var fields []NodeTreeField
		for i, field := range root.fields {
			if field.kind != nodeTreeChild || field.node == nil {
				continue
			}
			next, err := r.node(field.node, depth)
			if err != nil {
				return nil, err
			}
			if next != field.node {
				if fields == nil {
					fields = slices.Clone(root.fields)
				}
				fields[i].node = next
			}
		}
		if fields == nil {
			return root, nil
		}
		if err := validateNodeTreeFields(root.kind, fields); err != nil {
			return nil, err
		}
		next := *root
		next.fields = fields
		return &next, nil
	case nodeTreeList:
		var children []*NodeTreePayload
		for i, child := range root.children {
			next, err := r.node(child, depth)
			if err != nil {
				return nil, err
			}
			if next != child {
				if children == nil {
					children = slices.Clone(root.children)
				}
				children[i] = next
			}
		}
		if children != nil {
			next := *root
			next.children = children
			return &next, nil
		}
	}
	return root, nil
}

// ListChild reads one child of a node list.
func (p *NodeTreePayload) ListChild(i int) *NodeTreePayload {
	if p == nil || p.form != nodeTreeList || i < 0 || i >= len(p.children) {
		return nil
	}
	return p.children[i]
}
