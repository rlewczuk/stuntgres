package partition

import (
	"context"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// This is a bounded implication check for partition predicates, not an expression
// evaluator or a second binder. CHECK permits UNKNOWN. Endpoint reasoning is
// therefore performed only in the non-NULL key domain; explicit RANGE must first
// prove that domain, whereas its complement already accepts every NULL key.
type ProofGoal struct {
	left, Right *ProofGoal
	key         int
	Op          string
	value       sqltype.Value
}

func proofAnd(a, b *ProofGoal) *ProofGoal {
	if a.Op == "false" || b.Op == "false" {
		return &ProofGoal{Op: "false"}
	}
	if a.Op == "true" {
		return b
	}
	if b.Op == "true" {
		return a
	}
	return &ProofGoal{Op: "and", left: a, Right: b}
}
func proofOr(a, b *ProofGoal) *ProofGoal {
	if a.Op == "true" || b.Op == "true" {
		return &ProofGoal{Op: "true"}
	}
	if a.Op == "false" {
		return b
	}
	if b.Op == "false" {
		return a
	}
	return &ProofGoal{Op: "or", left: a, Right: b}
}

// Tuple predicates are lexicographic. Infinite suffixes terminate the finite
// prefix; they are not ordinary type infinity values.
func ProofTuple(tuple []catalog.PartitionDatum, at int, greater bool) *ProofGoal {
	datum := tuple[at]
	if datum.Kind != 0 {
		truth := datum.Kind < 0
		if !greater {
			truth = !truth
		}
		if truth {
			return &ProofGoal{Op: "true"}
		}
		return &ProofGoal{Op: "false"}
	}
	op := "<"
	if greater {
		op = ">="
	}
	if at == len(tuple)-1 {
		return &ProofGoal{key: at, Op: op, value: datum.Value}
	}
	rest := ProofTuple(tuple, at+1, greater)
	strict := "<"
	if greater {
		strict = ">"
	}
	return proofOr(&ProofGoal{key: at, Op: strict, value: datum.Value}, proofAnd(&ProofGoal{key: at, Op: "=", value: datum.Value}, rest))
}

func ConstraintProven(ctx context.Context, input sqltype.InputEnvironment, view catalog.Read, parent, relation *catalog.Relation, bound *catalog.PartitionMembership, exclude bool) (bool, error) {
	// HASH qualifications retain parent identity and are never replacement CHECKs.
	// Complement/default LIST implication is deliberately left to row validation.
	if bound.Strategy == parser.PartitionHash || bound.Strategy == parser.PartitionList && (exclude || bound.DefaultBound) {
		return false, ctx.Err()
	}
	var keys [32]expr.Expr
	in := analyze.LikeInput{Source: parent, TargetSlots: make([]int, len(parent.Columns))}
	for i, column := range parent.Columns {
		slot, ok := relation.Index[column.Name]
		if !ok {
			return false, ids.ErrCatalogReplaced
		}
		in.TargetSlots[i] = slot
	}
	for i, key := range parent.Partition.Keys {
		var node expr.Expr
		if key.Derived != nil {
			var err error
			node, err = stored.RemapLikeExpression(&in, key.Derived.Definition, relation, view)
			if err != nil {
				return false, err
			}
		} else {
			slot := in.TargetSlots[parent.IndexForAttribute(key.Attribute)]
			ref := view.CatalogOwner().Domain.Ref(view.Epoch(), relation.Address())
			ref.Address.SubID = relation.Attributes[slot]
			node = plan.ColumnExpr{Info: expr.Info{Usage: relation.Columns[slot].Usage, Property: expr.Properties{RowDependent: true}}, Origin: ref, Scope: 1, Frame: 1, Slot: slot}
		}
		if node.ResultUsage().Collation.ID != key.Usage.Collation.ID {
			node = plan.CollationExpr{Info: expr.Info{Usage: key.Usage, Property: node.Properties()}, Child: node}
		}
		keys[i] = node
	}
	proof := prover{catalog: view, ctx: ctx, input: input, relation: relation, keys: keys[:len(parent.Partition.Keys)], entries: parent.Partition.Keys}
	goalFor := func(membership *catalog.PartitionMembership, complement bool) (*ProofGoal, bool) {
		if membership.Strategy == parser.PartitionList {
			goal := &ProofGoal{Op: "false"}
			nullable := false
			for _, datum := range membership.Values {
				if datum.Value.IsNull() {
					goal = proofOr(goal, &ProofGoal{Op: "null", key: 0})
					nullable = true
				} else {
					goal = proofOr(goal, &ProofGoal{Op: "=", key: 0, value: datum.Value})
				}
			}
			return goal, nullable
		}
		if complement {
			return proofOr(ProofTuple(membership.Lower, 0, false), ProofTuple(membership.Upper, 0, true)), true
		}
		return proofAnd(ProofTuple(membership.Lower, 0, true), ProofTuple(membership.Upper, 0, false)), false
	}
	goal := &ProofGoal{Op: "true"}
	nullAllowed := exclude || bound.DefaultBound
	if bound.DefaultBound {
		for _, address := range parent.Partition.Children {
			child := view.MustRelation(address)
			if child.Membership.DefaultBound {
				continue
			}
			part, _ := goalFor(child.Membership, true)
			goal = proofAnd(goal, part)
		}
	} else {
		var nullable bool
		goal, nullable = goalFor(bound, exclude)
		nullAllowed = nullAllowed || nullable
	}
	if goal.Op == "true" && nullAllowed {
		return true, nil
	}
	if !nullAllowed {
		for at := range proof.keys {
			if !proof.nonNull(at) {
				return false, nil
			}
		}
	}
	return proof.implies(goal)
}

type prover struct {
	catalog  catalog.Read
	ctx      context.Context
	input    sqltype.InputEnvironment
	relation *catalog.Relation
	keys     []expr.Expr
	entries  []catalog.PartitionKeyEntry
}

func proofSame(a, b expr.Expr) bool {
	binder := analyze.Binder{Consumer: analyze.ConsumerContext{CheckDefinitionEquality: true}}
	return binder.SameGroupExpression(a, b)
}

func (p *prover) nonNull(at int) bool {
	key := p.keys[at]
	if column, ok := key.(plan.ColumnExpr); ok {
		for _, constraint := range p.relation.Constraints.NotNull {
			if constraint.Attribute == column.Origin.Address.SubID && !constraint.NotValid {
				return true
			}
		}
	}
	for _, check := range p.relation.Constraints.Check {
		if !check.NotValid && !check.NotEnforced && p.checkNonNull(check.Expression, at) {
			return true
		}
	}
	return false
}

func (p *prover) checkNonNull(node expr.Expr, at int) bool {
	switch e := node.(type) {
	case plan.NullTestExpr:
		return e.Not && p.sameKey(e.Child, at)
	case plan.LogicalExpr:
		if e.Op == parser.LogicalAnd {
			return p.checkNonNull(e.Left, at) || p.checkNonNull(e.Right, at)
		}
		if e.Op == parser.LogicalOr {
			return p.checkNonNull(e.Left, at) && p.checkNonNull(e.Right, at)
		}
	}
	return false
}

func (p *prover) implies(goal *ProofGoal) (bool, error) {
	if err := p.ctx.Err(); err != nil {
		return false, err
	}
	if goal.Op == "true" {
		return true, nil
	}
	if goal.Op == "and" {
		a, err := p.implies(goal.left)
		if err != nil || !a {
			return a, err
		}
		return p.implies(goal.Right)
	}
	for _, check := range p.relation.Constraints.Check {
		if check.NotValid || check.NotEnforced {
			continue
		}
		ok, err := p.fact(check.Expression, goal)
		if err != nil || ok {
			return ok, err
		}
	}
	return false, nil
}

func (p *prover) fact(node expr.Expr, goal *ProofGoal) (bool, error) {
	if goal.Op == "true" {
		return true, nil
	}
	if goal.Op == "and" {
		a, err := p.fact(node, goal.left)
		if err != nil || !a {
			return a, err
		}
		return p.fact(node, goal.Right)
	}
	// An OR fact needs every possible non-false branch. Different branches may
	// establish different alternatives of a lexicographic target predicate.
	if e, ok := node.(plan.LogicalExpr); ok && e.Op == parser.LogicalOr {
		a, err := p.fact(e.Left, goal)
		if err != nil || !a {
			return a, err
		}
		return p.fact(e.Right, goal)
	}
	if goal.Op == "or" {
		a, err := p.fact(node, goal.left)
		if err != nil || a {
			return a, err
		}
		a, err = p.fact(node, goal.Right)
		if err != nil || a {
			return a, err
		}
	}
	// A conjunction can supply facts jointly for an AND target, or a complete
	// disjunctive subpredicate for an OR target. Unknown unrelated facts cannot
	// establish a new comparison.
	if e, ok := node.(plan.LogicalExpr); ok && e.Op == parser.LogicalAnd {
		a, err := p.fact(e.Left, goal)
		if err != nil || a {
			return a, err
		}
		return p.fact(e.Right, goal)
	}
	if goal.Op == "or" {
		return false, nil
	}
	if e, ok := node.(plan.LiteralExpr); ok && e.Value.Type().ID() == sqltype.Bool {
		truth, err := plan.TruthOf(e.Value)
		return truth == plan.False, err
	}
	if e, ok := node.(plan.NullTestExpr); ok {
		if !p.sameKey(e.Child, goal.key) {
			return false, nil
		}
		if goal.Op == "null" {
			return !e.Not, nil
		}
		// IS NULL is a contradiction only in a separately proven non-NULL domain.
		return !e.Not && p.nonNull(goal.key), nil
	}
	if goal.Op == "null" {
		return false, nil
	}
	left, right, operator, ok := p.comparison(node, goal.key)
	if !ok || goal.Op == "false" {
		return false, nil
	}
	literal, matched, err := p.comparisonLiteral(right, goal.key)
	if err != nil {
		return false, err
	}
	if !p.sameKey(left, goal.key) || !matched {
		literal, matched, err = p.comparisonLiteral(left, goal.key)
		if err != nil {
			return false, err
		}
		if !matched || !p.sameKey(right, goal.key) {
			return false, nil
		}
		switch operator {
		case "<":
			operator = ">"
		case "<=":
			operator = ">="
		case ">":
			operator = "<"
		case ">=":
			operator = "<="
		}
	}
	entry := p.entries[goal.key]
	if literal.Value.IsNull() || literal.Value.Type() != entry.Usage.Type {
		return false, nil
	}
	order := 0
	if !sqltype.SameDatum(literal.Value, goal.value) {
		order, err = entry.Comparison.Compare(p.ctx, literal.Value, goal.value, p.input)
		if err != nil {
			return false, err
		}
	}
	switch goal.Op {
	case ">=":
		return (operator == ">" || operator == ">=" || operator == "=") && order >= 0, nil
	case ">":
		return operator == ">" && order >= 0 || (operator == ">=" || operator == "=") && order > 0, nil
	case "<":
		return operator == "<" && order <= 0 || (operator == "<=" || operator == "=") && order < 0, nil
	case "<=":
		return (operator == "<" || operator == "<=" || operator == "=") && order <= 0, nil
	case "=":
		return operator == "=" && order == 0, nil
	}
	return false, nil
}
