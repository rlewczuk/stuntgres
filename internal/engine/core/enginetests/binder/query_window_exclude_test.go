package binder_test

import (
	"context"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func TestQueryWindowExcludeIdentityAndMetadata(t *testing.T) {
	query, source := enginetest.QueryFixture(t, engine.New(), "SELECT count(*) OVER w,sum(v) OVER w,sum(v) OVER w,sum(v+1) OVER w,sum(v::bigint) OVER w,row_number() OVER w FROM t WINDOW w AS(ORDER BY id ROWS CURRENT ROW EXCLUDE GROUP)")
	defer source.Close()
	node := query.Root.(*plan.ProjectNode).Child.(*plan.WindowNode)
	if len(node.Calls) != 6 || len(node.Specs) != 1 {
		t.Fatal(node)
	}
	for i, column := range query.Root.Schema() {
		if column.Nullable != (i >= 1 && i <= 4) || !column.NullabilityKnown || column.OriginTable != 0 {
			t.Fatal(i, column)
		}
	}
	if node.Calls[4].Expression.ResultUsage().Type.ID() != sqltype.Numeric {
		t.Fatal("bigint SUM result")
	}
	binder := &analyze.Binder{}
	a, b := node.Specs[0], node.Specs[0]
	b.Frame.Exclusion = parser.ExcludeTies
	if binder.SameWindowSpec(a, b) || !binder.SameWindowSort(a, b) || !binder.SameWindowCall(node.Calls[1], node.Calls[2]) {
		t.Fatal("semantic frame/call identity")
	}
	if node.Calls[1].Expression.Slot == node.Calls[2].Expression.Slot {
		t.Fatal("equal SUM targets shared execution ownership")
	}
	for _, other := range node.Calls[3:5] {
		if binder.SameWindowCall(node.Calls[1], other) {
			t.Fatal("distinct typed SUM arguments compared equal")
		}
	}
	left, right := node.Calls[1], node.Calls[2]
	left.Spec, right.Spec = a, b
	if binder.SameWindowCall(left, right) {
		t.Fatal("distinct exclusion modes compared equal")
	}
	left.Raw, right.Raw = &parser.WindowSpec{}, &parser.WindowSpec{}
	if !binder.SameWindowCall(left, right) {
		t.Fatal("identical unresolved SUM targets compared unequal")
	}
	for _, call := range node.Calls[1:5] {
		state, err := call.Provider.Init(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		value, err := call.Provider.Finalize(context.Background(), state)
		if err != nil || !value.IsNull() || value.Type() != call.Expression.ResultUsage().Type {
			t.Fatal(value, err)
		}
	}
}

func TestQueryWindowExcludeGraphRemap(t *testing.T) {
	query, source := enginetest.QueryFixture(t, engine.New(), "SELECT sum(v+1) OVER(ORDER BY id ROWS CURRENT ROW EXCLUDE TIES) FROM t")
	defer source.Close()
	node := query.Root.(*plan.ProjectNode).Child.(*plan.WindowNode)
	argument := node.Calls[0].Argument
	found := false
	plan.QueryExpressions(node, func(expr expr.Expr) { found = found || expr == argument })
	if !found {
		t.Fatal("argument absent from graph")
	}
	next, err := plan.RewriteQueryExpressions(node, func(expr expr.Expr) (expr.Expr, bool, error) {
		if expr == argument {
			return node.Specs[0].Order[0].Expression, true, nil
		}
		return expr, false, nil
	})
	if err != nil || next == node || next.(*plan.WindowNode).Calls[0].Argument == argument || node.Calls[0].Argument != argument {
		t.Fatal("immutable argument rewrite", next, err)
	}
	types := make(map[sqltype.ID]*sqltype.Descriptor)
	for _, typ := range sqltype.Builtins() {
		types[typ.ID()] = typ
	}
	mapped, err := stored.RemapViewQuery(engine.New().CatalogRead(), query.Root, func(ref ids.ObjectRef) ids.ObjectRef { ref.Address.ObjectID += 100; return ref }, func(old *sqltype.Descriptor) *sqltype.Descriptor { return types[old.ID()] })
	if err != nil {
		t.Fatal(err)
	}
	call := mapped.(*plan.ProjectNode).Child.(*plan.WindowNode).Calls[0]
	provider := call.Provider.(functions.IntegralSum)
	if call.Argument == argument || call.Argument.ResultUsage().Type != types[sqltype.Int4] || provider.InputType() != types[sqltype.Int4] || provider.ResultUsage().Type != types[sqltype.Int8] || call.Expression == node.Calls[0].Expression {
		t.Fatal("argument/provider ownership", call)
	}
}

func TestQueryWindowAggregateFilterGraphRemap(t *testing.T) {
	t.Run("ownership and remap", func(t *testing.T) {
		e := engine.New()
		enginetest.Run(t, e, "CREATE TABLE filter_input(keep boolean)")
		enginetest.Run(t, e, "CREATE TABLE filter_replacement(keep boolean)")
		enginetest.Run(t, e, `CREATE AGGREGATE window_filter_total(integer) (
			SFUNC=pg_catalog.int4pl, STYPE=int4, INITCOND='100',
			MSFUNC=pg_catalog.int4pl, MINVFUNC=pg_catalog.int4mi, MSTYPE=int4, MINITCOND='0')`)
		query, source := enginetest.QueryFixture(t, e, `SELECT count(*) OVER (),
			count(*) FILTER (WHERE (SELECT keep FROM filter_input)) OVER (),
			window_filter_total(v) FILTER (WHERE f) OVER (ORDER BY id ROWS 1 PRECEDING),
			window_filter_total(v) FILTER (WHERE (SELECT t.f)) OVER (ORDER BY id ROWS 1 PRECEDING) FROM t`)
		defer source.Close()
		node := query.Root.(*plan.ProjectNode).Child.(*plan.WindowNode)
		if _, grouped := node.Child.(*plan.AggregateNode); grouped || len(node.Calls) != 4 {
			t.Fatal("window created a grouping stage or lost a call", node.Child, node.Calls)
		}
		count, filtered := node.Calls[0], node.Calls[1]
		if count.Operation != plan.WindowCount || count.Filter != nil ||
			filtered.Operation != plan.WindowAggregate || len(filtered.Arguments) != 0 || filtered.Argument != nil ||
			filtered.SkipNullInput || filtered.Expression.Slot == count.Expression.Slot {
			t.Fatal("incorrect count(*) execution ownership", count, filtered)
		}
		for _, call := range []plan.WindowCall{count, filtered} {
			if call.Routine.Address.ObjectID != 2803 || call.Procedure != e.CatalogRead().Get(call.Routine.Address) ||
				call.Expression.ResultUsage().Type.ID() != sqltype.Int8 || call.Expression.Nullable {
				t.Fatal("incorrect count(*) declaration or result type", call)
			}
		}
		if filtered.Provider == nil || filtered.Provider.ResultUsage() != filtered.Expression.ResultUsage() {
			t.Fatal("filtered count(*) lost its ordinary provider", filtered)
		}
		predicate := filtered.Filter.(plan.SubqueryExpr)
		originalRoot := predicate.QueryPlan.Root.(*plan.ProjectNode)
		oldColumn := originalRoot.Expressions[0].(plan.ColumnExpr)
		boolType := predicate.ResultUsage().Type
		if boolType.ID() != sqltype.Bool {
			t.Fatal("filter is not boolean", predicate)
		}
		isPredicate := func(expression expr.Expr) bool {
			subquery, ok := expression.(plan.SubqueryExpr)
			return ok && subquery.QueryPlan == predicate.QueryPlan
		}
		found := false
		plan.QueryExpressions(node, func(expression expr.Expr) { found = found || isPredicate(expression) })
		if !found {
			t.Fatal("window filter absent from expression graph")
		}
		replacement := node.Calls[2].Filter.(plan.ColumnExpr)
		next, err := plan.RewriteQueryExpressions(node, func(expression expr.Expr) (expr.Expr, bool, error) {
			if isPredicate(expression) {
				return replacement, true, nil
			}
			return expression, false, nil
		})
		if err != nil || next == node {
			t.Fatal("filter-only rewrite did not copy its window", next, err)
		}
		rewritten := next.(*plan.WindowNode)
		if !(*analyze.Binder)(nil).SameQueryTarget(rewritten.Calls[1].Filter, replacement) ||
			!isPredicate(node.Calls[1].Filter) || rewritten.Child != node.Child ||
			rewritten.Calls[1].Expression != filtered.Expression {
			t.Fatal("filter-only rewrite changed original or unrelated ownership")
		}

		before := originalRoot.Child.(*plan.SourceNode).Ref
		after := enginetest.RoleTableRef(t, e, "filter_replacement")
		refs := func(ref ids.ObjectRef) ids.ObjectRef {
			if ref.Address.ClassID == before.Address.ClassID && ref.Address.ObjectID == before.Address.ObjectID {
				ref.Address.ObjectID = after.Address.ObjectID
			}
			return ref
		}
		newBool := *boolType
		types := func(typ *sqltype.Descriptor) *sqltype.Descriptor {
			if typ == boolType {
				return &newBool
			}
			return typ
		}
		mapped, err := stored.RemapViewQuery(e.CatalogRead(), query.Root, refs, types)
		if err != nil {
			t.Fatal(err)
		}
		mappedNode := mapped.(*plan.ProjectNode).Child.(*plan.WindowNode)
		mappedCount := mappedNode.Calls[1]
		mappedPredicate := mappedCount.Filter.(plan.SubqueryExpr)
		mappedRoot := mappedPredicate.QueryPlan.Root.(*plan.ProjectNode)
		mappedColumn := mappedRoot.Expressions[0].(plan.ColumnExpr)
		if mappedCount.Expression == filtered.Expression || mappedCount.Procedure != filtered.Procedure ||
			mappedPredicate.QueryPlan == predicate.QueryPlan || mappedRoot == originalRoot ||
			mappedPredicate.ResultUsage().Type != &newBool || mappedColumn.ResultUsage().Type != &newBool ||
			mappedRoot.Child.(*plan.SourceNode).Ref != refs(before) || mappedColumn.Origin != refs(oldColumn.Origin) {
			t.Fatal("remap did not copy and retag the predicate and its child source", mappedCount, mappedColumn)
		}
		if !isPredicate(node.Calls[1].Filter) || predicate.QueryPlan.Root != originalRoot ||
			originalRoot.Expressions[0].(plan.ColumnExpr).Origin != oldColumn.Origin ||
			originalRoot.Child.(*plan.SourceNode).Ref != before || predicate.ResultUsage().Type != boolType {
			t.Fatal("remap mutated the original predicate or its child")
		}
		// The same bounded frame and operand select moving for the column
		// predicate and regular transitions for the subquery predicate.
		for i, moving := range []bool{true, false} {
			original, remapped := node.Calls[i+2], mappedNode.Calls[i+2]
			oldProvider := original.Provider.(*exec.TransitionAggregate)
			provider := remapped.Provider.(*exec.TransitionAggregate)
			if oldProvider.Moving != moving || provider.Moving != moving || provider == oldProvider ||
				remapped.Filter.ResultUsage().Type != &newBool ||
				remapped.Procedure != original.Procedure || provider.Support != oldProvider.Support {
				t.Fatal("remap changed retained owned aggregate selection", i, original, remapped)
			}
		}
	})

	t.Run("detached equality", func(t *testing.T) {
		const prefix = "(SELECT count(1)"
		const suffix = " OVER ())"
		predicate := func(operator string) string {
			return prefix + " FILTER (WHERE (SELECT member.f FROM t member WHERE member.id=t.id AND member.v" +
				operator + "0))" + suffix
		}
		left := predicate(">")
		query, source := enginetest.QueryFixture(t, engine.New(), "SELECT "+left+","+predicate("<")+","+left+","+prefix+suffix+" FROM t")
		defer source.Close()
		targets := query.Root.(*plan.ProjectNode).Expressions
		var binder *analyze.Binder
		if !binder.SameSubqueryTarget(targets[0], targets[2]) || !binder.SameQueryTarget(targets[0], targets[2]) {
			t.Fatal("independently bound, equal window filter subqueries did not match")
		}
		for _, other := range []expr.Expr{targets[1], targets[3]} {
			if binder.SameSubqueryTarget(targets[0], other) || binder.SameQueryTarget(targets[0], other) {
				t.Fatal("detached window queries matched despite different filters")
			}
		}
	})
}

func TestBuiltinWindowAggregateGraphRemap(t *testing.T) {
	e := engine.New()
	query, source := enginetest.QueryFixture(t, e, "SELECT count(v) OVER w, string_agg(v::text, ':'::text) OVER w FROM t WINDOW w AS (ORDER BY id)")
	defer source.Close()
	node := query.Root.(*plan.ProjectNode).Child.(*plan.WindowNode)
	if _, grouped := node.Child.(*plan.AggregateNode); grouped || len(node.Calls) != 2 {
		t.Fatal("window aggregate registered a grouping stage", node.Child, node.Calls)
	}
	for i, call := range node.Calls {
		id := [...]ids.OID{2147, 3538}[i] // count(any) and string_agg(text,text)
		if call.Operation != plan.WindowAggregate || !call.SkipNullInput ||
			len(call.Arguments) != i+1 || call.Argument != nil ||
			call.Routine.Address.ObjectID != id || call.Procedure != e.CatalogRead().Get(call.Routine.Address) ||
			call.Provider.ResultUsage() != call.Expression.ResultUsage() || call.Expression.Nullable != (i == 1) {
			t.Fatal("wrong retained normal aggregate selection", i, call)
		}
	}
	for _, support := range node.Calls[1].PrimaryStringSupport {
		if support == nil || support != e.CatalogRead().Get(support.Address()) {
			t.Fatal("string window lost captured support authority", support)
		}
	}
	types := make(map[sqltype.ID]*sqltype.Descriptor)
	for _, typ := range sqltype.Builtins() {
		types[typ.ID()] = typ
	}
	mapped, err := stored.RemapViewQuery(e.CatalogRead(), query.Root, func(ref ids.ObjectRef) ids.ObjectRef { return ref }, func(old *sqltype.Descriptor) *sqltype.Descriptor {
		return types[old.ID()]
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, call := range mapped.(*plan.ProjectNode).Child.(*plan.WindowNode).Calls {
		original := node.Calls[i]
		if call.Expression == original.Expression || call.Routine != original.Routine ||
			call.Procedure != original.Procedure || call.PrimaryStringSupport != original.PrimaryStringSupport ||
			call.Provider.ResultUsage() != call.Expression.ResultUsage() {
			t.Fatal("remap lost aggregate identity or type ownership", i, call)
		}
		for j, argument := range call.Arguments {
			if argument.ResultUsage().Type != types[original.Arguments[j].ResultUsage().Type.ID()] {
				t.Fatal("remap lost aggregate operand typing", i, j, argument)
			}
		}
	}
}

func TestQueryWindowBuiltinProviderRemap(t *testing.T) {
	e := engine.New()
	enginetest.Run(t, e, "CREATE SCHEMA intagg_source")
	enginetest.Run(t, e, "CREATE EXTENSION intagg SCHEMA intagg_source")
	query, source := enginetest.QueryFixture(t, e, `SELECT intagg_source.int_array_aggregate(v)
		OVER (ORDER BY id ROWS UNBOUNDED PRECEDING) FROM t`)
	source.Close()

	before := e.CatalogRead()
	installed := before.MustExtension(before.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: "intagg"}))
	check := func(read catalog.Read, root plan.Node) (plan.WindowCall, *functions.ArrayAggregateProvider) {
		t.Helper()
		node := root.(*plan.ProjectNode).Child.(*plan.WindowNode)
		if _, grouped := node.Child.(*plan.AggregateNode); grouped || len(node.Calls) != 1 {
			t.Fatal("intagg window registered a grouping stage", node.Child, node.Calls)
		}
		call := node.Calls[0]
		procedure := read.MustProcedure(installed.Members[2])
		result := read.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: 1007}).SQLType.Usage()
		argument := read.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(sqltype.Int4)}).SQLType
		provider, ok := call.Provider.(*functions.ArrayAggregateProvider)
		if !ok || call.Operation != plan.WindowAggregate || call.SkipNullInput ||
			call.Argument != nil || len(call.Arguments) != 1 || call.Arguments[0].ResultUsage().Type != argument ||
			call.Routine != e.Catalog.Domain.Ref(read.Epoch(), procedure.Address()) || call.Procedure != procedure ||
			provider.Arrays() || provider.ArgumentType() != argument || provider.ResultUsage() != result ||
			call.Expression.ResultUsage() != result || !call.Expression.Nullable {
			t.Fatal("wrong retained intagg carrier", call)
		}
		owner, supports := provider.AggregateSupports()
		if owner != procedure ||
			supports[0] != read.MustProcedure(installed.Members[0]) ||
			supports[1] != read.MustProcedure(installed.Members[1]) {
			t.Fatal("intagg lost its installed transition/final authority", owner, supports)
		}
		return call, provider
	}
	original, provider := check(before, query.Root)

	enginetest.Run(t, e, "ALTER EXTENSION intagg SET SCHEMA public")
	after := e.CatalogRead()
	mapper := stored.ViewQueryRemapper{
		Catalog: after,
		Ref: func(ref ids.ObjectRef) ids.ObjectRef {
			if ref.Domain() != nil {
				return e.Catalog.Domain.Ref(after.Epoch(), ref.Address)
			}
			return ref
		},
		Type: func(d *sqltype.Descriptor) *sqltype.Descriptor { return d },
		Procedure: func(old *catalog.Procedure) (*catalog.Procedure, error) {
			return after.MustProcedure(old.Address()), nil
		},
	}
	mapped, err := mapper.Nested(query.Root)
	if err != nil {
		t.Fatal(err)
	}
	remapped, nextProvider := check(after, mapped)
	if remapped.Procedure == original.Procedure || remapped.Expression == original.Expression || nextProvider == provider {
		t.Fatal("remap did not adopt the moved intagg declaration", remapped)
	}

	// The real support functions are not interchangeable, even within the same installation.
	for i := range 2 {
		substitution := mapper.Fresh()
		substitution.Procedure = func(old *catalog.Procedure) (*catalog.Procedure, error) {
			if old.Address() == installed.Members[i] {
				return after.MustProcedure(installed.Members[1-i]), nil
			}
			return mapper.Procedure(old)
		}
		if _, err := substitution.Nested(query.Root); err == nil || err.Error() != "stuntgres: invalid intagg window support" {
			t.Fatal("remap accepted a substituted intagg support", i, err)
		}
	}
}

