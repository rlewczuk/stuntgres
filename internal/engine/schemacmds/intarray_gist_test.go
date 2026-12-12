package schemacmds_test

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/schemacmds"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

func TestIntarrayGiSTProviderIdentity(t *testing.T) {
	e, ext, queryType := intarrayUnitInstalled(t)
	view := e.CatalogRead()
	members := ext.Installation.Members
	if len(members) < 69 || len(ext.Members) != extension.IntarrayMemberCount+2 {
		t.Fatal("fixed GiST chunk or expanded companion inventory is absent")
	}
	for _, spec := range []struct {
		kind                            extension.IntarrayGiSTKind
		class, prefix                   string
		procSlot, familySlot, classSlot int
		storage                         ids.OID
	}{
		{extension.IntarrayGiSTRange, "gist__int_ops", "g_int_", 49, 65, 66, 0},
		{extension.IntarrayGiSTSignature, "gist__intbig_ops", "g_intbig_", 57, 67, 68, members[3].ObjectID},
	} {
		t.Run(spec.class, func(t *testing.T) {
			family, ok := view.OperatorFamily(members[spec.familySlot])
			if !ok || family.Name() != spec.class || family.Method != 783 || family.Extension != ext.Address() ||
				family.Owner != ext.Owner || family.Namespace() != ext.TargetNamespace || family.Origin.Installation != ext.Installation || family.Origin.Declaration != spec.familySlot {
				t.Fatal("family declaration", family)
			}
			fact, ok := view.OperatorClass(members[spec.classSlot].ObjectID)
			if !ok || fact.Address() != members[spec.classSlot] || fact.Name() != spec.class || fact.Method != 783 || fact.InputType != 1007 ||
				fact.StorageType != spec.storage || fact.Default != (spec.storage == 0) || fact.Family != family.Address().ObjectID || fact.Extension != ext.Address() ||
				fact.Owner != ext.Owner || fact.Namespace() != ext.TargetNamespace || fact.Origin.Installation != ext.Installation || fact.Origin.Declaration != spec.classSlot {
				t.Fatal("class declaration", fact)
			}
			class, ok := view.IndexClass(fact.Address().ObjectID)
			if !ok || extension.IntarrayGiSTClassKind(view, class) != spec.kind {
				t.Fatal("class authority was not admitted")
			}
			if _, err := routine.BindClassSupport(view, class); err != nil {
				t.Fatal("hard graph was not admitted", err)
			}
			key := spec.storage
			if key == 0 {
				key = 1007
			}
			for i, support := range []struct {
				number int16
				name   string
				args   catalog.ProcedureSignature
				result ids.OID
				hard   bool
			}{
				{1, "consistent", "2281,1007,21,26,2281", 16, true},
				{2, "union", "2281,2281", key, true},
				{3, "compress", "2281", 2281, false},
				{4, "decompress", "2281", 2281, false},
				{5, "penalty", "2281,2281,2281", 2281, true},
				{6, "picksplit", "2281,2281", 2281, true},
				{7, "same", catalog.ProcedureSignature(fmt.Sprintf("%d,%d,2281", key, key)), 2281, true},
				{10, "options", "2281", 2278, false},
			} {
				slot, name := spec.procSlot+i, spec.prefix+support.name
				proc := view.MustProcedure(members[slot])
				symbol, err := extension.ProcedureSymbol(view, proc)
				if err != nil || symbol != name || proc.Name() != name || extension.IntarrayProcedureName(name) || proc.Signature != support.args || proc.Result != support.result ||
					proc.Strict != (support.number != 10) || proc.Volatility != expr.Immutable || proc.Installed.Parallel != 's' || proc.RoutineKind != catalog.FunctionRoutine ||
					proc.ReturnsSet() || proc.SecurityDefiner || proc.CostEstimate() != 1 || proc.RowEstimate() != 0 || proc.Owner != ext.Owner || proc.Namespace() != ext.TargetNamespace ||
					proc.Origin.Installation != ext.Installation || proc.Origin.Declaration != slot || proc.Display != (catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: name, Binary: "$libdir/_int", HasBinary: true}) {
					t.Fatal("procedure declaration", proc, symbol, err)
				}
				row, ok := view.FamilySupport(fact.Family, 1007, 1007, support.number)
				owner := ids.ObjectAddress{}
				if support.hard {
					owner = fact.Address()
				}
				if !ok || row.Number != support.number || row.Function != proc.Address().ObjectID || row.InternalOwner != owner || !row.CatalogVisible ||
					catalog.DescriptorOrigin(row) != nil || catalog.ExtensionMembership(row) != (ids.ObjectAddress{}) || extension.IntarrayGiSTSupportKind(view, class, support.number) != spec.kind {
					t.Fatal("support row", support.number, row)
				}
				dependency := catalog.FamilyDependency{Address: family.Address(), Kind: 'a'}
				implementation := catalog.FamilyDependency{Address: proc.Address(), Kind: 'a'}
				if support.hard {
					dependency = catalog.FamilyDependency{Address: fact.Address(), Kind: 'i'}
					implementation.Kind = 'n'
				}
				deps := catalog.OperatorFamilyDependencies(view, row)
				if !slices.Contains(deps, dependency) || !slices.Contains(deps, implementation) {
					t.Fatal("support dependencies", support.number, deps)
				}
			}
			for _, strategy := range []struct {
				number      int16
				left, right ids.OID
				operator    ids.OID
			}{
				{3, 1007, 1007, members[22].ObjectID}, {6, 2277, 2277, 1070},
				{7, 1007, 1007, members[23].ObjectID}, {20, 1007, queryType.Address().ObjectID, members[47].ObjectID},
			} {
				row, found := view.FamilyOperator(fact.Family, strategy.left, strategy.right, strategy.number, 's')
				op, admitted := extension.IntarrayGiSTStrategy(view, class, strategy.number)
				if !found || !admitted || row.SortFamily != 0 || row.Method != 783 || row.Operator != strategy.operator || op.Address().ObjectID != strategy.operator ||
					row.InternalOwner != (ids.ObjectAddress{}) || catalog.DescriptorOrigin(row) != nil || catalog.ExtensionMembership(row) != (ids.ObjectAddress{}) {
					t.Fatal("search row", strategy.number, row, op)
				}
			}
			operators, supports := 0, 0
			for _, d := range view.Descriptors() {
				switch row := d.(type) {
				case *catalog.OperatorFamilyOperator:
					if row.Family == fact.Family {
						operators++
					}
				case *catalog.OperatorFamilySupport:
					if row.Family == fact.Family {
						supports++
					}
				}
			}
			if operators != 4 || supports != 8 {
				t.Fatal("unexpected whole family inventory", operators, supports)
			}
		})
	}
	t.Run("authority_and_retained_view", func(t *testing.T) {
		testIntarrayGiSTAuthority(t, e, view, ext)
	})
	t.Run("late_collisions", testIntarrayGiSTCollisions)
}

