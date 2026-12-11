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

func TestBtreeGiSTTextBinding(t *testing.T) {
	e := engine.New()
	before := e.CatalogRead()
	enginetest.Run(t, e, "CREATE EXTENSION btree_gist VERSION '1.8'")
	view := e.CatalogRead()

	textType, _ := view.LookupType(sqltype.Text)
	varcharType, _ := view.LookupType(sqltype.VarChar)
	bpcharType, _ := view.LookupType(sqltype.BPChar)
	byteaType, _ := view.LookupType(sqltype.Bytea)
	int4Type, _ := view.LookupType(sqltype.Int4)

	for _, witness := range []struct {
		input   ids.OID
		search  [6]ids.OID
		accepts []*sqltype.Descriptor
		rejects []*sqltype.Descriptor
	}{
		{
			input:   25,
			search:  [6]ids.OID{664, 665, 98, 667, 666, 531},
			accepts: []*sqltype.Descriptor{textType, varcharType},
			rejects: []*sqltype.Descriptor{bpcharType, byteaType, int4Type},
		},
		{
			input:   1042,
			search:  [6]ids.OID{1058, 1059, 1054, 1061, 1060, 1057},
			accepts: []*sqltype.Descriptor{bpcharType, textType, varcharType},
			rejects: []*sqltype.Descriptor{byteaType, int4Type},
		},
		{
			input:   17,
			search:  [6]ids.OID{1957, 1958, 1955, 1960, 1959, 1956},
			accepts: []*sqltype.Descriptor{byteaType},
			rejects: []*sqltype.Descriptor{textType, varcharType, bpcharType, int4Type},
		},
	} {
		if _, ok := before.DefaultOperatorClass(783, witness.input); ok {
			t.Fatal("installation leaked into predecessor", witness.input)
		}
		class, ok := view.DefaultOperatorClass(783, witness.input)
		if !ok {
			t.Fatal("missing installed text GiST class", witness.input)
		}
		b, err := extension.BtreeGiSTClassBindings(view, class)
		if err != nil || b.Search != witness.search || b.Distance != 0 {
			t.Fatal("wrong installed text GiST graph", witness.input, b, err)
		}
		key := view.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: class.StorageType})
		array := view.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(key.Array)})
		if key.Name() != "gbtreekey_var" || key.SQLType.PostgreSQLTypeLength() != -1 ||
			array.SQLType.Element() != key.SQLType || array.Extension != key.Extension {
			t.Fatal("wrong storage key and implicit array", key, array)
		}
		var diagnostic *sqlstate.Error
		if _, err := key.SQLType.Input(t.Context(), "opaque", -1); !errors.As(err, &diagnostic) ||
			diagnostic.Code != "0A000" || diagnostic.Message != "cannot accept a value of type "+key.Name() {
			t.Fatal("storage key acquired nonnull public input", err)
		}
		resolved, _ := view.IndexClass(class.Address().ObjectID)
		for _, typ := range witness.accepts {
			if !resolved.Accepts(typ) {
				t.Fatalf("class %s rejected expected type %s", class.Name(), typ.Name())
			}
		}
		for _, typ := range witness.rejects {
			if resolved.Accepts(typ) {
				t.Fatalf("class %s admitted incompatible type %s", class.Name(), typ.Name())
			}
		}
		if _, err := routine.BindClassSupport(view, resolved); err != nil {
			t.Fatal("common class binding disagrees", witness.input, err)
		}
	}

	// Verify shared support procedure addresses between gist_text_ops and gist_bpchar_ops.
	textClass, _ := view.DefaultOperatorClass(783, 25)
	bpcharClass, _ := view.DefaultOperatorClass(783, 1042)
	for _, slot := range []int16{2, 4, 5, 6, 7, 9} {
		tSup, okT := view.FamilySupport(textClass.Family, 25, 25, slot)
		bSup, okB := view.FamilySupport(bpcharClass.Family, 1042, 1042, slot)
		if !okT || !okB || tSup.Function != bSup.Function {
			t.Fatalf("slot %d not shared between text and bpchar: text=%v(%t) bpchar=%v(%t)", slot, tSup, okT, bSup, okB)
		}
	}
	for _, slot := range []int16{1, 3, 11} {
		tSup, okT := view.FamilySupport(textClass.Family, 25, 25, slot)
		bSup, okB := view.FamilySupport(bpcharClass.Family, 1042, 1042, slot)
		if !okT || !okB || tSup.Function == bSup.Function {
			t.Fatalf("slot %d unexpectedly shared between text and bpchar: text=%v bpchar=%v", slot, tSup, bSup)
		}
	}

	// Tampered support and origin graphs must be rejected.
	support, _ := view.FamilySupport(textClass.Family, 25, 25, 7)
	helper := view.MustProcedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: support.Function})
	for _, tc := range []struct {
		label string
		alter func(*catalog.State) *catalog.OperatorClass
	}{
		{"missing origin", func(s *catalog.State) *catalog.OperatorClass {
			copy := *textClass
			copy.Origin = nil
			s.SetDescriptor(copy.Address(), &copy)
			return &copy
		}},
		{"foreign installation seal", func(s *catalog.State) *catalog.OperatorClass {
			copy := *textClass
			previous := copy.Origin.Installation
			foreign := catalog.NewInstallation(previous.Cohort, previous.Provider, previous.Version, previous.Implementation, previous.Members)
			foreign.Declarations = previous.Declarations
			copy.Origin = &catalog.InstalledOrigin{Installation: foreign, Declaration: copy.Origin.Declaration}
			s.SetDescriptor(copy.Address(), &copy)
			return &copy
		}},
		{"changed support owner", func(s *catalog.State) *catalog.OperatorClass {
			copy := *support
			copy.InternalOwner = ids.ObjectAddress{}
			s.SetDescriptor(copy.Address(), &copy)
			return textClass
		}},
		{"changed support signature", func(s *catalog.State) *catalog.OperatorClass {
			copy := *helper
			copy.Signature = "2281"
			s.SetDescriptor(copy.Address(), &copy)
			return textClass
		}},
	} {
		t.Run(tc.label, func(t *testing.T) {
			state := catalog.CloneState(view.State())
			changed := tc.alter(state)
			if _, err := extension.BtreeGiSTClassBindings(view.WithState(state), changed); err == nil {
				t.Fatal("accepted altered graph")
			}
		})
	}
}

