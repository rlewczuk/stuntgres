package schemacmds_test

import (
	"context"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/sqltype"
)

func TestNetworkDomainCatalogRemap(t *testing.T) {
	for _, tc := range []struct {
		typ, input, output string
		id                 sqltype.ID
	}{
		{"inet", "192.168.0.129/25", "192.168.0.129/25", sqltype.Inet},
		{"cidr", "10", "10.0.0.0/8", sqltype.Cidr},
	} {
		t.Run(tc.typ, func(t *testing.T) {
			e := engine.New()
			op, done := enginetest.RoleOperation(t, e, "postgres")
			defer done()
			domainUnitPublish(t, e, domainUnitStage(t, e, op, "CREATE DOMAIN public.network_direct AS "+tc.typ))
			domainUnitPublish(t, e, domainUnitStage(t, e, op, "CREATE DOMAIN public.network_chain AS public.network_direct"))
			view := e.CatalogRead()
			direct := domainUnitType(t, view, "network_direct")
			chain := domainUnitType(t, view, "network_chain")
			arrays := make([]*catalog.Type, 2)
			for i, domain := range []*catalog.Type{direct, chain} {
				array, ok := view.LookupArray(domain.SQLType)
				if !ok || array.Concrete() || !array.IsArray() || array.Element() != domain.SQLType || array.ID() != domain.Array {
					t.Fatal("lookup-only reciprocal", domain, array, ok)
				}
				arrays[i] = view.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(domain.Array)})
				if _, err := sqltype.Array(61000, "_forged", domain.SQLType); err == nil {
					t.Fatal("recursive network array constructor admitted")
				}
			}
			if chain.SQLType.DomainBase().Type != direct.SQLType || chain.SQLType.BaseType().ID() != tc.id || !direct.SQLType.Concrete() || !chain.SQLType.Concrete() {
				t.Fatal("scalar chain identity", direct, chain)
			}
			table := domainUnitTable(t, e, op, "CREATE TABLE public.network_saved(v public.network_chain)")
			value, err := chain.SQLType.Input(context.Background(), tc.input, -1)
			if err != nil {
				t.Fatal(err)
			}
			original := &storage.Relation{Generation: 2, Versions: []storage.RowVersion{{Row: 1, Version: 2, Born: 1, Values: []sqltype.Value{value}}}}
			relations := map[ids.ObjectAddress]*storage.Relation{table.Address(): original}
			next := catalog.CloneState(e.CatalogRead().State())
			fresh := engine.New().CatalogRead().State()
			scalarAddress := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(tc.id)}
			physical := fresh.MustType(scalarAddress).SQLType
			arrayAddress := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(physical.AssociatedArray())}
			for _, addr := range [...]ids.ObjectAddress{scalarAddress, arrayAddress} {
				builtin := *next.MustType(addr)
				builtin.SQLType = fresh.MustType(addr).SQLType
				next.SetDescriptor(addr, &builtin)
			}
			mapping := map[ids.ObjectAddress]ids.ObjectAddress{
				direct.Address(): {ClassID: ids.TypeClassID, ObjectID: 60001}, chain.Address(): {ClassID: ids.TypeClassID, ObjectID: 60002},
				arrays[0].Address(): {ClassID: ids.TypeClassID, ObjectID: 60003}, arrays[1].Address(): {ClassID: ids.TypeClassID, ObjectID: 60004},
			}
			changed, err := typedef.ReownDomainTypes(next, mapping, false, routine.RangeTypeRebinder(t.Context(), next, mapping), nil)
			if err != nil || !changed {
				t.Fatal(changed, err)
			}
			if err := stored.ReownScalarTypes(next, relations, mapping); err != nil {
				t.Fatal(err)
			}
			importedDirect := next.MustType(direct.Address())
			importedChain := next.MustType(chain.Address())
			if importedDirect.SQLType.ID() != 60001 || importedChain.SQLType.ID() != 60002 || importedChain.SQLType.DomainBase().Type != importedDirect.SQLType || importedChain.SQLType.BaseType() != physical {
				t.Fatal("remapped chain identity", importedDirect, importedChain)
			}
			for i, domain := range []*catalog.Type{importedDirect, importedChain} {
				array := next.MustType(arrays[i].Address())
				if array.SQLType.Concrete() || !array.SQLType.IsArray() || array.SQLType.Element() != domain.SQLType || array.SQLType.ID() != sqltype.ID(60003+i) || domain.Array != array.SQLType.ID() {
					t.Fatal("remap expanded reciprocal array authority", domain, array)
				}
				if _, err := sqltype.Array(61001, "_forged", domain.SQLType); err == nil {
					t.Fatal("remapped array constructor admitted")
				}
			}
			restored := relations[table.Address()]
			if restored == original || restored.Versions[0].Values[0].Type() != importedChain.SQLType || next.MustRelation(table.Address()).Columns[0].Usage.Type != importedChain.SQLType {
				t.Fatal("scalar storage remap")
			}
			out, err := importedChain.SQLType.Output(context.Background(), restored.Versions[0].Values[0])
			if err != nil || out != tc.output {
				t.Fatal(out, err)
			}
			if original.Versions[0].Values[0].Type() != chain.SQLType || arrays[0].SQLType.Element() != direct.SQLType || arrays[1].SQLType.Element() != chain.SQLType || arrays[0].SQLType.Concrete() || arrays[1].SQLType.Concrete() {
				t.Fatal("source authority mutated")
			}
		})
	}
}

func TestNetworkDomainOverArrayLookupAuthority(t *testing.T) {
	for _, tc := range []struct {
		name          string
		scalar, array sqltype.ID
	}{
		{"inet", sqltype.Inet, 1041},
		{"cidr", sqltype.Cidr, 651},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := engine.New()
			op, done := enginetest.RoleOperation(t, e, "postgres")
			defer done()
			name := tc.name + "_list"
			domainUnitPublish(t, e, domainUnitStage(t, e, op, "CREATE DOMAIN public."+name+" AS "+tc.name+"[]"))

			view := e.CatalogRead()
			scalar, ok := view.LookupType(tc.scalar)
			if !ok || !scalar.Concrete() || scalar.AssociatedArray() != tc.array {
				t.Fatal("builtin scalar owner", scalar, ok)
			}
			base, ok := view.LookupArray(scalar)
			if !ok || !base.Concrete() || !base.IsArray() || base.ID() != tc.array || base.Name() != "_"+tc.name || base.Element() != scalar {
				t.Fatal("canonical builtin array base", base, ok)
			}
			domain := domainUnitType(t, view, name)
			typ := domain.SQLType
			if typ.Concrete() || !typ.IsDomain() || typ.DomainBase().Type != base || typ.BaseType() != base {
				t.Fatal("lookup-only domain over canonical base", domain, base)
			}
			array, ok := view.LookupArray(typ)
			if !ok || array.Concrete() || !array.IsArray() || array.Name() != "_"+name || array.Element() != typ || array.ID() != domain.Array {
				t.Fatal("lookup-only reciprocal companion", domain, array, ok)
			}
			companion := view.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(domain.Array)})
			if companion.SQLType != array || companion.Owner != domain.Owner || companion.Namespace() != domain.Namespace() || companion.Revision() != domain.Revision() {
				t.Fatal("companion catalog authority", domain, companion)
			}
		})
	}
}
