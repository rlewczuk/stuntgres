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
	return remapPolicies(context.Background(), view, d, mapping, ref, typ, collation, procedure, nil)
}

func remapPolicies(
	ctx context.Context,
	view catalog.Read,
	d *catalog.Relation,
	mapping map[ids.ObjectAddress]ids.ObjectAddress,
	ref func(ids.ObjectRef) ids.ObjectRef,
	typ func(*sqltype.Descriptor) *sqltype.Descriptor,
	collation typedef.CollationRemapper,
	procedure catalog.ProcedureRemapper,
	refresh dependencyRefresh,
) (*catalog.Relation, error) {
	if len(d.Security.Policies) == 0 {
		return d, nil
	}
	copy := *d
	copy.Security.Policies = append([]catalog.PolicyDefinition(nil), d.Security.Policies...)
	for i := range copy.Security.Policies {
		p := &copy.Security.Policies[i]
		for _, slot := range []*catalog.PolicyPayload{&p.Using, &p.Check} {
			if *slot == nil {
				continue
			}
			expression := PolicyOf(*slot)
			frozen, err := remapView(ctx, view, expression.Presentation(), mapping, ref, typ, collation, nil, procedure, refresh)
			if err != nil {
				return nil, err
			}
			*slot = NewPolicy(expression.Syntax(), frozen.Query().Root.(*plan.ProjectNode).Expressions[0], frozen)
		}
	}
	return &copy, nil
}
