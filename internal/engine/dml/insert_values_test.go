package dml

import (
	"context"
	"errors"
	"testing"
	"time"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

type insertValuesTestExpr struct {
	expr.Info
	eval func(expr.Context) (sqltype.Value, error)
}

func (e insertValuesTestExpr) Eval(ctx expr.Context) (sqltype.Value, error) {
	return e.eval(ctx)
}

func mustInt4(t *testing.T, typ *sqltype.Descriptor, n int64) sqltype.Value {
	t.Helper()
	v, err := sqltype.Integer(typ, n)
	if err != nil {
		t.Fatalf("sqltype.Integer(%d): %v", n, err)
	}
	return v
}

func mustInt64Value(t *testing.T, v sqltype.Value) int64 {
	t.Helper()
	n, err := v.Integer()
	if err != nil {
		t.Fatalf("v.Integer(): %v", err)
	}
	return n
}

func mustBuiltinType(t *testing.T, id sqltype.ID) *sqltype.Descriptor {
	t.Helper()
	d, ok := builtinType(id)
	if !ok {
		t.Fatalf("missing builtin type %v", id)
	}
	return d
}

func TestInsertValuesColumnSupplied(t *testing.T) {
	intType := mustBuiltinType(t, sqltype.Int4)
	intLit := plan.LiteralExpr{
		Info:  expr.Info{Usage: intType.Usage()},
		Value: mustInt4(t, intType, 1),
	}
	arrTarget := &plan.ArrayAssignmentTarget{}

	binding := &analyze.Binding{
		Targets:      []int{0, 1, 2, 3},
		ArrayTargets: []*plan.ArrayAssignmentTarget{nil, arrTarget, nil, nil},
		Expressions: [][]expr.Expr{
			// Row 0: col 0 explicit, col 1 array subscript, col 2 DEFAULT (nil), col 3 omitted by shorter slice
			{intLit, intLit, nil},
			// Row 1: col 0 DEFAULT (nil), col 1 array subscript, col 2 explicit, col 3 explicit
			{nil, intLit, intLit, intLit},
		},
	}

	cases := []struct {
		name     string
		rowIndex int
		column   int
		want     bool
	}{
		{name: "row0_explicit", rowIndex: 0, column: 0, want: true},
		{name: "row0_array_subscript_excluded", rowIndex: 0, column: 1, want: false},
		{name: "row0_default_nil", rowIndex: 0, column: 2, want: false},
		{name: "row0_shorter_supplied_slice", rowIndex: 0, column: 3, want: false},
		{name: "row0_absent_target", rowIndex: 0, column: 4, want: false},
		{name: "row1_default_nil", rowIndex: 1, column: 0, want: false},
		{name: "row1_array_subscript_excluded", rowIndex: 1, column: 1, want: false},
		{name: "row1_explicit", rowIndex: 1, column: 2, want: true},
		{name: "row1_explicit_last", rowIndex: 1, column: 3, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := insertValuesColumnSupplied(binding, tc.rowIndex, tc.column); got != tc.want {
				t.Fatalf("insertValuesColumnSupplied(row=%d, col=%d) = %v, want %v", tc.rowIndex, tc.column, got, tc.want)
			}
		})
	}
}

