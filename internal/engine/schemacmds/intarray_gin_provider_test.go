package schemacmds_test

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/schemacmds"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

var intarrayGINExtensionName = ids.NameKey{ClassID: ids.ExtensionClassID, Name: "intarray"}

func TestIntarrayGINProviderIdentity(t *testing.T) {
	t.Run("fresh", func(t *testing.T) {
		e := engine.New()
		op, done := enginetest.RoleOperation(t, e, "postgres")
		defer done()
		before := e.CatalogRead()
		stage := intarrayUnitStage(t, e, op, "intarray", "")
		staged := e.StageRead(stage)
		ext := staged.MustExtension(staged.NameAddress(intarrayGINExtensionName))
		classAddress := ext.Installation.Members[extension.IntarrayGINClassSlot]
		class, ok := staged.OperatorClass(classAddress.ObjectID)
		if !ok || before.Get(classAddress) != nil || e.CatalogRead().State() != before.State() {
			t.Fatal("class did not remain private before publication")
		}
		bindings, err := extension.IntarrayGINClassBindings(staged, class)
		if err != nil || bindings.QueryType != ext.Installation.Members[0].ObjectID {
			t.Fatal("staged class binding", bindings, err)
		}
		if _, err := extension.IntarrayGINClassBindings(before, class); err == nil {
			t.Fatal("unpublished class acquired authority in its predecessor")
		}
		extensionUnitPublish(t, e, op, stage)
		view := e.CatalogRead()
		live := view.MustExtension(ext.Address())
		class, family := intarrayGINProviderMetadata(t, e, view, live, nil)
		intarrayGINForgery(t, e, view, live, class, family)

		enginetest.RoleExecute(t, e, op, "ALTER OPERATOR CLASS gin__int_ops USING gin RENAME TO ia_gin_renamed")
		enginetest.RoleExecute(t, e, op, "ALTER EXTENSION intarray DROP OPERATOR CLASS ia_gin_renamed USING gin")
		current := e.CatalogRead()
		renamed, ok := current.OperatorClass(classAddress.ObjectID)
		if !ok || renamed.Name() != "ia_gin_renamed" || renamed.Extension != (ids.ObjectAddress{}) {
			t.Fatal("class presentation or attachment did not change", renamed)
		}
		if b, err := extension.IntarrayGINClassBindings(current, renamed); err != nil || b != bindings {
			t.Fatal("legal class presentation or attachment lost provider identity", b, err)
		}
		if _, err := extension.IntarrayGINClassBindings(current, class); err == nil {
			t.Fatal("predecessor revision acquired current authority")
		}
		const consistent = "ginint4_consistent(internal,smallint,integer[],integer,internal,internal,internal,internal)"
		enginetest.RoleExecute(t, e, op, "ALTER EXTENSION intarray DROP FUNCTION "+consistent)
		enginetest.RoleExecute(t, e, op, "DROP FUNCTION "+consistent)
		retired := e.CatalogRead()
		stillLive, ok := retired.OperatorClass(classAddress.ObjectID)
		if !ok || retired.Get(family.Address()) == nil {
			t.Fatal("loose support procedure retirement dropped class or family")
		}
		if _, err := extension.IntarrayGINClassBindings(retired, stillLive); err == nil {
			t.Fatal("retired support procedure left a bindable GIN class")
		}
		if err := extension.StockIntarray.ValidateExtension(retired, retired.MustExtension(ext.Address())); err != nil {
			t.Fatal("retired support procedure revoked unrelated declarations", err)
		}
		enginetest.RoleExecute(t, e, op, "SELECT ARRAY[1,2] @@ '1&!3'::query_int")
	})

	t.Run("reused_family_and_late_collision", func(t *testing.T) {
		e := engine.New()
		op, done := enginetest.RoleOperation(t, e, "postgres")
		defer done()
		enginetest.RoleExecute(t, e, op, "CREATE OPERATOR FAMILY gin__int_ops USING gin")
		enginetest.RoleExecute(t, e, op, "ALTER OPERATOR FAMILY gin__int_ops USING gin ADD OPERATOR 3 pg_catalog.=(integer,integer)")
		enginetest.RoleExecute(t, e, op, "CREATE ROLE ia_gin_family_owner SUPERUSER")
		enginetest.RoleExecute(t, e, op, "ALTER OPERATOR FAMILY gin__int_ops USING gin OWNER TO ia_gin_family_owner")
		pre := e.CatalogRead()
		namespace := ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PublicNamespaceOID}
		familyAddress := pre.NameAddress(catalog.FamilyNameKey(namespace, 2742, "gin__int_ops"))
		incumbent, ok := pre.OperatorFamily(familyAddress)
		if !ok {
			t.Fatal("missing preexisting family")
		}
		extra, ok := pre.FamilyOperator(familyAddress.ObjectID, 23, 23, 3, 's')
		if !ok {
			t.Fatal("missing unrelated preexisting member")
		}
		stage := intarrayUnitStage(t, e, op, "intarray", "")
		staged := e.StageRead(stage)
		if staged.Get(familyAddress) != incumbent || staged.Get(extra.Address()) != extra || stage.Get(familyAddress) != nil {
			t.Fatal("reuse staged a replacement of the incumbent family or member")
		}
		extensionUnitPublish(t, e, op, stage)
		view := e.CatalogRead()
		ext := view.MustExtension(view.NameAddress(intarrayGINExtensionName))
		class, family := intarrayGINProviderMetadata(t, e, view, ext, incumbent)
		if family.Owner == ext.Owner || view.Get(extra.Address()) != extra {
			t.Fatal("reuse changed the incumbent owner or unrelated member")
		}
		equality, ok := view.FamilyOperator(class.Family, 2277, 2277, 6, 's')
		if !ok {
			t.Fatal("no equality row")
		}
		comparator, ok := view.FamilySupport(class.Family, 1007, 1007, 1)
		if !ok {
			t.Fatal("no comparator row")
		}

		enginetest.RoleExecute(t, e, op, "DROP EXTENSION intarray CASCADE")
		before := e.CatalogRead()
		for _, d := range []catalog.Descriptor{incumbent, extra, equality, comparator} {
			if before.Get(d.Address()) != d {
				t.Fatal("reused family or loose member did not survive retirement", d)
			}
		}
		for _, address := range ext.Members {
			if before.Get(address) != nil {
				t.Fatal("retired installed declaration survived", address)
			}
		}
		for _, d := range []catalog.Descriptor{equality, comparator} {
			if catalog.ExtensionMembership(d) != (ids.ObjectAddress{}) || catalog.OperatorFamilyMemberOwner(d) != (ids.ObjectAddress{}) {
				t.Fatal("surviving row is not a loose member", d)
			}
		}
		e.Mu.Lock()
		failed, err := schemacmds.StageExtensionLocked(&core.StatementScope{Op: op}, &parser.CreateExtension{Name: parser.Identifier{Text: "intarray"}})
		e.Mu.Unlock()
		extensionUnitDiscardFailed(t, e, failed)
		var diagnostic *sqlstate.Error
		want := &sqlstate.Error{
			Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "23505",
			Message: `duplicate key value violates unique constraint "pg_amop_fam_strat_index"`,
			Detail:  fmt.Sprintf("Key (amopfamily, amoplefttype, amoprighttype, amopstrategy)=(%d, 2277, 2277, 6) already exists.", class.Family),
			Context: intarrayGINCollisionContext,
			Schema:  "pg_catalog", Table: "pg_amop", Constraint: "pg_amop_fam_strat_index",
		}
		if !errors.As(err, &diagnostic) || !reflect.DeepEqual(diagnostic, want) || e.CatalogRead().State() != before.State() {
			t.Fatalf("late collision changed the published catalog or diagnostic: %#v (%v)", diagnostic, err)
		}
	})
}

