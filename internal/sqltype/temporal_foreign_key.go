package sqltype

import (
	"context"
	"fmt"

	"stuntgres/internal/sqlstate"
)

// TemporalPeriodComparison holds immutable range/multirange operator plans for
// temporal FOREIGN KEY (... PERIOD col) enforcement.
type TemporalPeriodComparison struct {
	typ       *Descriptor
	rangeType *Descriptor
	overlaps  RangeOperatorPlan // typ && typ -> bool
	intersect RangeOperatorPlan // typ * typ -> typ
	contained RangeOperatorPlan // typ <@ typ -> bool
}

func BindTemporalPeriodComparison(parent, child Usage, lookup func(ID) (*Descriptor, bool)) (TemporalPeriodComparison, error) {
	parent, child = parent.BaseUsage(), child.BaseUsage()
	for _, typ := range [2]*Descriptor{parent.Type, child.Type} {
		if typ == nil {
			return TemporalPeriodComparison{}, sqlstate.New("42804", "incompatible foreign-key period type")
		}
		current, ok := lookup(typ.id)
		if !ok || current != typ {
			return TemporalPeriodComparison{}, sqlstate.New("42804", "incompatible foreign-key descriptor generation")
		}
	}
	if parent.Type != child.Type || (!parent.Type.IsRange() && !parent.Type.IsMultirange()) {
		return TemporalPeriodComparison{}, sqlstate.New("42804", "incompatible foreign-key period types")
	}
	rangeType := operatorRangeType(parent.Type)
	if rangeType == nil {
		return TemporalPeriodComparison{}, sqlstate.New("42804", "incompatible foreign-key period types")
	}
	u := parent.Type.Usage()
	boolRes := RangeOperatorResult(rangeOverlap, parent.Type, parent.Type)
	if boolRes == nil {
		return TemporalPeriodComparison{}, sqlstate.New("42804", "incompatible foreign-key period types")
	}
	overlaps, err := BindRangeOperator(rangeOverlap, boolRes.Usage(), u, u)
	if err != nil {
		return TemporalPeriodComparison{}, err
	}
	intersect, err := BindRangeOperator(rangeIntersection, u, u, u)
	if err != nil {
		return TemporalPeriodComparison{}, err
	}
	contained, err := BindRangeOperator(rangeContained, boolRes.Usage(), u, u)
	if err != nil {
		return TemporalPeriodComparison{}, err
	}
	return TemporalPeriodComparison{
		typ:       parent.Type,
		rangeType: rangeType,
		overlaps:  overlaps,
		intersect: intersect,
		contained: contained,
	}, nil
}

func (p TemporalPeriodComparison) Overlaps(ctx context.Context, a, b Value, env InputEnvironment) (bool, error) {
	if a.IsNull() || b.IsNull() {
		return false, nil
	}
	left, err := a.BaseValue()
	if err != nil {
		return false, err
	}
	right, err := b.BaseValue()
	if err != nil {
		return false, err
	}
	if left.Type() != p.typ || right.Type() != p.typ {
		return false, fmt.Errorf("invalid temporal foreign-key period generation")
	}
	res, err := p.overlaps.EvaluateWithEnvironment(ctx, [2]Value{left, right}, env)
	if err != nil || res.IsNull() {
		return false, err
	}
	return res.boolean, nil
}

func (p TemporalPeriodComparison) Intersect(ctx context.Context, a, b Value, env InputEnvironment) (Value, error) {
	if a.IsNull() || b.IsNull() {
		return Null(p.typ), nil
	}
	left, err := a.BaseValue()
	if err != nil {
		return Value{}, err
	}
	right, err := b.BaseValue()
	if err != nil {
		return Value{}, err
	}
	if left.Type() != p.typ || right.Type() != p.typ {
		return Value{}, fmt.Errorf("invalid temporal foreign-key period generation")
	}
	return p.intersect.EvaluateWithEnvironment(ctx, [2]Value{left, right}, env)
}

func (p TemporalPeriodComparison) ContainedBy(ctx context.Context, a, b Value, env InputEnvironment) (bool, error) {
	if a.IsNull() || b.IsNull() {
		return false, nil
	}
	left, err := a.BaseValue()
	if err != nil {
		return false, err
	}
	right, err := b.BaseValue()
	if err != nil {
		return false, err
	}
	if left.Type() != p.typ || right.Type() != p.typ {
		return false, fmt.Errorf("invalid temporal foreign-key period generation")
	}
	res, err := p.contained.EvaluateWithEnvironment(ctx, [2]Value{left, right}, env)
	if err != nil || res.IsNull() {
		return false, err
	}
	return res.boolean, nil
}

// CoveredBy reports whether target is contained in the union (range_agg) of periods.
// An empty periods slice yields false (matching range_agg returning NULL on zero rows).
func (p TemporalPeriodComparison) CoveredBy(ctx context.Context, target Value, periods []Value, env InputEnvironment) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if target.IsNull() || len(periods) == 0 {
		return false, nil
	}
	child, err := target.BaseValue()
	if err != nil {
		return false, err
	}
	if child.Type() != p.typ {
		return false, fmt.Errorf("invalid temporal foreign-key period generation")
	}
	members := make([]rangeDatum, 0, len(periods))
	seen := false
	for _, raw := range periods {
		if raw.IsNull() {
			continue
		}
		v, err := raw.BaseValue()
		if err != nil {
			return false, err
		}
		if v.Type() != p.typ {
			return false, fmt.Errorf("invalid temporal foreign-key period generation")
		}
		seen = true
		if p.typ.IsRange() {
			if v.rangeDatum.flags&rangeEmpty == 0 {
				members = append(members, v.rangeDatum)
			}
		} else if v.multirangePayload() != nil {
			members = append(members, v.multirangePayload().members...)
		}
	}
	if !seen {
		return false, nil
	}
	merged, err := p.rangeType.normalizeRangeMembers(ctx, members, env)
	if err != nil {
		return false, err
	}
	if p.typ.IsRange() {
		if child.rangeDatum.flags&rangeEmpty != 0 {
			return true, nil
		}
		for _, m := range merged {
			ok, err := p.rangeType.rangeContains(ctx, m, child.rangeDatum, env)
			if err != nil || ok {
				return ok, err
			}
		}
		return false, nil
	}
	if child.multirangePayload() == nil || len(child.multirangePayload().members) == 0 {
		return true, nil
	}
	for _, want := range child.multirangePayload().members {
		covered := false
		for _, m := range merged {
			ok, err := p.rangeType.rangeContains(ctx, m, want, env)
			if err != nil {
				return false, err
			}
			if ok {
				covered = true
				break
			}
		}
		if !covered {
			return false, nil
		}
	}
	return true, nil
}
