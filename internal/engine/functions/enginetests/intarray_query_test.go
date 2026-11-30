package enginetests_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func TestIntarrayQueryExpression(t *testing.T) {
	e := engine.New()
	op, done := enginetest.RoleOperation(t, e, "postgres")
	defer done()
	enginetest.RoleExecute(t, e, op, "CREATE EXTENSION intarray")
	view := e.CatalogRead()
	installation := view.MustExtension(view.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: "intarray"})).Installation
	array, _ := view.LookupType(1007)
	query, _ := view.LookupType(sqltype.ID(installation.Members[0].ObjectID))
	boolean, _ := view.LookupType(sqltype.Bool)
	arrayType := parser.TypeName{Name: "integer", ArrayBounds: []int32{-1}}
	queryType := parser.TypeName{Name: "query_int"}
	for _, tc := range []struct {
		name      string
		operation sqltype.IntarrayQueryOperation
		member    uint8
		queryAt   int
	}{{"boolop", sqltype.IntarrayQueryForward, 44, 1}, {"rboolop", sqltype.IntarrayQueryReverse, 45, 0}} {
		t.Run(tc.name, func(t *testing.T) {
			procedure := view.MustProcedure(installation.Members[tc.member])
			formals := [2]*sqltype.Descriptor{array, array}
			formals[tc.queryAt] = query
			typeNames := [2]parser.TypeName{arrayType, arrayType}
			typeNames[tc.queryAt] = queryType
			args := [2]parser.Expr{}
			for i, typ := range typeNames {
				args[i] = parser.CastExpr{Child: parser.LiteralExpr{Value: parser.Value{Kind: parser.NullValue}}, TypeName: typ, Syntax: parser.PostfixCast}
			}
			raw := enginetest.FunctionCall(tc.name, args[:]...)
			e.Mu.Lock()
			auth, err := e.AuthorizationLocked(op)
			if err != nil {
				e.Mu.Unlock()
				t.Fatal(err)
			}
			b := core.NewExpressionBinder(t.Context(), e, sqltype.InputEnvironment{}, op, nil)
			b.Query.Auth, b.Params.NoParameters = &auth, true
			bound, err := b.BindFunctionProvider(raw)
			e.Mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			node, ok := bound.(functions.IntarrayQuery)
			ref := view.Domain().Ref(view.Epoch(), procedure.Address())
			if !ok || node.Operation != tc.operation || node.Member != tc.member || node.RoutineReference != procedure || node.ObjectReference() != ref {
				t.Fatal("wrong installed declaration", bound)
			}
			if node.Formals != formals || node.Usage.Type != boolean || node.Args[0].ResultUsage().Type != formals[0] || node.Args[1].ResultUsage().Type != formals[1] {
				t.Fatal("lost lexical argument order or exact formal/result identity")
			}
			if selected, err := routine.ExpressionRoutineDescriptor(node); err != nil || selected != procedure {
				t.Fatal("wrong opaque routine reference", err)
			}
			if !slices.ContainsFunc(b.Dependencies, func(dep catalog.ExpressionDependency) bool {
				return dep.Ref == ref && dep.Revision == procedure.Revision()
			}) {
				t.Fatal("missing selected dependency")
			}
			for _, rebuild := range []func(expr.Info, []expr.Expr) (expr.Expr, error){node.Rebuild, func(i expr.Info, args []expr.Expr) (expr.Expr, error) { return expr.Substitute(node, i, args) }} {
				next, err := rebuild(node.Info, node.Children())
				if err != nil || !reflect.DeepEqual(next, node) {
					t.Fatal("rebuild lost the immutable recipe", err)
				}
				if _, err := rebuild(node.Info, []expr.Expr{node.Args[1], node.Args[0]}); err == nil {
					t.Fatal("rebuild admitted reversed formal generations")
				}
				if _, err := rebuild(node.Info, []expr.Expr{node.Args[0]}); err == nil {
					t.Fatal("rebuild admitted wrong arity")
				}
			}
			operands := node.ReferenceOperands()
			if operands.Count != 2 || !reflect.DeepEqual(operands.Inline[:2], node.Children()) {
				t.Fatal("reference operands lost lexical order")
			}
			otherRef := ref
			otherRef.Epoch++
			next, err := node.Rereference(operands, otherRef, nil)
			want := node
			want.Ref = otherRef
			if err != nil || !reflect.DeepEqual(next, want) || node.Ref != ref {
				t.Fatal("reference reconstruction lost owned inputs", err)
			}
			if same := func(a, b expr.Expr) bool { return reflect.DeepEqual(a, b) }; !node.SameGroup(node, same, false) || node.SameGroup(next, same, false) {
				t.Fatal("grouping failed to distinguish a changed owned reference")
			}
			for _, kind := range []expr.WrittenKind{expr.WrittenFunction, expr.WrittenOperator} {
				written, ok, err := node.Written(kind)
				if err != nil || !ok || written.Check(node, 2) != nil {
					t.Fatal("missing written operands", err)
				}
				for i := range formals {
					arg, err := written.At(node, i)
					if err != nil || !reflect.DeepEqual(arg, node.Args[i]) {
						t.Fatal("written operands lost lexical order", err)
					}
				}
			}
			render, err := node.Render()
			if err != nil || render.Form != expr.FormCall || render.Name != tc.name || render.Namespace != "public" || !render.Replay.QuoteNamespace || len(render.Args) != 2 {
				t.Fatal("wrong callable rendering", render, err)
			}
			for i, arg := range render.Args {
				if arg.Transport != expr.TransportCast || arg.TransportType != formals[i].Usage() || !reflect.DeepEqual(arg.Expr, node.Args[i]) {
					t.Fatal("rendering lost exact lexical formals")
				}
			}
			mapped, err := sqltype.QueryInt(query.ID(), query.Name(), query.SQLName())
			if err != nil {
				t.Fatal(err)
			}
			children := node.Children()
			children[tc.queryAt] = plan.LiteralExpr{Info: expr.Info{Usage: mapped.Usage()}, Value: sqltype.Null(mapped)}
			if _, err := node.Rebuild(node.Info, children); err == nil {
				t.Fatal("rebuild admitted a different generation with the same query OID")
			}
			remapped, changed, err := node.Retag(node.Info, children, false, expr.Retag{Type: func(d *sqltype.Descriptor) *sqltype.Descriptor {
				if d == query {
					return mapped
				}
				return d
			}})
			want = node
			want.Args[tc.queryAt], want.Formals[tc.queryAt] = children[tc.queryAt], mapped
			if err != nil || !changed || !reflect.DeepEqual(remapped, want) || node.Formals != formals {
				t.Fatal("retag did not replace only the intended exact formal", err)
			}
			bad := node
			bad.Member = 46
			if bad.ValidateStoredProvider() == nil {
				t.Fatal("estimator slot admitted as a predicate")
			}
			if node.IntrinsicVolatility() != expr.Immutable || expr.StrictNull(node) != expr.StrictAfter || expr.PreflightFold(node) != expr.PreflightNullOrEvaluate {
				t.Fatal("wrong immutable strict invocation contract")
			}
			if admitted, set := node.SourceAllowed(); !admitted || set {
				t.Fatal("wrong scalar source contract")
			}
			assertIntarrayQueryNodeEval(t, node, tc.queryAt)
		})
	}
}