func TestApplyInsertValuesAssignments(t *testing.T) {
	intArrType := mustBuiltinType(t, sqltype.Int4Array)
	intType := intArrType.Element()

	intExpr := func(v int64) plan.LiteralExpr {
		return plan.LiteralExpr{
			Info:  expr.Info{Usage: intType.Usage()},
			Value: mustInt4(t, intType, v),
		}
	}
	reapplyPlan, err := sqltype.PlanCoercion(intArrType.Usage(), intArrType.Usage(), sqltype.Assignment)
	if err != nil {
		t.Fatalf("PlanCoercion: %v", err)
	}
	subscriptTarget := func(index int64) *plan.ArrayAssignmentTarget {
		return &plan.ArrayAssignmentTarget{
			Node: plan.SubscriptExpr{
				Info: expr.Info{Usage: intType.Usage()},
				Subscripts: []plan.BoundArraySubscript{
					{Upper: intExpr(index)},
				},
			},
			Container:   intArrType.Usage(),
			Destination: intType.Usage(),
			Reapply:     reapplyPlan,
		}
	}

	t.Run("presence_vs_evaluation_and_sequential_array_updates", func(t *testing.T) {
		neverCalled := insertValuesTestExpr{
			Info: expr.Info{Usage: intType.Usage()},
			eval: func(expr.Context) (sqltype.Value, error) {
				return sqltype.Value{}, errors.New("unexpected evaluation of binding or skipped expression")
			},
		}

		binding := &analyze.Binding{
			Relation: &catalog.Relation{
				Columns: []catalog.Column{
					{Name: "a", Usage: intType.Usage()},
					{Name: "b", Usage: intType.Usage()},
					{Name: "arr", Usage: intArrType.Usage()},
				},
			},
			Targets:      []int{0, 1, 2, 2, 2},
			ArrayTargets: []*plan.ArrayAssignmentTarget{nil, nil, subscriptTarget(2), subscriptTarget(3), subscriptTarget(2)},
			Expressions: [][]expr.Expr{
				// Binding-time presence markers: slot 0 present (must NOT be evaluated itself), slot 1 nil (must skip),
				// slots 2..4 present array subscript targets.
				{neverCalled, nil, neverCalled, neverCalled, neverCalled},
			},
			Insert: analyze.InsertBinding{
				Rows: [][]parser.Expr{
					{
						parser.LiteralExpr{Value: parser.Value{Kind: parser.IntegerValue, Text: "42"}},
						parser.DefaultExpr{},
						parser.LiteralExpr{Value: parser.Value{Kind: parser.IntegerValue, Text: "200"}},
						parser.LiteralExpr{Value: parser.Value{Kind: parser.IntegerValue, Text: "300"}},
						parser.LiteralExpr{Value: parser.Value{Kind: parser.IntegerValue, Text: "250"}},
					},
				},
			},
		}

		runtimeExprs := []expr.Expr{
			intExpr(42),
			neverCalled, // Must be skipped because b.Expressions[0][1] == nil.
			intExpr(200),
			intExpr(300),
			intExpr(250),
		}

		defaultArr, err := sqltype.ArrayValue(intArrType, []sqltype.ArrayDimension{{Lower: 1, Length: 3}}, []sqltype.Value{
			mustInt4(t, intType, 10),
			mustInt4(t, intType, 20),
			mustInt4(t, intType, 30),
		})
		if err != nil {
			t.Fatalf("build default array: %v", err)
		}

		row := []sqltype.Value{
			sqltype.Null(intType),
			mustInt4(t, intType, 7), // Pre-populated default for skipped slot 1.
			defaultArr,              // Pre-populated default for sequential array updates.
		}
		evaluation := &exec.Context{}
		evaluation.Context = context.Background()

		if err := applyInsertValuesAssignments(catalog.Read{}, binding, 0, runtimeExprs, row, evaluation); err != nil {
			t.Fatalf("applyInsertValuesAssignments: %v", err)
		}
		if got := mustInt64Value(t, row[0]); got != 42 {
			t.Fatalf("row[0] = %d, want 42", got)
		}
		if got := mustInt64Value(t, row[1]); got != 7 {
			t.Fatalf("row[1] = %d, want preserved default 7", got)
		}
		if n := row[2].ArrayLen(); n != 3 {
			t.Fatalf("row[2] len = %d, want 3", n)
		}
		gotArr := []int64{
			mustInt64Value(t, row[2].ArrayElement(0)),
			mustInt64Value(t, row[2].ArrayElement(1)),
			mustInt64Value(t, row[2].ArrayElement(2)),
		}
		if gotArr[0] != 10 || gotArr[1] != 250 || gotArr[2] != 300 {
			t.Fatalf("row[2] = %v, want [10 250 300]", gotArr)
		}
	})

	t.Run("error_attribution_preserves_target_and_raw_syntax", func(t *testing.T) {
		failingExpr := insertValuesTestExpr{
			Info: expr.Info{Usage: intType.Usage()},
			eval: func(expr.Context) (sqltype.Value, error) {
				return sqltype.Value{}, sqlstate.New("42804", "type mismatch")
			},
		}
		binding := &analyze.Binding{
			Relation: &catalog.Relation{
				Columns: []catalog.Column{
					{Name: "id", Usage: intType.Usage()},
					{Name: "amount", Usage: intType.Usage()},
				},
			},
			Targets: []int{1},
			Expressions: [][]expr.Expr{
				{intExpr(1)},
			},
			Insert: analyze.InsertBinding{
				Rows: [][]parser.Expr{
					{
						parser.LiteralExpr{
							Value: parser.Value{
								Kind: parser.NumericValue,
								Text: "1.5",
								Pos:  parser.Position{Character: 29},
							},
						},
					},
				},
			},
		}
		row := []sqltype.Value{
			sqltype.Null(intType),
			mustInt4(t, intType, 99),
		}
		evaluation := &exec.Context{}
		evaluation.Context = context.Background()

		err := applyInsertValuesAssignments(catalog.Read{}, binding, 0, []expr.Expr{failingExpr}, row, evaluation)
		var sqlErr *sqlstate.Error
		if !errors.As(err, &sqlErr) {
			t.Fatalf("err = %v, want *sqlstate.Error", err)
		}
		wantMsg := `column "amount" is of type integer but expression is of type numeric`
		if sqlErr.Code != "42804" || sqlErr.Message != wantMsg || sqlErr.Position != "29" || sqlErr.Hint != "You will need to rewrite or cast the expression." {
			t.Fatalf("sqlErr = %+v, want code=42804 msg=%q pos=29", sqlErr, wantMsg)
		}
		if got := mustInt64Value(t, row[1]); got != 99 {
			t.Fatalf("row[1] = %d after failure, want unchanged 99", got)
		}
	})
}