func TestQueryWindowExcludePeers(t *testing.T) {
	query, source := enginetest.QueryFixture(t, engine.New(), "SELECT count(*) OVER(ORDER BY v DESC NULLS FIRST,id) FROM t")
	defer source.Close()
	keys := query.Root.(*plan.ProjectNode).Child.(*plan.WindowNode).Specs[0].Order
	typ := keys[0].Expression.ResultUsage().Type
	one, err := sqltype.Integer(typ, 1)
	if err != nil {
		t.Fatal(err)
	}
	two, err := sqltype.Integer(typ, 2)
	if err != nil {
		t.Fatal(err)
	}
	values := []sqltype.Value{sqltype.Null(typ), one, sqltype.Null(typ), one, sqltype.Null(typ), two, two, one, one, one}
	for _, tc := range []struct{ a, b, want int }{
		{0, 1, 0}, {0, 2, -1}, {2, 0, 1}, {0, 3, -1}, {3, 4, -1}, {4, 3, 1},
	} {
		got, err := exec.CompareWindowRows(context.Background(), keys, values, tc.a, tc.b, sqltype.InputEnvironment{})
		if err != nil || got != tc.want {
			t.Fatal(tc, got, err)
		}
	}
	got, err := exec.CompareWindowRows(context.Background(), nil, nil, 0, 4, sqltype.InputEnvironment{})
	if err != nil || got != 0 {
		t.Fatal("orderless partition must be peers", got, err)
	}
}

