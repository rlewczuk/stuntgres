package enginetests_test

import (
	"fmt"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
)

func pgTrgmIndexCatalog(t *testing.T, e *core.Engine) (catalog.Read, *catalog.Extension, *catalog.OperatorClass, *catalog.OperatorClass) {
	t.Helper()
	view := e.CatalogRead()
	ext := view.MustExtension(view.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: "pg_trgm"}))
	class := func(name string, method ids.OID) *catalog.OperatorClass {
		key := ids.NameKey{ClassID: ids.OperatorClassCatalogID, Namespace: ext.TargetNamespace, Name: name, Signature: fmt.Sprint(method)}
		d, ok := view.OperatorClass(view.NameAddress(key).ObjectID)
		if !ok {
			t.Fatalf("missing installed class %s", name)
		}
		return d
	}
	return view, ext, class("gin_trgm_ops", 2742), class("gist_trgm_ops", 783)
}

func TestPgTrgmIndexBindings(t *testing.T) {
	e := engine.New()
	enginetest.Run(t, e, "CREATE EXTENSION pg_trgm")
	view, ext, gin, gist := pgTrgmIndexCatalog(t, e)
	if len(ext.Installation.Members) != 46 || len(ext.Installation.Declarations) != 46 || len(ext.Members) != 47 || len(ext.Installation.FamilyMembers) != 33 {
		t.Fatal("sealed declaration recipe must exclude the generated array and seal all 33 family rows")
	}
	if err := extension.StockPgTrgm.ValidateExtension(view, ext); err != nil {
		t.Fatal(err)
	}
	base := view.MustType(ext.Installation.Members[26])
	array := view.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(base.Array)})
	if base.Name() != "gtrgm" || !base.SQLType.IsGtrgm() || !base.SQLType.Concrete() || base.Origin.Declaration != 26 ||
		array.Name() != "_gtrgm" || array.SQLType.Concrete() || array.Origin != nil || array.SQLType.Element() != base.SQLType ||
		array.Namespace() != base.Namespace() || array.Owner != base.Owner || array.ObjectRevision == 0 ||
		!slices.Contains(ext.Members, array.Address()) || slices.Contains(ext.Installation.Members, array.Address()) {
		t.Fatal("base and generated array lost reciprocal identity/provenance")
	}
	if role, err := extension.MemberTypeRole(view, ext, array); err != nil || role != "gtrgm[]" {
		t.Fatal("array has no matching symbolic companion role", role, err)
	}
	byClass := map[ids.OID]int{}
	for n, addr := range ext.Members {
		d := view.Get(addr)
		if d == nil || d.Namespace() != ext.TargetNamespace || catalog.ExtensionMembership(d) != ext.Address() {
			t.Fatalf("missing reciprocal member %d: %v", n, addr)
		}
		if n < 46 {
			o := catalog.DescriptorOrigin(d)
			if !o.Valid(addr) || o.Installation != ext.Installation || o.Declaration != n {
				t.Fatalf("not an original installed slot: %v", addr)
			}
		} else if d != array {
			t.Fatalf("unexpected unsealed member %v", addr)
		}
		byClass[addr.ClassID]++
	}
	for class, want := range map[ids.OID]int{ids.TypeClassID: 2, ids.ProcedureClassID: 31, ids.OperatorClassID: 10, ids.OperatorClassCatalogID: 2, ids.OperatorFamilyClassID: 2} {
		if byClass[class] != want {
			t.Fatalf("class %d: got %d members, want %d", class, byClass[class], want)
		}
	}
	in, out, installed, err := catalog.InstalledTypeIO(view, base)
	if err != nil || !installed || in != view.MustProcedure(ext.Installation.Members[27]) || out != view.MustProcedure(ext.Installation.Members[28]) ||
		in.Name() != "gtrgm_in" || in.Signature != "2275" || in.Result != base.Address().ObjectID ||
		out.Name() != "gtrgm_out" || out.Signature != catalog.ProcedureSignature(fmt.Sprint(base.Address().ObjectID)) || out.Result != 2275 {
		t.Fatal("opaque type I/O is not its original released pair", err)
	}
	for _, proc := range []*catalog.Procedure{in, out} {
		assertPgTrgmIndexProcedure(t, proc, base, proc.Name(), true)
	}
	for _, tc := range []struct {
		class    *catalog.OperatorClass
		method   ids.OID
		storage  ids.OID
		support  [11]string
		internal []int
	}{
		{gin, 2742, 23, [11]string{1: "btint4cmp", 2: "gin_extract_value_trgm", 3: "gin_extract_query_trgm", 4: "gin_trgm_consistent", 6: "gin_trgm_triconsistent"}, []int{2, 3}},
		{gist, 783, base.Address().ObjectID, [11]string{1: "gtrgm_consistent", 2: "gtrgm_union", 3: "gtrgm_compress", 4: "gtrgm_decompress", 5: "gtrgm_penalty", 6: "gtrgm_picksplit", 7: "gtrgm_same", 8: "gtrgm_distance", 10: "gtrgm_options"}, []int{1, 2, 5, 6, 7}},
	} {
		class := tc.class
		t.Run(class.Name(), func(t *testing.T) {
			familyAddress := ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: class.Family}
			f, ok := view.OperatorFamily(familyAddress)
			if !ok || f.Name() != class.Name() || f.Namespace() != ext.TargetNamespace || f.Owner != base.Owner ||
				class.Owner != base.Owner || f.Method != tc.method || class.Method != tc.method || class.StorageType != tc.storage || class.InputType != 25 || class.Default {
				t.Fatal("invalid class/family identity, method, owner or storage")
			}
			bindings, err := extension.PgTrgmClassBindings(view, class)
			if err != nil {
				t.Fatal(err)
			}
			for number, name := range tc.support {
				row := bindings.Support[number]
				if name == "" {
					if row != nil {
						t.Fatalf("unexpected support %d", number)
					}
					continue
				}
				exact, ok := view.FamilySupport(class.Family, 25, 25, int16(number))
				if !ok || row == nil || row != exact || !row.CatalogVisible || slices.Contains(ext.Members, row.Address()) {
					t.Fatalf("missing or noncanonical support %d", number)
				}
				p := view.MustProcedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: row.Function})
				if name == "btint4cmp" {
					if p.Name() != name || p.Address().ObjectID != 351 || p.Signature != "23,23" || p.Result != 23 || p.Origin != nil || slices.Contains(ext.Members, p.Address()) {
						t.Fatal("GIN comparator is not the real builtin")
					}
				} else {
					assertPgTrgmIndexProcedure(t, p, base, name, number != 10)
				}
				owner, kind := familyAddress, byte('a')
				if slices.Contains(tc.internal, number) {
					owner, kind = class.Address(), 'i'
				}
				assertPgTrgmFamilyDependency(t, view, row, owner, kind)
			}
			for number, name := range [...]string{"", "%", "<->", "~~", "~~*", "~", "~*", "%>", "<->>", "%>>", "<->>>", "="} {
				row := bindings.Strategies[number]
				sortFamily, purpose := ids.OID(0), byte('s')
				if number == 2 || number == 8 || number == 10 {
					sortFamily, purpose = 1970, 'o'
				}
				if number == 0 || tc.method == 2742 && purpose == 'o' {
					if row != nil {
						t.Fatalf("unexpected strategy %d", number)
					}
					continue
				}
				exact, ok := view.FamilyOperator(class.Family, 25, 25, int16(number), purpose)
				if !ok || row == nil || row != exact || row.SortFamily != sortFamily || slices.Contains(ext.Members, row.Address()) {
					t.Fatalf("missing or noncanonical strategy %d", number)
				}
				op, ok := view.Operator(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: row.Operator})
				if !ok || op.Name() != name || op.Left != 25 || op.Right != 25 {
					t.Fatalf("wrong operator for strategy %d", number)
				}
				assertPgTrgmFamilyDependency(t, view, row, familyAddress, 'a')
			}
		})
	}
}

