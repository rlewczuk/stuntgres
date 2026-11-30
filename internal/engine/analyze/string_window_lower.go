package analyze

import (
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
)

func (b *Binder) LowerStringWindowSpecs(root plan.Node, specs []plan.WindowSpec, calls []plan.WindowCall, companions [][]expr.Expr) (plan.Node, error) {
	var requests []expr.Expr
	for _, spec := range specs {
		requests = append(requests, spec.Partition...)
		for _, key := range spec.Order {
			requests = append(requests, key.Expression)
		}
	}
	for _, call := range calls {
		requests = append(requests, call.Arguments...)
		if call.Argument != nil {
			requests = append(requests, call.Argument)
		}
		if call.Ordinal != nil {
			requests = append(requests, call.Ordinal)
		}
		if call.DefaultValue != nil {
			requests = append(requests, call.DefaultValue)
		}
		if call.Filter != nil {
			requests = append(requests, call.Filter)
		}
	}
	originalWidth := len(requests)
	requests, templates := QuerySetPeerClosure(requests, companions)
	root, err := b.LowerQuerySets(root, requests, companions, false, templates)
	requests = requests[:originalWidth]
	if err != nil {
		return nil, err
	}
	offset := 0
	for i := range specs {
		specs[i].Partition = append([]expr.Expr(nil), requests[offset:offset+len(specs[i].Partition)]...)
		offset += len(specs[i].Partition)
		specs[i].Order = append([]plan.SortKey(nil), specs[i].Order...)
		for j := range specs[i].Order {
			specs[i].Order[j].Expression = requests[offset]
			offset++
		}
	}
	for i := range calls {
		if len(calls[i].Arguments) > 0 {
			calls[i].Arguments = append([]expr.Expr(nil), requests[offset:offset+len(calls[i].Arguments)]...)
			offset += len(calls[i].Arguments)
		}
		if calls[i].Argument != nil {
			calls[i].Argument = requests[offset]
			offset++
		}
		if calls[i].Ordinal != nil {
			calls[i].Ordinal = requests[offset]
			offset++
		}
		if calls[i].DefaultValue != nil {
			calls[i].DefaultValue = requests[offset]
			offset++
		}
		if calls[i].Filter != nil {
			calls[i].Filter = requests[offset]
			offset++
		}
	}
	return root, nil
}
