package schemacmds_test

import (
	"testing"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/routine"
)

func TestLtreeArrayGiSTProvider(t *testing.T) {
	e, ext, path := ltreeUnitInstalled(t)
	view := e.CatalogRead()
	if extension.LtreeGiSTClassSlot != 107 || extension.LtreeArrayGiSTClassSlot != 116 || extension.LtreeMemberCount != 117 {
		t.Fatal("unexpected ltree array GiST slot layout", extension.LtreeGiSTClassSlot, extension.LtreeArrayGiSTClassSlot, extension.LtreeMemberCount)
	}
	if err := extension.StockLtree.ValidateExtension(view, ext); err != nil {
		t.Fatal(err)
	}
	arrType := view.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(path.Array)})
	storageType := view.MustType(ext.Installation.Members[extension.LtreeGiSTStorageTypeSlot])
	class, ok := view.LookupOperatorClass(ext.TargetNamespace, ltreeGiSTMethod, "gist__ltree_ops")
	if !ok || class.Address() != ext.Installation.Members[extension.LtreeArrayGiSTClassSlot] {
		t.Fatal("missing released gist__ltree_ops class", class)
	}
	family, ok := view.OperatorFamily(ext.Installation.Members[extension.LtreeArrayGiSTFamilySlot])
	if !ok || family.Address().ObjectID != class.Family || family.Name() != "gist__ltree_ops" ||
		class.InputType != arrType.Address().ObjectID || class.StorageType != storageType.Address().ObjectID || !class.Default {
		t.Fatal("invalid gist__ltree_ops family/class linkage", family, class)
	}
	selected, ok, err := view.DefaultIndexClass(ltreeGiSTMethod, arrType.SQLType)
	if err != nil || !ok || selected.OID() != uint32(class.Address().ObjectID) || selected.StorageOID() != uint32(storageType.Address().ObjectID) {
		t.Fatal("default GiST class selection for ltree[] failed", selected, err)
	}
	if bound, err := routine.BindClassSupport(view, selected); err != nil || !bound.SameIdentity(selected) {
		t.Fatal("BindClassSupport rejected released gist__ltree_ops", bound, err)
	}
	if !extension.LtreeArrayGiSTHasOptions(view, selected) {
		t.Fatal("released gist__ltree_ops missing options capability")
	}
	if input, ok := extension.LtreeArrayGiSTBinding(view, selected); !ok || input != arrType.SQLType {
		t.Fatal("released gist__ltree_ops missing binding capability", input, ok)
	}

	// Verify exact 8 strategies and 8 supports (with shared slot 4 ltree_decompress).
	wantStrategies := map[int16]int{
		10: extension.LtreeArrayOperatorStart + 2,
		11: extension.LtreeArrayOperatorStart + 3,
		12: extension.LtreeArrayOperatorStart + 4,
		13: extension.LtreeArrayOperatorStart + 5,
		14: extension.LtreeArrayOperatorStart + 10,
		15: extension.LtreeArrayOperatorStart + 11,
		16: extension.LtreeArrayOperatorStart + 8,
		17: extension.LtreeArrayOperatorStart + 9,
	}
	amops, amprocs := 0, 0
	for _, d := range view.Descriptors() {
		switch row := d.(type) {
		case *catalog.OperatorFamilyOperator:
			if row.Family != class.Family {
				continue
			}
			amops++
			slot, ok := wantStrategies[row.Number]
			if !ok || row.Operator != ext.Installation.Members[slot].ObjectID || row.InternalOwner != (ids.ObjectAddress{}) || row.Purpose != 's' {
				t.Fatal("unexpected array GiST AMOP row", row)
			}
		case *catalog.OperatorFamilySupport:
			if row.Family != class.Family {
				continue
			}
			amprocs++
			hard := row.Number == 1 || row.Number == 2 || row.Number == 5 || row.Number == 6 || row.Number == 7
			if hard && row.InternalOwner != class.Address() || !hard && row.InternalOwner != (ids.ObjectAddress{}) {
				t.Fatal("unexpected array GiST AMPROC owner", row)
			}
			if row.Number == 4 && row.Function != ext.Installation.Members[extension.LtreeGiSTDecompressSlot].ObjectID {
				t.Fatal("support 4 did not reuse shared ltree_decompress", row)
			}
		}
	}
	if amops != 8 || amprocs != 8 {
		t.Fatal("unexpected array GiST family member count", amops, amprocs)
	}

	// Corrupted class/origin/support must be rejected.
	badState := catalog.CloneState(view.State())
	stripped := *class
	stripped.Origin = nil
	badState.SetDescriptor(stripped.Address(), &stripped)
	if err := extension.ValidateLtreeGiSTClassBindings(e.Catalog.Read(badState), &stripped, family); err == nil {
		t.Fatal("stripped origin class admitted")
	}
	if _, ok := extension.LtreeArrayGiSTBinding(e.Catalog.Read(badState), selected); ok {
		t.Fatal("stripped origin class granted array binding")
	}

	// Synthetic same-spelling class does not inherit array capability or options.
	synthState := catalog.CloneState(view.State())
	synthFam := &catalog.OperatorFamily{
		ObjectAddress: ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: 999901},
		ObjectNamespace: ext.TargetNamespace, ObjectRevision: 1, ObjectName: "gist__ltree_ops", Method: ltreeGiSTMethod, Owner: class.Owner,
	}
	synthClass := &catalog.OperatorClass{
		ObjectAddress: ids.ObjectAddress{ClassID: ids.OperatorClassCatalogID, ObjectID: 999902},
		ObjectNamespace: ext.TargetNamespace, ObjectRevision: 1, ObjectName: "gist__ltree_ops", Method: ltreeGiSTMethod, Owner: class.Owner,
		Family: synthFam.Address().ObjectID, InputType: arrType.Address().ObjectID, StorageType: storageType.Address().ObjectID,
	}
	synthState.SetDescriptor(synthFam.Address(), synthFam)
	synthState.SetDescriptor(synthClass.Address(), synthClass)
	synthView := e.Catalog.Read(synthState)
	if synthIC, ok := synthView.IndexClass(synthClass.Address().ObjectID); ok {
		if extension.LtreeArrayGiSTHasOptions(synthView, synthIC) {
			t.Fatal("synthetic class inherited options")
		}
		if _, ok := extension.LtreeArrayGiSTBinding(synthView, synthIC); ok {
			t.Fatal("synthetic class inherited array binding")
		}
	}

	// Unrelated table without index still permits stored rank>1 and NULL-element ltree[] arrays.
	enginetest.Run(t, e, "CREATE TABLE la_unindexed(id int, v ltree[])")
	enginetest.Run(t, e, "INSERT INTO la_unindexed VALUES (1, '{{Top.Z,NULL}}'), (2, '{Top.Z,NULL}')")

	// Effective siglen rules: omitted=28, explicit 1/3/28/2024 (no 4-byte alignment rule).
	enginetest.Run(t, e, "CREATE TABLE la_opts_unit(id int, v ltree[])")
	enginetest.Run(t, e, "CREATE INDEX la_u_def ON la_opts_unit USING gist(v)")
	enginetest.Run(t, e, "CREATE INDEX la_u_1 ON la_opts_unit USING gist(v gist__ltree_ops(siglen=1))")
	enginetest.Run(t, e, "CREATE INDEX la_u_3 ON la_opts_unit USING gist(v gist__ltree_ops(siglen=3))")
	enginetest.Run(t, e, "CREATE INDEX la_u_28 ON la_opts_unit USING gist(v gist__ltree_ops(siglen=28))")
	enginetest.Run(t, e, "CREATE INDEX la_u_max ON la_opts_unit USING gist(v gist__ltree_ops(siglen=2024))")
	v2 := e.CatalogRead()
	for _, tc := range []struct {
		name     string
		want     int64
		explicit bool
	}{
		{"la_u_def", 28, false},
		{"la_u_1", 1, true},
		{"la_u_3", 3, true},
		{"la_u_28", 28, true},
		{"la_u_max", 2024, true},
	} {
		rel := v2.MustRelation(v2.NameAddress(ids.NameKey{ClassID: ids.RelationClassID, Namespace: ext.TargetNamespace, Name: tc.name}))
		key := rel.SQLIndex.Keys[0]
		got, ok := index.EffectiveClassSiglen(v2, key)
		if !ok || got != tc.want || key.ClassOptions.Explicit != tc.explicit {
			t.Fatalf("%s: siglen=(%d,%t) explicit=%t, want (%d,true) explicit=%t", tc.name, got, ok, key.ClassOptions.Explicit, tc.want, tc.explicit)
		}
	}

	// Legal rename preserves released role identity and capabilities.
	enginetest.Run(t, e, "ALTER OPERATOR CLASS public.gist__ltree_ops USING gist RENAME TO renamed_la_ops")
	enginetest.Run(t, e, "ALTER OPERATOR FAMILY public.gist__ltree_ops USING gist RENAME TO renamed_la_fam")
	v3 := e.CatalogRead()
	renamed, ok := v3.LookupOperatorClass(ext.TargetNamespace, ltreeGiSTMethod, "renamed_la_ops")
	if !ok {
		t.Fatal("renamed class missing")
	}
	renamedIC, ok := v3.IndexClass(renamed.Address().ObjectID)
	if !ok || !extension.LtreeArrayGiSTHasOptions(v3, renamedIC) {
		t.Fatal("renamed class lost options capability")
	}
	if _, ok := extension.LtreeArrayGiSTBinding(v3, renamedIC); !ok {
		t.Fatal("renamed class lost binding capability")
	}
}
