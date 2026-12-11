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

func TestBtreeGiSTCompoundBinding(t *testing.T) {
	e := engine.New()
	before := e.CatalogRead()
	enginetest.Run(t, e, "CREATE EXTENSION btree_gist VERSION '1.8'")
	enginetest.Run(t, e, "CREATE TYPE compound_bind_enum AS ENUM('z','a','m')")
	view := e.CatalogRead()
	for _, witness := range []struct {
		input    ids.OID
		name     string
		search   [6]ids.OID
		length   int16
		distance bool
	}{
		{790, "gist_cash_ops", [6]ids.OID{902, 904, 900, 905, 903, 901}, 16, true},
		{1560, "gist_bit_ops", [6]ids.OID{1786, 1788, 1784, 1789, 1787, 1785}, -1, false},
		{1562, "gist_vbit_ops", [6]ids.OID{1806, 1808, 1804, 1809, 1807, 1805}, -1, false},
		{3500, "gist_enum_ops", [6]ids.OID{3518, 3520, 3516, 3521, 3519, 3517}, 8, false},
	} {
		if _, ok := before.DefaultOperatorClass(783, witness.input); ok {
			t.Fatal("installation leaked into predecessor", witness.input)
		}
		class, ok := view.DefaultOperatorClass(783, witness.input)
		if !ok || class.Name() != witness.name {
			t.Fatal("missing installed compound GiST class", witness.input, class)
		}
		b, err := extension.BtreeGiSTClassBindings(view, class)
		if err != nil || b.Search != witness.search || (b.Distance != 0) != witness.distance {
			t.Fatal("wrong installed compound GiST graph", witness.input, b, err)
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
			t.Fatal("compound class admitted wrong key type", witness.input)
		}
		if _, err := routine.BindClassSupport(view, resolved); err != nil {
			t.Fatal("common class binding disagrees", witness.input, err)
		}
	}

	// Verify gist_vbit_ops shares gbt_bit_* procedures (1,2,3,5,6,7) and gbt_var_* (4,9)
	// with gist_bit_ops, and owns its own gbt_varbit_sortsupport (11).
	bitClass, _ := view.DefaultOperatorClass(783, 1560)
	vbitClass, _ := view.DefaultOperatorClass(783, 1562)
	for _, num := range []int16{1, 2, 3, 4, 5, 6, 7, 9} {
		bp, bok := view.FamilySupport(bitClass.Family, 1560, 1560, num)
		vp, vok := view.FamilySupport(vbitClass.Family, 1562, 1562, num)
		if !bok || !vok || bp.Function != vp.Function {
			t.Fatalf("gist_vbit_ops support %d did not share gist_bit_ops procedure: bit=%v vbit=%v", num, bp, vp)
		}
	}
	bitSort, _ := view.FamilySupport(bitClass.Family, 1560, 1560, 11)
	vbitSort, _ := view.FamilySupport(vbitClass.Family, 1562, 1562, 11)
	if bitSort.Function == vbitSort.Function {
		t.Fatal("gist_vbit_ops reused gbt_bit_sortsupport instead of gbt_varbit_sortsupport")
	}
	vbitSortProc := view.MustProcedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: vbitSort.Function})
	if vbitSortProc.Name() != "gbt_varbit_sortsupport" {
		t.Fatalf("vbit support 11 name = %q, want gbt_varbit_sortsupport", vbitSortProc.Name())
	}

	// Cross-type bit/varbit acceptance and enum polymorphism.
	bitResolved, _ := view.IndexClass(bitClass.Address().ObjectID)
	vbitResolved, _ := view.IndexClass(vbitClass.Address().ObjectID)
	bitType, _ := view.LookupType(sqltype.Bit)
	vbitType, _ := view.LookupType(sqltype.VarBit)
	if !bitResolved.Accepts(vbitType) || !vbitResolved.Accepts(bitType) {
		t.Fatal("bit/varbit GiST classes rejected binary-coercible counterpart")
	}
	enumClass, _ := view.DefaultOperatorClass(783, 3500)
	enumResolved, _ := view.IndexClass(enumClass.Address().ObjectID)
	enumAddr := view.NameAddress(ids.NameKey{ClassID: ids.TypeClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PublicNamespaceOID}, Name: "compound_bind_enum"})
	enumType := view.MustType(enumAddr).SQLType
	int4Type, _ := view.LookupType(sqltype.Int4)
	if !enumResolved.Accepts(enumType) || enumResolved.Accepts(int4Type) {
		t.Fatal("gist_enum_ops polymorphism mismatch")
	}

	// Counterfeit / altered catalog rejection.
	cashClass, _ := view.DefaultOperatorClass(783, 790)
	cashSupport, _ := view.FamilySupport(cashClass.Family, 790, 790, 7)
	cashHelper := view.MustProcedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: cashSupport.Function})
	for _, tc := range []struct {
		label string
		alter func(*catalog.State) *catalog.OperatorClass
	}{
		{"without provenance", func(s *catalog.State) *catalog.OperatorClass {
			cp := *cashClass
			cp.Origin = nil
			s.SetDescriptor(cp.Address(), &cp)
			return &cp
		}},
		{"changed support owner", func(s *catalog.State) *catalog.OperatorClass {
			cp := *cashSupport
			cp.InternalOwner = ids.ObjectAddress{}
			s.SetDescriptor(cp.Address(), &cp)
			return cashClass
		}},
		{"changed support signature", func(s *catalog.State) *catalog.OperatorClass {
			cp := *cashHelper
			cp.Signature = "2281"
			s.SetDescriptor(cp.Address(), &cp)
			return cashClass
		}},
	} {
		t.Run(tc.label, func(t *testing.T) {
			state := catalog.CloneState(view.State())
			changed := tc.alter(state)
			if _, err := extension.BtreeGiSTClassBindings(view.WithState(state), changed); err == nil {
				t.Fatal("accepted altered compound graph")
			}
		})
	}

	// Rename publishes successor generation and invalidates stale class descriptor.
	enginetest.Run(t, e, "ALTER OPERATOR CLASS gist_cash_ops USING gist RENAME TO gist_cash_renamed")
	current := e.CatalogRead()
	renamed, _ := current.DefaultOperatorClass(783, 790)
	if renamed.Name() != "gist_cash_renamed" || renamed.Address() != cashClass.Address() || renamed.Revision() == cashClass.Revision() {
		t.Fatal("rename did not publish a successor generation")
	}
	if b, err := extension.BtreeGiSTClassBindings(current, renamed); err != nil || b.Search[5] != 901 || b.Distance == 0 {
		t.Fatal("current renamed cash class lost its graph", b, err)
	}
	if _, err := extension.BtreeGiSTClassBindings(current, cashClass); err == nil {
		t.Fatal("accepted stale cash class in current catalog")
	}
}

