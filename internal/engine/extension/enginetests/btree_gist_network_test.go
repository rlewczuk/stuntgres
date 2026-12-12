package enginetests_test

import (
	"bytes"
	"errors"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func TestBtreeGiSTNetworkBinding(t *testing.T) {
	e := engine.New()
	before := e.CatalogRead()
	enginetest.Run(t, e, "CREATE EXTENSION btree_gist VERSION '1.8'")
	view := e.CatalogRead()
	for _, witness := range []struct {
		input, searchInput ids.OID
		name               string
		search             [6]ids.OID
		length             int16
		distance           bool
		hasFetch           bool
	}{
		{26, 26, "gist_oid_ops", [6]ids.OID{609, 611, 607, 612, 610, 608}, 8, true, true},
		{869, 869, "gist_inet_ops", [6]ids.OID{1203, 1204, 1201, 1206, 1205, 1202}, 16, false, false},
		{650, 869, "gist_cidr_ops", [6]ids.OID{1203, 1204, 1201, 1206, 1205, 1202}, 16, false, false},
		{829, 829, "gist_macaddr_ops", [6]ids.OID{1222, 1223, 1220, 1225, 1224, 1221}, 16, false, true},
		{774, 774, "gist_macaddr8_ops", [6]ids.OID{3364, 3365, 3362, 3367, 3366, 3363}, 16, false, true},
		{2950, 2950, "gist_uuid_ops", [6]ids.OID{2974, 2976, 2972, 2977, 2975, 2973}, 32, false, true},
	} {
		if _, ok := before.DefaultOperatorClass(783, witness.input); ok {
			t.Fatal("installation leaked into predecessor", witness.input)
		}
		class, ok := view.DefaultOperatorClass(783, witness.input)
		if !ok || class.Name() != witness.name {
			t.Fatal("missing installed network GiST class", witness.input, class)
		}
		b, err := extension.BtreeGiSTClassBindings(view, class)
		if err != nil || b.SearchInput != witness.searchInput || b.Search != witness.search || (b.Distance != 0) != witness.distance {
			t.Fatal("wrong installed network GiST graph", witness.input, b, err)
		}
		_, fetchPresent := view.FamilySupport(class.Family, witness.input, witness.input, 9)
		if fetchPresent != witness.hasFetch {
			t.Fatalf("%s fetch presence = %v, want %v", witness.name, fetchPresent, witness.hasFetch)
		}
		key := view.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: class.StorageType})
		array := view.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(key.Array)})
		if key.SQLType.PostgreSQLTypeLength() != witness.length || array.SQLType.Element() != key.SQLType || array.Extension != key.Extension {
			t.Fatal("wrong current storage and implicit array", key, array)
		}
		var diagnostic *sqlstate.Error
		if _, err := key.SQLType.Input(t.Context(), "opaque", -1); !errors.As(err, &diagnostic) ||
			diagnostic.Code != "0A000" || diagnostic.Message != "cannot accept a value of type "+key.Name() {
			t.Fatal("storage key acquired nonnull public input", err)
		}
		resolved, _ := view.IndexClass(class.Address().ObjectID)
		text, _ := view.LookupType(sqltype.Text)
		if resolved.Accepts(text) {
			t.Fatal("network class admitted wrong key type", witness.input)
		}
		if _, err := routine.BindClassSupport(view, resolved); err != nil {
			t.Fatal("common class binding disagrees", witness.input, err)
		}
	}

	// Verify gist_cidr_ops shares all gbt_inet_* procedures (1,2,3,4,5,6,7,11) with gist_inet_ops.
	inetClass, _ := view.DefaultOperatorClass(783, 869)
	cidrClass, _ := view.DefaultOperatorClass(783, 650)
	for _, num := range []int16{1, 2, 3, 4, 5, 6, 7, 11} {
		ip, iok := view.FamilySupport(inetClass.Family, 869, 869, num)
		cp, cok := view.FamilySupport(cidrClass.Family, 650, 650, num)
		if !iok || !cok || ip.Function != cp.Function {
			t.Fatalf("gist_cidr_ops support %d did not share gist_inet_ops procedure: inet=%v cidr=%v", num, ip, cp)
		}
	}
	// Verify exact sortsupport spelling on macaddr vs macaddr8.
	macClass, _ := view.DefaultOperatorClass(783, 829)
	mac8Class, _ := view.DefaultOperatorClass(783, 774)
	macSort, _ := view.FamilySupport(macClass.Family, 829, 829, 11)
	mac8Sort, _ := view.FamilySupport(mac8Class.Family, 774, 774, 11)
	if got := view.MustProcedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: macSort.Function}).Name(); got != "gbt_macaddr_sortsupport" {
		t.Fatalf("macaddr support 11 = %q, want gbt_macaddr_sortsupport", got)
	}
	if got := view.MustProcedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: mac8Sort.Function}).Name(); got != "gbt_macad8_sortsupport" {
		t.Fatalf("macaddr8 support 11 = %q, want gbt_macad8_sortsupport", got)
	}

	// Cross-type acceptance: cidr accepted by gist_inet_ops; inet rejected by gist_cidr_ops.
	inetResolved, _ := view.IndexClass(inetClass.Address().ObjectID)
	cidrResolved, _ := view.IndexClass(cidrClass.Address().ObjectID)
	inetType, _ := view.LookupType(sqltype.Inet)
	cidrType, _ := view.LookupType(sqltype.Cidr)
	if !inetResolved.Accepts(cidrType) || cidrResolved.Accepts(inetType) {
		t.Fatal("inet/cidr GiST class acceptance mismatch")
	}

	// Counterfeit / tampered / detached catalog rejection.
	oidClass, _ := view.DefaultOperatorClass(783, 26)
	oidSupport, _ := view.FamilySupport(oidClass.Family, 26, 26, 7)
	oidHelper := view.MustProcedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: oidSupport.Function})
	for _, tc := range []struct {
		label string
		alter func(*catalog.State) *catalog.OperatorClass
	}{
		{"without provenance", func(s *catalog.State) *catalog.OperatorClass {
			cp := *oidClass
			cp.Origin = nil
			s.SetDescriptor(cp.Address(), &cp)
			return &cp
		}},
		{"changed support owner", func(s *catalog.State) *catalog.OperatorClass {
			cp := *oidSupport
			cp.InternalOwner = ids.ObjectAddress{}
			s.SetDescriptor(cp.Address(), &cp)
			return oidClass
		}},
		{"changed support signature", func(s *catalog.State) *catalog.OperatorClass {
			cp := *oidHelper
			cp.Signature = "2281"
			s.SetDescriptor(cp.Address(), &cp)
			return oidClass
		}},
	} {
		t.Run(tc.label, func(t *testing.T) {
			state := catalog.CloneState(view.State())
			changed := tc.alter(state)
			if _, err := extension.BtreeGiSTClassBindings(view.WithState(state), changed); err == nil {
				t.Fatal("accepted altered network graph")
			}
		})
	}

	// Rename publishes successor generation and invalidates stale class descriptor.
	enginetest.Run(t, e, "ALTER OPERATOR CLASS gist_oid_ops USING gist RENAME TO gist_oid_renamed")
	current := e.CatalogRead()
	renamed, _ := current.DefaultOperatorClass(783, 26)
	if renamed.Name() != "gist_oid_renamed" || renamed.Address() != oidClass.Address() || renamed.Revision() == oidClass.Revision() {
		t.Fatal("rename did not publish a successor generation")
	}
	if b, err := extension.BtreeGiSTClassBindings(current, renamed); err != nil || b.Search[5] != 608 || b.Distance == 0 {
		t.Fatal("current renamed oid class lost its graph", b, err)
	}
	if _, err := extension.BtreeGiSTClassBindings(current, oidClass); err == nil {
		t.Fatal("accepted stale oid class in current catalog")
	}
}