func TestQueryWindowExcludeLiteralCapture(t *testing.T) {
	sql := "SELECT sum(v+1) OVER(ROWS CURRENT ROW EXCLUDE TIES) FROM t"
	e := engine.New()
	query, source := enginetest.QueryFixture(t, e, sql)
	defer source.Close()
	op, done, err := enginetest.Operation(e, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	binder := core.NewExpressionBinder(context.Background(), e, sqltype.InputEnvironment{}, op, nil)
	project := query.Root.(*plan.ProjectNode)
	window := project.Child.(*plan.WindowNode)
	binder.Grouping.WindowCalls = append([]plan.WindowCall(nil), window.Calls...)
	binder.Grouping.WindowCalls[0].Spec = window.Specs[0]
	raw := enginetest.Statement(t, sql).(*parser.Select).Targets[0]
	if err := binder.CaptureViewLiterals(raw, project.Expressions[0], analyze.ViewTargetLiteral, 0); err != nil {
		t.Fatal(err)
	}
	if len(binder.Capture.Literals) != 1 || len(binder.Capture.Columns) != 1 {
		t.Fatal("SUM argument children not captured", binder.Capture.Literals, binder.Capture.Columns)
	}
	for _, literal := range binder.Capture.Literals {
		value, err := literal.Eval(&exec.Context{EvalStatement: exec.EvalStatement{Context: context.Background()}})
		n, integerErr := value.Integer()
		if err != nil || integerErr != nil || n != 1 {
			t.Fatal(value, err, integerErr)
		}
	}
}

func TestQueryWindowExcludeDomainRemap(t *testing.T) {
	e := engine.New()
	enginetest.Run(t, e, "CREATE DOMAIN exclude_arg AS INT")
	enginetest.Run(t, e, "CREATE TABLE t(id INT)")
	ast := enginetest.Statement(t, "SELECT sum(id::exclude_arg) OVER(ROWS CURRENT ROW EXCLUDE GROUP) FROM t")
	ref := enginetest.RoleTableRef(t, e, "t")
	op, done := enginetest.RoleOperation(t, e, "postgres")
	defer done()
	e.Mu.Lock()
	auth, err := e.AuthorizationLocked(op)
	if err != nil {
		e.Mu.Unlock()
		t.Fatal(err)
	}
	description, err := core.Describe(op.Ctx, e.AnalysisHost(op), ast, auth, ref, sqltype.InputEnvironment{}, nil, nil)
	e.Mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	root := description.Query.Root
	original := root.(*plan.ProjectNode).Child.(*plan.WindowNode)
	var domain *sqltype.Descriptor
	plan.WalkExpression(original.Calls[0].Argument, func(expr expr.Expr) {
		if expr.ResultUsage().Type.IsDomain() {
			domain = expr.ResultUsage().Type
		}
	})
	if domain == nil {
		t.Fatal("missing coerced SUM domain child")
	}
	types := make(map[sqltype.ID]*sqltype.Descriptor)
	for _, typ := range sqltype.Builtins() {
		types[typ.ID()] = typ
	}
	types[domain.ID()], err = sqltype.Domain(domain.ID(), domain.DiagnosticName(), domain.SQLName(), types[domain.DomainBase().Type.ID()].Usage())
	if err != nil {
		t.Fatal(err)
	}
	lookup := func(old *sqltype.Descriptor) *sqltype.Descriptor { return types[old.ID()] }
	mapped, err := stored.RemapViewQuery(engine.New().CatalogRead(), root, func(ref ids.ObjectRef) ids.ObjectRef { ref.Address.ObjectID += 100; return ref }, lookup)
	if err != nil {
		t.Fatal(err)
	}
	next := mapped.(*plan.ProjectNode).Child.(*plan.WindowNode)
	var mappedDomain *sqltype.Descriptor
	plan.WalkExpression(next.Calls[0].Argument, func(expr expr.Expr) {
		if expr.ResultUsage().Type.IsDomain() {
			mappedDomain = expr.ResultUsage().Type
		}
	})
	if mappedDomain != types[domain.ID()] || mappedDomain == domain || !analyze.QueryDescriptorsChanged(root, lookup) || analyze.QueryDescriptorsChanged(mapped, lookup) || next.Specs[0].Frame.Exclusion != parser.ExcludeGroup {
		t.Fatal("SUM domain ownership", domain, mappedDomain)
	}
}
