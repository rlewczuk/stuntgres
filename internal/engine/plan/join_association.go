package plan

import (
	"slices"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// JoinAssociationProof borrows execution-private original-source/call proofs.
type JoinAssociationProof struct {
	Plain        func(*SourceNode) bool
	AdmittedCall func(expr.Expr) bool
}

func associationJoin(j *JoinNode, frame uint32) bool {
	if j == nil || j.Kind != parser.JoinInner || !j.Comma || j.Frame != frame || j.Predicate != nil || j.OutputSlots != nil || j.RangeName != "" || len(j.ColumnAliases) != 0 || j.PresenceSlot != 0 || len(j.Merges) != 0 || j.CorrelatedRight || j.CorrelationPrefix != 0 || j.CorrelationIdentityPrefix || len(j.Correlations) != 0 || j.Left == nil || j.Right == nil {
		return false
	}
	left, right := j.Left.Schema(), j.Right.Schema()
	return j.LeftWidth == len(left) && j.RightWidth == len(right) && len(j.QuerySchema) == len(left)+len(right) && slices.Equal(j.QuerySchema[:len(left)], left) && slices.Equal(j.QuerySchema[len(left):], right)
}

// associationSelect retains the original lexical AND templates and multiplicity.
func associationSelect(e expr.Expr, selected func(expr.Expr, int) bool, cursor *int) (expr.Expr, bool) {
	if n, ok := e.(LogicalExpr); ok && n.Op == parser.LogicalAnd && !n.QueryRight {
		left, a := associationSelect(n.Left, selected, cursor)
		right, b := associationSelect(n.Right, selected, cursor)
		if a && b {
			return e, true
		}
		if left == nil {
			return right, false
		}
		if right == nil {
			return left, false
		}
		n.Left, n.Right = left, right
		return n, false
	}
	index := *cursor
	*cursor++
	if selected(e, index) {
		return e, true
	}
	return nil, false
}

func associationColumn(e expr.Expr) (ColumnExpr, bool) {
	for {
		if n, ok := e.(CoercionExpr); ok {
			e = n.Child
			continue
		}
		n, ok := e.(ColumnExpr)
		return n, ok
	}
}

// AssociateJoinPrefix changes only a certified contiguous leftmost comma prefix.
func AssociateJoinPrefix(root Node, predicate expr.Expr, proof JoinAssociationProof) Node {
	outer, ok := root.(*JoinNode)
	if !ok || outer == nil || predicate == nil || proof.Plain == nil || proof.AdmittedCall == nil {
		return nil
	}
	var spine []*JoinNode
	first := root
	for {
		j, ok := first.(*JoinNode)
		if !ok {
			break
		}
		if !associationJoin(j, outer.Frame) {
			return nil
		}
		spine = append(spine, j)
		first = j.Left
	}
	slices.Reverse(spine)
	plain := func(node Node) (*SourceNode, bool) {
		source, ok := node.(*SourceNode)
		return source, ok && source != nil && source.Occurrence >= 0 && source.Sample == nil && source.PresenceSlot == 0 && proof.Plain(source)
	}
	source, ok := plain(first)
	if !ok {
		return nil
	}
	leaves := []*SourceNode{source}
	for _, j := range spine {
		source, ok := plain(j.Right)
		if !ok {
			break
		}
		for _, previous := range leaves {
			if previous.Occurrence == source.Occurrence {
				return nil
			}
		}
		leaves = append(leaves, source)
	}
	if len(leaves) < 2 {
		return nil
	}
	region := spine[len(leaves)-2]
	owner := make([]int, len(root.Schema()))
	for i := range owner {
		owner[i] = -1
	}
	starts := make([]int, len(leaves))
	width := 0
	for i, leaf := range leaves {
		starts[i] = width
		for range leaf.Schema() {
			owner[width] = i
			width++
		}
	}
	validColumn := func(c ColumnExpr) (ColumnExpr, bool) {
		return c, c.Slot < len(owner) && c.Usage == root.Schema()[c.Slot].Usage
	}
	if _, _, supported := mapAssociationScalar(predicate, outer.Frame, validColumn, proof.AdmittedCall); !supported || predicate.ResultUsage().Type.ID() != sqltype.Bool {
		return nil
	}
	var clauses []expr.Expr
	cursor := 0
	associationSelect(predicate, func(e expr.Expr, _ int) bool {
		clauses = append(clauses, e)
		return true
	}, &cursor)
	dependencies := make([][]int, len(clauses))
	locals := make([]bool, len(leaves))
	var edges [][2]int
	seen := make([]bool, len(leaves)+1)
	for i, clause := range clauses {
		clear(seen)
		_, _, supported := mapAssociationScalar(clause, outer.Frame, func(c ColumnExpr) (ColumnExpr, bool) {
			index := owner[c.Slot]
			if index < 0 {
				index = len(leaves)
			}
			seen[index] = true
			return c, true
		}, proof.AdmittedCall)
		if !supported {
			return nil
		}
		for index, used := range seen {
			if used {
				dependencies[i] = append(dependencies[i], index)
			}
		}
		if deps := dependencies[i]; len(deps) == 1 && deps[0] < len(leaves) {
			locals[deps[0]] = true
		}
		comparison, ok := clause.(ComparisonExpr)
		if !ok || comparison.Operator != "=" {
			continue
		}
		left, a := associationColumn(comparison.Left)
		right, b := associationColumn(comparison.Right)
		if a && b && owner[left.Slot] >= 0 && owner[right.Slot] >= 0 && owner[left.Slot] != owner[right.Slot] {
			edges = append(edges, [2]int{owner[left.Slot], owner[right.Slot]})
		}
	}
	seed := 0
	for i, constrained := range locals {
		if constrained {
			seed = i
			break
		}
	}
	order := []int{seed}
	used := make([]bool, len(leaves))
	used[seed] = true
	for len(order) < len(leaves) {
		next := -1
		for candidate := range leaves {
			if used[candidate] {
				continue
			}
			for _, edge := range edges {
				if edge[0] == candidate && used[edge[1]] || edge[1] == candidate && used[edge[0]] {
					next = candidate
					break
				}
			}
			if next >= 0 {
				break
			}
		}
		if next < 0 {
			return nil
		}
		used[next] = true
		order = append(order, next)
	}
	unchanged := true
	position, destination := make([]int, len(leaves)), make([]int, len(leaves))
	width = 0
	for i, leaf := range order {
		unchanged = unchanged && i == leaf
		position[leaf], destination[leaf] = i, width
		width += len(leaves[leaf].Schema())
	}
	if unchanged {
		return nil
	}
	permutation := make([]int, width)
	for leaf, source := range leaves {
		for slot := range source.Schema() {
			permutation[starts[leaf]+slot] = destination[leaf] + slot
		}
	}
	// Assignment codes: negative leaf-local, nonnegative join step, n residual.
	assigned := make([]int, len(clauses))
	for i, deps := range dependencies {
		assigned[i] = len(leaves)
		if len(deps) == 0 || deps[len(deps)-1] == len(leaves) {
			continue
		}
		if len(deps) == 1 {
			assigned[i] = -deps[0] - 1
			continue
		}
		assigned[i] = 0
		for _, leaf := range deps {
			assigned[i] = max(assigned[i], position[leaf])
		}
	}
	supported := true
	selectMapped := func(code, local int) expr.Expr {
		cursor := 0
		selected, _ := associationSelect(predicate, func(_ expr.Expr, i int) bool { return assigned[i] == code }, &cursor)
		if selected == nil || code == len(leaves) {
			return selected
		}
		mapped, _, ok := mapAssociationScalar(selected, outer.Frame, func(c ColumnExpr) (ColumnExpr, bool) {
			if local >= 0 {
				c.Slot -= starts[local]
			} else {
				c.Slot = permutation[c.Slot]
			}
			return c, true
		}, proof.AdmittedCall)
		supported = supported && ok
		return mapped
	}
	var result Node
	for step, leaf := range order {
		var input Node = leaves[leaf]
		if local := selectMapped(-leaf-1, leaf); local != nil {
			input = &FilterNode{QuerySchema: input.Schema(), Child: input, Predicate: local, NoJoinAssociation: true}
		}
		if result == nil {
			result = input
			continue
		}
		schema := make(QuerySchema, 0, len(result.Schema())+len(input.Schema()))
		schema = append(schema, result.Schema()...)
		schema = append(schema, input.Schema()...)
		result = &JoinNode{QuerySchema: schema, Kind: parser.JoinInner, Comma: true, Left: result, Right: input, LeftWidth: len(result.Schema()), RightWidth: len(input.Schema()), Frame: outer.Frame, Predicate: selectMapped(step, -1)}
	}
	boundary := result.(*JoinNode)
	clear(owner[:width])
	for outward, slot := range permutation {
		if slot < 0 || slot >= width || owner[slot] != 0 || region.QuerySchema[outward].Usage != boundary.QuerySchema[slot].Usage {
			return nil
		}
		owner[slot] = 1
	}
	boundary.QuerySchema, boundary.OutputSlots = region.QuerySchema, permutation
	for _, original := range spine[len(leaves)-1:] {
		copy := *original
		copy.Left = result
		if copy.ScanOwner == nil {
			copy.ScanOwner = original
		}
		result = &copy
	}
	if residual := selectMapped(len(leaves), -1); residual != nil {
		result = &FilterNode{QuerySchema: root.Schema(), Child: result, Predicate: residual, NoJoinAssociation: true}
	}
	if !supported {
		return nil
	}
	return result
}
