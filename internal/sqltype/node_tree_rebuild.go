package sqltype

import "slices"

// nodeTreeRebuildFunc is the recursive walker shape shared by the join and
// grouped rewrites: nil child in, nil child out.
type nodeTreeRebuildFunc func(*NodeTreePayload, uint64) (*NodeTreePayload, error)

// rebuildNodeTreeRecord rebuilds the node children of a record payload. It
// returns root itself when no child pointer changed, a shallow copy of root
// with a rebuilt fields slice when at least one did, and nil plus the first
// error otherwise.
func rebuildNodeTreeRecord(root *NodeTreePayload, depth uint64, walk nodeTreeRebuildFunc) (*NodeTreePayload, error) {
	var fields []NodeTreeField
	for i, field := range root.fields {
		if field.kind != nodeTreeChild || field.node == nil {
			continue
		}
		next, err := walk(field.node, depth)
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
}

// rebuildNodeTreeList rebuilds every slot of a list payload with the same
// identity and error rules. Lists have no field validation today.
func rebuildNodeTreeList(root *NodeTreePayload, depth uint64, walk nodeTreeRebuildFunc) (*NodeTreePayload, error) {
	var children []*NodeTreePayload
	for i, child := range root.children {
		next, err := walk(child, depth)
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
	if children == nil {
		return root, nil
	}
	next := *root
	next.children = children
	return &next, nil
}
