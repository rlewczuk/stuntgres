package regobj_test

import (
	"testing"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/sqltype"
)

func TestVectorDeclaration(t *testing.T) {
	state, view, path := typeDescribeCatalog()
	public := path[1]
	vector, err := sqltype.Vector(70001, "vector", "public.vector")
	if err != nil {
		t.Fatal(err)
	}
	array, err := sqltype.Array(70002, "_vector", vector)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		typ *sqltype.Descriptor
		arr sqltype.ID
	}{
		{vector, array.ID()},
		{array, 0},
	} {
		descriptor := &catalog.Type{SQLType: tc.typ, ObjectNamespace: public, Array: tc.arr}
		state.SetDescriptor(descriptor.Address(), descriptor)
		state.BindName(ids.NameKey{ClassID: ids.TypeClassID, Namespace: public, Name: descriptor.Name()}, descriptor.Address())
	}
	scalar := vector.Usage()
	scalar.Typmod = 3
	if got, err := regobj.TypeDeclaration(view, scalar); err != nil || got != `"public"."vector"(3)` {
		t.Fatalf("vector declaration = %q, %v", got, err)
	}
	unmodified := vector.Usage()
	if got, err := regobj.TypeDeclaration(view, unmodified); err != nil || got != `"public"."vector"` {
		t.Fatalf("unmodified declaration = %q, %v", got, err)
	}
	arrayed := array.Usage()
	arrayed.Typmod = 3
	if got, err := regobj.TypeDeclaration(view, arrayed); err != nil || got != `"public"."vector"(3)[]` {
		t.Fatalf("array declaration = %q, %v", got, err)
	}
	if got, err := regobj.ColumnDeclaration(view, catalog.Column{Name: "v", Usage: scalar}); err != nil || got != `"public"."vector"(3)` {
		t.Fatalf("column declaration = %q, %v", got, err)
	}
	if got, err := regobj.ColumnDeclaration(view, catalog.Column{Name: "v", Usage: arrayed}); err != nil || got != `"public"."_vector"(3)` {
		t.Fatalf("array column declaration = %q, %v", got, err)
	}
}