func TestBtreeGiSTCompoundReplay(t *testing.T) {
	source := engine.New()
	for _, statement := range []string{
		"CREATE SCHEMA cg_recipe",
		"CREATE EXTENSION btree_gist SCHEMA cg_recipe",
		"CREATE TYPE cg_recipe.status AS ENUM('z','a','m')",
		"CREATE TABLE cg_recipe.keys (m money, b bit(3), v varbit, e cg_recipe.status)",
		"INSERT INTO cg_recipe.keys VALUES ('$1.25','100','01','a'),(NULL,NULL,NULL,NULL)",
		"CREATE INDEX cg_recipe_i ON cg_recipe.keys USING gist(m cg_recipe.gist_cash_ops, b cg_recipe.gist_bit_ops, v cg_recipe.gist_vbit_ops, e cg_recipe.gist_enum_ops)",
		"ALTER OPERATOR FAMILY cg_recipe.gist_cash_ops USING gist RENAME TO opaque_cash_family",
		"ALTER OPERATOR CLASS cg_recipe.gist_cash_ops USING gist RENAME TO opaque_cash_class",
		"ALTER FUNCTION cg_recipe.cash_dist(money,money) RENAME TO opaque_cash_dist",
		"ALTER OPERATOR CLASS cg_recipe.gist_enum_ops USING gist RENAME TO opaque_enum_class",
	} {
		enginetest.Run(t, source, statement)
	}
	old := source.CatalogRead()
	oldCash, _ := old.DefaultOperatorClass(783, 790)
	oldEnum, _ := old.DefaultOperatorClass(783, 3500)
	var dump bytes.Buffer
	if err := engine.Dump(t.Context(), source, &dump); err != nil {
		t.Fatal(err)
	}
	target := engine.New()
	if err := engine.Restore(t.Context(), target, bytes.NewReader(dump.Bytes())); err != nil {
		t.Fatal(err)
	}
	view := target.CatalogRead()
	cashClass, _ := view.DefaultOperatorClass(783, 790)
	binding, err := extension.BtreeGiSTClassBindings(view, cashClass)
	if err != nil || binding.Search[2] != 900 || binding.Distance == 0 || cashClass.Name() != "opaque_cash_class" ||
		cashClass.Origin.Declaration != oldCash.Origin.Declaration || cashClass.Origin.Installation == oldCash.Origin.Installation {
		t.Fatal("restore did not bind independent cash class", binding, err)
	}
	if _, err := extension.BtreeGiSTClassBindings(view, oldCash); err == nil {
		t.Fatal("destination admitted source cash class generation")
	}
	enumClass, _ := view.DefaultOperatorClass(783, 3500)
	enumBinding, err := extension.BtreeGiSTClassBindings(view, enumClass)
	if err != nil || enumBinding.Search[2] != 3516 || enumBinding.Distance != 0 || enumClass.Name() != "opaque_enum_class" ||
		enumClass.Origin.Installation == oldEnum.Origin.Installation {
		t.Fatal("restore did not bind independent enum class", enumBinding, err)
	}
	if _, err := extension.BtreeGiSTClassBindings(view, oldEnum); err == nil {
		t.Fatal("destination admitted source enum class generation")
	}
	operator, _ := view.Operator(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: binding.Distance})
	procedure := view.MustProcedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: operator.Function})
	if symbol, err := extension.ProcedureSymbol(view, procedure); err != nil || symbol != "cash_dist" || procedure.Name() != "opaque_cash_dist" {
		t.Fatal("replay lost cash_dist provenance", symbol, err)
	}
	var found bool
	for _, d := range view.Descriptors() {
		idx, ok := d.(*catalog.Relation)
		if !ok || idx.Name() != "cg_recipe_i" {
			continue
		}
		found = true
		root := target.Storage.IndexRoots[idx.Address()]
		if idx.SQLIndex.Keys[0].Class.OID() != uint32(cashClass.Address().ObjectID) ||
			idx.SQLIndex.Keys[3].Class.OID() != uint32(enumClass.Address().ObjectID) ||
			root == nil || len(root.Entries) != 2 {
			t.Fatal("restore did not rebind compound index membership", idx, root)
		}
	}
	if !found {
		t.Fatal("restore omitted compound GiST index")
	}
}
