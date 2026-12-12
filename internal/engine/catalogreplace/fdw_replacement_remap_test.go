package catalogreplace

import (
	"reflect"
	"testing"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
)

func TestFDWReplacementRemap(t *testing.T) {
	source, w, s, m := fdwUnitSource()
	handler, validator := fdwUnitAddress(ids.ProcedureClassID, 91001), fdwUnitAddress(ids.ProcedureClassID, 91002)
	w.Handler, w.Validator = handler, validator
	mapping := map[ids.ObjectAddress]ids.ObjectAddress{}
	for _, a := range []ids.ObjectAddress{w.Address(), s.Address(), m.Address(), handler, validator} {
		mapping[a] = fdwUnitAddress(a.ClassID, a.ObjectID+1000)
	}
	identityRemap := replacementIdentityRemap{mapping: mapping}
	for _, d := range []*catalog.ForeignObject{w, s, m} {
		old := *d
		old.Options = append([]catalog.ForeignOption(nil), d.Options...)
		got, err := identityRemap.relocateDescriptor(source.Catalog, d.Address(), mapping[d.Address()], d)
		if err != nil {
			t.Fatal(err)
		}
		n := got.(*catalog.ForeignObject)
		if n.Address() != mapping[d.Address()] {
			t.Errorf("own address not moved: %v", n.Address())
		}
		move := func(a ids.ObjectAddress) ids.ObjectAddress {
			if target, ok := mapping[a]; ok {
				return target
			}
			return a
		}
		if n.Wrapper != move(d.Wrapper) || n.Server != move(d.Server) || n.Handler != move(d.Handler) || n.Validator != move(d.Validator) {
			t.Error("SQL/MED reference retained source address")
		}
		if n.Kind() == ids.ForeignMappingObject && n.Name() != catalog.ForeignMappingName(n.Server, n.MappedRole) {
			t.Error("mapping key not rebuilt after server remap")
		}
		if !reflect.DeepEqual(*d, old) {
			t.Error("address remap mutated source descriptor")
		}
	}
	table := &catalog.Relation{ObjectAddress: fdwUnitAddress(ids.RelationClassID, 92000), ObjectRevision: 1, RelationKind: catalog.ForeignRelation, Foreign: &catalog.ForeignTableDefinition{Server: s.Address(), Options: []catalog.ForeignOption{{Name: "table_name", Value: "real"}}, Columns: map[int32][]catalog.ForeignOption{3: {{Name: "column_name", Value: "note"}}}}}
	got, err := identityRemap.relocateRelation(source.Catalog, table.Address(), table.Address(), table)
	if err != nil {
		t.Fatal(err)
	}
	n := got.(*catalog.Relation)
	if n.Foreign.Server != mapping[s.Address()] || table.Foreign.Server != s.Address() {
		t.Fatal("table-server remap absent or mutated original")
	}
	if !reflect.DeepEqual(n.Foreign.Columns, table.Foreign.Columns) || !reflect.DeepEqual(n.Foreign.Options, table.Foreign.Options) {
		t.Fatal("column attnums or options changed")
	}
	if table.Foreign.Columns[3][0] != (catalog.ForeignOption{Name: "column_name", Value: "note"}) || table.Foreign.Options[0] != (catalog.ForeignOption{Name: "table_name", Value: "real"}) {
		t.Fatal("remap mutated original option bytes")
	}
	// Both remap orders must converge to the same server/principal key.
	targetDomain := new(authorization.Domain)
	remap := catalog.PrincipalRemap{Principal: func(ref authorization.PrincipalRef) (authorization.PrincipalRef, error) {
		return targetDomain.Principal(ref.ID() + 100), nil
	}}
	remap.SeededOwner = func(ref authorization.PrincipalRef, _ bool) (authorization.PrincipalRef, error) {
		return remap.Principal(ref)
	}
	for _, public := range []bool{false, true} {
		for _, principalFirst := range []bool{false, true} {
			state := catalog.CloneState(source.State)
			wantPrincipal := targetDomain.Principal(m.MappedRole.ID() + 100)
			if public {
				copied := *m
				copied.MappedRole = authorization.PrincipalRef{}
				copied.Owner = authorization.PrincipalRef{}
				copied.ObjectName = catalog.ForeignMappingName(copied.Server, copied.MappedRole)
				state.UnbindName(catalog.DescriptorNameKey(m))
				state.SetDescriptor(copied.Address(), &copied)
				state.BindName(catalog.DescriptorNameKey(&copied), copied.Address())
				wantPrincipal = authorization.PrincipalRef{}
			}
			applyAddress := func() {
				current := catalog.NewRead(nil, state)
				if err := RemapReplacementIdentities(current, state, nil, mapping, nil, nil, nil); err != nil {
					t.Fatal(err)
				}
			}
			if principalFirst {
				if err := catalog.RemapPrincipals(state, remap); err != nil {
					t.Fatal(err)
				}
				applyAddress()
			} else {
				applyAddress()
				if err := catalog.RemapPrincipals(state, remap); err != nil {
					t.Fatal(err)
				}
			}
			n, ok := state.Foreign(mapping[m.Address()])
			if !ok {
				t.Fatal("remapped mapping missing")
			}
			if n.MappedRole != wantPrincipal || n.Server != mapping[s.Address()] || n.Name() != catalog.ForeignMappingName(n.Server, n.MappedRole) {
				t.Fatal("principal/address order changed mapping identity")
			}
			if err := (catalog.ForeignCatalogProvider{Class: ids.ForeignMappingClassID}).Validate(catalog.NewRead(nil, state), n); err != nil {
				t.Fatal(err)
			}
		}
	}
}
