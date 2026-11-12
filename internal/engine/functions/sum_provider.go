package functions

import (
	"context"
	"fmt"
	"math"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/sqltype"

	"stuntgres/internal/sqlstate"
)

type IntegralSum struct {
	input *sqltype.Descriptor
	usage sqltype.Usage
}
type integralSumState struct {
	sum  int64
	seen bool
}

func NewIntegralSum(input *sqltype.Descriptor, usage sqltype.Usage) IntegralSum {
	return IntegralSum{input, usage}
}
func (p IntegralSum) InputType() *sqltype.Descriptor { return p.input }
func (p IntegralSum) Reconstruct(input *sqltype.Descriptor, usage sqltype.Usage) IntegralSum {
	return IntegralSum{input, usage}
}

func (p IntegralSum) ResultUsage() sqltype.Usage { return p.usage }
func (p IntegralSum) Init(ctx context.Context) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p.input == nil || (p.input.ID() != sqltype.Int2 && p.input.ID() != sqltype.Int4) || p.usage.Type == nil || p.usage.Type.ID() != sqltype.Int8 {
		return nil, fmt.Errorf("stuntgres: invalid integral sum descriptor")
	}
	state := &integralSumState{}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return state, nil
}
func (p IntegralSum) Advance(ctx context.Context, state any, values []sqltype.Value, _ expr.Context) error {
	value := values[0]
	if err := ctx.Err(); err != nil {
		return err
	}
	s, ok := state.(*integralSumState)
	if !ok || s == nil || value.Type() == nil || value.Type() != p.input {
		return fmt.Errorf("stuntgres: invalid integral sum state or datum")
	}
	if !value.IsNull() {
		n, err := value.Integer()
		if err != nil {
			return err
		}
		// Released int2_sum/int4_sum use an unchecked signed64 transition.
		s.sum += n
		s.seen = true
	}
	return ctx.Err()
}
func (p IntegralSum) Finalize(ctx context.Context, state any) (sqltype.Value, error) {
	if err := ctx.Err(); err != nil {
		return sqltype.Value{}, err
	}
	s, ok := state.(*integralSumState)
	if !ok || s == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: invalid integral sum state")
	}
	if !s.seen {
		if err := ctx.Err(); err != nil {
			return sqltype.Value{}, err
		}
		return sqltype.Null(p.usage.Type), nil
	}
	value, err := sqltype.Integer(p.usage.Type, s.sum)
	if err != nil {
		return sqltype.Value{}, err
	}
	if err := ctx.Err(); err != nil {
		return sqltype.Value{}, err
	}
	return value, nil
}

type numericSum struct {
	input *sqltype.Descriptor
	usage sqltype.Usage
}

func NewNumericSum(input *sqltype.Descriptor, usage sqltype.Usage) numericSum {
	return numericSum{input, usage}
}
func (p numericSum) InputType() *sqltype.Descriptor { return p.input }
func (p numericSum) Reconstruct(input *sqltype.Descriptor, usage sqltype.Usage) numericSum {
	return numericSum{input, usage}
}

func (p numericSum) ResultUsage() sqltype.Usage { return p.usage }
func (p numericSum) Init(ctx context.Context) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p.input == nil || (p.input.ID() != sqltype.Int8 && p.input.ID() != sqltype.Numeric) || p.usage.Type == nil || p.usage.Type.ID() != sqltype.Numeric {
		return nil, fmt.Errorf("stuntgres: invalid numeric sum descriptor")
	}
	state := &sqltype.NumericSumState{}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return state, nil
}
func (p numericSum) Advance(ctx context.Context, state any, values []sqltype.Value, _ expr.Context) error {
	value := values[0]
	if err := ctx.Err(); err != nil {
		return err
	}
	s, ok := state.(*sqltype.NumericSumState)
	if !ok || s == nil || value.Type() == nil || value.Type() != p.input {
		return fmt.Errorf("stuntgres: invalid numeric sum state or datum")
	}
	if err := s.Add(value); err != nil {
		return err
	}
	return ctx.Err()
}
func (p numericSum) Finalize(ctx context.Context, state any) (sqltype.Value, error) {
	if err := ctx.Err(); err != nil {
		return sqltype.Value{}, err
	}
	s, ok := state.(*sqltype.NumericSumState)
	if !ok || s == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: invalid numeric sum state")
	}
	value, err := s.Result(p.usage.Type)
	if err != nil {
		return sqltype.Value{}, err
	}
	if err := ctx.Err(); err != nil {
		return sqltype.Value{}, err
	}
	return value, nil
}

type floatSum struct {
	input *sqltype.Descriptor
	usage sqltype.Usage
}
type floatSumState struct {
	sum  float64
	seen bool
}

func NewFloatSum(input *sqltype.Descriptor, usage sqltype.Usage) floatSum {
	return floatSum{input, usage}
}
func (p floatSum) InputType() *sqltype.Descriptor { return p.input }
func (p floatSum) Reconstruct(input *sqltype.Descriptor, usage sqltype.Usage) floatSum {
	return floatSum{input, usage}
}

func (p floatSum) ResultUsage() sqltype.Usage { return p.usage }
func (p floatSum) Init(ctx context.Context) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p.input == nil || (p.input.ID() != sqltype.Float4 && p.input.ID() != sqltype.Float8) || p.usage.Type != p.input {
		return nil, fmt.Errorf("stuntgres: invalid float sum descriptor")
	}
	state := &floatSumState{}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return state, nil
}
func (p floatSum) Advance(ctx context.Context, state any, values []sqltype.Value, _ expr.Context) error {
	value := values[0]
	if err := ctx.Err(); err != nil {
		return err
	}
	s, ok := state.(*floatSumState)
	if !ok || s == nil || value.Type() == nil || value.Type() != p.input {
		return fmt.Errorf("stuntgres: invalid float sum state or datum")
	}
	if value.IsNull() {
		return ctx.Err()
	}
	n, err := value.Float()
	if err != nil {
		return err
	}
	if !s.seen {
		s.sum, s.seen = n, true
		return ctx.Err()
	}
	var sum float64
	if p.input.ID() == sqltype.Float4 {
		sum = float64(float32(float32(s.sum) + float32(n)))
	} else {
		sum = s.sum + n
	}
	if math.IsInf(sum, 0) && !math.IsInf(s.sum, 0) && !math.IsInf(n, 0) {
		return sqlstate.New("22003", "value out of range: overflow")
	}
	s.sum = sum
	return ctx.Err()
}
func (p floatSum) Finalize(ctx context.Context, state any) (sqltype.Value, error) {
	if err := ctx.Err(); err != nil {
		return sqltype.Value{}, err
	}
	s, ok := state.(*floatSumState)
	if !ok || s == nil {
		return sqltype.Value{}, fmt.Errorf("stuntgres: invalid float sum state")
	}
	if !s.seen {
		if err := ctx.Err(); err != nil {
			return sqltype.Value{}, err
		}
		return sqltype.Null(p.usage.Type), nil
	}
	// Already rounded at every transition; the constructor does no additional
	// arithmetic or narrowing, so it cannot invent an addition-underflow error.
	value, err := sqltype.Float(p.usage.Type, s.sum)
	if err != nil {
		return sqltype.Value{}, err
	}
	if err := ctx.Err(); err != nil {
		return sqltype.Value{}, err
	}
	return value, nil
}