func testIntarrayGiSTAuthority(t *testing.T, e *core.Engine, view catalog.Read, ext *catalog.Extension) {
	t.Helper()
	members := ext.Installation.Members
	fact, _ := view.OperatorClass(members[66].ObjectID)
	family, _ := view.OperatorFamily(members[65])
	class, _ := view.IndexClass(fact.Address().ObjectID)
	for _, test := range []struct {
		name    string
		corrupt func(*catalog.State)
	}{
		{"stripped_class", func(state *catalog.State) { bad := *fact; bad.Origin = nil; state.SetDescriptor(bad.Address(), &bad) }},
		{"stripped_family", func(state *catalog.State) { bad := *family; bad.Origin = nil; state.SetDescriptor(bad.Address(), &bad) }},
		{"foreign_owner", func(state *catalog.State) {
			bad := *fact
			bad.Owner = new(authorization.Domain).Principal(fact.Owner.ID())
			state.SetDescriptor(bad.Address(), &bad)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			state := catalog.CloneState(view.State())
			test.corrupt(state)
			changed := view.WithState(state)
			if extension.IntarrayGiSTClassKind(changed, class) != 0 || extension.IntarrayGiSTSupportKind(changed, class, 10) != 0 {
				t.Fatal("unsealed class/family gained capability")
			}
			if _, err := routine.BindClassSupport(changed, class); err == nil {
				t.Fatal("invalid sealed class/family bound")
			}
		})
	}
	for _, callback := range []struct {
		slot        int16
		foreignSlot int
	}{
		{1, 57}, {3, 59}, {10, 64},
	} {
		t.Run(fmt.Sprint("foreign_support_", callback.slot), func(t *testing.T) {
			state := catalog.CloneState(view.State())
			row, _ := view.FamilySupport(fact.Family, 1007, 1007, callback.slot)
			bad := *row
			bad.Function = members[callback.foreignSlot].ObjectID // Same signature, wrong class role.
			state.SetDescriptor(bad.Address(), &bad)
			changed := view.WithState(state)
			if extension.IntarrayGiSTClassKind(changed, class) != extension.IntarrayGiSTRange || extension.IntarrayGiSTSupportKind(changed, class, callback.slot) != 0 {
				t.Fatal("class identity and exact callback authority were conflated")
			}
			if _, err := routine.BindClassSupport(changed, class); (err != nil) != (callback.slot == 1) {
				t.Fatal("hard/loose binding policy", err)
			}
		})
	}
	state := catalog.CloneState(view.State())
	proc := *view.MustProcedure(members[56])
	proc.Strict = true
	state.SetDescriptor(proc.Address(), &proc)
	if extension.IntarrayGiSTSupportKind(view.WithState(state), class, 10) != 0 || extension.IntarrayGiSTSupportKind(view, class, 10) != extension.IntarrayGiSTRange {
		t.Fatal("forged routine changed or inherited retained callback authority")
	}
	search, _ := view.FamilyOperator(fact.Family, 1007, 1007, 3, 's')
	wrong := *search
	wrong.Operator = members[23].ObjectID // Same operand/result types, wrong operator.
	state.SetDescriptor(wrong.Address(), &wrong)
	if _, ok := extension.IntarrayGiSTStrategy(view.WithState(state), class, 3); ok {
		t.Fatal("substituted overlap strategy acquired authority")
	}
	if original, ok := extension.IntarrayGiSTStrategy(view, class, 3); !ok || original.Address() != members[22] {
		t.Fatal("substitution changed the retained strategy", original)
	}
	op, done := enginetest.RoleOperation(t, e, "postgres")
	defer done()
	enginetest.RoleExecute(t, e, op, "CREATE SCHEMA gist_lookalike")
	enginetest.RoleExecute(t, e, op, "CREATE OPERATOR CLASS gist_lookalike.gist__int_ops FOR TYPE integer[] USING gist FAMILY public.gist__int_ops AS STORAGE integer[]")
	changed := e.CatalogRead()
	ns := changed.NameAddress(ids.NameKey{ClassID: ids.NamespaceClassID, Name: "gist_lookalike"})
	ordinary, ok := changed.LookupOperatorClass(ns, 783, fact.Name())
	if !ok || ordinary.Family != fact.Family {
		t.Fatal("ordinary class did not use the real installed family", ordinary)
	}
	lookalike, _ := changed.IndexClass(ordinary.Address().ObjectID)
	if extension.IntarrayGiSTClassKind(changed, lookalike) != 0 || extension.IntarrayGiSTSupportKind(changed, lookalike, 3) != 0 {
		t.Fatal("ordinary class inherited stock authority from name/family")
	}
	if _, ok := extension.IntarrayGiSTStrategy(changed, lookalike, 6); ok {
		t.Fatal("ordinary class inherited strategy authority")
	}
	enginetest.RoleExecute(t, e, op, "ALTER OPERATOR CLASS public.gist__int_ops USING gist RENAME TO gist_relabelled")
	enginetest.RoleExecute(t, e, op, "ALTER OPERATOR FAMILY public.gist__int_ops USING gist RENAME TO gist_family_relabelled")
	retagged := e.CatalogRead()
	if extension.IntarrayGiSTSupportKind(retagged, class, 3) != extension.IntarrayGiSTRange {
		t.Fatal("presentation relabeling lost authentic compression authority")
	}
	enginetest.RoleExecute(t, e, op, "DROP EXTENSION intarray CASCADE")
	enginetest.RoleExecute(t, e, op, "CREATE EXTENSION intarray")
	later := e.CatalogRead()
	if extension.IntarrayGiSTClassKind(later, class) != 0 || extension.IntarrayGiSTSupportKind(view, class, 3) != extension.IntarrayGiSTRange {
		t.Fatal("same-spelling replacement authorized predecessor or changed retained view")
	}
}

