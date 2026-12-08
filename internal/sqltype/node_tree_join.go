package sqltype

import "slices"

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

// nodeTreeVarRewrite rewrites Vars copy-on-write, tracking the query depth.
type nodeTreeVarRewrite struct {
	query    bool // Subqueries are entered.
	variable func(root *NodeTreePayload, depth uint64) (*NodeTreePayload, error)
}

func (r nodeTreeVarRewrite) node(root *NodeTreePayload, depth uint64) (*NodeTreePayload, error) {
	if root == nil {
		return nil, nil
	}
	switch root.form {
	case nodeTreeRecord:
		if root.kind == NodeTreeVar {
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
