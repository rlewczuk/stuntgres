package sqltype

import (
	"context"
	"math"
	"slices"
)

// ReplaceNodeTree substitutes an already analyzed operand while retaining the
// selected wrapper and all of its original type and provider metadata.
func ReplaceNodeTree(root, old, replacement *NodeTreePayload) (*NodeTreePayload, bool, error) {
	if old == nil || replacement == nil || replacement.form == 0 {
		return nil, false, errNodeTreeShape
	}
	return (nodeTreeRewrite{old: old, replacement: replacement}).node(root, 0)
}

// InsertNodeTreeQueryLevel adjusts checked correlations when an analyzed
// query moves under a synthetic parent Query. References into the moved
// query and its descendants retain their original lexical coordinates.
func InsertNodeTreeQueryLevel(ctx context.Context, root *NodeTreePayload) (*NodeTreePayload, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !nodeTreeTag(root, NodeTreeQuery) {
		return nil, errNodeTreeShape
	}
	next, _, err := (nodeTreeRewrite{ctx: ctx}).node(root, -1)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return next, nil
}

type nodeTreeRewrite struct {
	old, replacement *NodeTreePayload
	ctx              context.Context // Non-nil in the query lexical shift.
}

func (r nodeTreeRewrite) node(root *NodeTreePayload, depth int) (*NodeTreePayload, bool, error) {
	if r.ctx != nil {
		if err := r.ctx.Err(); err != nil {
			return nil, false, err
		}
	}
	if root != nil && root == r.old {
		return r.replacement, true, nil
	}
	if root == nil {
		return nil, false, nil
	}
	var found bool
	switch root.form {
	case nodeTreeRecord:
		var fields []NodeTreeField
		if r.ctx != nil {
			if root.kind == NodeTreeQuery {
				depth++
			}
			index, limit := nodeTreeLexicalLevelField(root.kind)
			if index >= 0 && root.fields[index].number > uint64(depth) {
				if root.fields[index].number >= limit {
					return nil, false, errNodeTreeShape
				}
				fields = slices.Clone(root.fields)
				fields[index].number++
			}
		}
		for i, field := range root.fields {
			if field.kind != nodeTreeChild || field.node == nil {
				continue
			}
			next, matched, err := r.node(field.node, depth)
			if err != nil {
				return nil, false, err
			}
			found = found || matched
			if next != field.node {
				if fields == nil {
					fields = slices.Clone(root.fields)
				}
				fields[i].node = next
			}
		}
		if fields != nil {
			if err := validateNodeTreeFields(root.kind, fields); err != nil {
				return nil, false, err
			}
			next := *root
			next.fields = fields
			return &next, found, nil
		}
	case nodeTreeList:
		var children []*NodeTreePayload
		for i, child := range root.children {
			next, matched, err := r.node(child, depth)
			if err != nil {
				return nil, false, err
			}
			found = found || matched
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
			return &next, found, nil
		}
	}
	return root, found, nil
}

func nodeTreeLexicalLevelField(kind NodeTreeKind) (int, uint64) {
	switch kind {
	case NodeTreeVar:
		return 6, math.MaxUint32
	case NodeTreeAggref:
		return 15, math.MaxUint32
	case NodeTreeGroupingFunc:
		return 3, math.MaxUint32
	case NodeTreeCTERTE:
		return 4, math.MaxUint32
	case NodeTreeReturningExpr:
		return 0, math.MaxInt32
	default:
		return -1, 0
	}
}
