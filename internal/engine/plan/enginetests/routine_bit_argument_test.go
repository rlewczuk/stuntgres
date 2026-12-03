package enginetests

import (
	"testing"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/proc"
	"stuntgres/internal/sqltype"
)

func TestSQLRoutineBitArgumentUsage(t *testing.T) {
	builtinBit := func() *sqltype.Descriptor {
		for _, typ := range sqltype.Builtins() {
			if typ.ID() == sqltype.Bit {
				return typ
			}
		}
		t.Fatal("missing fixed BIT descriptor")
		return nil
	}
	bit, foreign := builtinBit(), builtinBit()
	const payload = "10000001"
	for _, tc := range []struct {
		name       string
		actual     *sqltype.Descriptor
		actualMod  int32
		formalMod  int32
		procedural bool
		valid      bool
	}{
		{"width retained", bit, 8, -1, false, true},
		{"invalid width", bit, 0, -1, false, false},
		{"foreign descriptor", foreign, 8, -1, false, false},
		{"constrained formal", bit, 8, 4, false, false},
		{"non-SQL function", bit, 8, -1, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			formal, actual := bit.Usage(), tc.actual.Usage()
			formal.Typmod, actual.Typmod = tc.formalMod, tc.actualMod
			value, err := sqltype.BitString(tc.actual, payload)
			if err != nil {
				t.Fatal(err)
			}
			definition := &proc.Definition{Inputs: []sqltype.Usage{formal}, Result: bit.Usage()}
			if tc.procedural {
				definition.Kind = proc.PLpgSQLBody
			}
			declaration := &catalog.Procedure{SQL: definition}
			call, err := (plan.SQLRoutineExpr{
				Info:         expr.Info{Usage: definition.Result, RoutineReference: declaration},
				Procedure:    declaration,
				Args:         []expr.Expr{plan.LiteralExpr{Info: expr.Info{Usage: actual}, Value: value}},
				WrittenCount: 1,
				InputMap:     []plan.RoutineInput{{Start: 0, Count: 1}},
				Signature:    proc.InvocationSignature{Inputs: definition.Inputs, Result: definition.Result},
			}).AssembleArguments()
			if (err == nil) != tc.valid {
				t.Fatalf("argument assembly error = %v, want valid %t", err, tc.valid)
			}
			if !tc.valid {
				return
			}
			rebuilt, err := call.Rebuild(call.Info, call.Args)
			if err != nil {
				t.Fatal(err)
			}
			next := rebuilt.(plan.SQLRoutineExpr)
			child := next.Args[0].(plan.LiteralExpr)
			if bits, err := child.Value.Bits(); err != nil || bits != payload || child.Usage != actual || next.Signature.Inputs[0] != formal {
				t.Fatalf("rebuilt call lost actual width/payload or changed formal: child=%v bits=%q err=%v input=%v", child.Usage, bits, err, next.Signature.Inputs[0])
			}
		})
	}
}
