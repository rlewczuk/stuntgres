package sqltype

import (
	"context"
	"fmt"

	"stuntgres/internal/sqlstate"
)

// IndexForeignKeyComparison belongs to the selected supporting class. Operator
// family membership, not general predicate comparability, admits cross inputs.
// Coercion targets are unsized released class inputs, never the parent typmod.
// Original domain values retain their storage authority; comparison strips only
// their already-validated wrappers.
type IndexForeignKeyComparison struct {
	parent, child                 *Descriptor
	operatorParent, operatorChild *Descriptor
	parentCast, childCast         CoercionPlan
	parentConvert, childConvert   bool
	cross                         bool
	comparison                    IndexComparison
	childComparison               IndexComparison
	index                         IndexComparison
	gistEq                        bool
	gistOp                        ExclusionOperator
	period                        bool
	periodPlan                    TemporalPeriodComparison
}

func (p IndexForeignKeyComparison) IsPeriod() bool { return p.period }

func (p IndexForeignKeyComparison) PeriodPlan() TemporalPeriodComparison { return p.periodPlan }

// InputTypes identifies the selected operator inputs for released RI query
// diagnostics. It is comparison authority, not destination assignment typing.
func (p IndexForeignKeyComparison) InputTypes() (*Descriptor, *Descriptor) {
	return p.operatorParent, p.operatorChild
}

// EqualityInputs exposes the selected family's pf, pp and ff signatures in
// declaration-pair order. Enum operators use the released polymorphic identity.
func (p IndexForeignKeyComparison) EqualityInputs() ([3][2]ID, error) {
	if p.operatorParent == nil || p.operatorChild == nil {
		return [3][2]ID{}, fmt.Errorf("missing foreign-key operator inputs")
	}
	parent, child := p.operatorParent.ID(), p.operatorChild.ID()
	if p.period {
		if p.operatorParent.IsMultirange() {
			return [3][2]ID{{AnyMultirange, AnyMultirange}, {AnyMultirange, AnyMultirange}, {AnyMultirange, AnyMultirange}}, nil
		}
		return [3][2]ID{{AnyRange, AnyRange}, {AnyRange, AnyRange}, {AnyRange, AnyRange}}, nil
	}
	if p.operatorParent.IsEnum() {
		if !p.operatorChild.IsEnum() {
			return [3][2]ID{}, fmt.Errorf("invalid enum foreign-key operator inputs")
		}
		parent, child = AnyEnum, AnyEnum
	} else if p.gistEq && p.operatorParent.IsRange() {
		parent, child = AnyRange, AnyRange
	} else if p.gistEq && p.operatorParent.IsMultirange() {
		parent, child = AnyMultirange, AnyMultirange
	}
	return [3][2]ID{{parent, child}, {parent, parent}, {child, child}}, nil
}

type IndexForeignKeySupport struct{ Cross, Child IndexSupport }

