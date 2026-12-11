package analyze

import (
	"context"
	"testing"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
	"stuntgres/internal/sqltype/pgcrypto"
)

func testAnalyzeBuiltinType(t *testing.T, id sqltype.ID) *sqltype.Descriptor {
	t.Helper()
	for _, d := range sqltype.Builtins() {
		if d.ID() == id {
			return d
		}
	}
	t.Fatalf("missing builtin type %d", id)
	return nil
}

func TestSameGroupExpressionInstalled(t *testing.T) {
	textType := testAnalyzeBuiltinType(t, sqltype.Text)
	int4Type := testAnalyzeBuiltinType(t, sqltype.Int4)
	byteaType := testAnalyzeBuiltinType(t, sqltype.Bytea)
	uuidType := testAnalyzeBuiltinType(t, sqltype.UUID)
	regdictType := testAnalyzeBuiltinType(t, sqltype.Regdictionary)

	procA := &catalog.Procedure{ObjectRevision: 5}
	procSameRev := &catalog.Procedure{ObjectRevision: 5}
	procOtherRev := &catalog.Procedure{ObjectRevision: 6}
	refA := ids.ObjectRef{Epoch: 1, Address: ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 200}}
	refB := ids.ObjectRef{Epoch: 1, Address: ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 201}}

	capA := plan.RoutineCapture{Procedure: procA, Ref: refA}
	capSameRev := plan.RoutineCapture{Procedure: procSameRev, Ref: refA}
	capOtherRev := plan.RoutineCapture{Procedure: procOtherRev, Ref: refA}
	capOtherRef := plan.RoutineCapture{Procedure: procA, Ref: refB}

	arg1 := plan.ParameterExpr{Info: expr.Info{Usage: textType.Usage()}, Number: 1}
	arg2 := plan.ParameterExpr{Info: expr.Info{Usage: textType.Usage()}, Number: 2}
	argInt := plan.ParameterExpr{Info: expr.Info{Usage: int4Type.Usage()}, Number: 2}
	argDict := plan.ParameterExpr{Info: expr.Info{Usage: regdictType.Usage()}, Number: 1}

	soundexA := plan.InstalledSoundexExpr{
		Soundex:        functions.Soundex{Info: expr.Info{Usage: textType.Usage()}, Function: "soundex", Args: []expr.Expr{arg1}},
		RoutineCapture: capA,
	}
	soundexSameRev := soundexA
	soundexSameRev.RoutineCapture = capSameRev
	soundexOtherRev := soundexA
	soundexOtherRev.RoutineCapture = capOtherRev
	if !SameGroupExpression(soundexA, soundexSameRev) {
		t.Fatalf("InstalledSoundexExpr: expected match for same revision")
	}
	if SameGroupExpression(soundexA, soundexOtherRev) {
		t.Fatalf("InstalledSoundexExpr: expected mismatch for different revision")
	}

	metaphoneA := plan.InstalledMetaphoneExpr{
		Metaphone:      functions.Metaphone{Info: expr.Info{Usage: textType.Usage()}, Function: "metaphone", Args: []expr.Expr{arg1, argInt}},
		RoutineCapture: capA,
	}
	metaphoneSameRev := metaphoneA
	metaphoneSameRev.RoutineCapture = capSameRev
	metaphoneDiffFunc := metaphoneA
	metaphoneDiffFunc.Function = "dmetaphone"
	if !SameGroupExpression(metaphoneA, metaphoneSameRev) {
		t.Fatalf("InstalledMetaphoneExpr: expected match for same revision")
	}
	if SameGroupExpression(metaphoneA, metaphoneDiffFunc) {
		t.Fatalf("InstalledMetaphoneExpr: expected mismatch for different function")
	}

	levA := plan.InstalledLevenshteinExpr{
		Levenshtein:    functions.Levenshtein{Info: expr.Info{Usage: int4Type.Usage()}, Function: "levenshtein", Args: []expr.Expr{arg1, arg2}},
		RoutineCapture: capA,
	}
	levSameRev := levA
	levSameRev.RoutineCapture = capSameRev
	levDiffRef := levA
	levDiffRef.RoutineCapture = capOtherRef
	if !SameGroupExpression(levA, levSameRev) {
		t.Fatalf("InstalledLevenshteinExpr: expected match for same revision")
	}
	if SameGroupExpression(levA, levDiffRef) {
		t.Fatalf("InstalledLevenshteinExpr: expected mismatch for different ref")
	}

	digestPlan, err := pgcrypto.BindPgcrypto("digest", byteaType.Usage(), textType.Usage(), textType.Usage())
	if err != nil {
		t.Fatal(err)
	}
	hmacPlan, err := pgcrypto.BindPgcrypto("hmac", byteaType.Usage(), textType.Usage(), textType.Usage(), textType.Usage())
	if err != nil {
		t.Fatal(err)
	}
	cryptoA := plan.InstalledCryptoExpr{
		Pgcrypto:       functions.Pgcrypto{Info: expr.Info{Usage: byteaType.Usage()}, Plan: digestPlan, Args: []expr.Expr{arg1, arg2}},
		RoutineCapture: capA,
	}
	cryptoSameRev := cryptoA
	cryptoSameRev.RoutineCapture = capSameRev
	cryptoDiffPlan := cryptoA
	cryptoDiffPlan.Plan = hmacPlan
	if !SameGroupExpression(cryptoA, cryptoSameRev) {
		t.Fatalf("InstalledCryptoExpr: expected match for same revision")
	}
	if SameGroupExpression(cryptoA, cryptoDiffPlan) {
		t.Fatalf("InstalledCryptoExpr: expected mismatch for different plan")
	}

	textA := plan.InstalledTextExpr{
		InstalledText:  functions.InstalledText{Info: expr.Info{Usage: textType.Usage()}, Dictionary: argDict, Arg: arg2, Function: "unaccent"},
		RoutineCapture: capA,
	}
	textSameRev := textA
	textSameRev.RoutineCapture = capSameRev
	textNoDict := textA
	textNoDict.Dictionary = nil
	if !SameGroupExpression(textA, textSameRev) {
		t.Fatalf("InstalledTextExpr: expected match for same revision")
	}
	if SameGroupExpression(textA, textNoDict) {
		t.Fatalf("InstalledTextExpr: expected mismatch when dictionary differs")
	}

	uuidA := plan.InstalledUUIDOsspExpr{
		UUIDGeneration: functions.UUIDGeneration{Info: expr.Info{Usage: uuidType.Usage()}, Name: "uuid_generate_v4"},
		RoutineCapture: capA,
	}
	uuidSamePtr := uuidA
	uuidDiffPtr := uuidA
	uuidDiffPtr.RoutineCapture = capSameRev
	if !SameGroupExpression(uuidA, uuidSamePtr) {
		t.Fatalf("InstalledUUIDOsspExpr: expected match for identical procedure pointer")
	}
	if SameGroupExpression(uuidA, uuidDiffPtr) {
		t.Fatalf("InstalledUUIDOsspExpr: expected mismatch for distinct procedure pointer")
	}
}

