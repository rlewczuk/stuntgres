package plan

import (
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// JoinRestriction retains the legacy left-input operation without call proofs.
// Its proof-bearing counterpart also places total right/connecting conjuncts.
// Both preserve canonical ownership and return execution-private copies.
func JoinRestriction(root Node, predicate expr.Expr) Node {
	return (JoinAssociationProof{}).Restrict(root, predicate)
}

// Restrict places conjuncts using the existing selected-call proof when present.
// Plain is association-only; restriction never reorders or recaptures sources.
// A missing AdmittedCall keeps the legacy left-only behavior.
func (proof JoinAssociationProof) Restrict(root Node, predicate expr.Expr) Node {
	join, ok := root.(*JoinNode)
	if !ok || join.OutputSlots != nil || join.Kind != parser.JoinInner && join.Kind != parser.JoinLeft || len(join.Merges) != 0 {
		return nil
	}
	ordinary := proof.AdmittedCall != nil && join.Kind == parser.JoinInner && !join.CorrelatedRight &&
		join.CorrelationPrefix == 0 && !join.CorrelationIdentityPrefix && len(join.Correlations) == 0
	scalar := func(node expr.Expr, shift int) (expr.Expr, bool, bool) {
		return mapAssociationScalar(node, join.Frame, func(c ColumnExpr) (ColumnExpr, bool) {
			if c.Slot < shift || c.Slot >= join.LeftWidth+join.RightWidth {
				return c, false
			}
			schema, slot := join.Left.Schema(), c.Slot
			if slot >= join.LeftWidth {
				schema, slot = join.Right.Schema(), slot-join.LeftWidth
			}
			if slot < 0 || slot >= len(schema) || schema[slot].Usage != c.Usage {
				return c, false
			}
			c.Slot -= shift
			return c, true
		}, proof.AdmittedCall)
	}
	if ordinary && join.Predicate != nil {
		_, _, ordinary = scalar(join.Predicate, 0)
	}
	// The first pass observes the conjuncts; the second keeps connecting ones in
	// the residual when a non-literal residual reads one input or none, so its errors are
	// not filtered by the ON, and keeps non-keys there when the ON has a key.
	keyed, blocked, final := ordinary && joinRestrictionKeyed(join, join.Predicate), false, false
	var partition func(expr.Expr) [4]expr.Expr
	partition = func(predicate expr.Expr) (parts [4]expr.Expr) {
		if logical, ok := predicate.(LogicalExpr); ok && logical.Op == parser.LogicalAnd && !logical.QueryRight {
			left, right := partition(logical.Left), partition(logical.Right)
			for i := range parts {
				parts[i] = joinRestrictionAnd(logical, left[i], right[i])
			}
			return parts
		}
		place := 3
		if JoinLeftRestriction(join, predicate) {
			place = 0
		} else if ordinary {
			sides, err := JoinExpressionSides(predicate, join.LeftWidth, join.RightWidth)
			shift := 0
			if sides == 2 {
				shift = join.LeftWidth
			}
			if err == nil && (sides == 2 || sides == 3) {
				if mapped, _, safe := scalar(predicate, shift); safe {
					key := sides == 3 && joinRestrictionKeyed(join, predicate)
					keyed = keyed || key
					if sides == 2 || !final || !blocked && (key || !keyed) {
						predicate, place = mapped, int(sides)-1
					}
				}
			}
			// A literal (a parameter comparison folded to NULL) cannot raise an error.
			_, literal := predicate.(LiteralExpr)
			blocked = blocked || place == 3 && sides != 3 && !literal
		}
		parts[place] = predicate
		return parts
	}
	partition(predicate)
	final = true
	parts := partition(predicate)
	if parts[0] == nil && parts[1] == nil && parts[2] == nil {
		return nil
	}
	copy := *join
	if copy.ScanOwner == nil {
		copy.ScanOwner = join
	}
	if parts[0] != nil {
		copy.Left = &FilterNode{QuerySchema: join.Left.Schema(), Child: join.Left, Predicate: parts[0], NoJoinAssociation: true}
	}
	if parts[1] != nil {
		copy.Right = &FilterNode{QuerySchema: join.Right.Schema(), Child: join.Right, Predicate: parts[1], NoJoinAssociation: true}
	}
	if parts[2] != nil {
		copy.Predicate = joinRestrictionAnd(LogicalExpr{Info: expr.InfoOf(parts[2]), Op: parser.LogicalAnd}, join.Predicate, parts[2])
	}
	if parts[3] == nil {
		return &copy
	}
	return &FilterNode{QuerySchema: join.Schema(), Child: &copy, Predicate: parts[3], NoJoinAssociation: true}
}

func joinRestrictionAnd(template LogicalExpr, left, right expr.Expr) expr.Expr {
	if left == nil {
		return right
	}
	if right == nil {
		return left
	}
	template.Left, template.Right = left, right
	template.Property = expr.MergeProperties(left.Properties(), right.Properties())
	return template
}

// joinRestrictionKeyed reports whether a conjunct of e is a builtin-shaped
// key = key equality between the join's inputs, a hash join key
// candidate. Without one, no ON can hash, so any connecting conjunct may join it.
func joinRestrictionKeyed(join *JoinNode, e expr.Expr) bool {
	if logical, ok := e.(LogicalExpr); ok && logical.Op == parser.LogicalAnd && !logical.QueryRight {
		return joinRestrictionKeyed(join, logical.Left) || joinRestrictionKeyed(join, logical.Right)
	}
	c, ok := e.(ComparisonExpr)
	if !ok || c.Operator != "=" || !joinRestrictionKey(join, c.Left) || !joinRestrictionKey(join, c.Right) {
		return false
	}
	sides, err := JoinExpressionSides(c, join.LeftWidth, join.RightWidth)
	_, groupingErr := c.Predicate.EqualityGrouping()
	return err == nil && sides == 3 && groupingErr == nil
}

// joinRestrictionKey mirrors exec's joinKey: a plain column of the join's own
// frame, maybe under casts between OID types, which only relabel it.
func joinRestrictionKey(join *JoinNode, e expr.Expr) bool {
	oid := func(t *sqltype.Descriptor) bool {
		id := sqltype.ID(0)
		if t != nil {
			id = t.ID()
		}
		return id == sqltype.Oid || id == sqltype.Regclass || id == sqltype.Regtype || id == sqltype.Regrole ||
			sqltype.IsOperatorAlias(id) || sqltype.IsRoutineAlias(id) || sqltype.IsRegObjectAlias(id) || sqltype.IsRegTS(id)
	}
	for coercion, ok := e.(CoercionExpr); ok; coercion, ok = e.(CoercionExpr) {
		if !oid(coercion.ResultUsage().Type) || !oid(coercion.Child.ResultUsage().Type) {
			return false
		}
		e = coercion.Child
	}
	c, ok := e.(ColumnExpr)
	return ok && c.Virtual == nil && !c.MergeSource && c.Scope == 1 && c.Frame == join.Frame
}

// PartitionJoinConjuncts splits a top-level conjunction into the conjuncts
// JoinLeftRestriction admits and the rest; any other expression moves or stays
// whole. Ordinary Boolean evaluation of each part is unchanged.
func PartitionJoinConjuncts(join *JoinNode, predicate expr.Expr) (before, after expr.Expr) {
	if join.OutputSlots != nil {
		return nil, predicate
	}
	if logical, ok := predicate.(LogicalExpr); ok && logical.Op == parser.LogicalAnd && !logical.QueryRight {
		leftBefore, leftAfter := PartitionJoinConjuncts(join, logical.Left)
		rightBefore, rightAfter := PartitionJoinConjuncts(join, logical.Right)
		combine := func(left, right expr.Expr) expr.Expr {
			if left == nil {
				return right
			}
			if right == nil {
				return left
			}
			copy := logical
			copy.Left, copy.Right = left, right
			copy.Property = expr.MergeProperties(left.Properties(), right.Properties())
			return copy
		}
		return combine(leftBefore, rightBefore), combine(leftAfter, rightAfter)
	}
	if JoinLeftRestriction(join, predicate) {
		return predicate, nil
	}
	return nil, predicate
}

// JoinLeftRestriction reports whether predicate may run on the join's left
// input instead of on joined rows: it reads only left columns of the join's own
// frame, and its evaluation properties do not depend on where it runs.
func JoinLeftRestriction(join *JoinNode, predicate expr.Expr) bool {
	if join.OutputSlots != nil {
		return false
	}
	if logical, ok := predicate.(LogicalExpr); ok && logical.QueryRight {
		return false
	}
	properties := predicate.Properties()
	if properties.Volatility == expr.Volatile || properties.StageDependent || properties.DomainDependent || properties.RuntimeDomainConversion {
		return false
	}
	currentFrame := true
	WalkExpression(predicate, func(expr expr.Expr) {
		if column, ok := expr.(ColumnExpr); ok && (column.Frame != join.Frame || column.Virtual != nil) {
			currentFrame = false
		}
	})
	if !currentFrame {
		return false
	}
	sides, err := JoinExpressionSides(predicate, join.LeftWidth, join.RightWidth)
	if err != nil || sides != 1 {
		// An unsupported dependency form is not a SQL failure or permission
		// to reorder it; the original post-join filter remains authoritative.
		return false
	}
	return true
}

// Slots, including descendant synthetic merged slots, belong to child frames.
// Physical origins are deliberately irrelevant to FULL path capability.
func JoinExpressionSides(node expr.Expr, leftWidth, rightWidth int) (uint8, error) {
	if node == nil {
		return 0, nil
	}
	if e, ok := node.(ColumnExpr); ok {
		if e.Slot < 0 || e.Slot >= leftWidth+rightWidth {
			return 0, fmt.Errorf("stuntgres: invalid join expression slot")
		}
		if e.Slot < leftWidth {
			return 1, nil
		}
		return 2, nil
	}
	var result uint8
	child := func(e expr.Expr) error {
		side, err := JoinExpressionSides(e, leftWidth, rightWidth)
		result |= side
		return err
	}
	var children []expr.Expr
	switch e := node.(type) {
	case LiteralExpr, ParameterExpr:
		return 0, nil
	case RowExpr:
		children = e.Fields
	case FieldExpr:
		return JoinExpressionSides(e.Base, leftWidth, rightWidth)
	case ArrayExpr:
		children = e.Elements
	case SubscriptExpr:
		sides, err := JoinExpressionSides(e.Base, leftWidth, rightWidth)
		if err != nil {
			return 0, err
		}
		for _, s := range e.Subscripts {
			for _, child := range [2]expr.Expr{s.Lower, s.Upper} {
				if child == nil {
					continue
				}
				side, err := JoinExpressionSides(child, leftWidth, rightWidth)
				if err != nil {
					return 0, err
				}
				sides |= side
			}
		}
		return sides, nil
	case CoercionExpr:
		return JoinExpressionSides(e.Child, leftWidth, rightWidth)
	case CollationExpr:
		return JoinExpressionSides(e.Child, leftWidth, rightWidth)
	case SelectedOperatorExpr:
		return JoinExpressionSides(e.Provider, leftWidth, rightWidth)
	case ArithmeticExpr:
		children = []expr.Expr{e.Left, e.Right}
	case BitwiseExpr:
		children = []expr.Expr{e.Left, e.Right}
	case RowComparisonExpr:
		var sides uint8
		for _, pair := range e.Comparisons {
			left, err := JoinExpressionSides(pair.Left, leftWidth, rightWidth)
			if err != nil {
				return 0, err
			}
			right, err := JoinExpressionSides(pair.Right, leftWidth, rightWidth)
			if err != nil {
				return 0, err
			}
			sides |= left | right
		}
		return sides, nil
	case ScalarArrayComparisonExpr:
		sides, err := JoinExpressionSides(e.Left, leftWidth, rightWidth)
		if err != nil {
			return 0, err
		}
		if e.Array != nil {
			side, err := JoinExpressionSides(e.Array, leftWidth, rightWidth)
			if err != nil {
				return 0, err
			}
			sides |= side
		}
		for _, item := range e.Items {
			side, err := JoinExpressionSides(item, leftWidth, rightWidth)
			if err != nil {
				return 0, err
			}
			sides |= side
		}
		return sides, nil
	case ComparisonExpr:
		children = []expr.Expr{e.Left, e.Right}
	case LogicalExpr:
		children = []expr.Expr{e.Left, e.Right}
	case DistinctExpr:
		children = []expr.Expr{e.Left, e.Right}
	case LikeExpr:
		children = []expr.Expr{e.Left, e.Right}
	case NullTestExpr:
		children = []expr.Expr{e.Child}
	case TruthTestExpr:
		children = []expr.Expr{e.Child}
	case ConditionalExpr:
		children = e.Args
	case ExtensionPathsExpr:
		return JoinExpressionSides(e.Arg, leftWidth, rightWidth)
	case InstalledTextExpr:
		if err := child(e.Dictionary); err != nil {
			return 0, err
		}
		if err := child(e.Arg); err != nil {
			return 0, err
		}
		return result, nil
	case CaseExpr:
		if err := child(e.Test); err != nil {
			return 0, err
		}
		if err := child(e.Otherwise); err != nil {
			return 0, err
		}
		for _, arm := range e.Arms {
			if err := child(arm.Condition); err != nil {
				return 0, err
			}
			if err := child(arm.Test); err != nil {
				return 0, err
			}
			if err := child(arm.Result); err != nil {
				return 0, err
			}
		}
		return result, nil
	case expr.Composite:
		// Last, so the explicit cases above keep precedence over embedded nodes.
		children = e.Children()
	default:
		return 0, fmt.Errorf("stuntgres: unsupported join dependency expression %T", node)
	}
	for _, e := range children {
		if err := child(e); err != nil {
			return 0, err
		}
	}
	return result, nil
}
