package enginetests_test

import (
	"reflect"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// These opaque stamps test metadata preservation, not execution authority.
type associationStamp struct{}

func (*associationStamp) RoutineOID() uint32       { return 84 }
func (*associationStamp) RoutineRecipeOID() uint32 { return 85 }

type associationUnknown struct{ expr.Info }

func (associationUnknown) Eval(expr.Context) (sqltype.Value, error) {
	panic("association evaluated an unknown provider")
}
func (associationUnknown) Children() []expr.Expr                               { return nil }
func (n associationUnknown) Rebuild(expr.Info, []expr.Expr) (expr.Expr, error) { return n, nil }

type associationDemand struct{ associationUnknown }

func (associationDemand) ExecutionDemand() {}

type associationFixture struct {
	t                                  *testing.T
	root                               *plan.JoinNode
	leaves                             []*plan.SourceNode
	starts                             []int
	integer, boolean, array, oid, text *sqltype.Descriptor
	next                               uint32
	stamp                              associationStamp
}

func associationConcat(left, right plan.Node) *plan.JoinNode {
	schema := make(plan.QuerySchema, 0, len(left.Schema())+len(right.Schema()))
	schema = append(schema, left.Schema()...)
	schema = append(schema, right.Schema()...)
	return &plan.JoinNode{QuerySchema: schema, Left: left, Right: right, LeftWidth: len(left.Schema()), RightWidth: len(right.Schema()), Kind: parser.JoinInner, Comma: true, Frame: 3}
}

func newAssociationFixture(t *testing.T, widths ...int) *associationFixture {
	view := engine.New().CatalogRead()
	f := &associationFixture{t: t, next: 1000}
	f.integer, _ = view.LookupType(sqltype.Int4)
	f.boolean, _ = view.LookupType(sqltype.Bool)
	f.array, _ = view.LookupType(1007)
	f.oid, _ = view.LookupType(sqltype.Oid)
	f.text, _ = view.LookupType(sqltype.Text)
	if f.integer == nil || f.boolean == nil || f.array == nil || f.oid == nil || f.text == nil || f.array.Element() != f.integer {
		t.Fatal("missing or foreign fixture descriptors")
	}
	var root plan.Node
	width := 0
	for i, count := range widths {
		source := &plan.SourceNode{QuerySchema: make(plan.QuerySchema, count), Occurrence: i, Ref: ids.ObjectRef{Epoch: 7, Address: ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: ids.OID(100 + i)}}}
		for j := range source.QuerySchema {
			source.QuerySchema[j] = catalog.Column{Name: "ordinary", Usage: f.integer.Usage()}
		}
		f.leaves, f.starts = append(f.leaves, source), append(f.starts, width)
		width += count
		if root == nil {
			root = source
		} else {
			root = associationConcat(root, source)
		}
	}
	f.root = root.(*plan.JoinNode)
	return f
}

func (f *associationFixture) column(slot int) plan.ColumnExpr {
	column := plan.ColumnExpr{Info: expr.Info{Usage: f.integer.Usage(), Occurrence: uint32(100 + slot), Pos: parser.Position{Character: 17}, Property: expr.Properties{RowDependent: true}}, Scope: 1, Frame: 3, Slot: slot}
	for i, source := range f.leaves {
		if slot >= f.starts[i] && slot < f.starts[i]+len(source.Schema()) {
			column.QueryOccurrence, column.Origin = i+1, source.Ref
			column.Origin.Address.SubID = int32(slot - f.starts[i] + 1)
		}
	}
	return column
}

func (f *associationFixture) equal(left, right expr.Expr) plan.ComparisonExpr {
	predicate, err := sqltype.BindComparisonPredicate(sqltype.CompareEqual, left.ResultUsage().Type, right.ResultUsage().Type, f.boolean, left.ResultUsage().Collation, false)
	if err != nil {
		f.t.Fatal(err)
	}
	f.next++
	return plan.ComparisonExpr{Info: expr.Info{Usage: f.boolean.Usage(), Occurrence: f.next, Pos: parser.Position{Character: 43}, Source: expr.FoldSourceOccurrence{Frame: 9}, RoutineReference: &f.stamp, RoutineRecipeReference: &f.stamp}, Namespace: "pg_catalog", Operator: "=", Predicate: predicate, Left: left, Right: right}
}

