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

func TestBtreeGiSTScalarBinding(t *testing.T) {
	e := engine.New()
	before := e.CatalogRead()
	enginetest.Run(t, e, "CREATE EXTENSION btree_gist VERSION '1.8'")
	view := e.CatalogRead()
	for _, witness := range []struct {
		input    ids.OID
		search   [6]ids.OID
		length   int16
		distance bool
	}{
		{21, [6]ids.OID{95, 522, 94, 524, 520, 519}, 4, true},
		{23, [6]ids.OID{97, 523, 96, 525, 521, 518}, 8, true},
		{20, [6]ids.OID{412, 414, 410, 415, 413, 411}, 16, true},
		{700, [6]ids.OID{622, 624, 620, 625, 623, 621}, 8, true},
		{701, [6]ids.OID{672, 673, 670, 675, 674, 671}, 16, true},
		{1700, [6]ids.OID{1754, 1755, 1752, 1757, 1756, 1753}, -1, false},
		{16, [6]ids.OID{58, 1694, 91, 1695, 59, 85}, 2, false},
	} {
		if _, ok := before.DefaultOperatorClass(783, witness.input); ok {
			t.Fatal("installation leaked into predecessor", witness.input)
		}
		class, ok := view.DefaultOperatorClass(783, witness.input)
		if !ok {
			t.Fatal("missing installed scalar GiST class", witness.input)
		}
		b, err := extension.BtreeGiSTClassBindings(view, class)
		if err != nil || b.Search != witness.search || (b.Distance != 0) != witness.distance {
			t.Fatal("wrong installed scalar GiST graph", witness.input, b, err)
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
			t.Fatal("scalar class admitted wrong key type", witness.input)
		}
		if _, err := routine.BindClassSupport(view, resolved); err != nil {
			t.Fatal("common class binding disagrees", witness.input, err)
		}
	}

	class, _ := view.DefaultOperatorClass(783, 23)
	member, _ := view.FamilyOperator(class.Family, 23, 23, 6, 's')
	support, _ := view.FamilySupport(class.Family, 23, 23, 7)
	helper := view.MustProcedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: support.Function})
	for _, tc := range []struct {
		label string
		alter func(*catalog.State) *catalog.OperatorClass
	}{
		{"same name and OID without provenance", func(s *catalog.State) *catalog.OperatorClass {
			copy := *class
			copy.Origin = nil
			s.SetDescriptor(copy.Address(), &copy)
			return &copy
		}},
		{"foreign seal with the same catalog addresses", func(s *catalog.State) *catalog.OperatorClass {
			copy := *class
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
			return class
		}},
		{"changed support signature", func(s *catalog.State) *catalog.OperatorClass {
			copy := *helper
			copy.Signature = "2281"
			s.SetDescriptor(copy.Address(), &copy)
			return class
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
	optional, _ := view.FamilySupport(class.Family, 23, 23, 11)
	for _, replace := range []bool{false, true} {
		state := catalog.CloneState(view.State())
		state.RemoveDescriptor(member.Address())
		state.RemoveDescriptor(optional.Address())
		if replace {
			copy := *member
			copy.ObjectRevision++
			state.SetDescriptor(copy.Address(), &copy)
		}
		binding, err := extension.BtreeGiSTClassBindings(view.WithState(state), class)
		if err != nil || binding.Search != ([6]ids.OID{97, 523, 96, 525, 521, 0}) || binding.Distance == 0 {
			t.Fatal("missing or replaced loose row hid authentic members", replace, binding, err)
		}
	}
	enginetest.Run(t, e, "ALTER OPERATOR CLASS gist_int4_ops USING gist RENAME TO gist_int4_renamed")
	current := e.CatalogRead()
	renamed, _ := current.DefaultOperatorClass(783, 23)
	if renamed.Name() != "gist_int4_renamed" || renamed.Address() != class.Address() || renamed.Revision() == class.Revision() {
		t.Fatal("rename did not publish a successor generation")
	}
	if a, err := extension.BtreeGiSTClassBindings(current, renamed); err != nil || a.Search[5] != 518 {
		t.Fatal("current renamed class lost its graph", a, err)
	}
	if _, err := extension.BtreeGiSTClassBindings(current, class); err == nil {
		t.Fatal("accepted stale class in current catalog")
	}
	if _, err := extension.BtreeGiSTClassBindings(view, class); err != nil {
		t.Fatal("rename damaged retained catalog read", err)
	}
}

func TestBtreeGiSTScalarReplay(t *testing.T) {
	source := engine.New()
	for _, statement := range []string{
		"CREATE SCHEMA sg_recipe",
		"CREATE EXTENSION btree_gist SCHEMA sg_recipe",
		"CREATE TABLE sg_recipe.keys (n integer)",
		"INSERT INTO sg_recipe.keys VALUES (3),(NULL),(-1)",
		"CREATE INDEX sg_recipe_i ON sg_recipe.keys USING gist(n sg_recipe.gist_int4_ops)",
		"ALTER TYPE sg_recipe.gbtreekey8 RENAME TO opaque_key",
		"ALTER OPERATOR FAMILY sg_recipe.gist_int4_ops USING gist RENAME TO opaque_family",
		"ALTER OPERATOR CLASS sg_recipe.gist_int4_ops USING gist RENAME TO opaque_class",
		"ALTER FUNCTION sg_recipe.int4_dist(integer,integer) RENAME TO opaque_distance",
	} {
		enginetest.Run(t, source, statement)
	}
	old := source.CatalogRead()
	oldClass, _ := old.DefaultOperatorClass(783, 23)
	var dump bytes.Buffer
	if err := engine.Dump(t.Context(), source, &dump); err != nil {
		t.Fatal(err)
	}
	target := engine.New()
	if err := engine.Restore(t.Context(), target, bytes.NewReader(dump.Bytes())); err != nil {
		t.Fatal(err)
	}
	view := target.CatalogRead()
	class, _ := view.DefaultOperatorClass(783, 23)
	binding, err := extension.BtreeGiSTClassBindings(view, class)
	if err != nil || binding.Search[2] != 96 || binding.Distance == 0 || class.Name() != "opaque_class" ||
		class.Origin.Declaration != oldClass.Origin.Declaration || class.Origin.Installation == oldClass.Origin.Installation {
		t.Fatal("restore did not bind independent installed class", binding, err)
	}
	if _, err := extension.BtreeGiSTClassBindings(view, oldClass); err == nil {
		t.Fatal("destination admitted source class generation")
	}
	key := view.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: class.StorageType})
	oldKey := old.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: oldClass.StorageType})
	if key.Name() != "opaque_key" || key.SQLType == oldKey.SQLType || key.SQLType.PostgreSQLTypeLength() != 8 {
		t.Fatal("replay lost current opaque key type", key)
	}
	in, out, installed, err := catalog.InstalledTypeIO(view, key)
	if err != nil || !installed || in.Result != key.Address().ObjectID || out.Result != 2275 {
		t.Fatal("replay lost actual type codec declarations", err)
	}
	operator, _ := view.Operator(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: binding.Distance})
	procedure := view.MustProcedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: operator.Function})
	if symbol, err := extension.ProcedureSymbol(view, procedure); err != nil || symbol != "int4_dist" || procedure.Name() != "opaque_distance" {
		t.Fatal("replay lost distance declaration provenance", symbol, err)
	}
	var found bool
	for _, d := range view.Descriptors() {
		idx, ok := d.(*catalog.Relation)
		if !ok || idx.Name() != "sg_recipe_i" {
			continue
		}
		found = true
		root := target.Storage.IndexRoots[idx.Address()]
		if idx.SQLIndex.Keys[0].Class.OID() != uint32(class.Address().ObjectID) || root == nil || len(root.Entries) != 3 {
			t.Fatal("restore did not rebind index membership", idx, root)
		}
		for _, entry := range root.Entries {
			if entry.Keys[0].Type().ID() != sqltype.Int4 {
				t.Fatal("opaque storage key replaced a logical index key", entry)
			}
		}
	}
	if !found {
		t.Fatal("restore omitted scalar GiST index")
	}
}
