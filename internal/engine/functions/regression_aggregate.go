package functions

import (
	"context"
	"fmt"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/sqltype"
)

type regressionAggregate struct {
	input     *sqltype.Descriptor
	usage     sqltype.Usage
	operation sqltype.RegressionOperation
}

func NewRegressionAggregate(input *sqltype.Descriptor, usage sqltype.Usage, operation sqltype.RegressionOperation) regressionAggregate {
	return regressionAggregate{input, usage, operation}
}
func (p regressionAggregate) InputType() *sqltype.Descriptor { return p.input }
func (p regressionAggregate) ResultUsage() sqltype.Usage     { return p.usage }
func (p regressionAggregate) Reconstruct(input *sqltype.Descriptor, usage sqltype.Usage) regressionAggregate {
	return NewRegressionAggregate(input, usage, p.operation)
}
func (p regressionAggregate) Init(ctx context.Context) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	state := &sqltype.FloatRegressionState{}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return state, nil
}
func (p regressionAggregate) Advance(ctx context.Context, state any, values []sqltype.Value, _ expr.Context) error {
	y := values[0]
	x := values[1]
	if err := ctx.Err(); err != nil {
		return err
	}
	s, ok := state.(*sqltype.FloatRegressionState)
	if !ok || s == nil {
		return fmt.Errorf("stuntgres: invalid regression state")
	}
	if y.Type() == nil || x.Type() == nil || y.Type() != p.input || x.Type() != p.input {
		return fmt.Errorf("stuntgres: invalid regression datum")
	}
	if err := s.Add(y, x); err != nil {
		return err
	}
	return ctx.Err()
}
func (p regressionAggregate) Finalize(ctx context.Context, state any) (sqltype.Value, error) {
	if err := ctx.Err(); err != nil {
		return sqltype.Value{}, err
	}
	s, ok := state.(*sqltype.FloatRegressionState)
	if !ok || s == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: invalid regression state")
	}
	value, err := s.Result(p.usage.Type, p.operation)
	if err != nil {
		return sqltype.Value{}, err
	}
	if err := ctx.Err(); err != nil {
		return sqltype.Value{}, err
	}
	return value, nil
}
