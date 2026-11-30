package analyze

import (
	"testing"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
)

func TestAggregateMovingSelection(t *testing.T) {
	stable := plan.ParameterExpr{Info: expr.Info{Property: expr.Properties{Volatility: expr.Stable}}}
	volatile := plan.ParameterExpr{Info: expr.Info{Property: expr.Properties{Volatility: expr.Volatile}}}
	subquery := plan.SubqueryExpr{}
	for _, tc := range []struct {
		name             string
		inverse          ids.OID
		ordinary, moving string
		start            parser.FrameBoundKind
		argument         expr.Expr
		filter           expr.Expr
		want             bool
	}{
		{"no_inverse", 0, "w", "r", parser.FrameCurrentRow, nil, nil, false},
		{"bounded", 1, "r", "r", parser.FrameOffsetPreceding, nil, nil, true},
		{"unbounded", 1, "r", "r", parser.FrameUnboundedPreceding, nil, nil, false},
		{"volatile", 1, "r", "r", parser.FrameOffsetPreceding, volatile, nil, false},
		{"subquery", 1, "r", "r", parser.FrameOffsetPreceding, subquery, nil, false},
		{"stable_filter", 1, "r", "r", parser.FrameOffsetPreceding, nil, stable, true},
		{"volatile_filter", 1, "r", "r", parser.FrameOffsetPreceding, nil, volatile, false},
		{"subquery_filter", 1, "r", "r", parser.FrameOffsetPreceding, nil, subquery, false},
		{"forced_unbounded", 1, "s", "r", parser.FrameUnboundedPreceding, nil, nil, true},
		{"forced_volatile", 1, "w", "r", parser.FrameUnboundedPreceding, volatile, nil, true},
		{"forced_subquery", 1, "s", "r", parser.FrameUnboundedPreceding, subquery, nil, true},
		{"forced_volatile_filter", 1, "w", "r", parser.FrameUnboundedPreceding, nil, volatile, true},
		{"forced_subquery_filter", 1, "s", "r", parser.FrameUnboundedPreceding, nil, subquery, true},
		{"unsafe_moving_selected", 1, "r", "w", parser.FrameOffsetPreceding, nil, nil, true},
		{"unsafe_moving_excluded", 1, "r", "s", parser.FrameUnboundedPreceding, nil, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := catalog.AggregateDefinition{Functions: [8]ids.OID{0, 0, 0, 0, 0, 0, tc.inverse}, FinalModify: tc.ordinary, MovingFinalModify: tc.moving}
			frame := plan.WindowFrame{Start: plan.WindowBound{Kind: tc.start}}
			var args []expr.Expr
			if tc.argument != nil {
				args = []expr.Expr{tc.argument}
			}
			if got := MovingAggregateSelected(d, frame, args, tc.filter); got != tc.want {
				t.Fatal("selected moving", got, "want", tc.want)
			}
		})
	}
}
