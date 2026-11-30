package enginetests_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func TestJoinLeftExpressionHash(t *testing.T) {
	const frame = 7
	integer, _, boolean := plannerTypes(t)
	usage := integer.Usage()
	schema := plan.QuerySchema{{Name: "id", Usage: usage}}
	column := func(frame uint32, slot int) plan.ColumnExpr {
		return plan.ColumnExpr{Info: expr.Info{Usage: usage, Property: expr.Properties{RowDependent: true}}, Scope: 1, Frame: frame, Slot: slot}
	}
	left, right := column(frame, 0), column(frame, 1)
	comparison := func(op sqltype.ComparisonOperator, written string, left, right expr.Expr) plan.ComparisonExpr {
		provider, err := sqltype.BindComparisonPredicate(op, integer, integer, boolean, sqltype.CollationRef{}, false)
		if err != nil {
			t.Fatal(err)
		}
		return plan.ComparisonExpr{
			Info:     expr.Info{Usage: boolean.Usage(), Property: expr.MergeProperties(left.Properties(), right.Properties())},
			Operator: written, Left: left, Right: right, Predicate: provider,
		}
	}
	equal := func(left, right expr.Expr) plan.ComparisonExpr {
		return comparison(sqltype.CompareEqual, "=", left, right)
	}
	scalar := func(frame uint32, child plan.Node, expression expr.Expr) plan.SubqueryExpr {
		project := &plan.ProjectNode{QuerySchema: schema, Child: child, Frame: frame, Expressions: []expr.Expr{expression}}
		return plan.SubqueryExpr{
			Info: expr.Info{Usage: usage, Property: expr.Properties{RowDependent: true, StageDependent: true}},
			Kind: parser.SubqueryScalar, QueryPlan: &plan.Query{Root: project},
		}
	}
	literal := func(value sqltype.Value) plan.LiteralExpr {
		return plan.LiteralExpr{Info: expr.Info{Usage: usage}, Value: value}
	}
	values := func(numbers ...int64) *plan.ValuesNode {
		rows := make([][]expr.Expr, len(numbers))
		for i, number := range numbers {
			value, err := sqltype.Integer(integer, number)
			if err != nil {
				t.Fatal(err)
			}
			rows[i] = []expr.Expr{literal(value)}
		}
		return &plan.ValuesNode{QuerySchema: schema, Rows: rows}
	}
	join := func(l, r plan.Node, condition expr.Expr) *plan.JoinNode {
		return &plan.JoinNode{QuerySchema: plan.QuerySchema{schema[0], schema[0]}, Frame: frame, Kind: parser.JoinInner,
			Left: l, Right: r, LeftWidth: 1, RightWidth: 1, Predicate: condition}
	}
	open := func(t *testing.T, node *plan.JoinNode, disabled bool) (*exec.Stage, context.Context, *exec.Observation, *plannerExecutionContext) {
		t.Helper()
		execution := &plannerExecutionContext{Context: context.Background()}
		ctx, observed := exec.Observe(execution, false)
		observed.Register(node)
		state := &exec.State{Frame: frame, Source: &exec.Source{Kind: exec.SourceSingleton}, Methods: settings.PlannerMethods{NoHashJoin: disabled}}
		stage, err := exec.OpenNode(ctx, state, node)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := stage.Close(); err != nil {
				t.Error(err)
			}
			state.ReleaseMemberships()
		})
		return &stage, ctx, observed, execution
	}
	type bag map[[2]int64]int
	verify := func(t *testing.T, node *plan.JoinNode, disabled, hash bool, project plan.Node, loops int64, want bag) {
		t.Helper()
		stage, ctx, observed, execution := open(t, node, disabled)
		if err := stage.Drain(ctx); err != nil {
			t.Fatal(err)
		}
		got := make(bag)
		for i := range stage.Count() {
			row := stage.Source.Row(stage.Index(i))
			a, err := row[0].Integer()
			if err != nil {
				t.Fatal(err)
			}
			b, err := row[1].Integer()
			if err != nil {
				t.Fatal(err)
			}
			got[[2]int64{a, b}]++
		}
		if actual := observed.Actual(project); !reflect.DeepEqual(got, want) || actual.Loops != loops || execution.hash.Load() != hash {
			t.Fatalf("bag %v, subplan loops %d, hash %t; want %v, %d, %t", got, actual.Loops, execution.hash.Load(), want, loops, hash)
		}
		if err := stage.Close(); err != nil {
			t.Fatal(err)
		}
	}

	key := scalar(8, &plan.SingletonNode{}, left)
	project := key.QueryPlan.Root.(*plan.ProjectNode)
	leftRows, rightRows := values(1, 1, 2), values(1, 1, 2)
	t.Run("demand_and_reopen", func(t *testing.T) {
		// Write the right input's plain key first; the shared plan must
		// retain that operand order and its original scalar occurrence.
		populated := join(leftRows, rightRows, equal(right, key))
		empty := join(leftRows, values(), populated.Predicate)
		null := literal(sqltype.ResultNull(usage))
		nulls := &plan.ValuesNode{QuerySchema: schema, Rows: [][]expr.Expr{{null}, {null}}}
		allNull := join(leftRows, nulls, populated.Predicate)
		for _, node := range []*plan.JoinNode{populated, empty, allNull} {
			if !exec.HashJoinEligible(node, frame, catalog.Read{}) {
				t.Fatal("row-independent right population changed admission")
			}
		}
		want := bag{{1, 1}: 4, {2, 2}: 1}
		for range 2 {
			verify(t, populated, false, true, project, 3, want)
			verify(t, populated, true, false, project, 9, want)
			verify(t, empty, false, false, project, 0, bag{})
			verify(t, allNull, false, true, project, 3, bag{})
			original := populated.Predicate.(plan.ComparisonExpr)
			if original.Left != right || original.Right.(plan.SubqueryExpr).QueryPlan != key.QueryPlan || project.Expressions[0] != left {
				t.Fatal("opening the join rewrote retained operands or the scalar projection")
			}
		}
	})

	t.Run("lexical_proof", func(t *testing.T) {
		sum, err := sqltype.BindArithmetic(sqltype.ArithmeticAdd, integer, integer, integer)
		if err != nil {
			t.Fatal(err)
		}
		add := func(a, b expr.Expr) plan.ArithmeticExpr {
			return plan.ArithmeticExpr{
				Info: expr.Info{Usage: usage, Property: expr.MergeProperties(a.Properties(), b.Properties())},
				Left: a, Right: b, Operator: sqltype.ArithmeticAdd, Provider: sum,
			}
		}
		local := column(9, 0) // same numeric slot as left, but owned by the inner subplan
		plusLeft := add(local, left)
		derived := func(projection expr.Expr) *plan.DerivedNode {
			return &plan.DerivedNode{QuerySchema: schema, ScanFrame: 9, Query: scalar(10, &plan.SingletonNode{}, projection).QueryPlan}
		}
		for _, tc := range []struct {
			name    string
			inner   plan.SubqueryExpr
			admit   bool
			execute bool
			want    bag
		}{
			{"nested_left", scalar(9, values(1), plusLeft), true, true, bag{{1, 2}: 2}},
			{"nested_right", scalar(9, values(1), add(plusLeft, right)), false, true, bag{}},
			{"derived_left", scalar(9, derived(left), local), true, true, bag{{1, 1}: 4, {2, 2}: 1}},
			{"derived_right", scalar(9, derived(add(left, right)), local), false, true, bag{}},
			{"derived_skips_enclosing_local", scalar(9, derived(local), local), false, false, nil},
			{"local_only", scalar(9, values(1), local), false, false, nil},
			{"shadowed", scalar(frame, values(1), left), false, false, nil},
			{"opaque", scalar(9, &plan.NamedRelationScanNode{QuerySchema: schema, Name: "runtime"}, left), false, false, nil},
			{"volatile", scalar(9, values(1), add(left, functions.Random{
				Info: expr.Info{Usage: usage, Property: expr.Properties{Volatility: expr.Volatile}}, Name: "random",
				Args: []expr.Expr{local, left},
			})), false, false, nil},
		} {
			t.Run(tc.name, func(t *testing.T) {
				outer := scalar(8, &plan.SingletonNode{}, tc.inner)
				node := join(leftRows, rightRows, equal(outer, right))
				if got := exec.HashJoinEligible(node, frame, catalog.Read{}); got != tc.admit {
					t.Fatalf("hash eligibility %t; want %t", got, tc.admit)
				}
				if tc.execute {
					loops := int64(9)
					if tc.admit {
						loops = 3
					}
					verify(t, node, false, tc.admit, tc.inner.QueryPlan.Root, loops, tc.want)
				}
			})
		}
	})

	t.Run("catalog_proof", func(t *testing.T) {
		read, foreign := engine.New().CatalogRead(), engine.New().CatalogRead()
		for _, tc := range []struct {
			oid   ids.OID
			admit bool
		}{
			{ids.RelationClassID, true}, {ids.NamespaceClassID, true}, {pgcatalog.SequencesOID, false},
		} {
			address := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: tc.oid}
			relation, ok := read.Relation(address)
			if !ok {
				t.Fatal("missing catalog fixture", address)
			}
			leaf := &plan.SourceNode{QuerySchema: relation.Columns, Ref: read.Domain().Ref(read.Epoch(), address)}
			key := scalar(8, leaf, left)
			node := join(leftRows, rightRows, equal(key, right))
			if got := exec.HashJoinEligible(node, frame, read); got != tc.admit {
				t.Fatalf("source %s eligibility %t; want %t", relation.Name(), got, tc.admit)
			}
			if exec.HashJoinEligible(node, frame, catalog.Read{}) || exec.HashJoinEligible(node, frame, foreign) {
				t.Fatal("a catalog leaf admitted without its own captured authority", relation.Name())
			}
		}
	})

	t.Run("later_null_does_not_mask_cardinality", func(t *testing.T) {
		leftKey, secondKey := column(8, 0), column(9, 0)
		first := scalar(8, &plan.FilterNode{QuerySchema: schema, Child: values(1), Predicate: equal(leftKey, left)}, leftKey)
		second := scalar(9, &plan.FilterNode{QuerySchema: schema, Child: values(1, 2),
			Predicate: comparison(sqltype.CompareLessEqual, "<=", secondKey, left)}, secondKey)
		conjunction := plan.LogicalExpr{
			Info: expr.Info{Usage: boolean.Usage(), Property: expr.Properties{RowDependent: true, StageDependent: true}},
			Op:   parser.LogicalAnd, QueryRight: true, Left: equal(first, right), Right: equal(right, second),
		}
		node := join(values(1, 2), values(1, 2), conjunction)
		if !exec.HashJoinEligible(node, frame, catalog.Read{}) {
			t.Fatal("computed conjunction was not admitted")
		}
		stage, ctx, observed, execution := open(t, node, false)
		if i, present, err := stage.NextOccurrence(ctx); err != nil || !present || i != 0 || execution.hash.Load() {
			t.Fatalf("first real pair did not yield before indexing: ordinal=%d present=%t hash=%t error=%v", i, present, execution.hash.Load(), err)
		}
		_, present, err := stage.NextOccurrence(ctx)
		var diagnostic *sqlstate.Error
		if present || !errors.As(err, &diagnostic) || diagnostic.Code != "21000" || diagnostic.Message != "more than one row returned by a subquery used as an expression" {
			t.Fatalf("later pair: present=%t, error=%v", present, err)
		}
		if a, b := observed.Actual(first.QueryPlan.Root), observed.Actual(second.QueryPlan.Root); a.Loops != 2 || b.Loops != 2 || !execution.hash.Load() {
			t.Fatalf("NULL key and later error were not demanded in written order: first=%+v second=%+v hash=%t", a, b, execution.hash.Load())
		}
	})
}

