package functions

import (
	"context"
	"fmt"
	"math"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/sqltype"

	"stuntgres/internal/sqlstate"
)

// Providers belong to immutable plans; a state belongs to exactly one provider
// and one execution group. Transitions only append past published elements.
type ArrayAggregateProvider struct {
	argument  *sqltype.Descriptor
	usage     sqltype.Usage
	arrays    bool
	aggregate expr.RoutineReference
	supports  [2]expr.RoutineReference
	internal  *sqltype.Descriptor
}

type arrayAggregateState struct {
	owner      *ArrayAggregateProvider
	elements   sqltype.ArrayElementBuffer
	dimensions [6]sqltype.ArrayDimension
	rank       int
	finalized  bool
	result     sqltype.Value
}

func (p *ArrayAggregateProvider) ResultUsage() sqltype.Usage { return p.usage }

func (p *ArrayAggregateProvider) valid() bool {
	if p == nil || !p.argument.Concrete() || !p.usage.Type.Concrete() || !p.usage.Type.IsArray() {
		return false
	}
	if p.arrays {
		return p.argument == p.usage.Type
	}
	return !p.argument.BaseType().IsArray() && p.usage.Type.Element() == p.argument
}

func (p *ArrayAggregateProvider) Init(ctx context.Context) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !p.valid() {
		return nil, fmt.Errorf("stuntgres: invalid array aggregate descriptor")
	}
	elements, err := sqltype.NewArrayElementBuffer(p.usage.Type)
	if err != nil {
		return nil, err
	}
	s := &arrayAggregateState{owner: p, elements: elements, rank: 1}
	s.dimensions[0].Lower = 1
	return s, nil
}

func (p *ArrayAggregateProvider) state(state any) (*arrayAggregateState, error) {
	s, ok := state.(*arrayAggregateState)
	if !ok || s == nil || !p.valid() || s.owner != p {
		return nil, fmt.Errorf("stuntgres: invalid array aggregate state")
	}
	return s, nil
}

func (p *ArrayAggregateProvider) Advance(ctx context.Context, state any, values []sqltype.Value, evaluation expr.Context) error {
	if len(values) != 1 {
		return fmt.Errorf("stuntgres: invalid array aggregate transition width")
	}
	value := values[0]
	if err := ctx.Err(); err != nil {
		return err
	}
	s, err := p.state(state)
	if err != nil {
		return err
	}
	if s.finalized {
		return fmt.Errorf("stuntgres: array aggregate transition after finalization")
	}
	if value.Type() != p.argument {
		return fmt.Errorf("stuntgres: invalid array aggregate datum")
	}
	count := s.dimensions[0].Length
	if p.aggregate != nil {
		if evaluation == nil {
			return fmt.Errorf("stuntgres: missing array aggregate support invocation")
		}
		body, err := evaluation.FunctionEnterRoutine(
			p.supports[0],
			nil,
			expr.RoutineBodyInputs{Count: 2, First: p.internal, Second: value.Type(), HasNull: count == 0 || value.IsNull(), AggregateOwner: p.aggregate},
		)
		if err != nil {
			return err
		}
		defer body.Leave()
	}
	if count == math.MaxInt32-1 {
		return sqlstate.New("54000", "array size exceeds the maximum allowed")
	}
	if !p.arrays {
		if err := s.elements.Append(value); err != nil {
			return err
		}
		s.dimensions[0].Length++
		return ctx.Err()
	}
	if value.IsNull() {
		return sqlstate.New("22004", "cannot accumulate null arrays")
	}
	rank := value.ArrayRank()
	if count == 0 {
		if rank == 0 {
			return sqlstate.New("2202E", "cannot accumulate empty arrays")
		}
		if rank >= 6 {
			return sqlstate.New("54000", fmt.Sprintf("number of array dimensions (%d) exceeds the maximum allowed (6)", rank+1))
		}
		s.rank = rank + 1
		for i := range rank {
			if err := ctx.Err(); err != nil {
				return err
			}
			s.dimensions[i+1] = value.ArrayDimension(i)
		}
	} else {
		if rank != s.rank-1 {
			return sqlstate.New("2202E", "cannot accumulate arrays of different dimensionality")
		}
		for i := range rank {
			if err := ctx.Err(); err != nil {
				return err
			}
			if value.ArrayDimension(i) != s.dimensions[i+1] {
				return sqlstate.New("2202E", "cannot accumulate arrays of different dimensionality")
			}
		}
	}
	if value.ArrayLen() > math.MaxInt32-s.elements.Len() {
		return sqlstate.New("54000", "array size exceeds the maximum allowed")
	}
	for i := range value.ArrayLen() {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.elements.Append(value.ArrayElement(i)); err != nil {
			return err
		}
	}
	s.dimensions[0].Length++
	return ctx.Err()
}