func testIntarrayGiSTCollisions(t *testing.T) {
	checkSupportCollision := func(t *testing.T, diagnostic *sqlstate.Error, name, context string) {
		t.Helper()
		want := sqlstate.New("42723", `function "`+name+`" already exists with same argument types`)
		want.Context = context
		if *diagnostic != *want {
			t.Fatalf("support collision diagnostic = %#v, want %#v", diagnostic, want)
		}
	}
	for _, test := range []struct{ name, args, context string }{
		{"g_int_consistent", "internal,integer[],smallint,oid,internal", "SQL statement \"CREATE FUNCTION g_int_consistent(internal,_int4,smallint,oid,internal)\nRETURNS bool\nAS '$libdir/_int'\nLANGUAGE C IMMUTABLE STRICT PARALLEL SAFE\"\nextension script file \"intarray--1.2.sql\", near line 361"},
		{"g_intbig_compress", "internal", "SQL statement \"CREATE FUNCTION g_intbig_compress(internal)\nRETURNS internal\nAS '$libdir/_int'\nLANGUAGE C IMMUTABLE STRICT PARALLEL SAFE\"\nextension script file \"intarray--1.2.sql\", near line 443"},
		{"g_intbig_options", "internal", "SQL statement \"CREATE FUNCTION g_intbig_options(internal)\nRETURNS void\nAS '$libdir/_int', 'g_intbig_options'\nLANGUAGE C IMMUTABLE PARALLEL SAFE\"\nextension script file \"intarray--1.2--1.3.sql\", near line 11"},
	} {
		t.Run(test.name, func(t *testing.T) {
			e := engine.New()
			op, done := enginetest.RoleOperation(t, e, "postgres")
			defer done()
			enginetest.RoleExecute(t, e, op, "CREATE EXTENSION intarray")
			enginetest.RoleExecute(t, e, op, "ALTER EXTENSION intarray DROP FUNCTION public."+test.name+"("+test.args+")")
			enginetest.RoleExecute(t, e, op, "DROP EXTENSION intarray")
			before := e.Catalog.State
			e.Mu.Lock()
			stage, err := schemacmds.StageExtensionLocked(&core.StatementScope{Op: op}, &parser.CreateExtension{Name: parser.Identifier{Text: "intarray"}})
			e.Mu.Unlock()
			extensionUnitDiscardFailed(t, e, stage)
			var diagnostic *sqlstate.Error
			if !errors.As(err, &diagnostic) || e.Catalog.State != before {
				t.Fatal("late GiST collision escaped the installation candidate", diagnostic, err)
			}
			checkSupportCollision(t, diagnostic, test.name, test.context)
		})
	}
	for _, test := range []struct {
		name, code string
		setup      []string
	}{
		{"family", "42710", []string{"CREATE OPERATOR FAMILY public.gist__intbig_ops USING gist"}},
		{"class", "42710", []string{
			"CREATE OPERATOR FAMILY public.gist_collision USING gist",
			"CREATE OPERATOR CLASS public.gist__intbig_ops FOR TYPE integer[] USING gist FAMILY public.gist_collision AS STORAGE bigint",
		}},
		{"default", "42710", []string{"CREATE OPERATOR CLASS public.gist_existing_default DEFAULT FOR TYPE integer[] USING gist AS STORAGE bigint"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			e := engine.New()
			op, done := enginetest.RoleOperation(t, e, "postgres")
			defer done()
			for _, sql := range test.setup {
				enginetest.RoleExecute(t, e, op, sql)
			}
			before := e.Catalog.State
			e.Mu.Lock()
			stage, err := schemacmds.StageExtensionLocked(&core.StatementScope{Op: op}, &parser.CreateExtension{Name: parser.Identifier{Text: "intarray"}})
			e.Mu.Unlock()
			extensionUnitDiscardFailed(t, e, stage)
			var diagnostic *sqlstate.Error
			if !errors.As(err, &diagnostic) || diagnostic.Code != test.code || e.Catalog.State != before {
				t.Fatal("late GiST collision escaped the installation candidate", diagnostic, err)
			}
		})
	}
}