func TestJoinLeftExpressionHashCasts(t *testing.T) {
	t.Run("xml_output_warning", func(t *testing.T) {
		_, _, boolean := plannerTypes(t)
		var xml, name *sqltype.Descriptor
		for _, d := range sqltype.Builtins() {
			switch d.ID() {
			case sqltype.XML:
				xml = d
			case sqltype.Name:
				name = d
			}
		}
		const adjacent = `<?xml version="1.0" encoding="UTF8"standalone="yes"?><a/>`
		ctx := context.Background()
		value, err := sqltype.XMLInput(ctx, xml, adjacent, sqltype.XMLDocument, sqltype.InputEnvironment{})
		if err != nil {
			t.Fatal(err)
		}
		xmlUsage, nameUsage := xml.Usage(), name.Usage()
		cast, err := sqltype.PlanCoercion(xmlUsage, nameUsage, sqltype.Explicit)
		if err != nil {
			t.Fatal(err)
		}
		provider, err := sqltype.BindComparisonPredicate(sqltype.CompareEqual, name, name, boolean, nameUsage.Collation, false)
		if err != nil {
			t.Fatal(err)
		}
		rowProps := expr.Properties{RowDependent: true}
		column := func(usage sqltype.Usage, slot int) plan.ColumnExpr {
			return plan.ColumnExpr{Info: expr.Info{Usage: usage, Property: rowProps}, Scope: 1, Frame: 1, Slot: slot}
		}
		left, right := plan.QuerySchema{{Usage: xmlUsage}}, plan.QuerySchema{{Usage: nameUsage}}
		rightLiteral := func(text string) plan.LiteralExpr {
			return plan.LiteralExpr{Info: expr.Info{Usage: nameUsage}, Value: sqltype.String(name, text)}
		}
		join := &plan.JoinNode{
			QuerySchema: plan.QuerySchema{left[0], right[0]}, Frame: 1, Kind: parser.JoinInner, LeftWidth: 1, RightWidth: 1,
			Left:  &plan.ValuesNode{QuerySchema: left, Rows: [][]expr.Expr{{plan.LiteralExpr{Info: expr.Info{Usage: xmlUsage}, Value: value}}}},
			Right: &plan.ValuesNode{QuerySchema: right, Rows: [][]expr.Expr{{rightLiteral(adjacent)}, {rightLiteral("different")}}},
			Predicate: plan.ComparisonExpr{
				Info:  expr.Info{Usage: boolean.Usage(), Property: rowProps},
				Left:  plan.CoercionExpr{Info: expr.Info{Usage: nameUsage, Property: rowProps}, Child: column(xmlUsage, 0), Plan: cast, Mode: sqltype.Explicit},
				Right: column(nameUsage, 1), Operator: "=", Predicate: provider,
			},
		}
		for _, disabled := range []bool{false, true} {
			var warnings []sqlstate.Error
			execution := &plannerExecutionContext{Context: ctx}
			state := &exec.State{Source: &exec.Source{Kind: exec.SourceSingleton}, Methods: settings.PlannerMethods{NoHashJoin: disabled},
				Output: sqltype.OutputEnvironment{XMLNotice: func(d sqlstate.Error) { warnings = append(warnings, d) }}}
			stage, err := exec.OpenNode(execution, state, join)
			if err != nil {
				t.Fatal(err)
			}
			defer stage.Close()
			if err := stage.Drain(execution); err != nil {
				t.Fatal(err)
			}
			if stage.Count() != 1 || execution.hash.Load() || len(warnings) != 2 {
				t.Fatalf("hash disabled=%t: rows=%d, hashed=%t, warnings=%v; want one row and two warnings", disabled, stage.Count(), execution.hash.Load(), warnings)
			}
			text, err := stage.Source.Row(stage.Index(0))[1].Text()
			if err != nil || text != adjacent {
				t.Fatal(text, err)
			}
			for _, warning := range warnings {
				if warning.Severity != "WARNING" || warning.Code != "XX001" || warning.Message != "could not parse XML declaration in stored value" || warning.Detail != "Space required." {
					t.Fatalf("unexpected output warning: %#v", warning)
				}
			}
		}
		if exec.HashJoinEligible(join, 1, catalog.Read{}) {
			t.Fatal("warning-producing conversion was admitted")
		}
	})

	verifyBoundCompound := func(t *testing.T, castSQL string, callable bool) {
		t.Helper()
		e := engine.New()
		for _, sql := range []string{
			"CREATE TABLE jl(id INT, k BIGINT)", "INSERT INTO jl VALUES (1,1),(1,1),(2,2)",
			"CREATE TABLE jm(id INT, k INT)", "INSERT INTO jm VALUES (1,1),(2,2)",
			"CREATE TABLE jr(id INT, k INT)", "INSERT INTO jr VALUES (1,1),(1,1),(2,2)",
		} {
			enginetest.Run(t, e, sql)
		}
		op, done, err := enginetest.Operation(e, context.Background())
		if err != nil {
			t.Fatal(err)
		}
		defer done()
		query, source, release := enginetest.HashCaptureQuery(t, e, op,
			"SELECT l.id AS lid,r.id AS rid FROM jl l LEFT JOIN jr r ON r.k="+castSQL+" AND r.k=(SELECT m.k FROM jm m WHERE m.id=l.id)")
		defer release()
		project := query.Root.(*plan.ProjectNode)
		join := project.Child.(*plan.JoinNode)
		conjunction := join.Predicate.(plan.LogicalExpr)
		operand := conjunction.Left.(plan.ComparisonExpr).Right
		// A selected cast can carry an outer Usage normalization. It is
		// not the narrowing operation; skip only inert same-type wrappers.
		for {
			wrapper, ok := operand.(plan.CoercionExpr)
			if !ok || wrapper.Child.ResultUsage().Type != wrapper.ResultUsage().Type || !wrapper.Plan.PairInvariant() {
				break
			}
			operand = wrapper.Child
		}
		switch cast := operand.(type) {
		case plan.CoercionExpr:
			if callable || cast.Child.ResultUsage().Type.ID() != sqltype.Int8 || cast.ResultUsage().Type.ID() != sqltype.Int4 || cast.Mode != sqltype.Explicit {
				t.Fatalf("wrong numeric coercion for %s: %+v", castSQL, cast)
			}
		case functions.CastRoutine:
			declaration, ok := cast.RoutineReference.(*catalog.Procedure)
			if !ok || declaration == nil || declaration.Address().ObjectID != 480 ||
				cast.Formals[0] != sqltype.Int8 || cast.Result != sqltype.Int4 {
				t.Fatalf("wrong builtin cast for %s: declaration=%v, formals=%v, result=%v", castSQL, declaration, cast.Formals, cast.Result)
			}
		default:
			t.Fatalf("unexpected bound cast type for %s: %T", castSQL, operand)
		}
		subplan := conjunction.Right.(plan.ComparisonExpr).Right.(plan.SubqueryExpr).QueryPlan.Root
		if !exec.HashJoinEligible(join, project.Frame, e.CatalogRead()) {
			t.Fatal("bound compound predicate declined hashing")
		}
		execution := &plannerExecutionContext{Context: op.Ctx}
		ctx, observed := exec.Observe(execution, false)
		observed.Register(project)
		exec.AdmitScan(project, source)
		state := &exec.State{Source: source, SourceMode: exec.SourceReusable}
		defer state.ReleaseMemberships()
		state.Input, state.Output = source.LiveHost().Environments()
		stage, err := exec.OpenNode(ctx, state, project)
		if err != nil {
			t.Fatal(err)
		}
		defer stage.Close()
		row := make([]sqltype.Value, 2)
		got := make(map[[2]int64]int)
		for {
			present, err := stage.Next(ctx, row)
			if err != nil {
				t.Fatal(err)
			}
			if !present {
				break
			}
			left, leftErr := row[0].Integer()
			right, rightErr := row[1].Integer()
			if leftErr != nil || rightErr != nil {
				t.Fatal(leftErr, rightErr)
			}
			got[[2]int64{left, right}]++
		}
		want := map[[2]int64]int{{1, 1}: 4, {2, 2}: 1}
		if actual := observed.Actual(subplan); !reflect.DeepEqual(got, want) || !execution.hash.Load() || actual.Loops != 3 {
			t.Fatalf("compound join rows=%v, hashed=%t, scalar loops=%d; want %v, true, 3", got, execution.hash.Load(), actual.Loops, want)
		}
	}
	t.Run("bound_compound_coercion", func(t *testing.T) {
		verifyBoundCompound(t, "l.k::int4", false)
	})
	t.Run("bound_compound_int84", func(t *testing.T) {
		// int84 is the internal entry point of pg_catalog.int4(bigint).
		verifyBoundCompound(t, "pg_catalog.int4(l.k)", true)
	})
}