func BindIndexForeignKey(
	parent, child Usage,
	class IndexClass,
	support IndexForeignKeySupport,
	lookup func(ID) (*Descriptor, bool),
) (IndexForeignKeyComparison, error) {
	if _, err := BindIndexOrdering(parent, class); err != nil {
		return IndexForeignKeyComparison{}, err
	}
	parent, child = parent.BaseUsage(), child.BaseUsage()
	for _, typ := range [2]*Descriptor{parent.Type, child.Type} {
		current, ok := lookup(typ.id)
		if !ok || current != typ {
			return IndexForeignKeyComparison{}, sqlstate.New("42804", "incompatible foreign-key descriptor generation")
		}
	}
	plan := IndexForeignKeyComparison{parent: parent.Type, child: child.Type, operatorParent: parent.Type, operatorChild: child.Type}
	if !class.enum {
		input, ok := lookup(class.input)
		if !ok || !input.Concrete() {
			return plan, fmt.Errorf("missing foreign-key class input descriptor")
		}
		plan.operatorParent, plan.operatorChild = input, input
		if support.Cross.Member != 0 {
			plan.operatorChild = child.Type
		}
	}
	// Binary-compatible same-base inputs already have the selected index's
	// equality semantics, including enums and CIDR through inet_ops.
	if parent.Type == child.Type {
		var err error
		plan.index, err = BindIndexOrdering(parent, class)
		return plan, err
	}
	if class.enum {
		return plan, sqlstate.New("42804", "incompatible foreign-key index inputs")
	}
	input, ok := lookup(class.input)
	if !ok || !input.Concrete() {
		return plan, fmt.Errorf("missing foreign-key class input descriptor")
	}
	parentInput, childInput := input.Usage(), input.Usage()
	// Foreign-key probes use the supporting index's comparison authority.
	parentInput.Collation = parent.Collation
	if support.Cross.Member != 0 {
		// Preserve genuine mixed-width members: no narrowing int8 into int4.
		childInput = child.Type.Usage()
		plan.cross = true
	}
	var err error
	plan.parentCast, err = PlanCoercion(parent, parentInput, Implicit)
	if err != nil {
		return plan, err
	}
	plan.childCast, err = PlanCoercion(child, childInput, Implicit)
	if err != nil {
		return plan, err
	}
	plan.parentConvert, plan.childConvert = parent.Type != parentInput.Type, child.Type != childInput.Type
	if plan.cross {
		plan.comparison, err = bindIndexPair(parentInput, childInput, support.Cross)
		if err == nil {
			plan.childComparison, err = bindIndexPair(childInput, childInput, support.Child)
		}
	} else {
		plan.index, err = BindIndexOrdering(parentInput, class)
	}
	return plan, err
}

// PrepareChild applies the admitted input coercion once for an ordered probe.
func (p *IndexForeignKeyComparison) PrepareChild(ctx context.Context, child Value, input InputEnvironment) (Value, error) {
	child, err := child.BaseValue()
	if err != nil {
		return Value{}, err
	}
	if child.Type() != p.child {
		return Value{}, fmt.Errorf("invalid foreign-key child generation")
	}
	if p.childConvert {
		return p.childCast.Apply(ctx, child, input, OutputEnvironment{})
	}
	return child, nil
}

// Compare orders an index-side parent against an ordinary referencing value.
func (p *IndexForeignKeyComparison) Compare(ctx context.Context, parent, child Value, input InputEnvironment) (int, error) {
	child, err := p.PrepareChild(ctx, child, input)
	if err != nil {
		return 0, err
	}
	return p.ComparePrepared(ctx, parent, child, input)
}

// ComparePrepared preserves provider/generation authority while avoiding a
// repeated child cast for every entry visited by a lower-bound/equal-run probe.
func (p *IndexForeignKeyComparison) ComparePrepared(ctx context.Context, parent, child Value, input InputEnvironment) (int, error) {
	parent, err := parent.BaseValue()
	if err != nil {
		return 0, err
	}
	childType := p.child
	if p.childConvert {
		childType = p.childCast.target.Type
	}
	if parent.Type() != p.parent || child.Type() != childType {
		return 0, fmt.Errorf("invalid foreign-key comparison generation")
	}
	if p.parentConvert {
		parent, err = p.parentCast.Apply(ctx, parent, input, OutputEnvironment{})
		if err != nil {
			return 0, err
		}
	}
	if p.cross {
		return p.comparison.Compare(ctx, parent, child, input)
	}
	if p.gistEq {
		matched, err := p.gistOp.MatchesWithEnvironment(ctx, parent, child, input)
		if err != nil {
			return 0, err
		}
		if matched {
			return 0, nil
		}
		return 1, nil
	}
	if p.period {
		matched, err := p.periodPlan.Overlaps(ctx, parent, child, input)
		if err != nil {
			return 0, err
		}
		if matched {
			return 0, nil
		}
		return 1, nil
	}
	return p.index.Compare(ctx, parent, child, input)
}

