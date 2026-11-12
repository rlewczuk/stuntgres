package functions

import (
	"context"
	"fmt"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/sqltype"
)

// A provider is immutable; each execution/group owns just one retained datum.
// Comparison is demanded only after the first eligible candidate.
type extremaProvider struct {
	usage      sqltype.Usage
	comparison sqltype.Comparison
	maximum    bool
}
type extremaState struct{ value sqltype.Value }

func (p extremaProvider) ResultUsage() sqltype.Usage { return p.usage }
func (p extremaProvider) Init(ctx context.Context) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !p.usage.Type.Concrete() || p.comparison.SessionDependent() {
		return nil, fmt.Errorf("stuntgres: invalid extrema result type")
	}
	return &extremaState{value: sqltype.Null(p.usage.Type)}, nil
}
func (p extremaProvider) Advance(ctx context.Context, state any, values []sqltype.Value, evaluation expr.Context) error {
	value := values[0]
	if err := ctx.Err(); err != nil {
		return err
	}
	s, ok := state.(*extremaState)
	if !ok || s == nil || !p.usage.Type.Concrete() || s.value.Type() != p.usage.Type {
		return fmt.Errorf("stuntgres: invalid extrema state")
	}
	if value.Type() != p.usage.Type {
		return fmt.Errorf("stuntgres: invalid extrema datum")
	}
	if value.IsNull() {
		return nil
	}
	if s.value.IsNull() {
		s.value = value
		return ctx.Err()
	}
	var input sqltype.InputEnvironment
	if evaluation != nil {
		input = evaluation.FunctionInput()
	}
	sign, err := p.comparison.Compare(ctx, value, s.value, input)
	if err != nil {
		return err
	}
	// BPCHAR's release transition retains the prior equal representation. Other
	// strict reducers choose the incoming datum (scale, interval fields, ±0).
	if sign == 0 && p.usage.Type.ID() != sqltype.BPChar || p.maximum && sign > 0 || !p.maximum && sign < 0 {
		s.value = value
	}
	return ctx.Err()
}
func (p extremaProvider) Finalize(ctx context.Context, state any) (sqltype.Value, error) {
	if err := ctx.Err(); err != nil {
		return sqltype.Value{}, err
	}
	s, ok := state.(*extremaState)
	if !ok || s == nil || !p.usage.Type.Concrete() || s.value.Type() != p.usage.Type {
		return sqltype.Value{}, fmt.Errorf("stuntgres: invalid extrema state")
	}
	return s.value, nil
}

func newExtremaProvider(usage sqltype.Usage, comparison sqltype.Comparison, maximum bool) extremaProvider {
	return extremaProvider{usage, comparison, maximum}
}
func (p extremaProvider) Maximum() bool { return p.maximum }

func (p extremaProvider) Comparison() sqltype.Comparison { return p.comparison }

func (p extremaProvider) VisitIndexSupports(visit func(sqltype.IndexSupport, uint16) error) error {
	return p.comparison.VisitIndexSupports(visit)
}