func TestBtreeGiSTNetworkReplay(t *testing.T) {
	source := engine.New()
	for _, statement := range []string{
		"CREATE SCHEMA ng_recipe",
		"CREATE EXTENSION btree_gist SCHEMA ng_recipe",
		"CREATE TABLE ng_recipe.keys (o oid, n inet, c cidr, m macaddr, m8 macaddr8, u uuid)",
		"INSERT INTO ng_recipe.keys VALUES (100,'10.0.0.1/24','10.0.0.0/24','08:00:2b:01:02:03','08:00:2b:ff:fe:01:02:03','11111111-2222-3333-4444-555555555555'),(NULL,NULL,NULL,NULL,NULL,NULL)",
		"CREATE INDEX ng_recipe_i ON ng_recipe.keys USING gist(o ng_recipe.gist_oid_ops, n ng_recipe.gist_inet_ops, c ng_recipe.gist_cidr_ops, m ng_recipe.gist_macaddr_ops, m8 ng_recipe.gist_macaddr8_ops, u ng_recipe.gist_uuid_ops)",
		"ALTER OPERATOR FAMILY ng_recipe.gist_oid_ops USING gist RENAME TO opaque_oid_family",
		"ALTER OPERATOR CLASS ng_recipe.gist_oid_ops USING gist RENAME TO opaque_oid_class",
		"ALTER FUNCTION ng_recipe.oid_dist(oid,oid) RENAME TO opaque_oid_dist",
		"ALTER OPERATOR CLASS ng_recipe.gist_uuid_ops USING gist RENAME TO opaque_uuid_class",
	} {
		enginetest.Run(t, source, statement)
	}
	old := source.CatalogRead()
	oldOID, _ := old.DefaultOperatorClass(783, 26)
	oldUUID, _ := old.DefaultOperatorClass(783, 2950)
	var dump bytes.Buffer
	if err := engine.Dump(t.Context(), source, &dump); err != nil {
		t.Fatal(err)
	}
	target := engine.New()
	if err := engine.Restore(t.Context(), target, bytes.NewReader(dump.Bytes())); err != nil {
		t.Fatal(err)
	}
	view := target.CatalogRead()
	oidClass, _ := view.DefaultOperatorClass(783, 26)
	binding, err := extension.BtreeGiSTClassBindings(view, oidClass)
	if err != nil || binding.Search[2] != 607 || binding.Distance == 0 || oidClass.Name() != "opaque_oid_class" ||
		oidClass.Origin.Declaration != oldOID.Origin.Declaration || oidClass.Origin.Installation == oldOID.Origin.Installation {
		t.Fatal("restore did not bind independent oid class", binding, err)
	}
	if _, err := extension.BtreeGiSTClassBindings(view, oldOID); err == nil {
		t.Fatal("destination admitted source oid class generation")
	}
	uuidClass, _ := view.DefaultOperatorClass(783, 2950)
	uuidBinding, err := extension.BtreeGiSTClassBindings(view, uuidClass)
	if err != nil || uuidBinding.Search[2] != 2972 || uuidBinding.Distance != 0 || uuidClass.Name() != "opaque_uuid_class" ||
		uuidClass.Origin.Installation == oldUUID.Origin.Installation {
		t.Fatal("restore did not bind independent uuid class", uuidBinding, err)
	}
	if _, err := extension.BtreeGiSTClassBindings(view, oldUUID); err == nil {
		t.Fatal("destination admitted source uuid class generation")
	}
	key32 := view.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: uuidClass.StorageType})
	if key32.Name() != "gbtreekey32" || key32.SQLType.PostgreSQLTypeLength() != 32 || key32.Origin.Installation != uuidClass.Origin.Installation {
		t.Fatal("replay lost gbtreekey32 ownership", key32)
	}
	operator, _ := view.Operator(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: binding.Distance})
	procedure := view.MustProcedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: operator.Function})
	if symbol, err := extension.ProcedureSymbol(view, procedure); err != nil || symbol != "oid_dist" || procedure.Name() != "opaque_oid_dist" {
		t.Fatal("replay lost oid_dist provenance", symbol, err)
	}
	var found bool
	for _, d := range view.Descriptors() {
		idx, ok := d.(*catalog.Relation)
		if !ok || idx.Name() != "ng_recipe_i" {
			continue
		}
		found = true
		root := target.Storage.IndexRoots[idx.Address()]
		if idx.SQLIndex.Keys[0].Class.OID() != uint32(oidClass.Address().ObjectID) ||
			idx.SQLIndex.Keys[5].Class.OID() != uint32(uuidClass.Address().ObjectID) ||
			root == nil || len(root.Entries) != 2 {
			t.Fatal("restore did not rebind network index membership", idx, root)
		}
	}
	if !found {
		t.Fatal("restore omitted network GiST index")
	}
}