func intarrayGINProviderMetadata(t *testing.T, e *core.Engine, view catalog.Read, ext *catalog.Extension, reused *catalog.OperatorFamily) (*catalog.OperatorClass, *catalog.OperatorFamily) {
	t.Helper()
	installation := ext.Installation
	count := extension.IntarrayFixedMemberCount
	if reused == nil {
		count = extension.IntarrayMemberCount
	}
	if len(installation.Members) != count || len(installation.Declarations) != count || len(ext.Members) != count+extension.IntarrayCompanionCount {
		t.Fatal("wrong fixed/optional/companion inventory", len(installation.Members), len(installation.Declarations), len(ext.Members))
	}
	role := func(slot int, classID ids.OID, name string) catalog.Descriptor {
		t.Helper()
		a := installation.Members[slot]
		d := view.Get(a)
		canonical := installation.Declarations[slot]
		origin := catalog.DescriptorOrigin(d)
		if d == nil || canonical == d || canonical.Name() != name || d.Name() != name || a.ClassID != classID || canonical.Address() != a ||
			!origin.Valid(a) || origin.Installation != installation || origin.Declaration != slot || d.Namespace() != ext.TargetNamespace ||
			catalog.ExtensionMembership(d) != ext.Address() || !slices.Contains(ext.Members, a) {
			t.Fatalf("installed role %d: %v / %v", slot, d, canonical)
		}
		return d
	}
	class := role(extension.IntarrayGINClassSlot, ids.OperatorClassCatalogID, "gin__int_ops").(*catalog.OperatorClass)
	familyAddress := ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: class.Family}
	family, ok := view.OperatorFamily(familyAddress)
	if !ok || family.Method != 2742 || class.Method != 2742 || class.InputType != 1007 || class.StorageType != 23 || class.Default || class.Owner != ext.Owner {
		t.Fatal("class/family definition", class, family)
	}
	if reused == nil {
		if family != role(extension.IntarrayGINFamilySlot, ids.OperatorFamilyClassID, "gin__int_ops") || family.Owner != ext.Owner {
			t.Fatal("fresh family lost installed provenance or owner", family)
		}
	} else if family != reused || family.Origin != nil || family.Extension != (ids.ObjectAddress{}) || slices.Contains(ext.Members, familyAddress) {
		t.Fatal("reused family was adopted or resealed", family)
	}
	for _, slot := range [2]int{0, 3} {
		base := view.MustType(installation.Members[slot])
		a := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(base.Array)}
		if !slices.Contains(ext.Members, a) || slices.Contains(installation.Members, a) || catalog.DescriptorOrigin(view.MustType(a)) != nil {
			t.Fatal("generated companion acquired a sealed declaration or lost membership", a)
		}
	}
	bindings, err := extension.IntarrayGINClassBindings(view, class)
	query := installation.Members[0].ObjectID
	if err != nil || bindings.QueryType != query || bindings.Support != [4]ids.OID{351, 2743, installation.Members[extension.IntarrayGINQueryExtractSlot].ObjectID, installation.Members[extension.IntarrayGINConsistentSlot].ObjectID} ||
		bindings.Operators != [5]ids.OID{installation.Members[22].ObjectID, 1070, installation.Members[23].ObjectID, installation.Members[24].ObjectID, installation.Members[47].ObjectID} {
		t.Fatal("resolved binding does not match released declaration roles", bindings, err)
	}
	for i, spec := range [...]struct {
		name string
		sig  catalog.ProcedureSignature
		ret  ids.OID
	}{
		{"ginint4_queryextract", "1007,2281,21,2281,2281,2281,2281", 2281},
		{"ginint4_consistent", "2281,21,1007,23,2281,2281,2281,2281", 16},
	} {
		proc := role(extension.IntarrayGINQueryExtractSlot+i, ids.ProcedureClassID, spec.name).(*catalog.Procedure)
		symbol, err := extension.ProcedureSymbol(view, proc)
		if err != nil || symbol != spec.name || proc.Owner != ext.Owner || proc.Signature != spec.sig || proc.Result != spec.ret ||
			proc.Display != (catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: spec.name, Binary: "$libdir/_int", HasBinary: true}) ||
			!proc.Strict || proc.Volatility != expr.Immutable || proc.Installed.Parallel != 's' || proc.Implementation != extension.StockIntarray || proc.GinSupport != 0 {
			t.Fatal("helper declaration or identity", proc, symbol, err)
		}
		if _, ok := extension.IntarrayQueryProcedure(view, proc); ok {
			t.Fatal("internal support was exposed as a scalar predicate", proc)
		}
	}
	intarrayGINMemberDependencies(t, view, class, family, bindings)
	roles := e.RoleStore.PublishedRead(view.CatalogOwner(), view)
	metadata, err := extension.OwnerMetadata(view, roles, ext)
	if err != nil {
		t.Fatal("installed owner metadata", err)
	}
	var record extension.OwnerRecord
	_, err = parser.ParseWithOptions("CREATE EXTENSION intarray;\n"+metadata, parser.Options{
		Context: t.Context(), StandardConformingStrings: true,
		LineComment: func(comment string, _ parser.Position) error {
			var err error
			record, _, err = extension.DecodeOwners(comment)
			return err
		},
	})
	if err != nil || len(record.Members) != len(ext.Members) {
		t.Fatal("owner metadata does not reproduce the reciprocal roster", record, err)
	}
	for _, member := range record.Members {
		if member.Kind == "operator_family" && member.Name == "gin__int_ops" {
			if reused != nil || member.Declaration == nil || *member.Declaration != extension.IntarrayGINFamilySlot || member.Owner != "postgres" || member.Signature != "gin" {
				t.Fatal("reused family or false recipe slot appeared in owner metadata", member)
			}
		}
	}
	return class, family
}