func assertIntarrayQueryNodeEval(t *testing.T, node functions.IntarrayQuery, queryAt int) {
	t.Helper()
	for _, populated := range []bool{true, false} {
		texts := [2]string{"{4,1,4,2}", "{4,1,4,2}"}
		texts[queryAt] = "1&2&!3"
		if !populated {
			texts[1-queryAt] = "{NULL}"
		}
		var counts [2]int
		var order []int
		children := [2]expr.Expr{}
		for i, formal := range node.Formals {
			v := sqltype.Null(formal)
			if populated || i != queryAt {
				var err error
				v, err = formal.Input(t.Context(), texts[i], -1)
				if err != nil {
					t.Fatal(err)
				}
			}
			children[i] = intarraySliceOperand{intarrayCountingOperand: intarrayCountingOperand{Info: expr.Info{Usage: formal.Usage()}, Value: v, Calls: &counts[i]}, Index: i, Order: &order}
		}
		counted, err := node.Rebuild(node.Info, children[:])
		if err != nil {
			t.Fatal(err)
		}
		ctx := &intarraySliceEntryContext{Context: &exec.Context{EvalStatement: exec.EvalStatement{Context: t.Context()}}}
		value, err := counted.Eval(ctx)
		if err != nil || value.IsNull() == populated || value.Type() != node.Usage.Type || counts != [2]int{1, 1} || !slices.Equal(order, []int{0, 1}) {
			t.Fatal("wrong result ownership or lexical evaluation", value, err, counts, order)
		}
		if populated {
			if match, err := value.Boolean(); err != nil || !match || ctx.Entries != 1 || ctx.Leaves != 1 || ctx.Reference != node.RoutineReference || ctx.Count != 2 {
				t.Fatal("provider body did not return one matching BOOLEAN", match, err)
			}
		} else if ctx.Entries != 0 || ctx.Leaves != 0 {
			t.Fatal("SQL NULL entered the predicate body")
		}
		if !populated {
			failure := errors.New("second argument failed")
			second := children[1].(intarraySliceOperand)
			second.Failure = failure
			children[1] = second
			counted, err = node.Rebuild(node.Info, children[:])
			if err != nil {
				t.Fatal(err)
			}
			counts, order = [2]int{}, nil
			if _, err := counted.Eval(ctx); !errors.Is(err, failure) || counts != [2]int{1, 1} || !slices.Equal(order, []int{0, 1}) || ctx.Entries != 0 {
				t.Fatal("later argument error lost to strictness", err, counts, order)
			}
			canceled, cancel := context.WithCancel(t.Context())
			cancel()
			ctx.Context.EvalStatement.Context = canceled
			counts, order = [2]int{}, nil
			if _, err := counted.Eval(ctx); !errors.Is(err, context.Canceled) || counts != [2]int{} || ctx.Entries != 0 {
				t.Fatal("canceled context evaluated the operands", err, counts)
			}
		}
	}
}
