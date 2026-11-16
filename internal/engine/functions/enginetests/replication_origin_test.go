package enginetests_test

import (
	"reflect"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
	"testing"

	"stuntgres/internal/engine/routine"
)

func TestReplicationOriginStateBindingProtocol(t *testing.T) {
	e, op, scope := strictNullUnitFixture(t)
	calls := []string{"pg_replication_origin_create(NULL::text)", "pg_replication_origin_drop(NULL::text)", "pg_replication_origin_oid(NULL::text)", "pg_replication_origin_advance(NULL::text,'0/1')", "pg_replication_origin_progress(NULL::text,true)"}
	for i, call := range calls {
		node, _, evaluation := strictNullUnitBind(t, e, op, scope, call)
		n := node.(functions.ReplicationOrigin)
		before := n
		result := []sqltype.ID{sqltype.Oid, sqltype.Void, sqltype.Oid, sqltype.Void, sqltype.PgLSN}[i]
		oid := []ids.OID{6003, 6004, 6005, 6012, 6013}[i]
		procedure, err := routine.ExpressionRoutineDescriptor(n)
		if err != nil || procedure.Address().ObjectID != oid || n.Kind != functions.ReplicationOriginKind(i) || n.ResultUsage().Type.ID() != result || n.Validate() != nil || n.PlanningFold() != expr.FoldNever || n.PreflightFold() != expr.PreflightKeep {
			t.Fatal(n, procedure, err)
		}
		volatility := expr.Volatile
		if i == 2 {
			volatility = expr.Stable
		}
		if n.IntrinsicVolatility() != volatility {
			t.Fatal("volatility", n)
		}
		value, err := n.Eval(&evaluation)
		if err != nil || !value.IsNull() || value.Type() != n.Usage.Type {
			t.Fatal("strict typed NULL", value, err)
		}
		children := n.Children()
		saved := append([]expr.Expr(nil), children...)
		children[0] = nil
		if n.Args[0] == nil {
			t.Fatal("children borrowed recipe backing")
		}
		rebuilt, err := n.Rebuild(n.Info, saved)
		if err != nil {
			t.Fatal(err)
		}
		next := rebuilt.(functions.ReplicationOrigin)
		if next.Args != n.Args || next.RoutineReference != n.RoutineReference || next.Occurrence != n.Occurrence || !reflect.DeepEqual(n, before) {
			t.Fatal("reconstruction changed authority or original")
		}
		rendering, err := next.Render()
		if err != nil || rendering.Name != n.Kind.Name() || len(rendering.Args) != int(n.Arity) {
			t.Fatal(rendering, err)
		}
		for _, arg := range rendering.Args {
			if arg.Label != "" {
				t.Fatal("invented callable names")
			}
		}
		capture, matched, err := next.Written(expr.WrittenFunction)
		if err != nil || !matched || capture.Count != int(n.Arity) || !capture.Indexed {
			t.Fatal(capture, err)
		}
		for j := range int(n.Arity) {
			child, err := next.WrittenOperand(j)
			if err != nil || child != saved[j] {
				t.Fatal("capture ownership", child, err)
			}
		}
		if _, err := next.WrittenOperand(-1); err == nil {
			t.Fatal("negative operand admitted")
		}
		if _, err := next.WrittenOperand(int(n.Arity)); err == nil {
			t.Fatal("extra operand admitted")
		}
		if _, err := n.Rebuild(n.Info, nil); err == nil {
			t.Fatal("missing children admitted")
		}
		bad := n
		bad.Kind = 255
		if bad.Validate() == nil {
			t.Fatal("invalid kind admitted")
		}
		bad = n
		bad.Arity++
		if bad.Validate() == nil {
			t.Fatal("invalid arity admitted")
		}
		bad = n
		bad.Args[0] = nil
		if bad.Validate() == nil {
			t.Fatal("missing operand admitted")
		}
		if n.Arity == 1 {
			bad = n
			bad.Args[1] = n.Args[0]
			if bad.Validate() == nil {
				t.Fatal("unused operand admitted")
			}
		}
		info := n.Info
		info.Usage = e.CatalogRead().MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: 23}).SQLType.Usage()
		if _, err := n.Rebuild(info, saved); err == nil {
			t.Fatal("wrong result admitted")
		}
		if !n.SameGroup(next, func(a, b expr.Expr) bool { return a == b }, false) {
			t.Fatal("same recipe group differs")
		}
	}
}

func TestReplicationOriginSessionBindingProtocol(t *testing.T) {
	e, op, scope := strictNullUnitFixture(t)
	calls := []string{
		"pg_replication_origin_session_setup(NULL::text)",
		"pg_replication_origin_session_reset()",
		"pg_replication_origin_session_is_setup()",
		"pg_replication_origin_session_progress(NULL::boolean)",
		"pg_replication_origin_xact_setup(NULL::pg_lsn,'2022-03-04+00'::timestamptz)",
		"pg_replication_origin_xact_reset()",
	}
	for i, call := range calls {
		node, _, evaluation := strictNullUnitBind(t, e, op, scope, call)
		n := node.(functions.ReplicationOrigin)
		before := n
		procedure, err := routine.ExpressionRoutineDescriptor(n)
		result := []sqltype.ID{sqltype.Void, sqltype.Void, sqltype.Bool, sqltype.PgLSN, sqltype.Void, sqltype.Void}[i]
		if err != nil || procedure.Address().ObjectID != ids.OID(6006+i) || n.Kind != functions.ReplicationOriginSessionSetup+functions.ReplicationOriginKind(i) || n.Validate() != nil || n.Usage.Type.ID() != result {
			t.Fatal("released declaration", n, procedure, err)
		}
		if n.IntrinsicVolatility() != expr.Volatile || n.PlanningFold() != expr.FoldNever || n.PreflightFold() != expr.PreflightKeep {
			t.Fatal("session recipe folded")
		}
		children := n.Children()
		saved := append([]expr.Expr(nil), children...)
		if n.Arity != 0 {
			children[0] = nil
			if n.Args[0] == nil {
				t.Fatal("children borrowed recipe backing")
			}
			value, err := n.Eval(&evaluation)
			if err != nil || !value.IsNull() || value.Type() != n.Usage.Type {
				t.Fatal("strict typed NULL", value, err)
			}
		}
		rebuilt, err := n.Rebuild(n.Info, saved)
		if err != nil || !reflect.DeepEqual(before, n) || !reflect.DeepEqual(rebuilt, n) {
			t.Fatal("immutable reconstruction", rebuilt, err)
		}
		capture, matched, err := n.Written(expr.WrittenFunction)
		if err != nil || !matched || capture.Count != int(n.Arity) || !capture.Indexed {
			t.Fatal("capture", capture, err)
		}
		rendering, err := n.Render()
		if err != nil || rendering.Name != originSessionProtocolName(i) || len(rendering.Args) != len(saved) {
			t.Fatal("render", rendering, err)
		}
		if _, err := n.WrittenOperand(int(n.Arity)); err == nil {
			t.Fatal("extra capture operand")
		}
		bad := n
		bad.Arity++
		if bad.Validate() == nil {
			t.Fatal("invalid arity")
		}
	}
}

func originSessionProtocolName(i int) string {
	return []string{"pg_replication_origin_session_setup", "pg_replication_origin_session_reset", "pg_replication_origin_session_is_setup", "pg_replication_origin_session_progress", "pg_replication_origin_xact_setup", "pg_replication_origin_xact_reset"}[i]
}