func TestRewriteGroupInstalled(t *testing.T) {
	b := &Binder{Ctx: context.Background()}
	textType := testAnalyzeBuiltinType(t, sqltype.Text)
	boolType := testAnalyzeBuiltinType(t, sqltype.Bool)
	regdictType := testAnalyzeBuiltinType(t, sqltype.Regdictionary)
	triggerType := testAnalyzeBuiltinType(t, sqltype.Trigger)

	keyText := plan.ColumnExpr{Info: expr.Info{Usage: textType.Usage(), Property: expr.Properties{RowDependent: true}}, Slot: 0}
	keyDict := plan.ColumnExpr{Info: expr.Info{Usage: regdictType.Usage(), Property: expr.Properties{RowDependent: true}}, Slot: 1}
	keys := []expr.Expr{keyText, keyDict}

	proc := &catalog.Procedure{ObjectRevision: 3}
	ref := ids.ObjectRef{Epoch: 1, Address: ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 55}}
	capture := plan.RoutineCapture{Procedure: proc, Ref: ref}

	t.Run("SSLInfoNoArg", func(t *testing.T) {
		node := plan.InstalledSSLInfoExpr{
			SSLInfo:        functions.SSLInfo{Info: expr.Info{Usage: boolType.Usage(), Property: expr.Properties{Volatility: expr.Immutable}}, Name: "ssl_is_used"},
			RoutineCapture: capture,
		}
		got, err := b.RewriteGroup(node, keys)
		if err != nil {
			t.Fatalf("RewriteGroup failed: %v", err)
		}
		ssl, ok := got.(plan.InstalledSSLInfoExpr)
		if !ok {
			t.Fatalf("got %T, want plan.InstalledSSLInfoExpr", got)
		}
		if ssl.Arg != nil || ssl.Property.Volatility != expr.Volatile || !ssl.Property.StageDependent || ssl.RoutineCapture != capture {
			t.Fatalf("unexpected rewritten SSLInfo: %+v", ssl)
		}
	})

	t.Run("SSLInfoWithArg", func(t *testing.T) {
		node := plan.InstalledSSLInfoExpr{
			SSLInfo: functions.SSLInfo{
				Info: expr.Info{Usage: textType.Usage(), Property: expr.Properties{Volatility: expr.Immutable, RowDependent: true}},
				Name: "ssl_client_dn_field",
				Arg:  keyText,
			},
			RoutineCapture: capture,
		}
		got, err := b.RewriteGroup(node, keys)
		if err != nil {
			t.Fatalf("RewriteGroup failed: %v", err)
		}
		ssl, ok := got.(plan.InstalledSSLInfoExpr)
		if !ok {
			t.Fatalf("got %T, want plan.InstalledSSLInfoExpr", got)
		}
		arg, ok := ssl.Arg.(plan.GroupExpr)
		if !ok || arg.Slot != 0 {
			t.Fatalf("Arg = %#v, want GroupExpr slot 0", ssl.Arg)
		}
		if ssl.Property.Volatility != expr.Volatile || ssl.Property.RowDependent || !ssl.Property.StageDependent || ssl.RoutineCapture != capture {
			t.Fatalf("unexpected rewritten SSLInfo: %+v", ssl)
		}
	})

	t.Run("InstalledText", func(t *testing.T) {
		node := plan.InstalledTextExpr{
			InstalledText: functions.InstalledText{
				Info:       expr.Info{Usage: textType.Usage()},
				Dictionary: keyDict,
				Arg:        keyText,
				Function:   "unaccent",
			},
			RoutineCapture: capture,
		}
		got, err := b.RewriteGroup(node, keys)
		if err != nil {
			t.Fatalf("RewriteGroup failed: %v", err)
		}
		txt, ok := got.(plan.InstalledTextExpr)
		if !ok {
			t.Fatalf("got %T, want plan.InstalledTextExpr", got)
		}
		dict, ok := txt.Dictionary.(plan.GroupExpr)
		if !ok || dict.Slot != 1 {
			t.Fatalf("Dictionary = %#v, want GroupExpr slot 1", txt.Dictionary)
		}
		arg, ok := txt.Arg.(plan.GroupExpr)
		if !ok || arg.Slot != 0 {
			t.Fatalf("Arg = %#v, want GroupExpr slot 0", txt.Arg)
		}
		if !txt.Property.StageDependent || txt.RoutineCapture != capture {
			t.Fatalf("unexpected rewritten InstalledTextExpr: %+v", txt)
		}
	})

	t.Run("InstalledSoundex", func(t *testing.T) {
		origArgs := []expr.Expr{keyText}
		call, err := functions.NewSoundex(expr.Info{Usage: textType.Usage()}, "soundex", origArgs)
		if err != nil {
			t.Fatal(err)
		}
		node := plan.InstalledSoundexExpr{Soundex: call, RoutineCapture: capture}
		got, err := b.RewriteGroup(node, keys)
		if err != nil {
			t.Fatalf("RewriteGroup failed: %v", err)
		}
		sx, ok := got.(plan.InstalledSoundexExpr)
		if !ok {
			t.Fatalf("got %T, want plan.InstalledSoundexExpr", got)
		}
		if len(sx.Args) != 1 {
			t.Fatalf("len(Args) = %d, want 1", len(sx.Args))
		}
		arg, ok := sx.Args[0].(plan.GroupExpr)
		if !ok || arg.Slot != 0 {
			t.Fatalf("Args[0] = %#v, want GroupExpr slot 0", sx.Args[0])
		}
		if !sx.Property.StageDependent || sx.RoutineCapture != capture {
			t.Fatalf("unexpected rewritten InstalledSoundexExpr: %+v", sx)
		}
		if _, ok := origArgs[0].(plan.ColumnExpr); !ok {
			t.Fatalf("original Args slice mutated: %#v", origArgs[0])
		}
	})

	t.Run("GroupLeafPrecedence", func(t *testing.T) {
		autoinc := plan.InstalledAutoincExpr{
			TriggerBuiltin: functions.TriggerBuiltin{
				Info: expr.Info{Usage: triggerType.Usage(), Property: expr.Properties{Volatility: expr.Volatile}, RoutineReference: proc},
				Name: "autoinc",
			},
			RoutineCapture: capture,
		}
		gotAutoinc, err := b.RewriteGroup(autoinc, keys)
		if err != nil {
			t.Fatalf("RewriteGroup(InstalledAutoincExpr) failed: %v", err)
		}
		if gotAutoinc != autoinc || expr.InfoOf(gotAutoinc).Property.StageDependent {
			t.Fatalf("InstalledAutoincExpr changed: got %+v, want %+v", gotAutoinc, autoinc)
		}

		insertUser := plan.InsertUsernameExpr{
			Info:      expr.Info{Usage: triggerType.Usage(), Property: expr.Properties{Volatility: expr.Volatile}, RoutineReference: proc},
			Ref:       ref,
			Namespace: "public",
		}
		gotInsert, err := b.RewriteGroup(insertUser, keys)
		if err != nil {
			t.Fatalf("RewriteGroup(InsertUsernameExpr) failed: %v", err)
		}
		if gotInsert != insertUser || expr.InfoOf(gotInsert).Property.StageDependent {
			t.Fatalf("InsertUsernameExpr changed: got %+v, want %+v", gotInsert, insertUser)
		}
	})
}