func assertPgTrgmIndexProcedure(t *testing.T, p *catalog.Procedure, base *catalog.Type, name string, strict bool) {
	t.Helper()
	typeOID := fmt.Sprint(base.Address().ObjectID)
	want := map[string]struct {
		signature catalog.ProcedureSignature
		result    ids.OID
	}{
		"gtrgm_in": {"2275", base.Address().ObjectID}, "gtrgm_out": {catalog.ProcedureSignature(typeOID), 2275},
		"gtrgm_consistent": {"2281,25,21,26,2281", 16}, "gtrgm_union": {"2281,2281", base.Address().ObjectID},
		"gtrgm_compress": {"2281", 2281}, "gtrgm_decompress": {"2281", 2281}, "gtrgm_penalty": {"2281,2281,2281", 2281},
		"gtrgm_picksplit": {"2281,2281", 2281}, "gtrgm_same": {catalog.ProcedureSignature(typeOID + "," + typeOID + ",2281"), 2281},
		"gtrgm_distance": {"2281,25,21,26,2281", 701}, "gtrgm_options": {"2281", 2278},
		"gin_extract_value_trgm": {"25,2281", 2281}, "gin_extract_query_trgm": {"25,2281,21,2281,2281,2281,2281", 2281},
		"gin_trgm_consistent": {"2281,21,25,23,2281,2281,2281,2281", 16}, "gin_trgm_triconsistent": {"2281,21,25,23,2281,2281,2281", 18},
	}[name]
	if p.Name() != name || p.Signature != want.signature || p.Result != want.result || p.Strict != strict || p.Volatility != expr.Immutable ||
		p.Display != (catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: name, Binary: "$libdir/pg_trgm", HasBinary: true}) ||
		p.Installed != (catalog.InstalledRoutineDeclaration{Parallel: 's'}) || p.Namespace() != base.Namespace() || p.Owner != base.Owner ||
		p.RoutineKind != catalog.FunctionRoutine || p.GinSupport != 0 || p.Builtin != nil || p.SQL != nil ||
		p.Implementation != extension.StockPgTrgm || p.Origin.Installation != base.Origin.Installation || p.Extension != base.Extension {
		t.Fatalf("wrong released declaration for %s: %+v", name, p)
	}
}

