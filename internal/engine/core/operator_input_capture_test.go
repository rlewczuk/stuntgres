package core_test

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/sqlstate"
)

func operatorCaptureAuthority(t *testing.T, e *core.Engine, op *session.Operation) core.AuthorizationView {
	t.Helper()
	e.Mu.Lock()
	auth, err := e.AuthorizationLocked(op)
	e.Mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	return auth
}

func operatorCaptureDescriptor(e *core.Engine, oid ids.OID, name string) *catalog.Operator {
	ns := ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PublicNamespaceOID}
	d := indexUnitOperator(oid, ns, name)
	d.Owner, d.Result, d.Function = e.RoleStore.Domain.Principal(10), 16, 65 // int4eq
	return d
}

func TestOperatorInputCaptureCatalogGeneration(t *testing.T) {
	e := engine.New()
	op, done := enginetest.RoleOperation(t, e, "postgres")
	defer done()
	capture := func() (catalog.Read, regobj.OperatorInput) {
		t.Helper()
		auth := operatorCaptureAuthority(t, e, op)
		input, err := core.CaptureOperatorInput(auth, op)
		if err != nil {
			t.Fatal(err)
		}
		return auth.View.Catalog, input
	}
	publish := func(change func(*core.CatalogStage) error) {
		t.Helper()
		stage := e.BeginCatalogStage(e.CatalogRead())
		if err := change(stage); err != nil {
			t.Fatal(err)
		}
		collationUnitPublish(t, e, stage)
	}

	old := operatorCaptureDescriptor(e, 90001, "#~#")
	fresh := operatorCaptureDescriptor(e, 90002, old.Name())
	publish(func(s *core.CatalogStage) error { return s.Create(old) })
	oldRead, oldInput := capture()
	publish(func(s *core.CatalogStage) error {
		return s.Remove(e.Catalog.Domain.Ref(s.Base.Epoch(), old.Address()))
	})
	gapRead, gapInput := capture()
	publish(func(s *core.CatalogStage) error { return s.Create(fresh) })
	freshRead, freshInput := capture()
	if oldRead.State() == gapRead.State() || oldRead.State() == freshRead.State() || gapRead.State() == freshRead.State() {
		t.Fatal("operator creation, removal and recreation did not publish distinct roots")
	}
	key := catalog.OperatorNameKey{Namespace: old.Namespace(), Name: old.Name()}
	if !slices.Equal(oldRead.State().OperatorNames().Buckets[key], []ids.ObjectAddress{old.Address()}) ||
		len(gapRead.State().OperatorNames().Buckets[key]) != 0 ||
		!slices.Equal(freshRead.State().OperatorNames().Buckets[key], []ids.ObjectAddress{fresh.Address()}) {
		t.Fatal("captured roots do not retain their original bucket membership")
	}
	if oldRead.Get(old.Address()) != old || oldRead.Get(fresh.Address()) != nil ||
		gapRead.Get(old.Address()) != nil || gapRead.Get(fresh.Address()) != nil ||
		freshRead.Get(old.Address()) != nil || freshRead.Get(fresh.Address()) != fresh {
		t.Fatal("captured roots do not own their original operator descriptors")
	}

	// The same bucket can resolve different ordered operand types in sibling roots.
	updated := *fresh
	updated.ObjectRevision++
	updated.Left, updated.Function = 20, 474 // int84eq
	publish(func(s *core.CatalogStage) error { return s.Replace(&updated) })
	updatedRead, updatedInput := capture()
	if updatedRead.State() == freshRead.State() || updatedRead.State().OperatorNames() != freshRead.State().OperatorNames() ||
		freshRead.Get(fresh.Address()) != fresh || updatedRead.Get(fresh.Address()) != &updated || updatedRead.Get(old.Address()) != nil {
		t.Fatal("signature replacement did not preserve membership and root-owned descriptors")
	}

	const original = "public.#~#(integer,integer)"
	const changed = "public.#~#(bigint,integer)"
	for _, tc := range []struct {
		input     regobj.OperatorInput
		signature string
		want      ids.OID
	}{
		{oldInput, original, old.Address().ObjectID},
		{gapInput, original, 0},
		{freshInput, original, fresh.Address().ObjectID},
		{freshInput, changed, 0},
		{updatedInput, original, 0},
		{updatedInput, changed, fresh.Address().ObjectID},
		{updatedInput, "public.#~#(integer,bigint)", 0},
	} {
		got, err := tc.input.ResolveRegoperator(context.Background(), tc.signature)
		if ids.OID(got) != tc.want {
			t.Fatalf("%s: OID %d, want %d (error %v)", tc.signature, got, tc.want, err)
		}
		if tc.want != 0 {
			if err != nil {
				t.Fatalf("%s: unexpected error: %v", tc.signature, err)
			}
			continue
		}
		soft, ok := err.(*sqlstate.InputError)
		var d *sqlstate.Error
		if !ok || !soft.Recoverable() || !errors.As(err, &d) || d.Code != "42883" || d.Message != "operator does not exist: "+tc.signature {
			t.Fatalf("%s: want soft 42883 missing operator, got %T %v", tc.signature, err, err)
		}
	}
}

func TestOperatorInputCaptureWork(t *testing.T) {
	e := engine.New()
	op, done := enginetest.RoleOperation(t, e, "postgres")
	defer done()
	target := operatorCaptureDescriptor(e, 90001, "#~#")
	stage := e.BeginCatalogStage(e.CatalogRead())
	if err := stage.Create(target); err != nil {
		t.Fatal(err)
	}
	collationUnitPublish(t, e, stage)
	sparse := operatorCaptureAuthority(t, e, op)

	const extra = 256
	stage = e.BeginCatalogStage(sparse.View.Catalog)
	for i := range extra {
		name := []byte("#@########")
		for bit := range 8 {
			name[2+bit] = "#!"[(i>>bit)&1]
		}
		d := operatorCaptureDescriptor(e, ids.OID(90002+i), string(name))
		if err := stage.Create(d); err != nil {
			t.Fatal(err)
		}
	}
	collationUnitPublish(t, e, stage)
	dense := operatorCaptureAuthority(t, e, op)
	sparseIndex := sparse.View.Catalog.State().OperatorNames()
	denseIndex := dense.View.Catalog.State().OperatorNames()
	key := catalog.OperatorNameKey{Namespace: target.Namespace(), Name: target.Name()}
	if len(denseIndex.Buckets)-len(sparseIndex.Buckets) != extra ||
		!slices.Equal(sparseIndex.Buckets[key], denseIndex.Buckets[key]) || dense.View.Catalog.Get(target.Address()) != target {
		t.Fatal("inventory growth changed the target bucket or did not publish all unrelated buckets")
	}

	allocations := func(auth core.AuthorizationView) float64 {
		return testing.AllocsPerRun(30, func() {
			input, err := core.CaptureOperatorInput(auth, op)
			if err != nil {
				t.Fatal(err)
			}
			runtime.KeepAlive(input)
		})
	}
	small, large := allocations(sparse), allocations(dense)
	t.Logf("capture allocations with %d extra unrelated names: %.0f → %.0f", extra, small, large)
	if large > small {
		t.Fatalf("capture allocations grew from %.0f to %.0f with %d unrelated operator names", small, large, extra)
	}
}
