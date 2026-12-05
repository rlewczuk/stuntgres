package stored

import (
	"testing"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

func TestRoutineFormalRemapBoundary(t *testing.T) {
	var scalar, array *sqltype.Descriptor
	for _, descriptor := range sqltype.Builtins() {
		switch descriptor.ID() {
		case sqltype.Int4:
			scalar = descriptor
		case 1007:
			array = descriptor
		}
	}
	if scalar == nil || array == nil {
		t.Fatal("missing integer test descriptors")
	}
	formal := plan.ParameterExpr{Info: expr.Info{Usage: scalar.Usage()}, Number: 1}
	nested := plan.ArrayExpr{Info: expr.Info{Usage: array.Usage()}, Elements: []expr.Expr{formal}}
	for _, node := range []expr.Expr{formal, nested} {
		if _, err := RemapExpression(node, nil, nil); err == nil {
			t.Fatal("generic expression admitted runtime parameter")
		}
		if _, err := RemapScalar(node, nil, ScalarRemap{}); err == nil {
			t.Fatal("generic scalar admitted runtime parameter")
		}
		if _, err := RemapScalar(node, nil, ScalarRemap{RoutineFormals: 1}); err != nil {
			t.Fatal("closed routine formal rejected", err)
		}
	}
	mapped, err := RemapScalar(nested, nil, ScalarRemap{RoutineFormals: 1})
	if err != nil {
		t.Fatal(err)
	}
	retained := mapped.(plan.ArrayExpr).Elements[0].(plan.ParameterExpr)
	if retained.Number != formal.Number || retained.ResultUsage() != formal.ResultUsage() {
		t.Fatal("formal identity/usage changed", retained)
	}
	for _, number := range []int{0, 2} {
		invalid := formal
		invalid.Number = number
		if _, err := RemapScalar(invalid, nil, ScalarRemap{RoutineFormals: 1}); err == nil {
			t.Fatal("out-of-frame formal admitted", number)
		}
	}
	if _, err := RemapScalar(formal, nil, ScalarRemap{RoutineFormals: 0}); err == nil {
		t.Fatal("empty formal namespace admitted parameter")
	}
	untyped := formal
	untyped.Usage = sqltype.Usage{}
	if _, err := RemapScalar(untyped, nil, ScalarRemap{RoutineFormals: 1}); err == nil {
		t.Fatal("untyped formal admitted")
	}
}
