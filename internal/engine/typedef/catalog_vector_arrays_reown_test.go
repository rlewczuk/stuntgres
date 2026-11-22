package typedef

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

func catalogVectorArrayReownFixture() *catalog.State {
	state := &catalog.State{}
	owner := (&authorization.Domain{}).Principal(10)
	namespace := &catalog.Namespace{ObjectAddress: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PGCatalogNamespaceOID}, ObjectName: "pg_catalog"}
	state.SetDescriptor(namespace.Address(), namespace)
	for _, typ := range sqltype.Builtins() {
		d := &catalog.Type{
			SQLType: typ, Array: typ.AssociatedArray(), ObjectNamespace: namespace.Address(),
			Owner: owner, ObjectRevision: 7, Comment: "retained builtin " + typ.Name(),
			ACL: authorization.ACLValue{Explicit: true, Entries: []authorization.ACLEntry{{Grantor: owner, Grantee: authorization.ACLGrantee{Public: true}, Privileges: authorization.UsagePrivilege}}},
		}
		state.SetDescriptor(d.Address(), d)
	}
	return state
}

func catalogVectorArrayType(state *catalog.State, id sqltype.ID) *catalog.Type {
	return state.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(id)})
}

func TestCatalogVectorCompanionDescriptorReownership(t *testing.T) {
	for _, family := range []struct{ outer, vector, numeric sqltype.ID }{{1006, 22, 21}, {1013, 30, 26}} {
		for _, companionFirst := range []bool{false, true} {
			for _, replace := range []bool{false, true} {
				t.Run(fmt.Sprintf("%d/companion_first=%t/replacement=%t", family.outer, companionFirst, replace), func(t *testing.T) {
					source := catalogVectorArrayReownFixture()
					next := catalog.CloneState(source)
					original := []*catalog.Type{catalogVectorArrayType(source, family.numeric), catalogVectorArrayType(source, family.vector), catalogVectorArrayType(source, family.outer)}
					var metadata [3]catalog.Type
					for i, d := range original {
						metadata[i] = *d
						metadata[i].ACL.Entries = append([]authorization.ACLEntry(nil), d.ACL.Entries...)
					}
					if replace {
						replacement := *original[0]
						replacement.SQLType = catalogVectorArrayType(catalogVectorArrayReownFixture(), family.numeric).SQLType
						next.SetDescriptor(replacement.Address(), &replacement)
					}
					numeric := catalogVectorArrayType(next, family.numeric)
					unrelated := catalogVectorArrayType(next, 25)
					roots := []catalog.Descriptor{numeric, original[1], original[2]}
					if companionFirst {
						roots[0], roots[2] = roots[2], roots[0]
					}
					var entered []ids.ObjectAddress
					ordered := func(yield func(ids.ObjectAddress, catalog.Descriptor) bool) {
						for _, d := range roots {
							entered = append(entered, d.Address())
							if !yield(d.Address(), d) {
								return
							}
						}
					}
					changed, err := reownDomainTypes(next, nil, false, nil, nil, ordered)
					if err != nil || changed != replace {
						t.Fatal("descriptor traversal", changed, err)
					}
					if len(entered) != len(roots) || entered[0] != roots[0].Address() {
						t.Fatal("root order not exercised", entered)
					}
					current := []*catalog.Type{catalogVectorArrayType(next, family.numeric), catalogVectorArrayType(next, family.vector), catalogVectorArrayType(next, family.outer)}
					if current[0] != numeric || current[1].SQLType.Element() != numeric.SQLType || current[2].SQLType.Element() != current[1].SQLType {
						t.Fatal("destination numeric/vector/companion graph is not pointer-closed")
					}
					for i, d := range current {
						old := original[i]
						typ, before := d.SQLType, old.SQLType
						if typ.ID() != before.ID() || typ.Name() != before.Name() || typ.SQLName() != before.SQLName() || typ.DatabaseName() != before.DatabaseName() || typ.NamespaceName() != "pg_catalog" || !typ.IsBuiltin() || typ.AssociatedArray() != before.AssociatedArray() || !typ.Concrete() {
							t.Fatal("reownership lost builtin descriptor identity/namespace", typ.ID(), typ.NamespaceName(), typ.IsBuiltin())
						}
						want := metadata[i]
						want.SQLType = typ
						if !reflect.DeepEqual(want, *d) || d.Owner != old.Owner || d.Revision() != old.Revision() || d.Origin != old.Origin || d.Namespace() != old.Namespace() {
							t.Fatal("catalog owner/revision/ACL/comment/provenance changed", typ.ID())
						}
						if replace && (d == old || typ == before) || !replace && d != old {
							t.Fatal("copy-on-change ownership", typ.ID())
						}
						if source.MustType(old.Address()) != old || !reflect.DeepEqual(metadata[i], *old) {
							t.Fatal("borrowed source catalog mutated", typ.ID())
						}
					}
					if original[2].SQLType.Element() != original[1].SQLType || original[1].SQLType.Element() != original[0].SQLType || catalogVectorArrayType(next, 25) != unrelated {
						t.Fatal("borrowed graph or unrelated target descriptor changed")
					}
				})
			}
		}
	}
}