func (f *associationFixture) and(left, right expr.Expr) plan.LogicalExpr {
	f.next++
	return plan.LogicalExpr{Info: expr.Info{Usage: f.boolean.Usage(), Occurrence: f.next}, Op: parser.LogicalAnd, Left: left, Right: right}
}

func associationProof() plan.JoinAssociationProof {
	return plan.JoinAssociationProof{Plain: func(*plan.SourceNode) bool { return true }, AdmittedCall: func(expr.Expr) bool { return true }}
}

func associationTestConjuncts(e expr.Expr) []expr.Expr {
	if e == nil {
		return nil
	}
	if n, ok := e.(plan.LogicalExpr); ok && n.Op == parser.LogicalAnd && !n.QueryRight {
		return append(associationTestConjuncts(n.Left), associationTestConjuncts(n.Right)...)
	}
	return []expr.Expr{e}
}

func TestJoinAssociationPlan(t *testing.T) {
	f := newAssociationFixture(t, 2, 2, 3, 2, 2)
	literal := plan.LiteralExpr{Info: expr.Info{Usage: f.integer.Usage()}, Value: sqltype.Null(f.integer)}
	local := f.equal(f.column(5), plan.ParameterExpr{Info: expr.Info{Usage: f.integer.Usage(), Property: expr.Properties{ParameterDependent: true}}, Number: 1})
	predicate := expr.Expr(local)
	for _, pair := range [][2]int{{0, 2}, {10, 8}, {7, 4}, {1, 3}, {10, 2}} {
		predicate = f.and(predicate, f.equal(f.column(pair[0]), f.column(pair[1])))
	}
	or := plan.LogicalExpr{Info: expr.Info{Usage: f.boolean.Usage(), Occurrence: 7000}, Op: parser.LogicalOr, Left: local, Right: local}
	not := plan.LogicalExpr{Info: expr.Info{Usage: f.boolean.Usage(), Occurrence: 7001}, Op: parser.LogicalNot, Left: or}
	fetch := plan.SubscriptExpr{Info: expr.Info{Usage: f.integer.Usage(), Occurrence: 7002}, Base: plan.LiteralExpr{Info: expr.Info{Usage: f.array.Usage()}, Value: sqltype.Null(f.array)}, Subscripts: []plan.BoundArraySubscript{{Upper: f.column(5)}}}
	arrayComparison := f.equal(fetch, literal)
	localTail := f.and(or, f.and(not, arrayComparison))
	withTail := f.and(predicate, localTail)
	expectedLocal := withTail
	expectedLocal.Left = local
	predicate = withTail
	oidColumn := func(slot int) expr.Expr {
		conversion, err := sqltype.PlanCoercion(f.integer.Usage(), f.oid.Usage(), sqltype.Implicit)
		if err != nil {
			t.Fatal(err)
		}
		return plan.CoercionExpr{Info: expr.Info{Usage: f.oid.Usage(), Occurrence: uint32(8000 + slot)}, Child: f.column(slot), Mode: sqltype.Implicit, Plan: conversion}
	}
	bridge := f.equal(oidColumn(9), oidColumn(0))
	predicate = f.and(predicate, f.and(bridge, bridge))
	predicate = f.and(f.equal(f.column(8), literal), predicate)
	zero := plan.LiteralExpr{Info: expr.Info{Usage: f.boolean.Usage()}, Value: sqltype.Null(f.boolean)}
	suffix := &plan.FunctionFromNode{QuerySchema: plan.QuerySchema{{Usage: f.integer.Usage()}}, Frame: 3}
	root := associationConcat(f.root, suffix)
	root.ScanOwner = f.root
	residual := f.and(zero, f.equal(f.column(11), literal))
	predicate = f.and(predicate, residual)
	original, expected := map[uint32]plan.ComparisonExpr{}, map[uint32]int{}
	coercions, infos := map[uint32]plan.CoercionExpr{}, map[reflect.Type][]expr.Info{}
	originalSlots := map[int]bool{}
	plan.WalkExpression(predicate, func(e expr.Expr) {
		info := reflect.ValueOf(e).FieldByName("Info").Interface().(expr.Info)
		infos[reflect.TypeOf(e)] = append(infos[reflect.TypeOf(e)], info)
		switch n := e.(type) {
		case plan.ComparisonExpr:
			original[n.Occurrence], expected[n.Occurrence] = n, expected[n.Occurrence]+1
		case plan.CoercionExpr:
			coercions[n.Occurrence] = n
		case plan.ColumnExpr:
			originalSlots[n.Slot] = true
		}
	})
	if originalSlots[6] {
		t.Fatal("fixture lost its unused outward slot")
	}
	savedJoins, joinBacking := map[*plan.JoinNode]plan.JoinNode{}, map[*plan.JoinNode]*catalog.Column{}
	for node := root; node != nil; {
		copy := *node
		copy.QuerySchema = append(plan.QuerySchema(nil), node.Schema()...)
		savedJoins[node], joinBacking[node] = copy, &node.Schema()[0]
		node, _ = node.Left.(*plan.JoinNode)
	}
	savedSources := make([]plan.SourceNode, len(f.leaves))
	sourceBacking := make([]*catalog.Column, len(f.leaves))
	for i, source := range f.leaves {
		savedSources[i] = *source
		savedSources[i].QuerySchema = append(plan.QuerySchema(nil), source.Schema()...)
		sourceBacking[i] = &source.Schema()[0]
	}
	oldBound, oldSuffix := fetch.Subscripts[0], *suffix
	oldSuffix.QuerySchema = append(plan.QuerySchema(nil), suffix.Schema()...)
	suffixBacking := &suffix.Schema()[0]
	var previous *plan.JoinNode
	for range 2 {
		proof := associationProof()
		proof.AdmittedCall = func(e expr.Expr) bool { return reflect.DeepEqual(e, original[e.(plan.ComparisonExpr).Occurrence]) }
		result, ok := plan.AssociateJoinPrefix(root, predicate, proof).(*plan.FilterNode)
		if !ok || !result.NoJoinAssociation || !reflect.DeepEqual(result.Predicate, residual) {
			t.Fatal("lost original residual", result)
		}
		enclosing := result.Child.(*plan.JoinNode)
		boundary := enclosing.Left.(*plan.JoinNode)
		if enclosing.Right != suffix || enclosing.ScanOwner != f.root || !slices.Equal(boundary.OutputSlots, []int{7, 8, 9, 10, 0, 1, 2, 3, 4, 5, 6}) || &boundary.Schema()[0] != &f.root.Schema()[0] {
			t.Fatal("outward permutation, unused slots or canonical suffix changed")
		}
		if previous != nil && (previous == boundary || &previous.OutputSlots[0] == &boundary.OutputSlots[0]) {
			t.Fatal("separate attempts shared mutable private topology")
		}
		previous = boundary
		actual, order := map[uint32]int{}, []int{}
		var visit func(plan.Node)
		visit = func(node plan.Node) {
			if source, ok := node.(*plan.SourceNode); ok {
				if source != f.leaves[source.Occurrence] {
					t.Fatal("associated input replaced its original occurrence")
				}
				order = append(order, source.Occurrence)
			}
			if filter, ok := node.(*plan.FilterNode); ok {
				if !filter.NoJoinAssociation {
					t.Fatal("synthetic provenance lost")
				}
				if leaf, local := filter.Child.(*plan.SourceNode); local && leaf.Occurrence == 2 {
					got, want := []expr.Expr{}, []expr.Expr{}
					plan.WalkExpression(filter.Predicate, func(e expr.Expr) { got = append(got, e) })
					plan.WalkExpression(expectedLocal, func(e expr.Expr) { want = append(want, e) })
					if len(got) != len(want) {
						t.Fatal("local AND subgroup lost a clause")
					}
					for i, e := range got {
						if reflect.TypeOf(e) != reflect.TypeOf(want[i]) || expr.InfoOf(e) != expr.InfoOf(want[i]) {
							t.Fatal("lexical order or original AND/OR/NOT template changed")
						}
						if logical, ok := e.(plan.LogicalExpr); ok && logical.Op != want[i].(plan.LogicalExpr).Op {
							t.Fatal("whole OR/NOT was flattened")
						}
					}
				}
			}
			if join, ok := node.(*plan.JoinNode); ok {
				if join != enclosing && (join.ScanOwner != nil || join != boundary && join.OutputSlots != nil) {
					t.Fatal("donor identity or interior output map")
				}
				for _, clause := range associationTestConjuncts(join.Predicate) {
					sides, err := plan.JoinExpressionSides(clause, join.LeftWidth, join.RightWidth)
					if err != nil || sides != 3 {
						t.Fatal("local/delayed clause leaked into complete ON")
					}
				}
			}
			plan.QueryExpressions(node, func(e expr.Expr) {
				plan.WalkExpression(e, func(e expr.Expr) {
					info := reflect.ValueOf(e).FieldByName("Info").Interface().(expr.Info)
					if !slices.Contains(infos[reflect.TypeOf(e)], info) {
						t.Fatal("scalar Info, recipe or occurrence replaced")
					}
					switch n := e.(type) {
					case plan.ComparisonExpr:
						old := original[n.Occurrence]
						copy := n
						copy.Left, copy.Right = old.Left, old.Right
						if !reflect.DeepEqual(copy, old) || !n.Predicate.Equal(old.Predicate) {
							t.Fatal("selected comparison metadata/provider lost")
						}
						actual[n.Occurrence]++
					case plan.CoercionExpr:
						old := coercions[n.Occurrence]
						copy := n
						copy.Child = old.Child
						if !reflect.DeepEqual(copy, old) || !n.Plan.Equal(old.Plan) {
							t.Fatal("selected relabel provider lost")
						}
					case plan.SubscriptExpr:
						if &n.Subscripts[0] == &fetch.Subscripts[0] || !reflect.DeepEqual(n.Base, fetch.Base) || n.Handler != fetch.Handler || n.Slice != fetch.Slice {
							t.Fatal("bound backing reused or unchanged subscript metadata replaced")
						}
					case plan.ColumnExpr:
						old := f.column(int(n.Occurrence) - 100)
						want := old.Slot
						if join, ok := node.(*plan.JoinNode); ok && join != enclosing {
							want = boundary.OutputSlots[old.Slot]
						}
						if filter, ok := node.(*plan.FilterNode); ok {
							if leaf, local := filter.Child.(*plan.SourceNode); local {
								want -= f.starts[leaf.Occurrence]
							}
						}
						if n.Slot != want || n.Slot < 0 || n.Slot >= len(node.Schema()) {
							t.Fatal("predicate lost its concat/local coordinates")
						}
						n.Slot = old.Slot
						if n != old {
							t.Fatal("column Info/origin/occurrence changed")
						}
					}
				})
			})
			left, right := plan.QueryInputs(node)
			if left != nil {
				visit(left)
			}
			if right != nil {
				visit(right)
			}
		}
		visit(result)
		if !reflect.DeepEqual(actual, expected) || !slices.Equal(order, []int{2, 3, 4, 0, 1}) {
			t.Fatal("clause multiplicity or stable connected order changed")
		}
		denied := associationProof()
		denied.AdmittedCall = func(expr.Expr) bool { return false }
		if plan.AssociateJoinPrefix(root, predicate, denied) != nil {
			t.Fatal("refusal published a partial plan")
		}
		for node, saved := range savedJoins {
			if !reflect.DeepEqual(*node, saved) || &node.Schema()[0] != joinBacking[node] {
				t.Fatal("original join/schema backing mutated")
			}
		}
		for i, source := range f.leaves {
			if !reflect.DeepEqual(*source, savedSources[i]) || &source.Schema()[0] != sourceBacking[i] {
				t.Fatal("original source/ref/occurrence/schema mutated")
			}
		}
		if fetch.Subscripts[0] != oldBound || !reflect.DeepEqual(*suffix, oldSuffix) || &suffix.Schema()[0] != suffixBacking {
			t.Fatal("original bound backing or fixed suffix mutated")
		}
	}
	for _, count := range []int{2, 65} {
		widths := make([]int, count)
		for i := range widths {
			widths[i] = 1
		}
		g := newAssociationFixture(t, widths...)
		literal := plan.LiteralExpr{Info: expr.Info{Usage: g.integer.Usage()}, Value: sqltype.Null(g.integer)}
		where := expr.Expr(g.equal(g.column(count-1), literal))
		edges := expr.Expr(g.equal(g.column(0), g.column(1)))
		for i := 1; i < count; i++ {
			where = g.and(where, g.equal(g.column(i-1), g.column(i)))
			if i > 1 {
				edges = g.and(edges, g.equal(g.column(i-1), g.column(i)))
			}
		}
		result, ok := plan.AssociateJoinPrefix(g.root, where, associationProof()).(*plan.JoinNode)
		if !ok || len(result.OutputSlots) != count {
			t.Fatal("artificial source/conjunct cap", count)
		}
		for i, slot := range result.OutputSlots {
			if slot != count-1-i {
				t.Fatal("large connected graph was truncated or ordered differently")
			}
		}
		if plan.AssociateJoinPrefix(g.root, g.equal(g.column(0), literal), associationProof()) != nil || plan.AssociateJoinPrefix(g.root, edges, associationProof()) != nil {
			t.Fatal("disconnected or unchanged graph published")
		}
	}
	g := newAssociationFixture(t, 1, 1, 1, 1, 1, 1, 1)
	gLiteral := plan.LiteralExpr{Info: expr.Info{Usage: g.integer.Usage()}, Value: sqltype.Null(g.integer)}
	where := expr.Expr(g.equal(g.column(6), gLiteral))
	for i := 1; i < 7; i++ {
		where = g.and(where, g.equal(g.column(i-1), g.column(i)))
	}
	series := &plan.FunctionFromNode{QuerySchema: plan.QuerySchema{{Usage: g.integer.Usage()}}, Frame: 3}
	class := &plan.SourceNode{QuerySchema: series.QuerySchema, Occurrence: 7}
	dependency := &plan.SourceNode{QuerySchema: series.QuerySchema, Occurrence: 8}
	seriesJoin := associationConcat(g.root, series)
	classJoin := associationConcat(seriesJoin, class)
	fixed := associationConcat(classJoin, dependency)
	fixedResidual := g.and(g.equal(g.column(8), gLiteral), g.equal(g.column(9), gLiteral))
	proof, certified := associationProof(), []int{}
	proof.Plain = func(n *plan.SourceNode) bool { certified = append(certified, n.Occurrence); return true }
	result := plan.AssociateJoinPrefix(fixed, g.and(where, fixedResidual), proof).(*plan.FilterNode)
	outer := result.Child.(*plan.JoinNode)
	middle, inner := outer.Left.(*plan.JoinNode), outer.Left.(*plan.JoinNode).Left.(*plan.JoinNode)
	if !result.NoJoinAssociation || !reflect.DeepEqual(result.Predicate, fixedResidual) {
		t.Fatal("fixed suffix residual lost its original coordinates")
	}
	if outer.Right != dependency || middle.Right != class || inner.Right != series {
		t.Fatal("seven-source region absorbed or displaced fixed suffix inputs")
	}
	if outer.ScanOwner != fixed || middle.ScanOwner != classJoin || inner.ScanOwner != seriesJoin {
		t.Fatal("fixed suffix copies lost canonical ownership")
	}
	if !slices.Equal(certified, []int{0, 1, 2, 3, 4, 5, 6}) || !slices.Equal(inner.Left.(*plan.JoinNode).OutputSlots, []int{6, 5, 4, 3, 2, 1, 0}) {
		t.Fatal("fixed Series consumed a captured occurrence or changed the prefix")
	}
}