type viewTriggerValuesHost struct {
	Host
	ctx context.Context
}

func (h viewTriggerValuesHost) Context() context.Context { return h.ctx }

func assertDMLInsertInputTimingClosed(t *testing.T, obs *exec.Observation, dmlObs *exec.DMLObservation) {
	t.Helper()
	before, ok := obs.DMLActual(exec.DMLInsertInput)
	if !ok {
		t.Fatal("missing DMLInsertInput observation")
	}
	role := dmlObs.Role(exec.DMLInsertInput)
	role.StartWork()
	start := time.Now()
	for time.Since(start) == 0 {
	}
	role.EndWork()
	after, _ := obs.DMLActual(exec.DMLInsertInput)
	if after.Elapsed <= before.Elapsed {
		t.Fatalf("DMLInsertInput active timing span not closed cleanly: before=%v after=%v", before.Elapsed, after.Elapsed)
	}
}

func TestViewTriggerInsertValues(t *testing.T) {
	intArrType := mustBuiltinType(t, sqltype.Int4Array)
	intType := intArrType.Element()
	reapplyPlan, err := sqltype.PlanCoercion(intArrType.Usage(), intArrType.Usage(), sqltype.Assignment)
	if err != nil {
		t.Fatalf("PlanCoercion: %v", err)
	}
	intExpr := func(v int64) plan.LiteralExpr {
		return plan.LiteralExpr{
			Info:  expr.Info{Usage: intType.Usage()},
			Value: mustInt4(t, intType, v),
		}
	}
	defaultArr, err := sqltype.ArrayValue(intArrType, []sqltype.ArrayDimension{{Lower: 1, Length: 2}}, []sqltype.Value{
		mustInt4(t, intType, 10),
		mustInt4(t, intType, 20),
	})
	if err != nil {
		t.Fatalf("build default array: %v", err)
	}
	defaultArrExpr := plan.LiteralExpr{
		Info:  expr.Info{Usage: intArrType.Usage()},
		Value: defaultArr,
	}
	subscript2 := &plan.ArrayAssignmentTarget{
		Node: plan.SubscriptExpr{
			Info:       expr.Info{Usage: intType.Usage()},
			Subscripts: []plan.BoundArraySubscript{{Upper: intExpr(2)}},
		},
		Container:   intArrType.Usage(),
		Destination: intType.Usage(),
		Reapply:     reapplyPlan,
	}

	t.Run("success_observes_once_and_preserves_default_under_array_update", func(t *testing.T) {
		ctx, obs := exec.Observe(context.Background(), true)
		dmlObs := obs.ReserveDML(nil, nil, exec.DMLInsertInput)
		ctx = dmlObs.Context(ctx)

		cmd := ViewTriggerCommand{
			Binding: analyze.Binding{
				Relation: &catalog.Relation{
					Columns: []catalog.Column{
						{Name: "a", Usage: intType.Usage()},
						{Name: "arr", Usage: intArrType.Usage()},
					},
					Attributes: []int32{1, 2},
				},
				Targets:      []int{0, 1},
				ArrayTargets: []*plan.ArrayAssignmentTarget{nil, subscript2},
				Expressions: [][]expr.Expr{
					{nil, intExpr(99)},
					{intExpr(5), intExpr(77)},
				},
				Insert: analyze.InsertBinding{
					Defaults: []expr.Expr{intExpr(1), defaultArrExpr},
					Rows: [][]parser.Expr{
						{
							parser.DefaultExpr{},
							parser.LiteralExpr{Value: parser.Value{Kind: parser.IntegerValue, Text: "99"}},
						},
						{
							parser.LiteralExpr{Value: parser.Value{Kind: parser.IntegerValue, Text: "5"}},
							parser.LiteralExpr{Value: parser.Value{Kind: parser.IntegerValue, Text: "77"}},
						},
					},
				},
			},
			Expressions: [][]expr.Expr{
				{nil, intExpr(99)},
				{intExpr(5), intExpr(77)},
			},
		}

		evaluation := &exec.Context{}
		evaluation.Context = ctx
		var accepted [][]sqltype.Value
		err := viewTriggerInsert(viewTriggerValuesHost{ctx: ctx}, cmd, nil, evaluation, func(row []sqltype.Value) error {
			accepted = append(accepted, row)
			return nil
		})
		if err != nil {
			t.Fatalf("viewTriggerInsert: %v", err)
		}
		if len(accepted) != 2 {
			t.Fatalf("accepted %d rows, want 2", len(accepted))
		}
		if got := mustInt64Value(t, accepted[0][0]); got != 1 {
			t.Fatalf("row0[0] = %d, want default 1", got)
		}
		if got0, got1 := mustInt64Value(t, accepted[0][1].ArrayElement(0)), mustInt64Value(t, accepted[0][1].ArrayElement(1)); got0 != 10 || got1 != 99 {
			t.Fatalf("row0[1] = [%d %d], want [10 99]", got0, got1)
		}
		if got := mustInt64Value(t, accepted[1][0]); got != 5 {
			t.Fatalf("row1[0] = %d, want 5", got)
		}
		if got0, got1 := mustInt64Value(t, accepted[1][1].ArrayElement(0)), mustInt64Value(t, accepted[1][1].ArrayElement(1)); got0 != 10 || got1 != 77 {
			t.Fatalf("row1[1] = [%d %d], want [10 77]", got0, got1)
		}

		actual, ok := obs.DMLActual(exec.DMLInsertInput)
		if !ok || actual.Loops != 1 || actual.Rows != 2 {
			t.Fatalf("DMLInsertInput = (%+v, %v), want loops=1 rows=2", actual, ok)
		}
		assertDMLInsertInputTimingClosed(t, obs, dmlObs)
	})

	t.Run("failure_closes_timing_once_without_emit", func(t *testing.T) {
		ctx, obs := exec.Observe(context.Background(), true)
		dmlObs := obs.ReserveDML(nil, nil, exec.DMLInsertInput)
		ctx = dmlObs.Context(ctx)

		failingExpr := insertValuesTestExpr{
			Info: expr.Info{Usage: intType.Usage()},
			eval: func(expr.Context) (sqltype.Value, error) {
				return sqltype.Value{}, sqlstate.New("42804", "type mismatch")
			},
		}

		cmd := ViewTriggerCommand{
			Binding: analyze.Binding{
				Relation: &catalog.Relation{
					Columns: []catalog.Column{
						{Name: "a", Usage: intType.Usage()},
					},
				},
				Targets: []int{0},
				Expressions: [][]expr.Expr{
					{intExpr(1)},
					{intExpr(2)},
				},
				Insert: analyze.InsertBinding{
					Rows: [][]parser.Expr{
						{parser.LiteralExpr{Value: parser.Value{Kind: parser.IntegerValue, Text: "1"}}},
						{parser.LiteralExpr{Value: parser.Value{Kind: parser.NumericValue, Text: "2.5", Pos: parser.Position{Character: 17}}}},
					},
				},
			},
			Expressions: [][]expr.Expr{
				{intExpr(1)},
				{failingExpr},
			},
		}

		evaluation := &exec.Context{}
		evaluation.Context = ctx
		var accepted int
		err := viewTriggerInsert(viewTriggerValuesHost{ctx: ctx}, cmd, nil, evaluation, func([]sqltype.Value) error {
			accepted++
			return nil
		})
		var sqlErr *sqlstate.Error
		if !errors.As(err, &sqlErr) {
			t.Fatalf("err = %v, want *sqlstate.Error", err)
		}
		wantMsg := `column "a" is of type integer but expression is of type numeric`
		if sqlErr.Code != "42804" || sqlErr.Message != wantMsg || sqlErr.Position != "17" {
			t.Fatalf("sqlErr = %+v, want code=42804 msg=%q pos=17", sqlErr, wantMsg)
		}
		if accepted != 1 {
			t.Fatalf("accepted = %d, want 1", accepted)
		}

		actual, ok := obs.DMLActual(exec.DMLInsertInput)
		if !ok || actual.Loops != 1 || actual.Rows != 1 {
			t.Fatalf("DMLInsertInput = (%+v, %v), want loops=1 rows=1", actual, ok)
		}
		assertDMLInsertInputTimingClosed(t, obs, dmlObs)
	})
}
