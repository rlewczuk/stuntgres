package binder_test

import (
	"context"
	"errors"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func subqueryTestInteger(t *testing.T, typ *sqltype.Descriptor, n int64) sqltype.Value {
	t.Helper()
	value, err := sqltype.Integer(typ, n)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func subqueryTestExpression(t *testing.T, e *core.Engine, q *plan.Query, kind parser.SubqueryKind) plan.SubqueryExpr {
	t.Helper()
	typ, ok := e.CatalogRead().LookupType(sqltype.Bool)
	if !ok {
		t.Fatal("missing BOOL descriptor")
	}
	usage := typ.Usage()
	if kind == parser.SubqueryScalar {
		usage = q.Root.Schema()[0].Usage
	}
	return plan.SubqueryExpr{Info: expr.Info{Usage: usage}, Kind: kind, QueryPlan: q, PresenceOnly: kind == parser.SubqueryExists && analyze.CanSimplifyExists(q)}
}

// Replace an actual scheduler-owned target rather than mocking a query result.
func subqueryTestTarget(t *testing.T, project *plan.ProjectNode, replacement expr.Expr) {
	t.Helper()
	for node := project.Child; node != nil; {
		switch n := node.(type) {
		case *plan.EvaluationNode:
			if len(n.Expressions) > 0 {
				n.Expressions[0] = replacement
				return
			}
		case *plan.SortNode:
			if len(n.Outputs) > 0 {
				n.Outputs[0] = replacement
				return
			}
		}
		left, right := plan.QueryInputs(node)
		if right != nil {
			t.Fatal("target scheduler crossed a join")
		}
		node = left
	}
	if len(project.Expressions) == 0 {
		t.Fatal("missing target")
	}
	project.Expressions[0] = replacement
}

func TestQuerySubqueryFrames(t *testing.T) {
	_, q, source := queryJoinsFixture(t, "SELECT (SELECT (SELECT a.k)) FROM a")
	rows, count, err := exec.Finalize(context.Background(), q.Root, source, nil)
	if err != nil || count != 4 {
		t.Fatal("grandparent query cardinality", count, err)
	}
	defer rows.Close()
	scratch := make([]sqltype.Value, 1)
	for _, want := range []struct {
		value int64
		null  bool
	}{{1, false}, {1, false}, {0, true}, {2, false}} {
		present, err := rows.Next(context.Background(), scratch)
		got, _ := scratch[0].Integer()
		if !present || err != nil || scratch[0].IsNull() != want.null || !want.null && got != want.value {
			t.Fatal("wrong lexical frame result", scratch[0], present, err)
		}
	}
	if present, err := rows.Next(context.Background(), scratch); present || err != nil {
		t.Fatal("grandparent query did not end", present, err)
	}
	binder := analyze.Binder{Query: analyze.QueryScopeState{Namespace: &analyze.QueryNamespace{}, Frame: 7}, Clause: analyze.ClauseState{AggregateClause: "RETURNING"}}
	original := binder.Query.Namespace
	restore := binder.EnterQuery(false)
	if binder.Query.Namespace != nil || binder.Query.FrameID() == 7 || len(binder.Query.Scopes) != 1 {
		t.Fatal("scope entry")
	}
	restore()
	if binder.Query.Namespace != original || binder.Query.FrameID() != 7 || binder.Clause.AggregateClause != "RETURNING" || len(binder.Query.Scopes) != 0 {
		t.Fatal("scope restoration")
	}
}

func TestQuerySubqueryManifest(t *testing.T) {
	e := engine.New()
	for _, sql := range []string{"CREATE TABLE a(k INT)", "CREATE TABLE b(k INT)", "CREATE TABLE c(k INT)"} {
		enginetest.Run(t, e, sql)
	}
	op, done, err := enginetest.Operation(e, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	scope, err := e.StartStatement(op)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := scope.Finish(nil); err != nil {
			t.Error(err)
		}
	}()
	ast := enginetest.Statement(t, "SELECT (SELECT b.k FROM b) FROM a WHERE EXISTS(SELECT c.k FROM c FOR UPDATE)")
	if _, err = scope.Describe(ast); err != nil {
		t.Fatal(err)
	}
	e.Mu.Lock()
	auth, err := e.AuthorizationLocked(op)
	var bound analyze.Binding
	if err == nil {
		bound, err = core.Describe(op.Ctx, e.AnalysisHost(op), ast, auth, scope.LockedRef, scope.Input, nil, &scope.QueryLockAdmission)
	}
	e.Mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if len(bound.QuerySources) != 3 {
		t.Fatal("missing admitted occurrence", len(bound.QuerySources))
	}
	if err = scope.ValidateQuerySources(bound.QuerySources); err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"a", "b", "c"} {
		if bound.QuerySources[i].Relation.Name() != name {
			t.Fatal(i, bound.QuerySources[i].Relation.Name())
		}
	}
	if bound.QuerySources[0].Mark.Mode != 0 || bound.QuerySources[1].Mark.Mode != 0 || bound.QuerySources[2].Mark.Mode == 0 {
		t.Fatal("row marks leaked across query boundaries")
	}
	changed := append([]exec.Leaf(nil), bound.QuerySources...)
	changed[0], changed[1] = changed[1], changed[0]
	if err = scope.ValidateQuerySources(changed); err != ids.ErrCatalogReplaced {
		t.Fatal("reordered admission accepted", err)
	}
	changed = append([]exec.Leaf(nil), bound.QuerySources...)
	changed[2].Mark = plan.RowMark{}
	if err = scope.ValidateQuerySources(changed); err != ids.ErrCatalogReplaced {
		t.Fatal("weakened row mark admitted", err)
	}
	if err = scope.ValidateQuerySources(bound.QuerySources[:2]); err != ids.ErrCatalogReplaced {
		t.Fatal("omitted occurrence admitted", err)
	}
}

func TestQuerySubqueryAggregateOwnership(t *testing.T) {
	for _, tc := range []struct {
		sql   string
		rows  int
		value int64
	}{
		{"SELECT count((SELECT count(b.k) FROM b)) FROM a", 1, 4},
		{"SELECT (SELECT (SELECT count((SELECT a.k)))) FROM a", 1, 3},
		{"SELECT (SELECT (SELECT count((SELECT b.k))) FROM b) FROM a", 4, 3},
	} {
		t.Run(tc.sql, func(t *testing.T) {
			_, q, source := queryJoinsFixture(t, tc.sql)
			rows, count, err := exec.Finalize(context.Background(), q.Root, source, nil)
			if err != nil || count != tc.rows {
				t.Fatal("aggregate ownership cardinality", count, err)
			}
			defer rows.Close()
			scratch := make([]sqltype.Value, 1)
			for range tc.rows {
				present, err := rows.Next(context.Background(), scratch)
				got, valueErr := scratch[0].Integer()
				if !present || err != nil || valueErr != nil || got != tc.value {
					t.Fatal("aggregate ownership result", scratch[0], present, err, valueErr)
				}
			}
			if present, err := rows.Next(context.Background(), scratch); present || err != nil {
				t.Fatal("aggregate ownership query did not end", present, err)
			}
		})
	}
	t.Run("same owner across sublink", func(t *testing.T) {
		e := engine.New()
		enginetest.Run(t, e, "CREATE TABLE a(k INT)")
		binder := enginetest.ExpressionBinder(t, context.Background(), e, sqltype.InputEnvironment{}, nil)
		sql := "SELECT count((SELECT count(a.k))) FROM a"
		e.Mu.Lock()
		auth, err := e.AuthorizationLocked(binderOperation(binder))
		binder.Query.Auth = &auth
		if err == nil {
			_, err = binder.BindSelect(enginetest.Statement(t, sql).(*parser.Select), false)
		}
		e.Mu.Unlock()
		var diagnostic *sqlstate.Error
		if !errors.As(err, &diagnostic) || diagnostic.Code != "42803" || diagnostic.Message != "aggregate function calls cannot be nested" {
			t.Fatal(err)
		}
	})
}

func TestQuerySubqueryDMLFrameRestoration(t *testing.T) {
	for _, sql := range []string{"SELECT 1", "SELECT missing"} {
		t.Run(sql, func(t *testing.T) {
			e := engine.New()
			enginetest.Run(t, e, "CREATE TABLE target(k INT)")
			enginetest.Run(t, e, "INSERT INTO target VALUES(77)")
			b := enginetest.ExpressionBinder(t, context.Background(), e, sqltype.InputEnvironment{}, nil)
			b.Target.Ref = enginetest.RoleTableRef(t, e, "target")
			b.Target.Relation = e.CatalogRead().MustRelation(b.Target.Ref.Address)
			b.Target.Name = "target"
			e.Mu.Lock()
			auth, authErr := e.AuthorizationLocked(binderOperation(b))
			e.Mu.Unlock()
			if authErr != nil {
				t.Fatal(authErr)
			}
			b.Query.Auth = &auth
			b.Params.UpdateParameters = true
			b.Clause.AggregateClause = "RETURNING"
			_, err := b.BindSelect(enginetest.Statement(t, sql).(*parser.Select), false)
			if (sql == "SELECT missing") != (err != nil) {
				t.Fatal(err)
			}
			if b.Query.Namespace != nil || b.Query.Frame != 0 || b.Clause.AggregateClause != "RETURNING" || len(b.Query.Scopes) != 0 {
				t.Fatal("synthesized ancestor leaked after binding", err)
			}
			if b.Target.Relation.Name() != "target" {
				t.Fatal("target relation changed")
			}
		})
	}
}

func TestQuerySubqueryViewRemap(t *testing.T) {
	e, q, _ := queryJoinsFixture(t, "SELECT EXISTS(SELECT (SELECT b.k FROM b) FROM a ORDER BY k LIMIT 1)")
	before, syntax := analyze.CollectQueryFrames(q.Root)
	integer, ok := e.CatalogRead().LookupType(sqltype.Int4)
	if !ok {
		t.Fatal("missing INT4")
	}
	replacement := *integer
	types := func(typ *sqltype.Descriptor) *sqltype.Descriptor {
		if typ == integer {
			return &replacement
		}
		return typ
	}
	refs := func(ref ids.ObjectRef) ids.ObjectRef { ref.Address.ObjectID += 100; return ref }
	if !analyze.QueryDescriptorsChanged(q.Root, types) {
		t.Fatal("nested type change invisible")
	}
	mapped, err := stored.RemapViewQuery(engine.New().CatalogRead(), q.Root, refs, types)
	if err != nil {
		t.Fatal(err)
	}
	after, queries := analyze.CollectQueryFrames(mapped)
	if len(after) != len(before) || len(queries) != len(syntax) {
		t.Fatal("remapping dropped analyzed ignored targets")
	}
	for frame, old := range before {
		project := after[frame]
		if project == nil || project == old || project.Syntax != old.Syntax {
			t.Fatal("frame identity or immutability lost", frame)
		}
		for i, column := range old.Schema() {
			if project.Schema()[i].Usage.Type != types(column.Usage.Type) {
				t.Fatal("nested output type not retagged", frame, i)
			}
		}
	}
	if analyze.QueryDescriptorsChanged(mapped, types) {
		t.Fatal("remap retained old nested descriptors")
	}
	if !analyze.QueryDescriptorsChanged(q.Root, types) {
		t.Fatal("remapping mutated the original analyzed query")
	}
	originalRefs := make(map[int]ids.ObjectRef)
	capture := true
	var walk func(plan.Node)
	walk = func(node plan.Node) {
		if n, ok := node.(*plan.SourceNode); ok {
			if capture {
				originalRefs[n.Occurrence] = n.Ref
			} else {
				old, found := originalRefs[n.Occurrence]
				if !found || n.Ref != refs(old) {
					t.Fatal("nested physical identity not remapped", n.Occurrence, n.Ref)
				}
			}
		}
		left, right := plan.QueryInputs(node)
		if left != nil {
			walk(left)
		}
		if right != nil {
			walk(right)
		}
		plan.QueryExpressions(node, func(bound expr.Expr) {
			plan.WalkExpression(bound, func(expr expr.Expr) {
				if child, ok := expr.(plan.SubqueryExpr); ok {
					walk(child.QueryPlan.Root)
				}
			})
		})
	}
	walk(q.Root)
	capture = false
	walk(mapped)
}

func TestQuerySubqueryDerivedDuplicateSchema(t *testing.T) {
	_, q, _ := queryJoinsFixture(t, "SELECT d.* FROM (SELECT 1 AS x,2 AS x)d")
	schema := q.Root.Schema()
	if len(schema) != 2 || schema[0].Name != "x" || schema[1].Name != "x" || schema[0].Usage.Type.ID() != sqltype.Int4 || schema[1].Usage.Type.ID() != sqltype.Int4 {
		t.Fatal("derived positional names/types changed", schema)
	}
	frames, _ := analyze.CollectQueryFrames(q.Root)
	for frame, project := range frames {
		if frame != q.Root.(*plan.ProjectNode).Frame {
			if project.Schema()[0].Name != "x" || project.Schema()[1].Name != "x" {
				t.Fatal("child names changed", project.Schema())
			}
		}
	}
}

func TestQuerySubqueryAuthorization(t *testing.T) {
	e := engine.New()
	op, done := enginetest.RoleOperation(t, e, "postgres")
	defer done()
	for _, sql := range []string{"CREATE USER subquery_reader", "CREATE TABLE o(id INT)", "CREATE TABLE c(k INT,v INT)"} {
		enginetest.RoleExecute(t, e, op, sql)
	}
	reader, _ := e.Roles().Lookup("subquery_reader")
	grantor := e.RoleStore.Published.Root.Read(authorization.PrincipalRef{}).LookupRef("postgres")
	outer, child := enginetest.RoleTableRef(t, e, "o"), enginetest.RoleTableRef(t, e, "c")
	grant := func(ref ids.ObjectRef, rights authorization.Privileges) {
		t.Helper()
		if err := enginetest.SetObjectACL(e, context.Background(), ref, authorization.ACLValue{Explicit: true, Entries: []authorization.ACLEntry{{Grantor: grantor, Grantee: authorization.ACLGrantee{Role: reader.Ref}, Privileges: rights}}}); err != nil {
			t.Fatal(err)
		}
	}
	grant(outer, authorization.SelectPrivilege)
	grant(child, 0)
	key, value := child, child
	key.Address.SubID = 1
	value.Address.SubID = 2
	grant(key, authorization.SelectPrivilege)
	enginetest.RoleExecute(t, e, op, "SET SESSION AUTHORIZATION subquery_reader")
	ast := enginetest.Statement(t, "SELECT EXISTS(SELECT c.v FROM c WHERE c.k=o.id) FROM o WHERE FALSE")
	e.Mu.Lock()
	auth, err := e.AuthorizationLocked(op)
	var bound analyze.Binding
	if err == nil {
		bound, err = core.Describe(op.Ctx, e.AnalysisHost(op), ast, auth, outer, sqltype.InputEnvironment{}, nil, nil)
	}
	e.Mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	check := func(denied bool) {
		t.Helper()
		e.Mu.Lock()
		current, err := e.AuthorizationLocked(op)
		if err == nil {
			err = analyze.CheckBinding(current, bound, ast)
		}
		e.Mu.Unlock()
		var diagnostic *sqlstate.Error
		if denied {
			want := sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42501", Message: "permission denied for table c"}
			if !errors.As(err, &diagnostic) || *diagnostic != want {
				t.Fatal("unused/empty child escaped column ACL", err)
			}
		} else if err != nil {
			t.Fatal(err)
		}
	}
	check(true)
	grant(value, authorization.SelectPrivilege)
	check(false)
	grant(value, 0)
	check(true)
}

// binderOperation and binderEngine read a binder's host state in tests.
func binderOperation(b *analyze.Binder) *session.Operation { return b.Host.(*core.BindingHost).Op }
