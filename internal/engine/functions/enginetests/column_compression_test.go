package enginetests_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func TestColumnStorageInquiryProtocol(t *testing.T) {
	e, op, scope := strictNullUnitFixture(t)
	for _, spec := range []struct { name string; oid uint32; result sqltype.ID }{
		{"pg_column_size", 1269, sqltype.Int4},
		{"pg_column_compression", 2121, sqltype.Text},
		{"pg_column_toast_chunk_id", 6316, sqltype.Oid},
	} {
	for _, operand := range []string{"$1::text", "$1::integer", "'short'", "'short'::text", "NULL", "NULL::text"} {
		t.Run(spec.name+"/"+operand, func(t *testing.T) {
			node, binder, evaluation := strictNullUnitBind(t, e, op, scope, "pg_catalog."+spec.name+"("+operand+")")
			n := node.(functions.ColumnStorageInquiry)
			arg := n.Children()[0]
			declaration, err := routine.ExpressionRoutineDescriptor(n)
			if err != nil || declaration == nil || declaration.Builtin == nil { t.Fatal("selected declaration", declaration, err) }
			d := declaration.Builtin
			if uint32(d.Identity.ID) != spec.oid || d.Identity.Namespace != 11 || d.Identity.Name != spec.name || d.Identity.Signature != "2276" || sqltype.ID(d.Result) != spec.result || !d.Strict || d.Volatility != expr.Stable || d.Parallel != 's' || d.ReturnsSet || d.Providers != functions.CatalogRoutineProvider { t.Fatal("released identity and actual provider", d) }
			if declaration.Display.Language != catalog.InternalRoutineLanguage || declaration.Display.Source != spec.name || declaration.Cost != 1 { t.Fatal("released display and cost", declaration.Display, declaration.Cost) }
			if n.Validate() != nil || n.IntrinsicVolatility() != expr.Stable || n.PlanningFold() != expr.FoldNever || n.PreflightFold() != expr.PreflightChildren || n.ResultUsage().Type.ID() != spec.result { t.Fatal("immutable typed protocol", n) }
			if len(n.Children()) != 1 || arg == nil { t.Fatal("single operand", n.Children()) }
			original := n
			info := n.Info
			info.Occurrence++
			rebuilt, err := n.Rebuild(info, n.Children())
			if err != nil { t.Fatal(err) }
			next := rebuilt.(functions.ColumnStorageInquiry)
			if next.Info != info || next.RoutineReference != n.RoutineReference || !reflect.DeepEqual(next.Children(), n.Children()) || !reflect.DeepEqual(n, original) { t.Fatal("reconstruction changed owned recipe or authority") }
			if !n.SameGroup(next, func(a, b expr.Expr) bool { return reflect.DeepEqual(a, b) }, true) { t.Fatal("reconstructed grouping") }
			for _, children := range [][]expr.Expr{nil, {arg, arg}, {nil}} {
				if _, err := n.Rebuild(n.Info, children); err == nil { t.Fatal("malformed children accepted", children) }
			}
			bad := n
			bad.Usage.Type, _ = e.CatalogRead().LookupType(sqltype.Bool)
			if bad.Validate() == nil { t.Fatal("changed result accepted") }
			if _, err := n.Rebuild(bad.Info, n.Children()); err == nil { t.Fatal("changed reconstruction accepted") }
			if _, err := bad.Render(); err == nil { t.Fatal("invalid recipe rendered") }
			render, err := n.Render()
			if err != nil || render.Name != spec.name || len(render.Inputs) != 1 || !reflect.DeepEqual(render.Inputs[0], arg) { t.Fatal("ordinary renderer", render, err) }
			if operand == "'short'" || operand == "NULL" { if render.Form != expr.FormTemplate { t.Fatal("lost authenticated UNKNOWN spelling") } } else if render.Form != expr.FormCall { t.Fatal("changed typed rendering") }
			capture, ok, err := n.Written(expr.WrittenFunction)
			if err != nil || !ok || capture.Count != 1 || capture.Check(n, 1) != nil { t.Fatal("function capture", capture, err) }
			if _, ok, err := n.Written(expr.WrittenOperator); err != nil || ok { t.Fatal("operator capture", ok, err) }
			retagged, changed, err := stored.RetagTypes(e.CatalogRead(), n, func(d *sqltype.Descriptor) *sqltype.Descriptor { return d })
			if err != nil || changed || !reflect.DeepEqual(retagged, n) { t.Fatal("identity retag changed recipe/provenance", retagged, err) }
			retaggedWrapper, ok := retagged.(functions.ColumnStorageInquiry)
			if !ok { t.Fatal("retag leaked non-wrapper node", reflect.TypeOf(retagged)) }
			if operand == "$1::text" || operand == "$1::integer" {
				typ := binder.Params.Parameters[1].Type
				if arg.ResultUsage().Type != typ { t.Fatal("any formal coerced concrete input", arg.ResultUsage(), typ) }
				evaluation.Parameters = []sqltype.Value{sqltype.Null(typ)}
				value, err := n.Eval(&evaluation)
				if err != nil || !value.IsNull() || value.Type() != n.Usage.Type { t.Fatal("strict typed NULL", value, err) }
				if typ.ID() == sqltype.Text { evaluation.Parameters[0] = sqltype.String(typ, "short") } else { evaluation.Parameters[0], err = sqltype.Integer(typ, 7); if err != nil { t.Fatal(err) } }
			}
			for _, candidate := range []functions.ColumnStorageInquiry{n, next, retaggedWrapper} {
				value, err := candidate.Eval(&evaluation)
				if err != nil || value.Type() != n.Usage.Type { t.Fatal("owned result", value, err) }
				if operand == "NULL" || operand == "NULL::text" || spec.result != sqltype.Int4 {
					if !value.IsNull() { t.Fatal("strict or absent representation facts", value) }
				} else {
					want := int64(9)
					if operand == "'short'" { want = 6 }; if operand == "$1::integer" { want = 4 }
					got, err := value.Integer(); if err != nil || got != want { t.Fatal("datum size", got, want, err) }
				}
			}
			planned, _, err := exec.PreflightCoercionsWithPolicy(&evaluation, n, true)
			if err != nil { t.Fatal("preflight failed", err) }
			if operand == "NULL" || operand == "NULL::text" {
				lit, ok := planned.(plan.LiteralExpr)
				if !ok || !lit.Value.IsNull() || lit.Value.Type() != n.Usage.Type { t.Fatal("strict literal NULL preflight", planned) }
			} else if reflect.TypeOf(planned) != reflect.TypeOf(n) {
				t.Fatal("preflight demanded inspector", planned, err)
			}
			ctx, cancel := context.WithCancel(context.Background()); cancel(); evaluation.Context = ctx
			if _, err := n.Eval(&evaluation); !errors.Is(err, context.Canceled) { t.Fatal("ordinary cancellation", err) }
			if !reflect.DeepEqual(n, original) { t.Fatal("evaluation mutated immutable recipe") }
		})
	}
		node, _, evaluation := strictNullUnitBind(t, e, op, scope, spec.name+"(1/0)")
		child := node.(functions.ColumnStorageInquiry).Children()[0]
		_, expected := child.Eval(&evaluation)
		_, actual := node.Eval(&evaluation)
		if expected == nil || !reflect.DeepEqual(actual, expected) { t.Fatal("parent replaced child diagnostic", actual, expected) }
		nullCountUnitDiagnostic(t, actual, sqlstate.Error{Code: "22012", Message: "division by zero"})
	}

	// SameGroup must distinguish storage inquiry kinds and TypeInquiry.
	sizeNode, _, _ := strictNullUnitBind(t, e, op, scope, "pg_catalog.pg_column_size(1::integer)")
	compNode, _, _ := strictNullUnitBind(t, e, op, scope, "pg_catalog.pg_column_compression(1::integer)")
	chunkNode, _, _ := strictNullUnitBind(t, e, op, scope, "pg_catalog.pg_column_toast_chunk_id(1::integer)")
	typeofNode, _, evalCtx := strictNullUnitBind(t, e, op, scope, "pg_catalog.pg_typeof(1::integer)")
	same := func(a, b expr.Expr) bool { return reflect.DeepEqual(a, b) }
	if sizeNode.(functions.ColumnStorageInquiry).SameGroup(compNode, same, true) { t.Fatal("SameGroup collapsed size and compression") }
	if sizeNode.(functions.ColumnStorageInquiry).SameGroup(chunkNode, same, true) { t.Fatal("SameGroup collapsed size and chunk") }
	if compNode.(functions.ColumnStorageInquiry).SameGroup(chunkNode, same, true) { t.Fatal("SameGroup collapsed compression and chunk") }
	if sizeNode.(functions.ColumnStorageInquiry).SameGroup(typeofNode, same, true) { t.Fatal("SameGroup collapsed storage inquiry and pg_typeof") }

	// Shared private machinery must preserve TypeInquiry (pg_typeof, format_type, pg_basetype).
	typeofVal, err := typeofNode.(functions.TypeInquiry).Eval(&evalCtx)
	if err != nil { t.Fatal("pg_typeof regression", err) }
	if oid, err := typeofVal.TypeOID(); err != nil || oid != uint32(sqltype.Int4) { t.Fatal("pg_typeof result", oid, err) }
	formatNode, _, _ := strictNullUnitBind(t, e, op, scope, "pg_catalog.format_type(23::oid, -1)")
	if _, ok := formatNode.(functions.TypeInquiry); !ok { t.Fatal("format_type lost concrete TypeInquiry") }
	baseNode, _, _ := strictNullUnitBind(t, e, op, scope, "pg_catalog.pg_basetype('integer'::regtype)")
	if _, ok := baseNode.(functions.TypeInquiry); !ok { t.Fatal("pg_basetype lost concrete TypeInquiry") }
}