func TestJoinAssociationBarriers(t *testing.T) {
	f := newAssociationFixture(t, 1, 1)
	literal := plan.LiteralExpr{Info: expr.Info{Usage: f.integer.Usage()}, Value: sqltype.Null(f.integer)}
	edge := f.equal(f.column(0), f.column(1))
	good := f.and(f.equal(f.column(1), literal), edge)
	rootBefore := *f.root
	rootSchema := append(plan.QuerySchema(nil), f.root.Schema()...)
	sourceBefore := []plan.SourceNode{*f.leaves[0], *f.leaves[1]}
	sourceBacking := []*catalog.Column{&f.leaves[0].Schema()[0], &f.leaves[1].Schema()[0]}
	for i := range sourceBefore {
		sourceBefore[i].QuerySchema = append(plan.QuerySchema(nil), sourceBefore[i].QuerySchema...)
	}
	reject := func(root plan.Node, predicate expr.Expr) {
		t.Helper()
		if plan.AssociateJoinPrefix(root, predicate, associationProof()) != nil {
			t.Fatalf("unsupported plan/predicate admitted: %T", predicate)
		}
	}
	for _, change := range []func(*plan.JoinNode){
		func(n *plan.JoinNode) { n.Comma = false },
		func(n *plan.JoinNode) { n.Kind = parser.JoinLeft },
		func(n *plan.JoinNode) { n.Kind = parser.JoinFull },
		func(n *plan.JoinNode) { n.Merges = []expr.Expr{literal} },
		func(n *plan.JoinNode) { n.RangeName = "alias" },
		func(n *plan.JoinNode) { n.ColumnAliases = []string{"alias"} },
		func(n *plan.JoinNode) { n.CorrelatedRight = true },
		func(n *plan.JoinNode) { n.CorrelationPrefix = 1 },
		func(n *plan.JoinNode) { n.CorrelationIdentityPrefix = true },
		func(n *plan.JoinNode) { n.Correlations = []plan.FunctionCorrelation{{}} },
		func(n *plan.JoinNode) { n.PresenceSlot = 1 },
		func(n *plan.JoinNode) { n.Frame++ },
		func(n *plan.JoinNode) { n.LeftWidth++ },
		func(n *plan.JoinNode) { n.RightWidth++ },
		func(n *plan.JoinNode) { n.OutputSlots = []int{1, 0} },
		func(n *plan.JoinNode) { n.Predicate = good },
		func(n *plan.JoinNode) { n.QuerySchema = n.QuerySchema[:1] },
		func(n *plan.JoinNode) {
			n.QuerySchema = append(plan.QuerySchema(nil), n.QuerySchema...)
			n.QuerySchema[0].Usage = f.boolean.Usage()
		},
		func(n *plan.JoinNode) {
			leaf := *f.leaves[0]
			leaf.Sample = &plan.TableSample{}
			n.Left = &leaf
		},
		func(n *plan.JoinNode) {
			leaf := *f.leaves[0]
			leaf.PresenceSlot = 1
			n.Left = &leaf
		},
		func(n *plan.JoinNode) {
			leaf := *f.leaves[1]
			leaf.Occurrence = f.leaves[0].Occurrence
			n.Right = &leaf
		},
		func(n *plan.JoinNode) {
			leaf := *f.leaves[0]
			leaf.Occurrence = -1
			n.Left = &leaf
		},
		func(n *plan.JoinNode) { n.Left = &plan.ValuesNode{QuerySchema: f.leaves[0].QuerySchema} },
		func(n *plan.JoinNode) { n.Left = &plan.FunctionFromNode{QuerySchema: f.leaves[0].QuerySchema} },
		func(n *plan.JoinNode) { n.Left = &plan.DerivedNode{QuerySchema: f.leaves[0].QuerySchema} },
		func(n *plan.JoinNode) {
			n.Left = &plan.DerivedNode{QuerySchema: f.leaves[0].QuerySchema, CTE: &plan.CTEDefinition{}}
		},
		func(n *plan.JoinNode) { n.Left = nil },
	} {
		copy := *f.root
		change(&copy)
		reject(&copy, good)
	}
	// Malformed operands use the known-good selected predicate, never a failing bind.
	wrap := func(operand expr.Expr) plan.ComparisonExpr {
		copy := edge
		copy.Left, copy.Right = operand, operand
		return copy
	}
	for _, change := range []func(*plan.ColumnExpr){
		func(n *plan.ColumnExpr) { n.Scope = 0 },
		func(n *plan.ColumnExpr) { n.Scope = 2 },
		func(n *plan.ColumnExpr) { n.Frame++ },
		func(n *plan.ColumnExpr) { n.Slot = -1 },
		func(n *plan.ColumnExpr) { n.Slot = 2 },
		func(n *plan.ColumnExpr) { n.Usage = f.boolean.Usage() },
		func(n *plan.ColumnExpr) { n.Usage = sqltype.Usage{} },
		func(n *plan.ColumnExpr) { n.Virtual = literal },
		func(n *plan.ColumnExpr) { n.VirtualOwner = &catalog.Relation{} },
		func(n *plan.ColumnExpr) { n.VirtualAttribute = 1 },
		func(n *plan.ColumnExpr) { n.RowStart = 1 },
		func(n *plan.ColumnExpr) { n.RowWidth = 1 },
		func(n *plan.ColumnExpr) { n.MergeSource = true },
		func(n *plan.ColumnExpr) { n.Origin.Address.SubID = -1 },
		func(n *plan.ColumnExpr) { n.QueryOccurrence = -1 },
	} {
		column := f.column(0)
		change(&column)
		reject(f.root, f.and(good, wrap(column)))
	}
	domain, err := sqltype.Domain(60001, "association_domain", "public.association_domain", f.integer.Usage())
	if err != nil {
		t.Fatal(err)
	}
	conversion, err := sqltype.PlanCoercion(f.text.Usage(), f.integer.Usage(), sqltype.Explicit)
	if err != nil {
		t.Fatal(err)
	}
	registered, err := sqltype.RegisteredCollation(60002, 950)
	if err != nil {
		t.Fatal(err)
	}
	unknown := associationUnknown{Info: expr.Info{Usage: f.boolean.Usage()}}
	raw := plan.LiteralExpr{Info: expr.Info{Usage: f.text.Usage()}, Value: sqltype.Null(f.text)}
	conflict, customComparison := f.equal(raw, raw), f.equal(raw, raw)
	conflict.Predicate, err = sqltype.BindComparisonPredicate(sqltype.CompareEqual, f.text, f.text, f.boolean, raw.Usage.Collation, true)
	if err != nil {
		t.Fatal(err)
	}
	custom := raw
	custom.Usage.Collation = registered
	customComparison.Left = custom
	collated := plan.CollationExpr{Info: raw.Info, Child: raw}
	collated.Usage.Collation = sqltype.CollationRef{ID: 950, Derivation: sqltype.Default}
	fetch := plan.SubscriptExpr{Info: literal.Info, Base: plan.LiteralExpr{Info: expr.Info{Usage: f.array.Usage()}, Value: sqltype.Null(f.array)}, Subscripts: []plan.BoundArraySubscript{{Upper: literal}}}
	six := fetch
	six.Subscripts = make([]plan.BoundArraySubscript, 6)
	for i := range six.Subscripts {
		six.Subscripts[i].Upper = literal
	}
	for _, extra := range []expr.Expr{f.equal(collated, collated), f.equal(fetch, literal), f.equal(six, literal)} {
		if plan.AssociateJoinPrefix(f.root, f.and(good, extra), associationProof()) == nil {
			t.Fatal("ordinary collation/NULL fetch/six-bound fetch refused")
		}
	}
	for _, bad := range []expr.Expr{
		unknown,
		associationDemand{unknown},
		plan.SelectedOperatorExpr{Info: unknown.Info, Provider: unknown},
		wrap(plan.ArithmeticExpr{Info: literal.Info, Left: literal, Right: literal}),
		wrap(plan.CaseExpr{Info: literal.Info, Otherwise: literal}),
		plan.UnnestExpr{Info: unknown.Info},
		plan.SubqueryExpr{Info: unknown.Info},
		conflict,
		customComparison,
		wrap(plan.LiteralExpr{Info: expr.Info{Usage: domain.Usage()}, Value: sqltype.Null(domain)}),
		wrap(plan.ParameterExpr{Info: literal.Info}),
		wrap(plan.LiteralExpr{Info: literal.Info, Value: sqltype.Null(f.boolean)}),
		wrap(plan.LiteralExpr{Info: literal.Info, Value: literal.Value, UnknownInput: &expr.UnknownInput{}}),
		wrap(plan.LiteralExpr{Info: expr.Info{Usage: f.integer.Usage(), UnknownNull: true}, Value: literal.Value}),
		wrap(plan.CoercionExpr{Info: literal.Info, Child: raw, Mode: sqltype.Explicit, Plan: conversion}),
		wrap(plan.CoercionExpr{Info: literal.Info, Child: literal}),
		f.equal(plan.CollationExpr{Info: raw.Info, Child: literal}, raw),
		f.equal(plan.CollationExpr{Info: raw.Info}, raw),
		f.equal(plan.SubscriptExpr{Info: unknown.Info, Base: fetch.Base, Subscripts: fetch.Subscripts}, plan.LiteralExpr{Info: unknown.Info, Value: sqltype.Null(f.boolean)}),
	} {
		reject(f.root, f.and(good, bad))
	}
	for _, change := range []func(*plan.SubscriptExpr){
		func(n *plan.SubscriptExpr) { n.Base = literal },
		func(n *plan.SubscriptExpr) { n.Subscripts = nil },
		func(n *plan.SubscriptExpr) { n.Subscripts = make([]plan.BoundArraySubscript, 7) },
		func(n *plan.SubscriptExpr) { n.Slice = true },
		func(n *plan.SubscriptExpr) { n.Handler = plan.HstoreSubscripts },
		func(n *plan.SubscriptExpr) { n.Handler = plan.SubscriptHandler(255) },
		func(n *plan.SubscriptExpr) { n.Subscripts[0].Lower = literal },
		func(n *plan.SubscriptExpr) { n.Subscripts[0].Slice = true },
		func(n *plan.SubscriptExpr) { n.Subscripts[0].Upper = nil },
		func(n *plan.SubscriptExpr) { n.Subscripts[0].Upper = good },
	} {
		bad := fetch
		bad.Subscripts = append([]plan.BoundArraySubscript(nil), fetch.Subscripts...)
		change(&bad)
		reject(f.root, f.and(good, wrap(bad)))
	}
	for _, change := range []func(*plan.ComparisonExpr){
		func(n *plan.ComparisonExpr) { n.Named = true },
		func(n *plan.ComparisonExpr) { n.Namespace = "custom" },
		func(n *plan.ComparisonExpr) { n.Operator = "unknown" },
		func(n *plan.ComparisonExpr) { n.Operator = "<>" },
		func(n *plan.ComparisonExpr) { n.Predicate = sqltype.ComparisonPredicate{} },
		func(n *plan.ComparisonExpr) { n.Left = nil },
	} {
		bad := edge
		change(&bad)
		reject(f.root, f.and(good, bad))
	}
	for _, change := range []func(*plan.LogicalExpr){
		func(n *plan.LogicalExpr) { n.QueryRight = true },
		func(n *plan.LogicalExpr) { n.Left = nil },
		func(n *plan.LogicalExpr) { n.Right = nil },
		func(n *plan.LogicalExpr) { n.Op = parser.LogicalNot },
		func(n *plan.LogicalExpr) { n.Op = parser.LogicalNot + 1 },
	} {
		bad := good
		change(&bad)
		reject(f.root, bad)
	}
	for _, property := range []expr.Properties{{Volatility: expr.Volatile}, {Volatility: expr.Stable}, {StageDependent: true}, {DomainDependent: true}, {RuntimeDomainConversion: true}} {
		bad := edge
		bad.Property = property
		reject(f.root, f.and(good, bad))
	}
	for _, proof := range []plan.JoinAssociationProof{
		{AdmittedCall: func(expr.Expr) bool { return true }},
		{Plain: func(*plan.SourceNode) bool { return true }},
		{Plain: func(*plan.SourceNode) bool { return false }, AdmittedCall: func(expr.Expr) bool { return true }},
		{Plain: func(*plan.SourceNode) bool { return true }, AdmittedCall: func(expr.Expr) bool { return false }},
	} {
		if plan.AssociateJoinPrefix(f.root, good, proof) != nil {
			t.Fatal("missing/negative source or call proof admitted")
		}
	}
	wholeOr := plan.LogicalExpr{Info: edge.Info, Op: parser.LogicalOr, Left: edge, Right: edge}
	reject(f.root, f.and(good.Left, wholeOr))
	notEqual := edge
	notEqual.Operator = "<>"
	notEqual.Predicate, err = sqltype.BindComparisonPredicate(sqltype.CompareNotEqual, f.integer, f.integer, f.boolean, sqltype.CollationRef{}, false)
	if err != nil {
		t.Fatal(err)
	}
	reject(f.root, f.and(good.Left, notEqual))
	rightRegion := associationConcat(f.leaves[0], associationConcat(f.leaves[1], &plan.SourceNode{QuerySchema: f.leaves[1].QuerySchema, Occurrence: 2}))
	reject(rightRegion, f.and(f.equal(f.column(2), literal), f.equal(f.column(1), f.column(2))))
	reject(f.root, edge)
	reject(nil, good)
	reject(f.root, nil)
	legacy := plan.JoinRestriction(f.root, f.and(f.equal(f.column(0), literal), edge)).(*plan.FilterNode)
	if !legacy.NoJoinAssociation || !legacy.Child.(*plan.JoinNode).Left.(*plan.FilterNode).NoJoinAssociation {
		t.Fatal("legacy synthetic provenance")
	}
	mapped := *f.root
	mapped.OutputSlots = []int{1, 0}
	before, after := plan.PartitionJoinConjuncts(&mapped, good)
	if before != nil || !reflect.DeepEqual(after, good) || plan.JoinLeftRestriction(&mapped, good) || plan.JoinRestriction(&mapped, good) != nil {
		t.Fatal("mapped legacy proof admitted")
	}
	if !reflect.DeepEqual(*f.root, rootBefore) || !slices.Equal(f.root.Schema(), rootSchema) || &f.root.Schema()[0] != &rootBefore.QuerySchema[0] {
		t.Fatal("refusal mutated the original root or schema backing")
	}
	for i, source := range f.leaves {
		if !reflect.DeepEqual(*source, sourceBefore[i]) || &source.Schema()[0] != sourceBacking[i] {
			t.Fatal("refusal mutated the original source occurrence/ref/backing")
		}
	}
}