// EqualChildren uses the admitted family's same-child equality, including
// cross-width members. For temporal PERIOD columns it checks after <@ before
// (matching PostgreSQL's ri_KeysEqual).
func (p *IndexForeignKeyComparison) EqualChildren(ctx context.Context, before, after Value, input InputEnvironment) (bool, error) {
	if before.IsNull() || after.IsNull() {
		return false, nil
	}
	if p.period {
		return p.periodPlan.ContainedBy(ctx, after, before, input)
	}
	left, err := p.PrepareChild(ctx, before, input)
	if err != nil {
		return false, err
	}
	right, err := p.PrepareChild(ctx, after, input)
	if err != nil {
		return false, err
	}
	if p.gistEq {
		return p.gistOp.MatchesWithEnvironment(ctx, left, right, input)
	}
	var comparison int
	if p.cross {
		comparison, err = p.childComparison.Compare(ctx, left, right, input)
	} else {
		comparison, err = p.index.Compare(ctx, left, right, input)
	}
	return comparison == 0, err
}

func BindGiSTForeignKeyEquality(
	parent, child Usage,
	class IndexClass,
	eqOp ExclusionOperator,
	lookup func(ID) (*Descriptor, bool),
) (IndexForeignKeyComparison, error) {
	parent, child = parent.BaseUsage(), child.BaseUsage()
	for _, typ := range [2]*Descriptor{parent.Type, child.Type} {
		current, ok := lookup(typ.id)
		if !ok || current != typ {
			return IndexForeignKeyComparison{}, sqlstate.New("42804", "incompatible foreign-key descriptor generation")
		}
	}
	plan := IndexForeignKeyComparison{
		parent:         parent.Type,
		child:          child.Type,
		operatorParent: parent.Type,
		operatorChild:  child.Type,
		gistEq:         true,
		gistOp:         eqOp,
	}
	if parent.Type == child.Type {
		if !class.enum && class.input != 0 && class.input != AnyRange && class.input != AnyMultirange {
			if input, ok := lookup(class.input); ok && input.Concrete() {
				plan.operatorParent, plan.operatorChild = input, input
				if parent.Type != input {
					target := input.Usage()
					target.Collation = parent.Collation
					var err error
					plan.parentCast, err = PlanCoercion(parent, target, Implicit)
					if err != nil {
						return plan, err
					}
					plan.childCast, err = PlanCoercion(child, target, Implicit)
					if err != nil {
						return plan, err
					}
					plan.parentConvert, plan.childConvert = true, true
				}
			}
		}
		return plan, nil
	}
	if class.enum || class.input == AnyRange || class.input == AnyMultirange {
		return plan, sqlstate.New("42804", "incompatible foreign-key index inputs")
	}
	input, ok := lookup(class.input)
	if !ok || !input.Concrete() {
		return plan, sqlstate.New("42804", "incompatible foreign-key index inputs")
	}
	target := input.Usage()
	target.Collation = parent.Collation
	var err error
	plan.parentCast, err = PlanCoercion(parent, target, Implicit)
	if err != nil {
		return plan, err
	}
	plan.childCast, err = PlanCoercion(child, target, Implicit)
	if err != nil {
		return plan, err
	}
	plan.parentConvert = parent.Type != target.Type
	plan.childConvert = child.Type != target.Type
	plan.operatorParent, plan.operatorChild = input, input
	return plan, nil
}

func BindGiSTForeignKeyPeriod(
	parent, child Usage,
	lookup func(ID) (*Descriptor, bool),
) (IndexForeignKeyComparison, error) {
	periodPlan, err := BindTemporalPeriodComparison(parent, child, lookup)
	if err != nil {
		return IndexForeignKeyComparison{}, err
	}
	baseParent, baseChild := parent.BaseUsage(), child.BaseUsage()
	return IndexForeignKeyComparison{
		parent:         baseParent.Type,
		child:          baseChild.Type,
		operatorParent: baseParent.Type,
		operatorChild:  baseChild.Type,
		period:         true,
		periodPlan:     periodPlan,
	}, nil
}
