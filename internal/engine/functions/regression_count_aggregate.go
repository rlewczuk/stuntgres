package functions

import (
	"context"
	"fmt"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/sqltype"
)

// regressionCountAggregate counts admitted pairs without inspecting their payloads
// or computing floating moments. Input and result descriptors belong to its catalog.
type regressionCountAggregate struct {
	input *sqltype.Descriptor
	usage sqltype.Usage
}

func NewRegressionCountAggregate(input *sqltype.Descriptor, usage sqltype.Usage) regressionCountAggregate {
	return regressionCountAggregate{input, usage}
}
func (p regressionCountAggregate) InputType() *sqltype.Descriptor { return p.input }
func (p regressionCountAggregate) ResultUsage() sqltype.Usage     { return p.usage }
func (p regressionCountAggregate) Reconstruct(input *sqltype.Descriptor, usage sqltype.Usage) regressionCountAggregate {
	return NewRegressionCountAggregate(input, usage)
}
func (p regressionCountAggregate) Init(ctx context.Context) (any, error) {
	return NewCountProvider(p.usage).Init(ctx)
}
func (p regressionCountAggregate) Advance(ctx context.Context, state any, values []sqltype.Value, _ expr.Context) error {
	y := values[0]
	x := values[1]
	if err := ctx.Err(); err != nil {
		return err
	}
	s, ok := state.(*countState)
	if !ok || s == nil {
		return fmt.Errorf("stuntgres: invalid regression count state")
	}
	if y.Type() == nil || x.Type() == nil || y.Type() != p.input || x.Type() != p.input {
		return fmt.Errorf("stuntgres: invalid regression count datum")
	}
	if y.IsNull() || x.IsNull() {
		return ctx.Err()
	}
	return NewCountProvider(p.usage).Advance(ctx, s, values, nil)
}
func (p regressionCountAggregate) Finalize(ctx context.Context, state any) (sqltype.Value, error) {
	if err := ctx.Err(); err != nil {
		return sqltype.Value{}, err
	}
	s, ok := state.(*countState)
	if !ok || s == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: invalid regression count state")
	}
	value, err := NewCountProvider(p.usage).Finalize(ctx, s)
	if err != nil {
		return sqltype.Value{}, err
	}
	if err := ctx.Err(); err != nil {
		return sqltype.Value{}, err
	}
	return value, nil
}