func intarrayGINMemberDependencies(t *testing.T, view catalog.Read, class *catalog.OperatorClass, family *catalog.OperatorFamily, b extension.IntarrayGINBindings) {
	t.Helper()
	all, err := pgcatalog.CollectDepend(t.Context(), view, core.NewCatalogRuntime(core.CatalogRuntimeFields{}))
	if err != nil {
		t.Fatal(err)
	}
	contains := func(from, to ids.ObjectAddress, kind byte) bool {
		return slices.Contains(all, pgcatalog.DependEdge{Dependent: from, Referenced: to, DepType: kind})
	}
	if !contains(class.Address(), family.Address(), 'a') || !contains(class.Address(), class.Extension, 'e') ||
		contains(family.Address(), class.Extension, 'e') != (family.Extension == class.Extension) {
		t.Fatal("class/family extension or AUTO edges missing")
	}
	check := func(a, owner ids.ObjectAddress, kind byte, routine ids.ObjectAddress, rkind byte) {
		t.Helper()
		want := 1
		if routine != (ids.ObjectAddress{}) {
			want++
			if !contains(a, routine, rkind) {
				t.Fatal("missing exact callable dependency", a, routine, rkind)
			}
		}
		got := 0
		for _, edge := range all {
			if edge.Dependent == a {
				got++
			}
		}
		if got != want || !contains(a, owner, kind) {
			t.Fatal("wrong member dependencies", a, owner, kind, got, want)
		}
	}
	for i, number := range [...]int16{3, 6, 7, 8, 20} {
		left, right := ids.OID(1007), ids.OID(1007)
		var dependency ids.ObjectAddress
		if number == 6 {
			left, right = 2277, 2277
		} else {
			dependency = ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: b.Operators[i]}
			if number == 20 {
				right = b.QueryType
			}
		}
		m, ok := view.FamilyOperator(class.Family, left, right, number, 's')
		if !ok || m.Operator != b.Operators[i] || m.Left != left || m.Right != right || m.Method != 2742 || m.SortFamily != 0 || m.InternalOwner != (ids.ObjectAddress{}) {
			t.Fatal("wrong search member", number, m)
		}
		check(m.Address(), family.Address(), 'a', dependency, 'a')
	}
	for i, function := range b.Support {
		number := int16(i + 1)
		m, ok := view.FamilySupport(class.Family, 1007, 1007, number)
		if !ok || m.Function != function || m.Left != 1007 || m.Right != 1007 || !m.CatalogVisible {
			t.Fatal("wrong support member", number, m)
		}
		owner, kind, rkind := family.Address(), byte('a'), byte('a')
		var internalOwner, dependency ids.ObjectAddress
		if number == 2 || number == 3 {
			internalOwner, rkind = class.Address(), 'n'
			owner, kind = internalOwner, 'i'
		}
		if number >= 3 {
			dependency = ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: function}
		}
		if m.InternalOwner != internalOwner {
			t.Fatal("wrong insertion-time support owner", number, m)
		}
		check(m.Address(), owner, kind, dependency, rkind)
	}
	for _, number := range [...]int16{5, 6} {
		if _, ok := view.FamilySupport(class.Family, 1007, 1007, number); ok {
			t.Fatal("unexpected installed support member", number)
		}
	}
	for _, number := range [...]int16{13, 14} {
		if _, ok := view.FamilyOperator(class.Family, 1007, 1007, number, 's'); ok {
			t.Fatal("retired legacy search strategy installed", number)
		}
	}
}

