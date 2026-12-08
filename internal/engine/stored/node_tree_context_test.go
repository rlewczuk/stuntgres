package stored

import (
	"context"
	"errors"
	"testing"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

func contextConstPayload(t *testing.T, payload *sqltype.NodeTreePayload, want string) {
	t.Helper()
	bytes, err := payload.AppendPayload(t.Context(), nil)
	if err != nil || string(bytes) != want {
		t.Fatalf("physical Const = %s, %v; want %s", bytes, err, want)
	}
	size, err := payload.PayloadSize(t.Context())
	if err != nil || size != uint64(len(want)) {
		t.Fatalf("physical Const count = %d, %v", size, err)
	}
}

func TestNodeTreeContextConstRemap(t *testing.T) {
	read, relation, _, _ := routineCaptureFixture(t)
	regclass, _ := read.LookupType(sqltype.Regclass)
	original := plan.LiteralExpr{Info: expr.Info{Usage: regclass.Usage(), RegclassRef: read.CatalogOwner().Domain.Ref(read.Epoch(), relation.Address())}, Value: sqltype.String(regclass, "901")}
	var err error
	original.ReleaseTree, err = sqltype.NewNodeTreeConst(t.Context(), original.Usage, original.Value)
	if err != nil {
		t.Fatal(err)
	}
	const sourceImage = "{CONST :consttype 2205 :consttypmod -1 :constcollid 0 :constlen 4 :constbyval true :constisnull false :location -1 :constvalue 4 [ -123 3 0 0 0 0 0 0 ]}"
	const targetImage = "{CONST :consttype 2205 :consttypmod -1 :constcollid 0 :constlen 4 :constbyval true :constisnull false :location -1 :constvalue 4 [ -122 3 0 0 0 0 0 0 ]}"
	contextConstPayload(t, original.ReleaseTree, sourceImage)
	identityType := func(d *sqltype.Descriptor) *sqltype.Descriptor { return d }
	identityRef := func(ref ids.ObjectRef) ids.ObjectRef { return ref }
	unchanged, err := RemapExpression(original, identityRef, nil)
	if err != nil || unchanged.(plan.LiteralExpr).ReleaseTree != original.ReleaseTree {
		t.Fatal("identity mapping replaced backing", err)
	}
	if err := ValidateExpressionProviders(read, original); err != nil {
		t.Fatal(err)
	}
	if original.ReleaseTree != unchanged.(plan.LiteralExpr).ReleaseTree {
		t.Fatal("pure validation replaced backing")
	}
	if runtimeMapped, changed, err := MapExpression(read, original, ScalarRetag{}, nil, nil); err != nil || changed || runtimeMapped.(plan.LiteralExpr).ReleaseTree != original.ReleaseTree {
		t.Fatal("runtime MapExpression walked or replaced release backing", changed, err)
	}
	first, second := *relation, *relation
	first.ObjectAddress.ObjectID, first.ObjectName = 902, "first"
	second.ObjectAddress.ObjectID, second.ObjectName = 903, "second"
	read.State().SetDescriptor(first.Address(), &first)
	read.State().SetDescriptor(second.Address(), &second)
	ref := func(old ids.ObjectRef) ids.ObjectRef {
		if old.Address == relation.Address() {
			old.Address = first.Address()
		} else if old.Address == first.Address() {
			old.Address = second.Address()
		}
		return old
	}
	mapper := ViewQueryRemapper{Context: t.Context(), Catalog: read, Ref: ref, Type: identityType}
	logical, err := remapScalar(&mapper, original, &ScalarRemap{RowRef: ref})
	if err != nil {
		t.Fatal(err)
	}
	if logical.(plan.LiteralExpr).ReleaseTree != original.ReleaseTree || !mapper.constPending(original.ReleaseTree) {
		t.Fatal("logical phase regenerated physical backing")
	}
	mapped, changed, err := mapper.retag(logical, identityType)
	if err != nil || !changed {
		t.Fatal("final typed phase did not close Const", changed, err)
	}
	literal := mapped.(plan.LiteralExpr)
	text, err := literal.Value.Text()
	if err != nil || text != "902" || literal.RegclassRef.Address != first.Address() || literal.ReleaseTree == original.ReleaseTree {
		t.Fatal("logical address did not map exactly once", literal, err)
	}
	contextConstPayload(t, literal.ReleaseTree, targetImage)
	contextConstPayload(t, original.ReleaseTree, sourceImage)
	fresh := mapper.Fresh()
	if fresh.constPending(original.ReleaseTree) {
		t.Fatal("Fresh inherited deferred physical authority")
	}
	standalone, err := RemapExpression(original, ref, nil)
	if err != nil {
		t.Fatal(err)
	}
	contextConstPayload(t, standalone.(plan.LiteralExpr).ReleaseTree, targetImage)
}

func TestNodeTreeContextCancellation(t *testing.T) {
	read, relation, _, _ := routineCaptureFixture(t)
	regclass, _ := read.LookupType(sqltype.Regclass)
	original := plan.LiteralExpr{Info: expr.Info{Usage: regclass.Usage()}, Value: sqltype.String(regclass, "901")}
	var err error
	original.ReleaseTree, err = sqltype.NewNodeTreeConst(t.Context(), original.Usage, original.Value)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	ref := func(old ids.ObjectRef) ids.ObjectRef {
		if old.Address == relation.Address() {
			old.Address.ObjectID = 902
		}
		return old
	}
	identity := func(d *sqltype.Descriptor) *sqltype.Descriptor { return d }
	mapper := ViewQueryRemapper{Context: ctx, Catalog: read, Ref: ref, Type: identity}
	logical, err := remapScalar(&mapper, original, &ScalarRemap{RowRef: ref})
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if next, _, err := mapper.retag(logical, identity); next != nil || !errors.Is(err, context.Canceled) {
		t.Fatal("canceled finalization published a carrier", next, err)
	}
	if next, err := RemapScalar(original, ref, ScalarRemap{Context: ctx}); next != nil || !errors.Is(err, context.Canceled) {
		t.Fatal("canceled reference mapping published a carrier", next, err)
	}
	if err := ValidateExpressionProviders(read, original); err != nil {
		t.Fatal("pure unchanged validation acquired canceled operation state", err)
	}
	if next, err := RemapExpression(original, ref, nil); err != nil || next.(plan.LiteralExpr).ReleaseTree == original.ReleaseTree {
		t.Fatal("genuine later operation could not reuse source", err)
	}
}

func TestNodeTreeContextPureProviderValidation(t *testing.T) {
	read, _, integer, _ := routineCaptureFixture(t)
	value, err := sqltype.Integer(integer, 1)
	if err != nil {
		t.Fatal(err)
	}
	literal := plan.LiteralExpr{Info: expr.Info{Usage: integer.Usage()}, Value: value}
	literal.ReleaseTree, err = sqltype.NewNodeTreeConst(t.Context(), literal.Usage, value)
	if err != nil {
		t.Fatal(err)
	}
	backing := literal.ReleaseTree
	if err := ValidateExpressionProviders(read, literal); err != nil {
		t.Fatal(err)
	}
	if literal.ReleaseTree != backing {
		t.Fatal("pure validation replaced physical backing")
	}
	bad := plan.UnknownOutput{}
	if ValidateExpressionProviders(read, bad) == nil {
		t.Fatal("malformed contextual output accepted")
	}
	if ValidateExpressionProviders(read, plan.InstalledCubeExpr{}) == nil {
		t.Fatal("malformed installed provider accepted")
	}
	if err := validateExpressionDependencyCoverage(catalog.Read{}, nil, nil); err != nil {
		t.Fatal("empty pure coverage", err)
	}
}