func assertPgTrgmFamilyDependency(t *testing.T, view catalog.Read, row catalog.Descriptor, owner ids.ObjectAddress, kind byte) {
	t.Helper()
	count := 0
	for _, dependency := range catalog.OperatorFamilyDependencies(view, row) {
		if dependency.Address.ClassID == ids.OperatorFamilyClassID && dependency.Address.ObjectID == 1970 {
			continue
		}
		if dependency.Address.ClassID == ids.OperatorClassCatalogID || dependency.Address.ClassID == ids.OperatorFamilyClassID {
			count++
			if dependency.Address != owner || dependency.Kind != kind {
				t.Fatalf("wrong support/strategy owner: got %v, want %c %v", dependency, kind, owner)
			}
		}
	}
	if count != 1 {
		t.Fatalf("got %d class/family dependency owners, want one", count)
	}
}

func TestPgTrgmIndexBindingProvenance(t *testing.T) {
	e := engine.New()
	enginetest.Run(t, e, "CREATE SCHEMA trigram_moved")
	enginetest.Run(t, e, "CREATE EXTENSION pg_trgm")
	view, ext, gin, gist := pgTrgmIndexCatalog(t, e)
	oldGin, err := extension.PgTrgmClassBindings(view, gin)
	if err != nil {
		t.Fatal(err)
	}
	oldGist, err := extension.PgTrgmClassBindings(view, gist)
	if err != nil {
		t.Fatal(err)
	}
	enginetest.Run(t, e, "ALTER EXTENSION pg_trgm SET SCHEMA trigram_moved")
	enginetest.Run(t, e, "ALTER OPERATOR CLASS trigram_moved.gin_trgm_ops USING gin RENAME TO actual_trgm")
	enginetest.Run(t, e, "ALTER EXTENSION pg_trgm DROP OPERATOR CLASS trigram_moved.actual_trgm USING gin")
	moved := e.CatalogRead()
	newGin, ok := moved.OperatorClass(gin.Address().ObjectID)
	if !ok || newGin == gin || newGin.Origin != gin.Origin || newGin.Extension != (ids.ObjectAddress{}) || newGin.Name() != "actual_trgm" {
		t.Fatal("class relocation/relabel/detach changed its sealed authority")
	}
	if next, err := extension.PgTrgmClassBindings(moved, newGin); err != nil || next != oldGin {
		t.Fatal("actual surviving GIN relationships lost their immutable bindings", err)
	}
	newGist, ok := moved.OperatorClass(gist.Address().ObjectID)
	if !ok || newGist == gist || newGist.Origin != gist.Origin {
		t.Fatal("GiST did not receive a new presentation generation")
	}
	if next, err := extension.PgTrgmClassBindings(moved, newGist); err != nil || next != oldGist {
		t.Fatal("actual surviving GiST relationships lost their immutable bindings", err)
	}
	base := view.MustType(ext.Installation.Members[26])
	newBase := moved.MustType(base.Address())
	array := moved.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(newBase.Array)})
	if newBase == base || newBase.SQLType == base.SQLType || newBase.Namespace() != newGist.Namespace() || array.SQLType.Element() != newBase.SQLType {
		t.Fatal("relocation retained a stale base or array generation")
	}
	if _, err := extension.PgTrgmClassBindings(moved, gin); err == nil {
		t.Fatal("stale class pointer authenticated in the changed catalog")
	}
	for _, tc := range []struct {
		name   string
		change func(*catalog.State) *catalog.OperatorClass
	}{
		{"same-name ordinary class", func(state *catalog.State) *catalog.OperatorClass {
			forged := *newGin
			forged.Origin = nil
			state.SetDescriptor(forged.Address(), &forged)
			return &forged
		}},
		{"wrong GiST storage", func(state *catalog.State) *catalog.OperatorClass {
			forged := *newGist
			forged.StorageType = 23
			state.SetDescriptor(forged.Address(), &forged)
			return &forged
		}},
		{"wrong GIN dependency owner", func(state *catalog.State) *catalog.OperatorClass {
			row := *oldGin.Support[2]
			row.InternalOwner = ids.ObjectAddress{}
			state.SetDescriptor(row.Address(), &row)
			return newGin
		}},
		{"missing consistent support", func(state *catalog.State) *catalog.OperatorClass {
			row := oldGist.Support[1]
			state.UnbindName(catalog.DescriptorNameKey(row))
			state.RemoveDescriptor(row.Address())
			return newGist
		}},
		{"lookalike gtrgm union", func(state *catalog.State) *catalog.OperatorClass {
			p := *moved.MustProcedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: oldGist.Support[2].Function})
			p.Result = 23
			state.SetDescriptor(p.Address(), &p)
			return newGist
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := catalog.CloneState(moved.State())
			class := tc.change(state)
			if binding, err := extension.PgTrgmClassBindings(moved.WithState(state), class); err == nil || binding != (extension.PgTrgmIndexBindings{}) {
				t.Fatal("invalid graph received provider authority")
			}
		})
	}
	for _, tc := range []struct {
		name   string
		change func(*catalog.State) (*catalog.OperatorClass, func(extension.PgTrgmIndexBindings) bool)
	}{
		{"injected unused support", func(state *catalog.State) (*catalog.OperatorClass, func(extension.PgTrgmIndexBindings) bool) {
			row := *oldGin.Support[6]
			row.ObjectAddress.ObjectID, row.Number = ^ids.OID(0), 5
			state.SetDescriptor(row.Address(), &row)
			state.BindName(catalog.DescriptorNameKey(&row), row.Address())
			return newGin, func(b extension.PgTrgmIndexBindings) bool { return b == oldGin && b.Support[5] == nil }
		}},
		{"altered comparator binding", func(state *catalog.State) (*catalog.OperatorClass, func(extension.PgTrgmIndexBindings) bool) {
			row := *oldGin.Support[1]
			row.Function = 350
			state.SetDescriptor(row.Address(), &row)
			return newGin, func(b extension.PgTrgmIndexBindings) bool { return b.Support[1] == nil && b.Support[2] == oldGin.Support[2] }
		}},
		{"wrong search operator", func(state *catalog.State) (*catalog.OperatorClass, func(extension.PgTrgmIndexBindings) bool) {
			row := *oldGin.Strategies[3]
			row.Operator = 1627
			state.SetDescriptor(row.Address(), &row)
			return newGin, func(b extension.PgTrgmIndexBindings) bool { return b.Strategies[3] == nil && b.Strategies[1] == oldGin.Strategies[1] }
		}},
		{"wrong ordering sort family", func(state *catalog.State) (*catalog.OperatorClass, func(extension.PgTrgmIndexBindings) bool) {
			row := *oldGist.Strategies[2]
			row.SortFamily = 1994
			state.SetDescriptor(row.Address(), &row)
			return newGist, func(b extension.PgTrgmIndexBindings) bool { return b.Strategies[2] == nil && b.Strategies[1] == oldGist.Strategies[1] }
		}},
		{"dropped loose GiST search", func(state *catalog.State) (*catalog.OperatorClass, func(extension.PgTrgmIndexBindings) bool) {
			row := oldGist.Strategies[3]
			state.UnbindName(catalog.DescriptorNameKey(row))
			state.RemoveDescriptor(row.Address())
			return newGist, func(b extension.PgTrgmIndexBindings) bool { return b.Strategies[3] == nil && b.Strategies[1] == oldGist.Strategies[1] }
		}},
		{"replaced loose GiST search", func(state *catalog.State) (*catalog.OperatorClass, func(extension.PgTrgmIndexBindings) bool) {
			row := *oldGist.Strategies[3]
			row.ObjectRevision++
			state.SetDescriptor(row.Address(), &row)
			return newGist, func(b extension.PgTrgmIndexBindings) bool { return b.Strategies[3] == nil && b.Strategies[1] == oldGist.Strategies[1] }
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := catalog.CloneState(moved.State())
			class, check := tc.change(state)
			binding, err := extension.PgTrgmClassBindings(moved.WithState(state), class)
			if err != nil || !check(binding) {
				t.Fatalf("loose/unused family mutation gave wrong bindings: %+v, err=%v", binding, err)
			}
		})
	}
}
