package exec

import (
	"testing"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
)

func testPgBuffercacheSchema(cols int) []catalog.Column {
	schema := make([]catalog.Column, cols)
	for i := range cols {
		schema[i] = catalog.Column{Name: "c"}
	}
	return schema
}

func testPgBuffercacheFn(cols int, kind functions.PgBuffercacheKind, ordinality bool) *plan.FunctionFromNode {
	call := plan.InstalledPgBuffercacheExpr{
		PgBuffercache: functions.PgBuffercache{Kind: kind},
	}
	return &plan.FunctionFromNode{
		QuerySchema: testPgBuffercacheSchema(cols),
		Calls:       []expr.Expr{call},
		Ordinality:  ordinality,
		Frame:       1,
	}
}

func testCol(frame uint32, slot int) plan.ColumnExpr {
	return plan.ColumnExpr{Scope: 1, Frame: frame, Slot: slot}
}

func TestPgBuffercachePredicateAdmission(t *testing.T) {
	const frame uint32 = 1
	param := plan.ParameterExpr{Number: 1}
	eq := func(l, r expr.Expr) plan.ComparisonExpr {
		return plan.ComparisonExpr{Left: l, Right: r, Operator: "="}
	}

	fn := testPgBuffercacheFn(9, functions.PgBuffercachePages, false)
	cases := []struct {
		name string
		pred expr.Expr
		want bool
	}{
		{"relfilenode_eq_param", eq(testCol(frame, 1), param), true},
		{"relfilenode_is_not_null", plan.NullTestExpr{Child: testCol(frame, 1), Not: true}, true},
		{"and_with_bufferid", plan.LogicalExpr{Op: parser.LogicalAnd, Left: eq(testCol(frame, 0), param), Right: eq(testCol(frame, 1), param)}, true},
		{"or_both_reject", plan.LogicalExpr{Op: parser.LogicalOr, Left: eq(testCol(frame, 1), param), Right: eq(testCol(frame, 2), param)}, true},
		{"bare_bool_column", testCol(frame, 6), true},
		{"safe_coercion_column", eq(plan.CoercionExpr{Child: testCol(frame, 1)}, param), true},
		{"bufferid_only", eq(testCol(frame, 0), param), false},
		{"relfilenode_is_null", plan.NullTestExpr{Child: testCol(frame, 1), Not: false}, false},
		{"or_with_bufferid", plan.LogicalExpr{Op: parser.LogicalOr, Left: eq(testCol(frame, 1), param), Right: eq(testCol(frame, 0), param)}, false},
		{"or_with_is_null", plan.LogicalExpr{Op: parser.LogicalOr, Left: eq(testCol(frame, 1), param), Right: plan.NullTestExpr{Child: testCol(frame, 1), Not: false}}, false},
		{"not_is_null", plan.LogicalExpr{Op: parser.LogicalNot, Left: plan.NullTestExpr{Child: testCol(frame, 1), Not: false}}, false},
		{"distinct_from", plan.DistinctExpr{Left: testCol(frame, 1), Right: param}, false},
		{"coalesce", eq(plan.ConditionalExpr{Kind: parser.Coalesce, Args: []expr.Expr{testCol(frame, 1), param}}, param), false},
		{"and_with_arithmetic", plan.LogicalExpr{Op: parser.LogicalAnd, Left: eq(testCol(frame, 1), param), Right: eq(plan.ArithmeticExpr{Left: param, Right: param}, param)}, false},
		{"wrong_frame_column", eq(testCol(frame+1, 1), param), false},
		{"unknown_input_cast", eq(plan.CoercionExpr{Child: testCol(frame, 1), UnknownInputCast: &plan.UnknownInputCast{}}, param), false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			state := &State{}
			restore := admitPgBuffercacheOccupied(state, fn, tc.pred, 0, frame)
			if got := state.buffercacheOccupied[fn]; got != tc.want {
				t.Fatalf("admitted = %v, want %v", got, tc.want)
			}
			restore()
			if state.buffercacheOccupied[fn] {
				t.Fatal("restore did not clear direct admission")
			}
		})
	}

	t.Run("ordinality_and_numa_rejected", func(t *testing.T) {
		pred := eq(testCol(frame, 1), param)
		ordFn := testPgBuffercacheFn(9, functions.PgBuffercachePages, true)
		numaFn := testPgBuffercacheFn(3, functions.PgBuffercacheNUMA, false)
		multiFn := testPgBuffercacheFn(9, functions.PgBuffercachePages, false)
		multiFn.Calls = append(multiFn.Calls, multiFn.Calls[0])
		for _, target := range []*plan.FunctionFromNode{ordFn, numaFn, multiFn} {
			state := &State{}
			restore := admitPgBuffercacheOccupied(state, target, pred, 0, frame)
			if state.buffercacheOccupied[target] {
				t.Fatalf("unexpected admission for %+v", target)
			}
			restore()
		}
	})

	t.Run("eight_column_shape_admitted", func(t *testing.T) {
		fn8 := testPgBuffercacheFn(8, functions.PgBuffercachePages, false)
		state := &State{}
		restore := admitPgBuffercacheOccupied(state, fn8, eq(testCol(frame, 1), param), 0, frame)
		if !state.buffercacheOccupied[fn8] {
			t.Fatal("8-column pg_buffercache_pages should be admitted")
		}
		restore()
	})

	t.Run("self_join_view_no_crosstalk", func(t *testing.T) {
		sharedFn := testPgBuffercacheFn(9, functions.PgBuffercachePages, false)
		projExprs := make([]expr.Expr, 9)
		for i := range 9 {
			projExprs[i] = testCol(2, i)
		}
		sharedViewRoot := &plan.ProjectNode{
			QuerySchema: testPgBuffercacheSchema(9),
			Child:       sharedFn,
			Expressions: projExprs,
			Frame:       2,
		}
		srcA := &Source{Nested: NestedQuery{Root: sharedViewRoot}}
		srcB := &Source{Nested: NestedQuery{Root: sharedViewRoot}}
		inputs := &Source{Sources: []*Source{srcA, srcB}}
		nodeA := &plan.SourceNode{QuerySchema: testPgBuffercacheSchema(9), Occurrence: 0}
		nodeB := &plan.SourceNode{QuerySchema: testPgBuffercacheSchema(9), Occurrence: 1}
		join := &plan.JoinNode{
			QuerySchema: testPgBuffercacheSchema(18),
			Kind:        parser.JoinInner,
			Left:        nodeA,
			Right:       nodeB,
			LeftWidth:   9,
			RightWidth:  9,
		}
		// Filter only on side A (slot 1), not side B (slot 10).
		state := &State{Source: inputs}
		restore := admitPgBuffercacheOccupied(state, join, eq(testCol(frame, 1), param), 0, frame)
		if !state.buffercacheView[srcA][sharedFn] {
			t.Fatal("side A should be admitted")
		}
		if state.buffercacheView[srcB][sharedFn] {
			t.Fatal("side B must not be admitted by side A predicate")
		}
		restore()
		if len(state.buffercacheView) != 0 {
			t.Fatal("restore did not clear view admission")
		}

		// Left outer join must not admit either side.
		join.Kind = parser.JoinLeft
		restore = admitPgBuffercacheOccupied(state, join, eq(testCol(frame, 1), param), 0, frame)
		if state.buffercacheView[srcA][sharedFn] || state.buffercacheView[srcB][sharedFn] {
			t.Fatal("left join must not admit occupied-only scan")
		}
		restore()
	})

	t.Run("view_guards", func(t *testing.T) {
		sharedFn := testPgBuffercacheFn(9, functions.PgBuffercachePages, false)
		projExprs := make([]expr.Expr, 9)
		for i := range 9 {
			projExprs[i] = testCol(2, i)
		}
		viewRoot := &plan.ProjectNode{
			QuerySchema: testPgBuffercacheSchema(9),
			Child:       sharedFn,
			Expressions: projExprs,
			Frame:       2,
		}
		node := &plan.SourceNode{QuerySchema: testPgBuffercacheSchema(9), Occurrence: 0}
		pred := eq(testCol(frame, 1), param)

		for _, tc := range []struct {
			name  string
			setup func(*State, *Source)
		}{
			{"sharedReads", func(st *State, _ *Source) { st.sharedReads = true }},
			{"borrowed", func(st *State, _ *Source) { st.SourceMode = SourceBorrowed }},
			{"openedStage", func(_ *State, src *Source) { src.Nested.Stage = &Stage{} }},
			{"rls", func(_ *State, src *Source) { src.RowSecurity.Program = &RLSProgram{} }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				src := &Source{Nested: NestedQuery{Root: viewRoot}}
				st := &State{Source: &Source{Sources: []*Source{src}}}
				tc.setup(st, src)
				restore := admitPgBuffercacheOccupied(st, node, pred, 0, frame)
				if st.buffercacheView[src][sharedFn] {
					t.Fatalf("guard %s failed to block admission", tc.name)
				}
				restore()
			})
		}
	})

	t.Run("derived_table_admitted", func(t *testing.T) {
		innerFn := testPgBuffercacheFn(9, functions.PgBuffercachePages, false)
		projExprs := make([]expr.Expr, 9)
		for i := range 9 {
			projExprs[i] = testCol(2, i)
		}
		derived := &plan.DerivedNode{
			QuerySchema: testPgBuffercacheSchema(9),
			ScanFrame:   frame,
			Query: &plan.Query{
				Root: &plan.ProjectNode{
					QuerySchema: testPgBuffercacheSchema(9),
					Child:       innerFn,
					Expressions: projExprs,
					Frame:       2,
				},
			},
		}
		state := &State{}
		restore := admitPgBuffercacheOccupied(state, derived, eq(testCol(frame, 1), param), 0, frame)
		if !state.buffercacheOccupied[innerFn] {
			t.Fatal("derived table over pg_buffercache_pages should be admitted")
		}
		restore()
	})

	t.Run("project_guards_derived_and_view", func(t *testing.T) {
		pred := eq(testCol(frame, 1), param)
		makeProject := func(fn *plan.FunctionFromNode) *plan.ProjectNode {
			projExprs := make([]expr.Expr, 9)
			for i := range 9 {
				projExprs[i] = testCol(2, i)
			}
			return &plan.ProjectNode{
				QuerySchema: testPgBuffercacheSchema(9),
				Child:       fn,
				Expressions: projExprs,
				Frame:       2,
			}
		}
		guards := []struct {
			name   string
			mutate func(*plan.ProjectNode)
		}{
			{"volatile_call_column", func(p *plan.ProjectNode) {
				p.Expressions[8] = plan.SQLRoutineExpr{}
			}},
			{"erroring_arithmetic_column", func(p *plan.ProjectNode) {
				p.Expressions[8] = plan.ArithmeticExpr{Left: param, Right: param}
			}},
			{"has_target_set", func(p *plan.ProjectNode) {
				p.HasTargetSet = true
			}},
			{"cte_owner", func(p *plan.ProjectNode) {
				p.CTEOwner = true
			}},
			{"frozen_values", func(p *plan.ProjectNode) {
				p.FrozenValues = true
			}},
			{"rule_invocation", func(p *plan.ProjectNode) {
				p.RuleInvocation = true
			}},
		}
		for _, tc := range guards {
			t.Run("derived/"+tc.name, func(t *testing.T) {
				fn := testPgBuffercacheFn(9, functions.PgBuffercachePages, false)
				proj := makeProject(fn)
				tc.mutate(proj)
				derived := &plan.DerivedNode{
					QuerySchema: testPgBuffercacheSchema(9),
					ScanFrame:   frame,
					Query:       &plan.Query{Root: proj},
				}
				state := &State{}
				restore := admitPgBuffercacheOccupied(state, derived, pred, 0, frame)
				if state.buffercacheOccupied[fn] {
					t.Fatalf("derived guard %s failed to block admission", tc.name)
				}
				restore()
			})
			t.Run("view/"+tc.name, func(t *testing.T) {
				fn := testPgBuffercacheFn(9, functions.PgBuffercachePages, false)
				proj := makeProject(fn)
				tc.mutate(proj)
				src := &Source{Nested: NestedQuery{Root: proj}}
				state := &State{Source: &Source{Sources: []*Source{src}}}
				node := &plan.SourceNode{QuerySchema: testPgBuffercacheSchema(9), Occurrence: 0}
				restore := admitPgBuffercacheOccupied(state, node, pred, 0, frame)
				if state.buffercacheView[src][fn] {
					t.Fatalf("view guard %s failed to block admission", tc.name)
				}
				restore()
			})
		}
	})
}