func intarrayGINForgery(t *testing.T, e *core.Engine, view catalog.Read, ext *catalog.Extension, class *catalog.OperatorClass, family *catalog.OperatorFamily) {
	t.Helper()
	support, ok := view.FamilySupport(class.Family, 1007, 1007, 3)
	if !ok {
		t.Fatal("missing query extraction row")
	}
	foreignEngine, foreignExt, _ := intarrayUnitInstalled(t)
	foreignView := foreignEngine.CatalogRead()
	foreign, ok := foreignView.OperatorClass(foreignExt.Installation.Members[extension.IntarrayGINClassSlot].ObjectID)
	if !ok || foreign.Address() != class.Address() {
		t.Fatal("independent installations did not provide coincident class numbers")
	}
	if _, err := extension.IntarrayGINClassBindings(view, foreign); err == nil {
		t.Fatal("foreign catalog class with coincident numbers acquired authority")
	}
	badFunction, badRevision, badOwner := *support, *support, *support
	badFunction.Function = ext.Installation.Members[extension.IntarrayGINConsistentSlot].ObjectID
	badRevision.ObjectRevision = 0
	badOwner.InternalOwner = family.Address()
	help, wrongOrigin := *view.MustProcedure(ext.Installation.Members[extension.IntarrayGINQueryExtractSlot]), *class
	help.Origin = foreignView.MustProcedure(foreignExt.Installation.Members[extension.IntarrayGINQueryExtractSlot]).Origin
	wrongOrigin.Origin = foreign.Origin
	for _, bad := range [...]catalog.Descriptor{&badFunction, &badRevision, &badOwner, &help, &wrongOrigin} {
		state := catalog.CloneState(view.State())
		state.SetDescriptor(bad.Address(), bad)
		forged := e.Catalog.Read(state)
		live, _ := forged.OperatorClass(class.Address().ObjectID)
		if _, err := extension.IntarrayGINClassBindings(forged, live); err == nil {
			t.Fatalf("forged binding acquired authority: %T %#v", bad, bad)
		}
	}
}

const intarrayGINCollisionContext = `SQL statement "CREATE OPERATOR CLASS gin__int_ops
FOR TYPE _int4 USING gin
AS
	OPERATOR	3	&&,
	OPERATOR	6	= (anyarray, anyarray),
	OPERATOR	7	@>,
	OPERATOR	8	<@,
	OPERATOR	13	@,
	OPERATOR	14	~,
	OPERATOR	20	@@ (_int4, query_int),
	FUNCTION	1	btint4cmp (int4, int4),
	FUNCTION	2	ginarrayextract (anyarray, internal, internal),
	FUNCTION	3	ginint4_queryextract (_int4, internal, int2, internal, internal, internal, internal),
	FUNCTION	4	ginint4_consistent (internal, int2, _int4, int4, internal, internal, internal, internal),
	STORAGE		int4"
extension script file "intarray--1.2.sql", near line 506`
