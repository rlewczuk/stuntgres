package functions

import (
	"context"
	"fmt"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/sqltype"
)

type booleanAggregateProvider struct {
	usage       sqltype.Usage
	conjunction bool
}
type booleanAggregateState struct{ seen, value bool }

func (p booleanAggregateProvider) ResultUsage() sqltype.Usage { return p.usage }
func (p booleanAggregateProvider) Init(ctx context.Context) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &booleanAggregateState{}, nil
}
func (p booleanAggregateProvider) Advance(ctx context.Context, state any, values []sqltype.Value, _ expr.Context) error {
	value := values[0]
	if err := ctx.Err(); err != nil {
		return err
	}
	s, ok := state.(*booleanAggregateState)
	if !ok {
		return fmt.Errorf("stuntgres: invalid Boolean aggregate state")
	}
	v, err := value.Boolean()
	if err != nil || value.Type() != p.usage.Type {
		return fmt.Errorf("stuntgres: invalid Boolean aggregate datum")
	}
	if !s.seen {
		s.seen, s.value = true, v
	} else if p.conjunction {
		s.value = s.value && v
	} else {
		s.value = s.value || v
	}
	return ctx.Err()
}
func (p booleanAggregateProvider) Finalize(ctx context.Context, state any) (sqltype.Value, error) {
	if err := ctx.Err(); err != nil {
		return sqltype.Value{}, err
	}
	s, ok := state.(*booleanAggregateState)
	if !ok {
		return sqltype.Value{}, fmt.Errorf("stuntgres: invalid Boolean aggregate state")
	}
	if !s.seen {
		return sqltype.Null(p.usage.Type), nil
	}
	return sqltype.Boolean(p.usage.Type, s.value), nil
}

func NewBooleanAggregateProvider(usage sqltype.Usage, conjunction bool) booleanAggregateProvider {
	return booleanAggregateProvider{usage, conjunction}
}

func (p booleanAggregateProvider) Conjunction() bool { return p.conjunction }
