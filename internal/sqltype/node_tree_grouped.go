package sqltype

import "slices"

// NodeTreeGroupedSubstitution replaces grouping expressions by references to
// their GROUP range-table entry, and completes GROUPING calls, as released
// analysis does for the target list and HAVING clause of a grouped query.
type NodeTreeGroupedSubstitution struct {
	keys, vars []*NodeTreePayload
	refs       []int32
	expression bool // Some grouping expression is not a plain Var.
	grouping   bool
	ungrouped  []int32
}

// NewNodeTreeGroupedSubstitution takes each grouping expression with the
// level-zero Var that replaces it and its sort-group reference.
func NewNodeTreeGroupedSubstitution(keys, vars []*NodeTreePayload, refs []int32) (*NodeTreeGroupedSubstitution, error) {
	if len(keys) != len(vars) || len(keys) != len(refs) {
		return nil, errNodeTreeShape
	}
	s := &NodeTreeGroupedSubstitution{keys: slices.Clone(keys), vars: slices.Clone(vars), refs: slices.Clone(refs)}
	for i, key := range keys {
		if key == nil || !nodeTreeTag(vars[i], NodeTreeVar) {
			return nil, errNodeTreeShape
		}
		s.expression = s.expression || !nodeTreeTag(key, NodeTreeVar)
	}
	return s, nil
}

// Grouping reports that a rewritten expression holds a GROUPING call of the
// grouped query.
func (s *NodeTreeGroupedSubstitution) Grouping() bool { return s.grouping }

// Ungrouped lists the range-table indexes of columns that only a functional
// dependency admits, in the order released analysis meets them.
func (s *NodeTreeGroupedSubstitution) Ungrouped() []int32 { return s.ungrouped }

// Apply rewrites one expression of the grouped query.
func (s *NodeTreeGroupedSubstitution) Apply(root *NodeTreePayload) (*NodeTreePayload, error) {
	return s.node(root, 0)
}

// groupingCall gives a GROUPING call the references of its arguments. Invalid
// arguments are left to the ordinary admission.
func (s *NodeTreeGroupedSubstitution) groupingCall(root *NodeTreePayload, depth uint64) *NodeTreePayload {
	s.grouping = true
	arguments := root.fields[0].node
	if arguments == nil {
		return root
	}
	refs := make([]int32, 0, len(arguments.children))
	for _, argument := range arguments.children {
		for i, key := range s.keys {
			if depth == 0 && equalNodeTree(argument, key) || depth != 0 && sameNodeTreeColumn(argument, key, depth) {
				refs = append(refs, s.refs[i])
				break
			}
		}
	}
	if len(refs) != len(arguments.children) {
		return root
	}
	next := *root
	next.fields = slices.Clone(root.fields)
	next.fields[1].node = NewNodeTreeIntList(refs...)
	return &next
}

// sameNodeTreeColumn reports a Var of the level that names the column of a
// level-zero Var.
func sameNodeTreeColumn(v, key *NodeTreePayload, level uint64) bool {
	const varno, varattno, varlevelsup = 0, 1, 6
	return nodeTreeTag(v, NodeTreeVar) && nodeTreeTag(key, NodeTreeVar) &&
		v.fields[varlevelsup].number == level && key.fields[varlevelsup].number == 0 &&
		v.fields[varno].number == key.fields[varno].number && v.fields[varattno].number == key.fields[varattno].number
}

func (s *NodeTreeGroupedSubstitution) node(root *NodeTreePayload, depth uint64) (*NodeTreePayload, error) {
	if root == nil {
		return nil, nil
	}
	if root.form == nodeTreeList {
		return s.list(root, depth)
	}
	if root.form == nodeTreeRecord && (root.kind == NodeTreeAggref || root.kind == NodeTreeGroupingFunc) {
		index, _ := nodeTreeLexicalLevelField(root.kind)
		level := root.fields[index].number
		if root.kind == NodeTreeAggref && level == depth {
			// Ordinary arguments are evaluated before grouping.
			const directArguments = 6
			direct, err := s.node(root.fields[directArguments].node, depth)
			if err != nil || direct == root.fields[directArguments].node {
				return root, err
			}
			next := *root
			next.fields = slices.Clone(root.fields)
			next.fields[directArguments].node = direct
			return &next, nil
		}
		if level > depth {
			return root, nil
		}
		if root.kind == NodeTreeGroupingFunc && level == depth {
			return s.groupingCall(root, depth), nil
		}
	}
	// A grouping expression itself is recognized at the grouped query's own level.
	if s.expression && depth == 0 {
		for i, key := range s.keys {
			if equalNodeTree(root, key) {
				return s.vars[i], nil
			}
		}
	}
	if root.form != nodeTreeRecord {
		return root, nil
	}
	if root.kind == NodeTreeVar {
		return s.variable(root, depth)
	}
	if root.kind == NodeTreeQuery {
		depth++
	}
	var fields []NodeTreeField
	for i, field := range root.fields {
		if field.kind != nodeTreeChild || field.node == nil {
			continue
		}
		next, err := s.node(field.node, depth)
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

func (s *NodeTreeGroupedSubstitution) list(root *NodeTreePayload, depth uint64) (*NodeTreePayload, error) {
	var children []*NodeTreePayload
	for i, child := range root.children {
		next, err := s.node(child, depth)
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

func (s *NodeTreeGroupedSubstitution) variable(root *NodeTreePayload, depth uint64) (*NodeTreePayload, error) {
	const varno, varlevelsup = 0, 6
	if root.fields[varlevelsup].number != depth {
		return root, nil
	}
	if !s.expression || depth != 0 {
		for i, key := range s.keys {
			if !sameNodeTreeColumn(root, key, depth) {
				continue
			}
			if depth == 0 {
				return s.vars[i], nil
			}
			next := *s.vars[i]
			next.fields = slices.Clone(next.fields)
			next.fields[varlevelsup].number = depth
			return &next, nil
		}
	}
	if number := int32(root.fields[varno].number); !slices.Contains(s.ungrouped, number) {
		s.ungrouped = append(s.ungrouped, number)
	}
	return root, nil
}

// equalNodeTree compares two trees as released equal() does: display positions
// of a Var and coercion forms do not distinguish expressions.
func equalNodeTree(a, b *NodeTreePayload) bool {
	if a == b {
		return true
	}
	if a == nil || b == nil || a.form != b.form || a.kind != b.kind || a.text != b.text ||
		len(a.fields) != len(b.fields) || len(a.children) != len(b.children) || !slices.Equal(a.numbers, b.numbers) {
		return false
	}
	if a.form == nodeTreeConst {
		x, y := a.constant, b.constant
		return x.usage == y.usage && x.value.null == y.value.null && x.length == y.length && x.byval == y.byval && slices.Equal(x.image, y.image)
	}
	for i := range a.fields {
		switch name := nodeTreeSchemas[a.kind].fields[i]; name {
		case "varnosyn", "varattnosyn", "funcformat", "relabelformat", "coerceformat", "coercionformat", "row_format":
			continue
		}
		x, y := a.fields[i], b.fields[i]
		if x.kind != y.kind || x.number != y.number || x.text != y.text || !equalNodeTree(x.node, y.node) {
			return false
		}
	}
	for i := range a.children {
		if !equalNodeTree(a.children[i], b.children[i]) {
			return false
		}
	}
	return true
}