func TestCatalogVectorCompanionDatumImport(t *testing.T) {
	ctx := context.Background()
	for _, family := range []struct{ outer, vector, numeric, other sqltype.ID }{{1006, 22, 21, 1013}, {1013, 30, 26, 1006}} {
		t.Run(fmt.Sprint(family.outer), func(t *testing.T) {
			source, destination := catalogVectorArrayReownFixture(), catalogVectorArrayReownFixture()
			old, target := catalogVectorArrayType(source, family.outer), catalogVectorArrayType(destination, family.outer)
			vector := catalogVectorArrayType(source, family.vector).SQLType
			first, err := vector.Input(ctx, "7 8", -1)
			if err != nil {
				t.Fatal(err)
			}
			empty, err := vector.Input(ctx, "", -1)
			if err != nil {
				t.Fatal(err)
			}
			last, err := vector.Input(ctx, "9", -1)
			if err != nil {
				t.Fatal(err)
			}
			dimensions := []sqltype.ArrayDimension{{Lower: -2, Length: 2}, {Lower: 3, Length: 2}}
			elements := []sqltype.Value{first, sqltype.Null(vector), empty, last}
			value, err := sqltype.ArrayValue(old.SQLType, dimensions, elements)
			if err != nil {
				t.Fatal(err)
			}
			emptyOuter, err := sqltype.ArrayValue(old.SQLType, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			for i, input := range []sqltype.Value{value, emptyOuter, sqltype.Null(old.SQLType)} {
				unchanged, err := ReownDomainDatum(input, old.SQLType, nil, nil, nil)
				if err != nil || unchanged != input {
					t.Fatal("same-generation import did not share complete immutable datum", i, err)
				}
				mapped, err := ReownDomainDatum(input, target.SQLType, nil, nil, nil)
				if err != nil || mapped.Type() != target.SQLType || mapped.IsNull() != input.IsNull() || mapped.ArrayRank() != input.ArrayRank() || mapped.ArrayLen() != input.ArrayLen() {
					t.Fatal("destination import", i, err)
				}
				same, err := input.SamePayload(ctx, mapped)
				if err != nil || !same {
					t.Fatal("import changed stored representation", i, err)
				}
				for axis := range input.ArrayRank() {
					if input.ArrayDimension(axis) != mapped.ArrayDimension(axis) {
						t.Fatal("outer bounds changed", axis)
					}
				}
				for slot := range input.ArrayLen() {
					before, after := input.ArrayElement(slot), mapped.ArrayElement(slot)
					if after.Type() != target.SQLType.Element() || before.Type() != vector || after.Type() == before.Type() || after.IsNull() != before.IsNull() || after.ArrayRank() != before.ArrayRank() || after.ArrayLen() != before.ArrayLen() {
						t.Fatal("vector generation/shape not reminted", slot)
					}
					if !after.IsNull() && after.ArrayDimension(0).Lower != 0 {
						t.Fatal("vector lower bound changed", slot)
					}
					for leaf := range before.ArrayLen() {
						if after.ArrayElement(leaf).Type() != catalogVectorArrayType(destination, family.numeric).SQLType || before.ArrayElement(leaf).Type() != catalogVectorArrayType(source, family.numeric).SQLType || after.ArrayElement(leaf) == before.ArrayElement(leaf) {
							t.Fatal("numeric generation not reminted", slot, leaf)
						}
					}
				}
			}
			// Keep the actual old values, not a rendered reconstruction, across both
			// destination mismatch and a rejected explicit scalar-import mapping.
			for _, attempt := range []struct {
				target  *sqltype.Descriptor
				imports map[*sqltype.Descriptor]*sqltype.Descriptor
			}{
				{catalogVectorArrayType(destination, family.other).SQLType, nil},
				{target.SQLType, map[*sqltype.Descriptor]*sqltype.Descriptor{vector.Element(): catalogVectorArrayType(destination, family.other).SQLType.Element().Element()}},
			} {
				failed, err := ReownDomainDatum(value, attempt.target, nil, attempt.imports, nil)
				if err == nil || failed != (sqltype.Value{}) {
					t.Fatal("mismatched import published a datum", err)
				}
				if value.Type() != old.SQLType || value.ArrayElement(0) != first || value.ArrayElement(1) != elements[1] || value.ArrayElement(2) != empty || value.ArrayElement(3) != last || !reflect.DeepEqual(value.ArrayDimensions(), dimensions) {
					t.Fatal("failed import changed borrowed datum/backing")
				}
				if catalogVectorArrayType(source, family.outer) != old || catalogVectorArrayType(destination, family.outer) != target || old.SQLType.Element() != vector || target.SQLType.Element() != catalogVectorArrayType(destination, family.vector).SQLType {
					t.Fatal("datum import mutated catalog ownership")
				}
			}
			// ArrayValue must have detached its borrowed outer buffers while retaining
			// the immutable vector values that survived every import attempt.
			dimensions[0].Lower = 99
			elements[0] = last
			if value.ArrayDimension(0).Lower != -2 || value.ArrayElement(0) != first {
				t.Fatal("source outer buffers were not detached")
			}
		})
	}
}
