package exec

import (
	"context"
	"testing"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func TestJSONEachPredecessorFilterPlacement(t *testing.T) {
	types := jsonObjectUnitTypes()
	left := &plan.ValuesNode{QuerySchema: plan.QuerySchema{{Usage: types[sqltype.Bool].Usage()}}}
	right := &plan.FunctionFromNode{QuerySchema: plan.QuerySchema{{Usage: types[sqltype.Text].Usage()}, {Usage: types[sqltype.JSON].Usage()}}, Correlated: true, Frame: 7}
	join := &plan.JoinNode{QuerySchema: append(append(plan.QuerySchema(nil), left.Schema()...), right.Schema()...), Left: left, Right: right, LeftWidth: 1, RightWidth: 2, Kind: parser.JoinInner, CorrelatedRight: true, Frame: 7}
	predicate := plan.ColumnExpr{Info: expr.Info{Usage: types[sqltype.Bool].Usage(), Property: expr.Properties{RowDependent: true}}, Frame: 7, Scope: 1, Slot: 0}
	placed := func(label string, root *plan.JoinNode) {
		t.Helper()
		moved, ok := plan.JoinRestriction(root, predicate).(*plan.JoinNode)
		if !ok || moved == root || moved.Right != root.Right || moved.Frame != root.Frame || moved.LeftWidth != 1 || moved.RightWidth != 2 || moved.ScanOwner != root {
			t.Fatal("incorrect copied join", label, moved)
		}
		filter, ok := moved.Left.(*plan.FilterNode)
		if !ok || filter.Child != left || filter.Predicate != predicate || len(filter.Schema()) != 1 || root.Left != left || root.ScanOwner != nil {
			t.Fatal("predicate duplicated or retained tree mutated", label, moved)
		}
		// A copy of a copy keeps the canonical foreign-scan owner.
		if again, ok := plan.JoinRestriction(moved, predicate).(*plan.JoinNode); !ok || again.ScanOwner != root {
			t.Fatal("scan owner not retained", label, again)
		}
	}
	placed("correlated function", join)
	copy := *join
	copy.CorrelatedRight = false
	placed("uncorrelated", &copy)
	copy = *join
	copy.Right = &plan.DerivedNode{}
	placed("subquery right input", &copy)
	copy = *join
	copy.Kind = parser.JoinLeft
	placed("left outer", &copy)
	unchanged := func(label string, root plan.Node, predicate expr.Expr) {
		t.Helper()
		if plan.JoinRestriction(root, predicate) != nil {
			t.Fatal("unsafe predicate moved", label)
		}
	}
	for _, kind := range []parser.JoinKind{parser.JoinRight, parser.JoinFull} {
		copy := *join
		copy.Kind = kind
		unchanged("nullable left input", &copy, predicate)
	}
	copy = *join
	copy.Merges = []expr.Expr{predicate}
	unchanged("merged", &copy, predicate)
	for _, property := range []expr.Properties{{RowDependent: true, Volatility: expr.Volatile}, {RowDependent: true, StageDependent: true}, {RowDependent: true, RuntimeDomainConversion: true}, {RowDependent: true, DomainDependent: true}} {
		unsafe := predicate
		unsafe.Info.Property = property
		unchanged("expression barrier", join, unsafe)
	}
	foreign := predicate
	foreign.Frame = 9
	unchanged("outer frame", join, foreign)
	rhs := predicate
	rhs.Slot = 1
	unchanged("right reference", join, rhs)
	unsupported := &queryProbeExpression{Info: expr.Info{Usage: types[sqltype.Bool].Usage()}, eval: func(*Context) (sqltype.Value, error) {
		t.Fatal("placement evaluated predicate")
		return sqltype.Value{}, nil
	}}
	unchanged("unsupported dependency", join, unsupported)
	unchanged("nonjoin", left, predicate)
}

func TestJSONElementsPredecessorConjunctDemand(t *testing.T) {
	types := jsonObjectUnitTypes()
	usage := types[sqltype.Bool].Usage()
	left := &plan.ValuesNode{QuerySchema: plan.QuerySchema{{Usage: usage}}}
	right := &plan.FunctionFromNode{QuerySchema: plan.QuerySchema{{Usage: usage}}, Frame: 7}
	join := &plan.JoinNode{QuerySchema: plan.QuerySchema{{Usage: usage}, {Usage: usage}}, Left: left, Right: right, LeftWidth: 1, RightWidth: 1, Kind: parser.JoinInner, Frame: 7}
	column := plan.ColumnExpr{Info: expr.Info{Usage: usage, Property: expr.Properties{RowDependent: true}}, Frame: 7, Scope: 1, Slot: 0}
	calls := 0
	volatile := &queryProbeExpression{Info: expr.Info{Usage: usage, Property: expr.Properties{Volatility: expr.Volatile}}, eval: func(*Context) (sqltype.Value, error) {
		calls++
		return sqltype.Boolean(usage.Type, true), nil
	}}
	predicate := plan.LogicalExpr{Info: expr.Info{Usage: usage, Property: expr.MergeProperties(column.Properties(), volatile.Properties())}, Op: parser.LogicalAnd, Left: column, Right: volatile}
	root, ok := plan.JoinRestriction(join, predicate).(*plan.FilterNode)
	if !ok || root.Predicate != volatile {
		t.Fatal("volatile residual lost", root)
	}
	moved, ok := root.Child.(*plan.JoinNode)
	if !ok || moved == join || moved.Right != right || moved.CorrelatedRight || moved.Frame != join.Frame || moved.ScanOwner != join {
		t.Fatal("uncorrelated function join not copied", root.Child)
	}
	predecessor, ok := moved.Left.(*plan.FilterNode)
	if !ok || predecessor.Child != left || predecessor.Predicate != column || join.Left != left || predicate.Left != column || predicate.Right != volatile {
		t.Fatal("predicate duplicated or canonical tree mutated", moved)
	}
	// FALSE and UNKNOWN predecessor rows both reject before expansion. Only
	// the TRUE row reaches three members, evaluating the volatile residual
	// three times rather than once per source or once per unfiltered member.
	for _, value := range []sqltype.Value{sqltype.Boolean(usage.Type, true), sqltype.Boolean(usage.Type, false), sqltype.Null(usage.Type)} {
		evaluation := &Context{EvalStatement: EvalStatement{Context: context.Background()}, EvalFrame: EvalFrame{Scope: 1, Frame: 7, Row: []sqltype.Value{value}}}
		selected, err := predecessor.Predicate.Eval(evaluation)
		if err != nil {
			t.Fatal(err)
		}
		truth, err := plan.TruthOf(selected)
		if err != nil {
			t.Fatal(err)
		}
		if truth != plan.True {
			continue
		}
		for range 3 {
			if _, err := root.Predicate.Eval(evaluation); err != nil {
				t.Fatal(err)
			}
		}
	}
	if calls != 3 {
		t.Fatal("wrong residual demand", calls)
	}
}

func TestJSONElementsPredecessorConjunctBarriers(t *testing.T) {
	types := jsonObjectUnitTypes()
	usage := types[sqltype.Bool].Usage()
	left := &plan.ValuesNode{QuerySchema: plan.QuerySchema{{Usage: usage}}}
	right := &plan.FunctionFromNode{QuerySchema: plan.QuerySchema{{Usage: usage}}, Frame: 7}
	join := &plan.JoinNode{QuerySchema: plan.QuerySchema{{Usage: usage}, {Usage: usage}}, Left: left, Right: right, LeftWidth: 1, RightWidth: 1, Kind: parser.JoinInner, Frame: 7}
	column := plan.ColumnExpr{Info: expr.Info{Usage: usage, Property: expr.Properties{RowDependent: true}}, Frame: 7, Scope: 1, Slot: 0}
	and := func(a, b expr.Expr) plan.LogicalExpr {
		return plan.LogicalExpr{Info: expr.Info{Usage: usage, Property: expr.MergeProperties(a.Properties(), b.Properties())}, Op: parser.LogicalAnd, Left: a, Right: b}
	}
	var unsafe []expr.Expr
	for _, properties := range []expr.Properties{{RowDependent: true, Volatility: expr.Volatile}, {RowDependent: true, StageDependent: true}, {RowDependent: true, DomainDependent: true}, {RowDependent: true, RuntimeDomainConversion: true}} {
		copy := column
		copy.Property = properties
		unsafe = append(unsafe, copy)
	}
	foreign := column
	foreign.Frame = 9
	rhs := column
	rhs.Slot = 1
	virtual := column
	virtual.Virtual = plan.LiteralExpr{Info: expr.Info{Usage: usage}, Value: sqltype.Boolean(usage.Type, true)}
	or := plan.LogicalExpr{Info: column.Info, Op: parser.LogicalOr, Left: column, Right: column}
	not := plan.LogicalExpr{Info: column.Info, Op: parser.LogicalNot, Left: column}
	mixed := or
	mixed.Right = rhs
	query := and(column, column)
	query.QueryRight = true
	queryOr := or
	queryOr.QueryRight = true
	unsupported := &queryProbeExpression{Info: expr.Info{Usage: usage}, eval: func(*Context) (sqltype.Value, error) {
		t.Fatal("partition evaluated expression")
		return sqltype.Value{}, nil
	}}
	unsafe = append(unsafe, foreign, rhs, virtual, mixed, query, queryOr, unsupported)
	for _, barrier := range unsafe {
		before, after := plan.PartitionJoinConjuncts(join, and(column, barrier))
		if before != column || after != barrier {
			t.Fatalf("unsafe conjunct moved: %T", barrier)
		}
		if plan.JoinRestriction(join, and(barrier, barrier)) != nil {
			t.Fatalf("no-safe-conjunct expression moved: %T", barrier)
		}
	}
	for _, kind := range []parser.JoinKind{parser.JoinRight, parser.JoinFull} {
		copy := *join
		copy.Kind = kind
		if plan.JoinRestriction(&copy, and(column, column)) != nil {
			t.Fatal("nullable left input restricted")
		}
	}
	leftOuter := *join
	leftOuter.Kind = parser.JoinLeft
	if root, ok := plan.JoinRestriction(&leftOuter, and(column, rhs)).(*plan.FilterNode); !ok || root.Predicate != rhs || root.Child.(*plan.JoinNode).Left.(*plan.FilterNode).Predicate != column {
		t.Fatal("left outer conjuncts not partitioned")
	}
	copy := *join
	copy.Merges = []expr.Expr{column}
	if plan.JoinRestriction(&copy, and(column, column)) != nil {
		t.Fatal("merged join boundary crossed")
	}
	if plan.JoinRestriction(left, and(column, column)) != nil {
		t.Fatal("nonjoin restricted")
	}
	// Left-only OR and NOT move whole, beside an ordinary conjunct, for any
	// right input; the conjunction is rebuilt, never mutated.
	copy = *join
	copy.Right = &plan.DerivedNode{}
	for _, whole := range []expr.Expr{or, not} {
		conjunction := and(column, whole)
		before, after := plan.PartitionJoinConjuncts(&copy, conjunction)
		moved, ok := before.(plan.LogicalExpr)
		if !ok || moved.Op != parser.LogicalAnd || moved.Left != column || moved.Right != whole || after != nil || conjunction.Right != whole {
			t.Fatalf("left-only %T not moved", whole)
		}
		if placed, ok := plan.JoinRestriction(&copy, whole).(*plan.JoinNode); !ok || placed.Left.(*plan.FilterNode).Predicate != whole || placed.ScanOwner != &copy {
			t.Fatalf("whole left-only %T not placed", whole)
		}
	}
	// A fully eligible conjunction moves as a whole, without a residual or
	// mutation of the original expression and join.
	if moved, ok := plan.JoinRestriction(join, and(column, column)).(*plan.JoinNode); !ok || moved == join || moved.Right != right || join.Left != left {
		t.Fatal("safe conjunction not moved immutably")
	}
}

// These units use only unwrapped scalar kernels; real admission is observed
// separately at the actual normal portal boundary, never manufactured here.
func restrictionUnwrapped(root plan.Node, predicate expr.Expr) plan.Node {
	proof := plan.JoinAssociationProof{AdmittedCall: func(e expr.Expr) bool {
		info := expr.InfoOf(e)
		return info.RoutineReference == nil && info.RoutineRecipeReference == nil
	}}
	return proof.Restrict(root, predicate)
}

func TestJoinRestrictionRightCoordinates(t *testing.T) {
	types := jsonObjectUnitTypes()
	integer, boolean := types[sqltype.Int4], types[sqltype.Bool]
	array := types[integer.AssociatedArray()]
	value := func(n int64) sqltype.Value {
		v, err := sqltype.Integer(integer, n)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	column := func(slot int, typ *sqltype.Descriptor) plan.ColumnExpr {
		return plan.ColumnExpr{Info: expr.Info{Usage: typ.Usage(), Occurrence: 17, Property: expr.Properties{RowDependent: true}}, Scope: 1, Frame: 7, Slot: slot}
	}
	compare := func(operator sqltype.ComparisonOperator, a, b expr.Expr) plan.ComparisonExpr {
		provider, err := sqltype.BindComparisonPredicate(operator, a.ResultUsage().Type, b.ResultUsage().Type, boolean, sqltype.CollationRef{}, false)
		if err != nil {
			t.Fatal(err)
		}
		symbol := map[sqltype.ComparisonOperator]string{sqltype.CompareEqual: "=", sqltype.CompareLess: "<"}[operator]
		return plan.ComparisonExpr{Info: expr.Info{Usage: boolean.Usage(), Property: expr.Properties{RowDependent: true}}, Left: a, Right: b, Operator: symbol, Predicate: provider}
	}
	equal := func(a, b expr.Expr) plan.ComparisonExpr { return compare(sqltype.CompareEqual, a, b) }
	left := &plan.ValuesNode{QuerySchema: plan.QuerySchema{{Usage: integer.Usage()}, {Usage: integer.Usage()}, {Usage: integer.Usage()}}}
	right := &plan.ValuesNode{QuerySchema: plan.QuerySchema{{Usage: array.Usage()}, {Usage: integer.Usage()}}}
	join := &plan.JoinNode{Left: left, Right: right, LeftWidth: 3, RightWidth: 2, Frame: 7, Kind: parser.JoinInner}
	join.QuerySchema = append(append(plan.QuerySchema(nil), left.Schema()...), right.Schema()...)
	base, bound := column(3, array), column(4, integer)
	base.Origin.Address.SubID = 1
	sub := plan.SubscriptExpr{Info: expr.Info{Usage: integer.Usage()}, Base: base, Subscripts: []plan.BoundArraySubscript{{Upper: bound}}}
	parameter := plan.ParameterExpr{Info: expr.Info{Usage: integer.Usage()}, Number: 1}
	predicate := equal(sub, parameter)
	local := plan.LogicalExpr{Info: predicate.Info, Op: parser.LogicalOr, Left: predicate, Right: equal(bound, parameter)}
	key := equal(column(0, integer), bound)
	where := plan.LogicalExpr{Info: predicate.Info, Op: parser.LogicalAnd, Left: key, Right: local}
	if plan.JoinRestriction(join, predicate) != nil {
		t.Fatal("legacy entry minted a right-input proof")
	}
	denied := plan.JoinAssociationProof{AdmittedCall: func(e expr.Expr) bool {
		if expr.InfoOf(e) != predicate.Info {
			t.Fatal("call proof did not receive original metadata")
		}
		return false
	}}
	if denied.Restrict(join, predicate) != nil {
		t.Fatal("refused current call moved")
	}
	moved := restrictionUnwrapped(join, where).(*plan.JoinNode)
	filter := moved.Right.(*plan.FilterNode)
	mapped := filter.Predicate.(plan.LogicalExpr).Left.(plan.ComparisonExpr)
	mappedSub := mapped.Left.(plan.SubscriptExpr)
	wantBase, wantBound := base, bound
	wantBase.Slot, wantBound.Slot = 0, 1
	if mappedSub.Base != wantBase || mappedSub.Subscripts[0].Upper != wantBound || mapped.Info != predicate.Info || !mapped.Predicate.Equal(predicate.Predicate) ||
		&mappedSub.Subscripts[0] == &sub.Subscripts[0] || join.Right != right || join.Predicate != nil || join.ScanOwner != nil ||
		moved.ScanOwner != join || !HashJoinEligible(moved, 7, catalog.Read{}) {
		t.Fatal("mapping, immutable backing, canonical owner or complete hash predicate lost")
	}
	a, err := sqltype.ArrayValue(array, []sqltype.ArrayDimension{{Lower: 1, Length: 2}}, []sqltype.Value{value(7), sqltype.Null(integer)})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		index, parameter sqltype.Value
		want             plan.Truth
	}{
		{value(1), value(7), plan.True}, {value(1), value(9), plan.False},
		{value(2), value(7), plan.Unknown}, {value(3), value(3), plan.True},
		{sqltype.Null(integer), value(7), plan.Unknown}, {value(1), sqltype.Null(integer), plan.Unknown},
	} {
		for _, original := range []bool{true, false} {
			row, p := []sqltype.Value{a, tc.index}, filter.Predicate
			if original {
				row, p = append([]sqltype.Value{value(0), value(0), value(0)}, row...), local
			}
			ctx := &Context{EvalStatement: EvalStatement{Context: context.Background(), Parameters: []sqltype.Value{tc.parameter}}, EvalFrame: EvalFrame{Scope: 1, Frame: 7, Row: row}}
			v, err := p.Eval(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if truth, err := plan.TruthOf(v); err != nil || truth != tc.want {
				t.Fatalf("original=%v truth=%v error=%v want=%v", original, truth, err, tc.want)
			}
		}
	}
	// A non-key connecting conjunct stays directly above a hashable ON, moved or
	// existing; a residual right-only conjunct keeps every connecting one there.
	less := compare(sqltype.CompareLess, column(1, integer), bound)
	keyed := *join
	keyed.Predicate = key
	above := restrictionUnwrapped(join, plan.LogicalExpr{Info: predicate.Info, Op: parser.LogicalAnd, Left: less, Right: where}).(*plan.FilterNode)
	if above.Predicate.(plan.ComparisonExpr).Operator != "<" || !HashJoinEligible(above.Child.(*plan.JoinNode), 7, catalog.Read{}) ||
		restrictionUnwrapped(&keyed, less) != nil || restrictionUnwrapped(join, less) == nil {
		t.Fatal("non-key connecting conjunct entered a hashable ON")
	}
	volatile := equal(bound, parameter)
	volatile.Property.Volatility = expr.Volatile
	above = restrictionUnwrapped(join, plan.LogicalExpr{Info: predicate.Info, Op: parser.LogicalAnd, Left: where, Right: volatile}).(*plan.FilterNode)
	if below := above.Child.(*plan.JoinNode); below.Predicate != nil || below.Right == right {
		t.Fatal("connecting conjunct filtered a residual right-only conjunct")
	}
	mappedSub.Subscripts[0].Upper = parameter
	if sub.Subscripts[0].Upper != bound || restrictionUnwrapped(moved, where).(*plan.JoinNode).ScanOwner != join {
		t.Fatal("repeat restriction mutated accepted backing or canonical owner")
	}
	// A folded NULL literal residual cannot raise, so it does not block the key.
	null := plan.LiteralExpr{Info: expr.Info{Usage: boolean.Usage()}, Value: sqltype.Null(boolean)}
	if above, ok := restrictionUnwrapped(join, plan.LogicalExpr{Info: predicate.Info, Op: parser.LogicalAnd, Left: key, Right: null}).(*plan.FilterNode); !ok || !HashJoinEligible(above.Child.(*plan.JoinNode), 7, catalog.Read{}) {
		t.Fatal("literal residual blocked the hash key")
	} else if _, literal := above.Predicate.(plan.LiteralExpr); !literal {
		t.Fatal("literal residual moved")
	}
	// An OID-alias key relabelled to oid is a hash key too (exec's joinKey).
	regproc, oid := types[sqltype.Regproc], types[sqltype.Oid]
	relabel, err := sqltype.PlanCoercion(regproc.Usage(), oid.Usage(), sqltype.Implicit)
	if err != nil {
		t.Fatal(err)
	}
	aliasLeft, aliasRight := &plan.ValuesNode{QuerySchema: plan.QuerySchema{{Usage: regproc.Usage()}, {Usage: oid.Usage()}}}, &plan.ValuesNode{QuerySchema: plan.QuerySchema{{Usage: oid.Usage()}}}
	alias := &plan.JoinNode{Left: aliasLeft, Right: aliasRight, LeftWidth: 2, RightWidth: 1, Frame: 7, Kind: parser.JoinInner}
	alias.QuerySchema = append(append(plan.QuerySchema(nil), aliasLeft.Schema()...), aliasRight.Schema()...)
	cast := plan.CoercionExpr{Info: expr.Info{Usage: oid.Usage(), Property: expr.Properties{RowDependent: true}}, Child: column(0, regproc), Plan: relabel, Mode: sqltype.Implicit}
	aliasKey, aliasLess := equal(cast, column(2, oid)), compare(sqltype.CompareLess, column(1, oid), column(2, oid))
	aliasON := *alias
	aliasON.Predicate = aliasKey
	above, ok := restrictionUnwrapped(alias, plan.LogicalExpr{Info: predicate.Info, Op: parser.LogicalAnd, Left: aliasKey, Right: aliasLess}).(*plan.FilterNode)
	if !HashJoinEligible(&aliasON, 7, catalog.Read{}) || restrictionUnwrapped(&aliasON, aliasLess) != nil || !ok ||
		above.Predicate.(plan.ComparisonExpr).Operator != "<" || !HashJoinEligible(above.Child.(*plan.JoinNode), 7, catalog.Read{}) {
		t.Fatal("non-key connecting conjunct entered an OID-alias hash ON")
	}
}

func TestJoinRestrictionNewMovementAuthority(t *testing.T) {
	usage := jsonObjectUnitTypes()[sqltype.Bool].Usage()
	left := &plan.ValuesNode{QuerySchema: plan.QuerySchema{{Usage: usage}}}
	right := &plan.ValuesNode{QuerySchema: plan.QuerySchema{{Usage: usage}}}
	join := &plan.JoinNode{Left: left, Right: right, LeftWidth: 1, RightWidth: 1, Frame: 7, Kind: parser.JoinInner}
	rhs := plan.ColumnExpr{Info: expr.Info{Usage: usage, Property: expr.Properties{RowDependent: true}}, Scope: 1, Frame: 7, Slot: 1}
	var barriers []expr.Expr
	for _, property := range []expr.Properties{{Volatility: expr.Volatile}, {StageDependent: true}, {DomainDependent: true}, {RuntimeDomainConversion: true}} {
		copy := rhs
		copy.Property = property
		barriers = append(barriers, copy)
	}
	for _, change := range []func(*plan.ColumnExpr){
		func(c *plan.ColumnExpr) { c.Scope = 2 },
		func(c *plan.ColumnExpr) { c.Frame = 8 },
		func(c *plan.ColumnExpr) { c.MergeSource = true },
		func(c *plan.ColumnExpr) { c.RowWidth = 1 },
		func(c *plan.ColumnExpr) { c.Slot = -1 },
		func(c *plan.ColumnExpr) { c.Origin.Address.SubID = -1 },
		func(c *plan.ColumnExpr) { c.Virtual = rhs },
	} {
		copy := rhs
		change(&copy)
		barriers = append(barriers, copy)
	}
	probe := &queryProbeExpression{Info: rhs.Info, eval: func(*Context) (sqltype.Value, error) {
		t.Fatal("placement executed provider authority")
		return sqltype.Value{}, nil
	}}
	barriers = append(barriers, probe, plan.LogicalExpr{Info: rhs.Info, Op: parser.LogicalOr, Left: rhs, Right: rhs, QueryRight: true})
	for _, barrier := range barriers {
		// Deliberately omit descendant properties from the wrapper's metadata.
		wrapped := plan.LogicalExpr{Info: rhs.Info, Op: parser.LogicalOr, Left: rhs, Right: barrier}
		if restrictionUnwrapped(join, wrapped) != nil {
			t.Fatalf("descendant barrier moved: %T", barrier)
		}
	}
	lhs := rhs
	lhs.Slot = 0
	connecting := plan.LogicalExpr{Info: rhs.Info, Op: parser.LogicalOr, Left: lhs, Right: rhs}
	for _, guarded := range []plan.JoinNode{
		{}, {CorrelatedRight: true}, {CorrelationPrefix: 1}, {CorrelationIdentityPrefix: true}, {Correlations: []plan.FunctionCorrelation{{Frame: 8}}},
	} {
		guarded.Left, guarded.Right, guarded.LeftWidth, guarded.RightWidth, guarded.Frame, guarded.Kind = left, right, 1, 1, 7, parser.JoinInner
		ordinary := guarded.CorrelationPrefix == 0 && !guarded.CorrelatedRight && !guarded.CorrelationIdentityPrefix && guarded.Correlations == nil
		for _, movable := range []expr.Expr{rhs, connecting} {
			if moved := restrictionUnwrapped(&guarded, movable) != nil; moved != ordinary {
				t.Fatalf("correlation authority: moved=%v ordinary=%v", moved, ordinary)
			}
		}
	}
	unsafeON := *join
	unsafeON.Predicate = probe
	if restrictionUnwrapped(&unsafeON, rhs) != nil || restrictionUnwrapped(&unsafeON, lhs) == nil || unsafeON.Predicate != probe {
		t.Fatal("unsafe ON demand or legacy left authority changed")
	}
}

func jsonObjectUnitTypes() map[sqltype.ID]*sqltype.Descriptor {
	types := make(map[sqltype.ID]*sqltype.Descriptor)
	for _, d := range sqltype.Builtins() {
		types[d.ID()] = d
	}
	return types
}

type queryProbeExpression struct {
	expr.Info
	eval func(*Context) (sqltype.Value, error)
}

func (e queryProbeExpression) Eval(ctx expr.Context) (sqltype.Value, error) {
	return e.eval(evalContext(ctx))
}

// evalContext recovers the engine evaluation context in test probes. A nil or
// foreign context yields nil.
func evalContext(ctx expr.Context) *Context {
	c, _ := ctx.(*Context)
	return c
}