func TestBtreeGiSTTextReplay(t *testing.T) {
	source := engine.New()
	for _, statement := range []string{
		"CREATE SCHEMA tg_recipe",
		"CREATE EXTENSION btree_gist SCHEMA tg_recipe",
		"CREATE TABLE tg_recipe.keys (t text, v varchar(16), c char(6), b bytea)",
		`INSERT INTO tg_recipe.keys VALUES ('a','a','ab','\x01'),(NULL,NULL,NULL,NULL),('b','b','ab  ','\x02')`,
		"CREATE INDEX tg_recipe_t ON tg_recipe.keys USING gist(t tg_recipe.gist_text_ops)",
		"CREATE INDEX tg_recipe_v ON tg_recipe.keys USING gist(v)",
		"CREATE INDEX tg_recipe_c ON tg_recipe.keys USING gist(c tg_recipe.gist_bpchar_ops)",
		"CREATE INDEX tg_recipe_b ON tg_recipe.keys USING gist(b tg_recipe.gist_bytea_ops)",
		"ALTER TYPE tg_recipe.gbtreekey_var RENAME TO opaque_var_key",
		"ALTER OPERATOR FAMILY tg_recipe.gist_text_ops USING gist RENAME TO opaque_text_family",
		"ALTER OPERATOR CLASS tg_recipe.gist_text_ops USING gist RENAME TO opaque_text_class",
		"ALTER OPERATOR FAMILY tg_recipe.gist_bpchar_ops USING gist RENAME TO opaque_bpchar_family",
		"ALTER OPERATOR CLASS tg_recipe.gist_bpchar_ops USING gist RENAME TO opaque_bpchar_class",
		"ALTER OPERATOR FAMILY tg_recipe.gist_bytea_ops USING gist RENAME TO opaque_bytea_family",
		"ALTER OPERATOR CLASS tg_recipe.gist_bytea_ops USING gist RENAME TO opaque_bytea_class",
	} {
		enginetest.Run(t, source, statement)
	}
	old := source.CatalogRead()
	oldTextClass, _ := old.DefaultOperatorClass(783, 25)
	var dump bytes.Buffer
	if err := engine.Dump(t.Context(), source, &dump); err != nil {
		t.Fatal(err)
	}
	target := engine.New()
	if err := engine.Restore(t.Context(), target, bytes.NewReader(dump.Bytes())); err != nil {
		t.Fatal(err)
	}
	view := target.CatalogRead()
	for _, tc := range []struct {
		input      ids.OID
		className  string
		eqOperator ids.OID
	}{
		{25, "opaque_text_class", 98},
		{1042, "opaque_bpchar_class", 1054},
		{17, "opaque_bytea_class", 1955},
	} {
		class, ok := view.DefaultOperatorClass(783, tc.input)
		if !ok {
			t.Fatal("missing restored class", tc.input)
		}
		binding, err := extension.BtreeGiSTClassBindings(view, class)
		if err != nil || binding.Search[2] != tc.eqOperator || binding.Distance != 0 || class.Name() != tc.className ||
			class.Origin.Installation == oldTextClass.Origin.Installation {
			t.Fatal("restore did not bind independent installed class", tc.input, binding, err)
		}
	}
	if _, err := extension.BtreeGiSTClassBindings(view, oldTextClass); err == nil {
		t.Fatal("destination admitted source class generation")
	}

	textClass, _ := view.DefaultOperatorClass(783, 25)
	key := view.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: textClass.StorageType})
	oldKey := old.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: oldTextClass.StorageType})
	if key.Name() != "opaque_var_key" || key.SQLType == oldKey.SQLType || key.SQLType.PostgreSQLTypeLength() != -1 {
		t.Fatal("replay lost current opaque key type", key)
	}
	in, out, installed, err := catalog.InstalledTypeIO(view, key)
	if err != nil || !installed || in.Result != key.Address().ObjectID || out.Result != 2275 {
		t.Fatal("replay lost actual type codec declarations", err)
	}

	wantIndexes := map[string]sqltype.ID{
		"tg_recipe_t": sqltype.Text,
		"tg_recipe_v": sqltype.VarChar,
		"tg_recipe_c": sqltype.BPChar,
		"tg_recipe_b": sqltype.Bytea,
	}
	seen := make(map[string]bool, len(wantIndexes))
	for _, d := range view.Descriptors() {
		idx, ok := d.(*catalog.Relation)
		if !ok {
			continue
		}
		wantType, ok := wantIndexes[idx.Name()]
		if !ok {
			continue
		}
		seen[idx.Name()] = true
		root := target.Storage.IndexRoots[idx.Address()]
		if root == nil || len(root.Entries) != 3 {
			t.Fatal("restore lost index membership", idx.Name(), root)
		}
		for _, entry := range root.Entries {
			if entry.Keys[0].Type().ID() != wantType {
				t.Fatalf("index %s stored key type %v, want logical %v", idx.Name(), entry.Keys[0].Type().ID(), wantType)
			}
		}
	}
	if len(seen) != len(wantIndexes) {
		t.Fatalf("restored indexes = %v, want all of %v", seen, wantIndexes)
	}
}