func (p *ArrayAggregateProvider) Finalize(ctx context.Context, state any) (sqltype.Value, error) {
	if err := ctx.Err(); err != nil {
		return sqltype.Value{}, err
	}
	s, err := p.state(state)
	if err != nil {
		return sqltype.Value{}, err
	}
	return p.finalize(ctx, s, false)
}

func (p *ArrayAggregateProvider) finalize(ctx context.Context, s *arrayAggregateState, snapshot bool) (sqltype.Value, error) {
	if s.finalized {
		return s.result, nil
	}
	result := sqltype.Null(p.usage.Type)
	if s.dimensions[0].Length != 0 {
		var err error
		result, err = s.elements.Snapshot(s.dimensions[:s.rank])
		if err != nil {
			return sqltype.Value{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return sqltype.Value{}, err
	}
	if !snapshot {
		s.result, s.finalized = result, true
		// Drop the append cursor. Only immutable results retain the elements.
		s.elements = sqltype.ArrayElementBuffer{}
	}
	return result, nil
}

func NewArrayAggregateProvider(argument *sqltype.Descriptor, usage sqltype.Usage, arrays bool) *ArrayAggregateProvider {
	return &ArrayAggregateProvider{argument: argument, usage: usage, arrays: arrays}
}
func (p *ArrayAggregateProvider) ArgumentType() *sqltype.Descriptor { return p.argument }
func (p *ArrayAggregateProvider) Arrays() bool                      { return p.arrays }

// NewIntaggArrayAggregateProvider retains only genuine immutable declarations;
// invocation subject and authority are borrowed from each executor call.
func NewIntaggArrayAggregateProvider(
	argument *sqltype.Descriptor,
	usage sqltype.Usage,
	internal *sqltype.Descriptor,
	aggregate expr.RoutineReference,
	supports [2]expr.RoutineReference,
) (*ArrayAggregateProvider, error) {
	p := NewArrayAggregateProvider(argument, usage, false)
	if !p.valid() ||
		argument.ID() != sqltype.Int4 ||
		internal == nil ||
		internal.ID() != sqltype.Internal ||
		aggregate == nil ||
		supports[0] == nil ||
		supports[1] == nil {
		return nil, fmt.Errorf("stuntgres: invalid intagg support declarations")
	}
	p.aggregate, p.supports, p.internal = aggregate, supports, internal
	return p, nil
}
func (p *ArrayAggregateProvider) AggregateSupports() (expr.RoutineReference, [2]expr.RoutineReference) {
	return p.aggregate, p.supports
}
func (p *ArrayAggregateProvider) InitWithContext(ctx context.Context, _ expr.Context) (any, error) {
	return p.Init(ctx)
}
func (p *ArrayAggregateProvider) FinalizeWithContext(ctx context.Context, state any, direct []sqltype.Value, evaluation expr.Context) (sqltype.Value, error) {
	if len(direct) != 0 {
		return sqltype.Value{}, fmt.Errorf("stuntgres: unexpected array aggregate direct arguments")
	}
	return p.finalizeWithContext(ctx, state, evaluation, false)
}

func (p *ArrayAggregateProvider) FinalizeWindow(ctx context.Context, state any, evaluation expr.Context) (sqltype.Value, error) {
	return p.finalizeWithContext(ctx, state, evaluation, true)
}

func (p *ArrayAggregateProvider) finalizeWithContext(ctx context.Context, state any, evaluation expr.Context, snapshot bool) (sqltype.Value, error) {
	s, err := p.state(state)
	if err != nil {
		return sqltype.Value{}, err
	}
	if p.aggregate != nil && !s.finalized {
		if evaluation == nil {
			return sqltype.Value{}, fmt.Errorf("stuntgres: missing array aggregate final invocation")
		}
		body, err := evaluation.FunctionEnterRoutine(
			p.supports[1],
			nil,
			expr.RoutineBodyInputs{Count: 1, First: p.internal, HasNull: s.dimensions[0].Length == 0, AggregateOwner: p.aggregate},
		)
		if err != nil {
			return sqltype.Value{}, err
		}
		defer body.Leave()
	}
	if err := ctx.Err(); err != nil {
		return sqltype.Value{}, err
	}
	return p.finalize(ctx, s, snapshot)
}
