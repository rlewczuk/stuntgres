package stored

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/sqltype"
)

// remapPolicy is what one stored remap maps with: the request context that fences
// it, the destination catalog read, the address mapping, the reference, type,
// collation and procedure maps, and the dependency refresh (nil outside transform
// refresh). Its methods are the remap family. A method receives a copy and may
// narrow it, as rules does for a TEMP relation.
type remapPolicy struct {
	ctx       context.Context
	read      catalog.Read
	mapping   map[ids.ObjectAddress]ids.ObjectAddress
	ref       func(ids.ObjectRef) ids.ObjectRef
	typ       func(*sqltype.Descriptor) *sqltype.Descriptor
	collation typedef.CollationRemapper
	procedure catalog.ProcedureRemapper
	refresh   dependencyRefresh
}

// newViewQueryRemapper builds one operation mapper from a policy and explicit
// operation state. Mutation stays caller-set.
func newViewQueryRemapper(policy remapPolicy, state remapOperationState) *ViewQueryRemapper {
	return &ViewQueryRemapper{
		Context:   nonNilContext(policy.ctx),
		Ref:       policy.ref,
		Type:      policy.typ,
		Collation: policy.collation,
		Catalog:   policy.read,
		Procedure: policy.procedure,
		state:     state,
	}
}

func (p remapPolicy) ruleMapper(routineFormals int, addressMapper func(ids.ObjectAddress) ids.ObjectAddress) *ViewQueryRemapper {
	p.ctx = nonNilContext(p.ctx)
	p.procedure = originalProcedureMapper(p.ctx, p.read, nil, p.procedure)
	mapper := newViewQueryRemapper(p, remapOperationState{
		routineFormals:    routineFormals,
		addressMapper:     addressMapper,
		refreshDependency: p.refresh,
	})
	mapper.Mutation = func(definition *plan.CTEDefinition) (analyze.Binding, error) {
		mutation, ok := analyze.MutationBinding(definition)
		if !ok {
			return analyze.Binding{}, fmt.Errorf("stuntgres: missing checked modifying CTE binding")
		}
		return p.ruleBinding(*mutation, mapper)
	}
	return mapper
}
