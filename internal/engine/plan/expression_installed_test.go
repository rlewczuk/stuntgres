package plan

import (
	"testing"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
	"stuntgres/internal/sqltype/pgcrypto"
)

func sameTestParam(a, b expr.Expr) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	pa, okA := a.(ParameterExpr)
	pb, okB := b.(ParameterExpr)
	return okA && okB && pa.Number == pb.Number && pa.Usage == pb.Usage
}

func TestInstalledSameGroup(t *testing.T) {
	textType := testBuiltinType(t, sqltype.Text)
	int4Type := testBuiltinType(t, sqltype.Int4)
	byteaType := testBuiltinType(t, sqltype.Bytea)
	regdictType := testBuiltinType(t, sqltype.Regdictionary)

	procA := &catalog.Procedure{ObjectRevision: 7}
	procSameRev := &catalog.Procedure{ObjectRevision: 7}
	procOtherRev := &catalog.Procedure{ObjectRevision: 8}
	refA := ids.ObjectRef{Epoch: 2, Address: ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 100}}
	refB := ids.ObjectRef{Epoch: 2, Address: ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 101}}

	capA := RoutineCapture{Procedure: procA, Ref: refA}
	capSameRev := RoutineCapture{Procedure: procSameRev, Ref: refA}
	capOtherRev := RoutineCapture{Procedure: procOtherRev, Ref: refA}
	capOtherRef := RoutineCapture{Procedure: procA, Ref: refB}

	t.Run("Soundex", func(t *testing.T) {
		base := InstalledSoundexExpr{
			Soundex:        functions.Soundex{Info: expr.Info{Usage: textType.Usage()}, Function: "soundex", Args: []expr.Expr{typedParam(textType, 1)}},
			RoutineCapture: capA,
		}
		sameRev := base
		sameRev.RoutineCapture = capSameRev
		if !base.SameGroup(sameRev, sameTestParam, false) {
			t.Fatalf("expected true for matching revision, ref, function, and args")
		}

		diffRef := base
		diffRef.RoutineCapture = capOtherRef
		diffRev := base
		diffRev.RoutineCapture = capOtherRev
		diffFunc := base
		diffFunc.Function = "difference"
		diffArity := base
		diffArity.Args = []expr.Expr{typedParam(textType, 1), typedParam(textType, 2)}
		diffArg := base
		diffArg.Args = []expr.Expr{typedParam(textType, 2)}

		for name, other := range map[string]expr.Expr{
			"DiffRef":   diffRef,
			"DiffRev":   diffRev,
			"DiffFunc":  diffFunc,
			"DiffArity": diffArity,
			"DiffArg":   diffArg,
			"DiffType":  typedParam(textType, 1),
		} {
			if base.SameGroup(other, sameTestParam, false) {
				t.Fatalf("%s: expected false", name)
			}
		}
	})

	t.Run("Metaphone", func(t *testing.T) {
		base := InstalledMetaphoneExpr{
			Metaphone:      functions.Metaphone{Info: expr.Info{Usage: textType.Usage()}, Function: "metaphone", Args: []expr.Expr{typedParam(textType, 1), typedParam(int4Type, 2)}},
			RoutineCapture: capA,
		}
		sameRev := base
		sameRev.RoutineCapture = capSameRev
		if !base.SameGroup(sameRev, sameTestParam, false) {
			t.Fatalf("expected true for matching revision, ref, function, and args")
		}

		diffRef := base
		diffRef.RoutineCapture = capOtherRef
		diffRev := base
		diffRev.RoutineCapture = capOtherRev
		diffFunc := base
		diffFunc.Function = "dmetaphone"
		diffArity := base
		diffArity.Args = []expr.Expr{typedParam(textType, 1)}
		diffArg := base
		diffArg.Args = []expr.Expr{typedParam(textType, 1), typedParam(int4Type, 3)}

		for name, other := range map[string]expr.Expr{
			"DiffRef":   diffRef,
			"DiffRev":   diffRev,
			"DiffFunc":  diffFunc,
			"DiffArity": diffArity,
			"DiffArg":   diffArg,
			"DiffType":  typedParam(textType, 1),
		} {
			if base.SameGroup(other, sameTestParam, false) {
				t.Fatalf("%s: expected false", name)
			}
		}
	})

	t.Run("Levenshtein", func(t *testing.T) {
		base := InstalledLevenshteinExpr{
			Levenshtein:    functions.Levenshtein{Info: expr.Info{Usage: int4Type.Usage()}, Function: "levenshtein", Args: []expr.Expr{typedParam(textType, 1), typedParam(textType, 2)}},
			RoutineCapture: capA,
		}
		sameRev := base
		sameRev.RoutineCapture = capSameRev
		if !base.SameGroup(sameRev, sameTestParam, false) {
			t.Fatalf("expected true for matching revision, ref, function, and args")
		}

		diffRef := base
		diffRef.RoutineCapture = capOtherRef
		diffRev := base
		diffRev.RoutineCapture = capOtherRev
		diffFunc := base
		diffFunc.Function = "levenshtein_less_equal"
		diffArity := base
		diffArity.Args = []expr.Expr{typedParam(textType, 1), typedParam(textType, 2), typedParam(int4Type, 3)}
		diffArg := base
		diffArg.Args = []expr.Expr{typedParam(textType, 1), typedParam(textType, 3)}

		for name, other := range map[string]expr.Expr{
			"DiffRef":   diffRef,
			"DiffRev":   diffRev,
			"DiffFunc":  diffFunc,
			"DiffArity": diffArity,
			"DiffArg":   diffArg,
			"DiffType":  typedParam(int4Type, 1),
		} {
			if base.SameGroup(other, sameTestParam, false) {
				t.Fatalf("%s: expected false", name)
			}
		}
	})

	t.Run("Crypto", func(t *testing.T) {
		digestPlan, err := pgcrypto.BindPgcrypto("digest", byteaType.Usage(), textType.Usage(), textType.Usage())
		if err != nil {
			t.Fatal(err)
		}
		cryptPlan, err := pgcrypto.BindPgcrypto("crypt", textType.Usage(), textType.Usage(), textType.Usage())
		if err != nil {
			t.Fatal(err)
		}
		base := InstalledCryptoExpr{
			Pgcrypto:       functions.Pgcrypto{Info: expr.Info{Usage: byteaType.Usage()}, Plan: digestPlan, Args: []expr.Expr{typedParam(textType, 1), typedParam(textType, 2)}},
			RoutineCapture: capA,
		}
		sameRev := base
		sameRev.RoutineCapture = capSameRev
		if !base.SameGroup(sameRev, sameTestParam, false) {
			t.Fatalf("expected true for matching revision, ref, plan, and args")
		}

		diffRef := base
		diffRef.RoutineCapture = capOtherRef
		diffRev := base
		diffRev.RoutineCapture = capOtherRev
		diffPlan := base
		diffPlan.Plan = cryptPlan
		diffArity := base
		diffArity.Args = []expr.Expr{typedParam(textType, 1)}
		diffArg := base
		diffArg.Args = []expr.Expr{typedParam(textType, 1), typedParam(textType, 3)}

		for name, other := range map[string]expr.Expr{
			"DiffRef":   diffRef,
			"DiffRev":   diffRev,
			"DiffPlan":  diffPlan,
			"DiffArity": diffArity,
			"DiffArg":   diffArg,
			"DiffType":  typedParam(byteaType, 1),
		} {
			if base.SameGroup(other, sameTestParam, false) {
				t.Fatalf("%s: expected false", name)
			}
		}
	})

	t.Run("Text", func(t *testing.T) {
		base := InstalledTextExpr{
			InstalledText: functions.InstalledText{
				Info:       expr.Info{Usage: textType.Usage()},
				Dictionary: typedParam(regdictType, 1),
				Arg:        typedParam(textType, 2),
				Function:   "unaccent",
			},
			RoutineCapture: capA,
		}
		sameRev := base
		sameRev.RoutineCapture = capSameRev
		if !base.SameGroup(sameRev, sameTestParam, false) {
			t.Fatalf("expected true for matching revision, ref, dictionary, and arg")
		}

		oneArg := base
		oneArg.Dictionary = nil
		oneArgSameRev := oneArg
		oneArgSameRev.RoutineCapture = capSameRev
		if !oneArg.SameGroup(oneArgSameRev, sameTestParam, false) {
			t.Fatalf("expected true for matching one-arg InstalledTextExpr")
		}

		diffRef := base
		diffRef.RoutineCapture = capOtherRef
		diffRev := base
		diffRev.RoutineCapture = capOtherRev
		diffDict := base
		diffDict.Dictionary = typedParam(regdictType, 3)
		diffArg := base
		diffArg.Arg = typedParam(textType, 3)

		for name, other := range map[string]expr.Expr{
			"DiffRef":  diffRef,
			"DiffRev":  diffRev,
			"DiffDict": diffDict,
			"NilDict":  oneArg,
			"DiffArg":  diffArg,
			"DiffType": typedParam(textType, 1),
		} {
			if base.SameGroup(other, sameTestParam, false) {
				t.Fatalf("%s: expected false", name)
			}
		}
	})
}
