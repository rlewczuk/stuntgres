package functions

import (
	"context"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// AggregateProvider is an ordinary aggregate's state algorithm. Providers are
// immutable; states belong exclusively to one execution's group.
type AggregateProvider interface {
	ResultUsage() sqltype.Usage
	Init(context.Context) (any, error)
	Advance(context.Context, any, []sqltype.Value, expr.Context) error
	Finalize(context.Context, any) (sqltype.Value, error)
}

// PartialAggregateProvider combines actual independently accumulated states.
// PartialCapable distinguishes a declared combine from a serial-only recipe.
type PartialAggregateProvider interface {
	PartialCapable() bool
	Combine(context.Context, any, any, expr.Context) error
}

// AggregateStateTransport owns the private opaque-state wire format. A missing
// state is represented out of band; present empty states still have payloads.
type AggregateStateTransport interface {
	Serialize(context.Context, any) ([]byte, bool, error)
	Deserialize(context.Context, []byte, bool) (any, error)
}

// ContextualAggregateProvider is implemented by providers whose output is
// environment-sensitive; they opt into execution-local initialization.
// Ordinary providers retain the AggregateProvider Init contract.
type ContextualAggregateProvider interface {
	InitWithEnvironment(context.Context, sqltype.OutputEnvironment) (any, error)
}

// ExecutionAggregateProvider borrows the current statement capabilities for
// initialization and finalization, never a retained session pointer.
type ExecutionAggregateProvider interface {
	InitWithContext(context.Context, expr.Context) (any, error)
	FinalizeWithContext(context.Context, any, []sqltype.Value, expr.Context) (sqltype.Value, error)
}

// WindowFinalAggregateProvider publishes an immutable frame result without
// consuming a state that can still receive transitions for a growing frame.
// Providers whose ordinary final already has that property need no hook.
type WindowFinalAggregateProvider interface {
	FinalizeWindow(context.Context, any, expr.Context) (sqltype.Value, error)
}

// AggregateOperation identifies the selected aggregate algorithm. The engine
// compares it, with the provider's result usage, when it merges equal calls.
type AggregateOperation uint8

const (
	AggregateCount AggregateOperation = iota
	aggregateAnd
	aggregateOr
	AggregateIntervalAvg
	AggregateNumericAvg
	AggregateFloatAvg
	aggregateAnyValue
	AggregateString
	aggregateXML
	AggregateMin
	AggregateMax
	AggregateIntegralSum
	AggregateNumericSum
	AggregateFloatSum
	AggregateMoneySum
	AggregateIntervalSum
	AggregateArrayScalar
	AggregateArrayArray
	AggregateRangeUnion
	AggregateRangeIntersection
	AggregateBitAnd
	AggregateBitOr
	AggregateBitXor
	AggregateJSON
	AggregateJSONStrict
	AggregateJSONArray
	AggregateJSONArrayAbsent
	AggregateJSONObject
	AggregateJSONObjectStrict
	AggregatePercentileCont
	AggregatePercentileDisc
	AggregateMode
	aggregateVarPop
	aggregateVarSamp
	aggregateStddevPop
	aggregateStddevSamp
	aggregateRegrSlope
	aggregateRegrSxx
	aggregateRegrSxy
	aggregateRegrSyy
	aggregateCorr
	aggregateCovarPop
	aggregateCovarSamp
	aggregateRegrAvgx
	aggregateRegrAvgy
	aggregateRegrIntercept
	aggregateRegrR2
	AggregateRegrCount
	AggregateHypotheticalRank
	AggregateHypotheticalDenseRank
	AggregateHypotheticalPercentRank
	AggregateHypotheticalCumeDist
	AggregateTransition
)

// AggregateCall is the function-owned part of an analyzed aggregate call:
// the selected provider and routine and the coerced inputs. The engine adds
// FILTER, ORDER BY, DISTINCT and grouping state in Binder.FinishAggregate.
type AggregateCall struct {
	Provider  AggregateProvider
	Operation AggregateOperation
	// Routine is the selected owning declaration; the caller's ACL is checked
	// fresh at admission.
	Routine   ids.ObjectRef
	Arguments []expr.Expr
	Direct    []expr.Expr
	// StageWidth counts ordinary arguments and unique local ordering targets.
	StageWidth int
	// IncludeNulls makes the provider see SQL NULL inputs (non-strict
	// providers), including in ordered replay.
	IncludeNulls bool
	// RetainUntypedArgument keeps the finished argument pending when it is a
	// parameter whose type is still unresolved (an ANY formal), after ORDER BY
	// matching had its chance to resolve it.
	RetainUntypedArgument bool
	// Order is the WITHIN GROUP sort of an ordered-set or hypothetical-set
	// call, bound by the family; FinishAggregate then binds no ORDER BY.
	Order []AggregateSortKey
}

// AggregateSortKey is one bound WITHIN GROUP sort key.
type AggregateSortKey struct {
	Expression expr.Expr
	Comparison sqltype.Comparison
	Key        parser.OrderKey
	// Argument marks a key that sorts the call's argument (stage slot 0);
	// other keys stage their own value after the value and separator slots.
	Argument bool
}
