package enginetests_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func TestJoinAssociationOutputAllocationAndLifetime(t *testing.T) {
	e := engine.New()
	integer, _ := e.CatalogRead().LookupType(sqltype.Int4)
	boolean, _ := e.CatalogRead().LookupType(sqltype.Bool)
	value, _ := sqltype.Integer(integer, 1)
	schema := plan.QuerySchema{{Usage: integer.Usage()}}
	join := &plan.JoinNode{QuerySchema: append(append(plan.QuerySchema(nil), schema...), schema...), Kind: parser.JoinInner, Left: &plan.SourceNode{QuerySchema: schema}, Right: &plan.SourceNode{QuerySchema: schema, Occurrence: 1}, LeftWidth: 1, RightWidth: 1}
	allocations := func(mapped bool, size int) float64 {
		n := *join
		if mapped {
			n.OutputSlots = []int{1, 0}
		}
		rows := make([][]sqltype.Value, size)
		for i := range rows {
			rows[i] = []sqltype.Value{value}
		}
		source := &exec.Source{Sources: []*exec.Source{{Kind: exec.SourceAnonymous, Anonymous: rows}, {Kind: exec.SourceAnonymous, Anonymous: rows}}}
		return testing.AllocsPerRun(2, func() {
			stage, err := exec.OpenJoinNode(context.Background(), &exec.State{Source: source}, &n)
			if err != nil {
				t.Fatal(err)
			}
			if err := stage.Drain(context.Background()); err != nil {
				t.Fatal(err)
			}
			if stage.Count() != size*size || len(stage.Source.Flat.Values) != size*size*2 {
				t.Fatal("retained cardinality/width", stage.Count())
			}
			if err := stage.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
	for _, size := range []int{0, 8, 64} {
		plain, mapped := allocations(false, size), allocations(true, size)
		if mapped > plain+2 {
			t.Fatal("mapped emission allocated per row", size, plain, mapped)
		}
	}
	for _, terminal := range []string{"primary", "cancel", "close"} {
		closed := [2]int{}
		primary, closeFailure := errors.New("predicate primary"), errors.New("child close")
		ctx, cancel := context.WithCancel(context.Background())
		bridge := func(which int) *exec.Source {
			inner := &exec.Stage{Source: &exec.Source{Kind: exec.SourceAnonymous, Anonymous: [][]sqltype.Value{{value}}}, Columns: schema}
			inner.Finish = func() error {
				closed[which]++
				return closeFailure
			}
			return &exec.Source{Kind: exec.SourceMaterialized, Flat: exec.FlatRows{Width: len(schema)}, Nested: exec.NestedQuery{Root: &plan.ProjectNode{QuerySchema: schema, Child: &plan.SingletonNode{}}, Stage: inner}}
		}
		source := &exec.Source{Sources: []*exec.Source{bridge(0), bridge(1)}}
		n := *join
		n.OutputSlots = []int{1, 0}
		n.Predicate = queryProbe(boolean.Usage(), func(*exec.Context) (sqltype.Value, error) {
			if terminal == "primary" {
				return sqltype.Value{}, primary
			}
			if terminal == "cancel" {
				cancel()
			}
			return sqltype.Boolean(boolean, true), nil
		})
		rows, _, err := exec.Finalize(ctx, &plan.ProjectNode{Child: &n}, source, nil)
		cancel()
		want := primary
		if terminal == "cancel" {
			want = context.Canceled
		}
		if terminal == "close" {
			want = closeFailure
		}
		if rows != nil || !errors.Is(err, want) || closed != [2]int{1, 1} {
			t.Fatal("mapped terminal exposed prefix or lost primary/close ownership", rows, err, closed)
		}
	}
}

func TestJoinAssociationZeroWidth(t *testing.T) {
	for _, slots := range [][]int{nil, {}} {
		for _, count := range []int{0, 3} {
			left := [][]sqltype.Value{{}, {}}
			right := make([][]sqltype.Value, count)
			for i := range right {
				right[i] = []sqltype.Value{}
			}
			source := &exec.Source{Sources: []*exec.Source{{Kind: exec.SourceAnonymous, Anonymous: left}, {Kind: exec.SourceAnonymous, Anonymous: right}}}
			node := &plan.JoinNode{Kind: parser.JoinInner, Left: &plan.SourceNode{}, Right: &plan.SourceNode{Occurrence: 1}, OutputSlots: slots}
			stage, err := exec.OpenJoinNode(context.Background(), &exec.State{Source: source}, node)
			if err != nil {
				t.Fatal(err)
			}
			if err := stage.Drain(context.Background()); err != nil {
				t.Fatal(err)
			}
			if stage.Count() != 2*count || stage.Source.Flat.Count != 2*count || len(stage.Source.Flat.Values) != 0 {
				t.Fatal("zero width lost occurrence cardinality", stage.Count(), stage.Source.Flat.Count)
			}
			if err := stage.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestJoinAssociationArrayOutput(t *testing.T) {
	e := engine.New()
	integer, _ := e.CatalogRead().LookupType(sqltype.Int4)
	arrayType, _ := e.CatalogRead().LookupType(1007)
	value, _ := sqltype.Integer(integer, 7)
	array, err := sqltype.ArrayValue(arrayType, []sqltype.ArrayDimension{{Lower: 0, Length: 2}}, []sqltype.Value{value, sqltype.Null(integer)})
	if err != nil {
		t.Fatal(err)
	}
	left := plan.QuerySchema{{Usage: integer.Usage()}}
	right := plan.QuerySchema{{Usage: arrayType.Usage()}}
	join := &plan.JoinNode{QuerySchema: append(append(plan.QuerySchema(nil), right...), left...), Kind: parser.JoinInner, Left: &plan.SourceNode{QuerySchema: left}, Right: &plan.SourceNode{QuerySchema: right, Occurrence: 1}, LeftWidth: 1, RightWidth: 1, OutputSlots: []int{1, 0}}
	source := &exec.Source{Sources: []*exec.Source{{Kind: exec.SourceAnonymous, Anonymous: [][]sqltype.Value{{value}}}, {Kind: exec.SourceAnonymous, Anonymous: [][]sqltype.Value{{array}}}}}
	stage, err := exec.OpenJoinNode(context.Background(), &exec.State{Source: source}, join)
	if err != nil {
		t.Fatal(err)
	}
	defer stage.Close()
	if err := stage.Drain(context.Background()); err != nil {
		t.Fatal(err)
	}
	evaluation := exec.Context{EvalFrame: exec.EvalFrame{Scope: 1, Frame: 1, Row: stage.Source.Row(0)}}
	evaluation.Context = context.Background()
	for _, index := range []int64{-1, 0, 1, 2} {
		bound, _ := sqltype.Integer(integer, index)
		fetch := plan.SubscriptExpr{Info: expr.Info{Usage: integer.Usage()}, Base: plan.ColumnExpr{Info: expr.Info{Usage: arrayType.Usage()}, Scope: 1, Frame: 1, Slot: 0}, Handler: plan.ArraySubscripts, Subscripts: []plan.BoundArraySubscript{{Upper: plan.LiteralExpr{Info: expr.Info{Usage: integer.Usage()}, Value: bound}}}}
		got, err := fetch.Eval(&evaluation)
		if err != nil || got.Type() != integer || got.IsNull() != (index != 0) || index == 0 && got != value {
			t.Fatal("restored array NULL/bounds", index, got, err)
		}
	}
}

// These inert components check State ownership; they do not certify admission.
func TestJoinAssociationProjectCallerState(t *testing.T) {
	for _, rule := range []bool{false, true} {
		state := &exec.State{Source: &exec.Source{Kind: exec.SourceSingleton}}
		invocation := &exec.Context{EvalFrame: exec.EvalFrame{Scope: 1, Frame: 7}}
		state.Invocation = invocation
		root := &plan.ProjectNode{Child: &plan.SingletonNode{}, Frame: 2, RuleInvocation: rule, CTEOwner: true}
		stage, err := exec.OpenQueryProjectStage(context.Background(), state, root)
		if err != nil {
			t.Fatal(err)
		}
		want := uint32(2)
		var outer *exec.Context
		if rule {
			want, outer = 0, invocation
		}
		if state.Frame != want || state.Outer != nil || stage.Evaluation.Frame != 2 || stage.Evaluation.Outer != outer || (stage.Evaluation.Query == state) == rule {
			t.Fatal("caller State/rule invocation ownership", rule, state.Frame, stage.Evaluation.Frame)
		}
		if (state.Ctes == nil) != rule || stage.Evaluation.Query.Ctes == nil {
			t.Fatal("CTE owner was confined to an unrelated State", rule)
		}
		owner := reflect.ValueOf(stage.Evaluation.Query).Elem().FieldByName("hashOwner").Pointer()
		if owner != reflect.ValueOf(stage.Evaluation.Query).Pointer() {
			t.Fatal("membership owner lost its self identity", rule)
		}
		evaluation := state.Evaluation(context.Background())
		if want == 0 {
			want = 1
		}
		if evaluation.Frame != want {
			t.Fatal("post-open caller frame", rule, evaluation.Frame)
		}
		if err := stage.Close(); err != nil {
			t.Fatal(err)
		}
		state.ReleaseMemberships()
		if reflect.ValueOf(state).Elem().FieldByName("hashOwner").Pointer() != 0 {
			t.Fatal("caller cleanup retained its membership owner")
		}
	}
}

func TestJoinAssociationProjectDerivedState(t *testing.T) {
	e := engine.New()
	integer, _ := e.CatalogRead().LookupType(sqltype.Int4)
	value, _ := sqltype.Integer(integer, 7)
	schema := plan.QuerySchema{{Usage: integer.Usage()}}
	inner := &plan.ProjectNode{QuerySchema: schema, Child: &plan.SingletonNode{}, Frame: 3,
		Expressions: []expr.Expr{plan.LiteralExpr{Info: expr.Info{Usage: integer.Usage()}, Value: value}}}
	derived := &plan.DerivedNode{QuerySchema: schema, Query: &plan.Query{Root: inner}}
	root := &plan.ProjectNode{QuerySchema: schema, Child: derived, Frame: 2,
		Expressions: []expr.Expr{plan.ColumnExpr{Info: expr.Info{Usage: integer.Usage()}, Scope: 1, Frame: 2}}}
	state := &exec.State{Source: &exec.Source{Kind: exec.SourceSingleton, Locks: &exec.LockContext{}}}
	stage, err := exec.OpenQueryProjectStage(context.Background(), state, root)
	if err != nil {
		t.Fatal(err)
	}
	defer stage.Close()
	if stage.Evaluation.Query != state || stage.Source.Lineage == nil || stage.Source.Lineage.Root != inner {
		t.Fatal("derived execution/lineage owner disconnected")
	}
	cached := reflect.ValueOf(state).Elem().FieldByName("derived").MapIndex(reflect.ValueOf(derived))
	if !cached.IsValid() || cached.Pointer() != reflect.ValueOf(stage.Source).Pointer() {
		t.Fatal("caller cannot reach the actual derived recheck source")
	}
	lineage := reflect.ValueOf(stage.Source.Lineage).Elem().FieldByName("state").Elem()
	if lineage.FieldByName("Frame").Uint() != 3 {
		t.Fatal("derived lineage retained an uninitialized inner frame")
	}
	row := make([]sqltype.Value, 1)
	present, err := stage.Next(context.Background(), row)
	if err != nil || !present || row[0] != value {
		t.Fatal("derived projection", present, row, err)
	}
	if err := stage.Close(); err != nil {
		t.Fatal(err)
	}
	if reflect.ValueOf(state).Elem().FieldByName("derived").MapIndex(reflect.ValueOf(derived)).IsValid() {
		t.Fatal("closed derived producer retained its caller cache entry")
	}
}

func TestJoinAssociationProjectAdmissionScope(t *testing.T) {
	e := engine.New()
	integer, _ := e.CatalogRead().LookupType(sqltype.Int4)
	value, _ := sqltype.Integer(integer, 1)
	sentinel := errors.New("root opening failure")
	for _, fail := range []bool{false, true} {
		state := &exec.State{Source: &exec.Source{Kind: exec.SourceSingleton}}
		count := queryProbe(integer.Usage(), func(c *exec.Context) (sqltype.Value, error) {
			local := reflect.ValueOf(c.Query).Elem()
			if c.Query != state || local.FieldByName("associationAdmission").Uint() != 1 || !local.FieldByName("associationRoot").IsNil() {
				t.Fatal("inert root acquired admission or changed its real owner")
			}
			nested, err := exec.OpenNode(context.Background(), state, &plan.ProjectNode{Child: &plan.SingletonNode{}, Frame: 2})
			if err != nil {
				return sqltype.Value{}, err
			}
			if err := nested.Close(); err != nil {
				return sqltype.Value{}, err
			}
			if local.FieldByName("associationAdmission").Uint() != 1 || !local.FieldByName("associationRoot").IsNil() {
				t.Fatal("reentrant opening did not restore its enclosing root scope")
			}
			if fail {
				return sqltype.Value{}, sentinel
			}
			return value, nil
		})
		root := &plan.ProjectNode{Child: &plan.LimitNode{Child: &plan.SingletonNode{}, Count: count}, Frame: 2}
		stage, err := exec.OpenNode(context.Background(), state, root)
		var want error
		if fail {
			want = sentinel
		}
		if !errors.Is(err, want) {
			t.Fatal("opening error changed", err)
		}
		local := reflect.ValueOf(state).Elem()
		if state.Frame != 2 || local.FieldByName("associationAdmission").Uint() != 0 || !local.FieldByName("associationRoot").IsNil() {
			t.Fatal("root metadata escaped success/error scope or caller frame was lost")
		}
		if err := stage.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
