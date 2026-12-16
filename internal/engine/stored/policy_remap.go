package stored

import (
	"context"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/sqltype"
)

func RemapPolicies(
	view catalog.Read,
	d *catalog.Relation,
	mapping map[ids.ObjectAddress]ids.ObjectAddress,
	ref func(ids.ObjectRef) ids.ObjectRef,
	typ func(*sqltype.Descriptor) *sqltype.Descriptor,
	collation typedef.CollationRemapper,
	procedure catalog.ProcedureRemapper,
) (*catalog.Relation, error) {
	typ = analyze.RecordTypeMapper(typ, collation)
	p := remapPolicy{ctx: context.Background(), read: view, mapping: mapping, ref: ref, typ: typ, collation: collation, procedure: procedure}
	return p.policies(d)
}

func (p remapPolicy) policies(d *catalog.Relation) (*catalog.Relation, error) {
	if len(d.Security.Policies) == 0 {
		return d, nil
	}
	copy := *d
	copy.Security.Policies = append([]catalog.PolicyDefinition(nil), d.Security.Policies...)
	for i := range copy.Security.Policies {
		policy := &copy.Security.Policies[i]
		for _, slot := range []*catalog.PolicyPayload{&policy.Using, &policy.Check} {
			if *slot == nil {
				continue
			}
			expression := PolicyOf(*slot)
			frozen, err := p.frozenView(expression.Presentation())
			if err != nil {
				return nil, err
			}
			*slot = NewPolicy(expression.Syntax(), frozen.Query().Root.(*plan.ProjectNode).Expressions[0], frozen)
		}
	}
	return &copy, nil
}
