package stored_test

import (
	"fmt"
	"reflect"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/stored"
)

func TestRoutineStoredDomainCheckReplacementPublication(t *testing.T) {
	t.Run("check-and-default", testRoutineDomainCheckAndDefaultPublication)
	t.Run("independent-default", testRoutineDomainIndependentDefaultPublication)
	t.Run("omitted-argument", testRoutineDomainOmittedArgumentPublication)
	t.Run("default-coercion", testRoutineDomainDefaultCoercionPublication)
	t.Run("removed-variadic", testRoutineDomainRemovedVariadicPublication)
}

func testRoutineDomainCheckAndDefaultPublication(t *testing.T) {
	e := engine.New()
	for _, q := range []string{
		"CREATE FUNCTION domain_guard(integer) RETURNS boolean LANGUAGE plpgsql IMMUTABLE AS $$BEGIN RETURN $1>0; END$$",
		"CREATE FUNCTION domain_sibling_guard(integer) RETURNS boolean IMMUTABLE RETURN $1<100",
		"CREATE DOMAIN checked_domain AS integer DEFAULT (CASE WHEN domain_guard(1) THEN 1 ELSE 2 END) CONSTRAINT a_selected CHECK(domain_guard(VALUE)) CONSTRAINT z_sibling CHECK(domain_sibling_guard(VALUE))",
		"CREATE DOMAIN inherited_domain AS checked_domain",
		"CREATE DOMAIN unrelated_domain AS integer CHECK(domain_sibling_guard(VALUE))",
		"CREATE DOMAIN default_only_domain AS integer DEFAULT (CASE WHEN domain_guard(1) THEN 1 ELSE 2 END)",
		"CREATE TABLE domain_rows(v checked_domain, inherited inherited_domain, unrelated unrelated_domain, default_only default_only_domain)",
		"INSERT INTO domain_rows VALUES (1,1,1,1)",
	} {
		enginetest.Run(t, e, q)
	}
	initial := e.CatalogRead()
	initialTable := transformStoredRelation(t, initial, "domain_rows")
	domainAddress := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(initialTable.Columns[0].Usage.Type.ID())}
	initialDomain := initial.MustType(domainAddress)
	enginetest.Run(t, e, "ALTER DOMAIN checked_domain RENAME TO renamed_checked_domain")
	source := e.CatalogRead()
	old := source.MustType(domainAddress)
	if old.Name() != "renamed_checked_domain" || old.Revision() <= initialDomain.Revision() || old.DomainPlanStamp == 0 || old.EffectiveDomainPlanStamp() != initialDomain.EffectiveDomainPlanStamp() {
		t.Fatal("domain rename did not retain the pre-rename plan stamp")
	}
	before := checkedDefaultOwnerProcedure(t, source, "domain_guard")
	table := source.MustRelation(initialTable.Address())
	heap := e.Storage.Relations[table.Address()]
	if heap == nil {
		t.Fatal("missing populated source storage")
	}
	companion := source.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(old.Array)})
	rowType := source.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(table.RowType)})
	inherited := source.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(table.Columns[1].Usage.Type.ID())})
	unrelated := source.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(table.Columns[2].Usage.Type.ID())})
	defaultOnly := source.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(table.Columns[3].Usage.Type.ID())})
	if len(defaultOnly.DomainChecks) != 0 || !defaultOnly.DomainDefaultOwn {
		t.Fatal("scope witness must own only a DEFAULT")
	}
	if !old.DomainDefaultOwn || inherited.DomainDefaultOwn || inherited.DomainDefault != old.DomainDefault {
		t.Fatal("child did not snapshot the checked owner's DEFAULT")
	}
	ownDefault := observeDomainReplacementDefault(t, source, old, before)
	inheritedDefault := observeDomainReplacementDefault(t, source, inherited, before)
	outsideDefault := observeDomainReplacementDefault(t, source, defaultOnly, before)
	unchanged := []catalog.Descriptor{companion, inherited, unrelated, defaultOnly, table, rowType}
	checks := old.DomainChecks
	if len(checks) != 2 || checks[0].Name != "a_selected" || checks[1].Name != "z_sibling" || len(checks[1].Dependencies) == 0 {
		t.Fatal("missing selected and sibling CHECK recipes")
	}
	frozen := slices.Clone(checks)
	for i := range frozen {
		frozen[i].Dependencies = slices.Clone(frozen[i].Dependencies)
	}
	oldCall := domainReplacementCall(t, checks[0].Expression, before.Address(), checks[0].Name)
	ref := source.CatalogOwner().Domain.Ref(source.Epoch(), before.Address())
	depIndex := slices.IndexFunc(checks[0].Dependencies, func(dep catalog.ExpressionDependency) bool { return dep.Ref == ref })
	if oldCall.Ref != ref || oldCall.Procedure != before || oldCall.RoutineReference != before || oldCall.Property.Volatility != expr.Immutable || oldCall.ValidateStoredProvider() != nil ||
		depIndex < 0 || checks[0].Dependencies[depIndex].Revision != before.Revision() || checks[0].Dependencies[depIndex].Purpose != catalog.DefinitionDependency {
		t.Fatal("source CHECK did not capture the authentic predecessor and manifest")
	}

	enginetest.Run(t, e, "CREATE OR REPLACE FUNCTION domain_guard(integer) RETURNS boolean LANGUAGE plpgsql STABLE AS $$BEGIN RETURN $1>1; END$$")
	published := e.CatalogRead()
	after := checkedDefaultOwnerProcedure(t, published, "domain_guard")
	if after.Address() != before.Address() || after.Revision() <= before.Revision() || routine.SameRoutineDeclaration(before, after) {
		t.Fatal("replacement did not create a new executable at the original address")
	}
	if _, err := routine.ValidateStoredRoutineDescriptor(published, before); err == nil {
		t.Fatal("stale predecessor acquired successor authority")
	}

	// Recreate the genuine pre-refresh stage with only the checked successor.
	targetState := catalog.CloneState(source.State())
	targetState.SetDescriptor(after.Address(), after)
	target := source.WithState(targetState)
	refresh := func(s, dest catalog.Read, predecessor *catalog.Procedure) (*stored.ScalarRoutinePublish, error) {
		e.Mu.Lock()
		defer e.Mu.Unlock()
		return stored.RefreshStoredScalarRoutine(s, dest, predecessor, after, e.Catalog.RevisionLocked, nil)
	}
	wantDependencies := slices.Clone(frozen[0].Dependencies)
	wantDependencies[depIndex].Revision = after.Revision()
	assertRefreshed := func(t *testing.T, view catalog.Read) {
		t.Helper()
		next := view.MustType(old.Address())
		if next == old || next.SQLType != old.SQLType || next.Revision() <= old.Revision() || next.DomainPlanStamp != 0 || next.EffectiveDomainPlanStamp() != next.Revision() {
			t.Fatal("replacement did not revise the domain wrapper and clear its lexical stamp while retaining the codec")
		}
		if len(next.DomainChecks) != len(frozen) || &next.DomainChecks[0] == &checks[0] {
			t.Fatal("replacement reused source CHECK backing")
		}
		selected, sibling := next.DomainChecks[0], next.DomainChecks[1]
		if selected.OID != frozen[0].OID || selected.Name != frozen[0].Name || selected.Ordinal != frozen[0].Ordinal || selected.NotValid != frozen[0].NotValid {
			t.Fatal("replacement changed the selected constraint's identity or validation state")
		}
		if !reflect.DeepEqual(sibling, frozen[1]) || &sibling.Dependencies[0] != &checks[1].Dependencies[0] {
			t.Fatal("replacement changed the sibling CHECK or its manifest backing")
		}
		call := domainReplacementCall(t, selected.Expression, after.Address(), selected.Name)
		if view.Get(after.Address()) != after || call.Procedure != after || call.RoutineReference != after || call.Ref != ref || call.Property.Volatility != expr.Stable || call.ValidateStoredProvider() != nil ||
			!slices.Equal(selected.Dependencies, wantDependencies) || &selected.Dependencies[0] == &checks[0].Dependencies[0] {
			t.Fatal("replacement split the successor, CHECK call and dependency manifest")
		}
		ownDefault.assert(t, next, after, true)
		// Ineligible owners keep their original recipes; do not invoke those
		// recipes against the successor catalog.
		inheritedDefault.assert(t, view.MustType(inherited.Address()), before, false)
		outsideDefault.assert(t, view.MustType(defaultOnly.Address()), before, false)
		for _, descriptor := range unchanged {
			if view.Get(descriptor.Address()) != descriptor {
				t.Fatalf("replacement copied unchanged descriptor %s", descriptor.Name())
			}
		}
	}
	t.Run("published", func(t *testing.T) { assertRefreshed(t, published) })
	t.Run("private-stage", func(t *testing.T) {
		publication, err := refresh(source, target, before)
		if err != nil {
			t.Fatal("authentic domain publication", err)
		}
		changed := publication.Descriptors()
		if len(changed) != 1 || changed[0].Address() != domainAddress {
			t.Fatal("expected only the selected domain to need publication", changed)
		}
		completed := catalog.CloneState(target.State())
		completed.SetDescriptor(domainAddress, changed[0])
		assertRefreshed(t, target.WithState(completed))
	})
	t.Run("forged-predecessor", func(t *testing.T) {
		forged := *before
		if result, err := refresh(source, target, &forged); err == nil || result != nil {
			t.Fatal("copied predecessor authorized an installable publication", err)
		}
	})
	t.Run("malformed-manifest", func(t *testing.T) {
		// Use the same copied owner in both reads, so only the selected
		// manifest is wrong, not the owner or routine publication boundary.
		bad := *old
		bad.DomainChecks = slices.Clone(checks)
		bad.DomainChecks[0].Dependencies = slices.Clone(frozen[0].Dependencies)
		bad.DomainChecks[0].Dependencies[depIndex].Revision = after.Revision()
		badSource, badTarget := catalog.CloneState(source.State()), catalog.CloneState(target.State())
		badSource.SetDescriptor(domainAddress, &bad)
		badTarget.SetDescriptor(domainAddress, &bad)
		if result, err := refresh(source.WithState(badSource), target.WithState(badTarget), before); err == nil || result != nil {
			t.Fatal("mismatched capture revision authorized an installable publication", err)
		}
		if badSource.Get(domainAddress) != &bad || badTarget.Get(domainAddress) != &bad || !reflect.DeepEqual(bad.DomainChecks[0].Expression, frozen[0].Expression) || !slices.Equal(bad.DomainChecks[0].Dependencies, wantDependencies) {
			t.Fatal("rejected refresh mutated the caller's malformed candidate")
		}
	})
	if e.CatalogRead().State() != published.State() || e.Storage.Relations[table.Address()] != heap ||
		source.Get(domainAddress) != old || target.Get(domainAddress) != old || old.EffectiveDomainPlanStamp() != initialDomain.EffectiveDomainPlanStamp() || !reflect.DeepEqual(old.DomainChecks, frozen) {
		t.Fatal("refresh changed the installed root, heap, source or caller target")
	}
	ownDefault.assert(t, source.MustType(domainAddress), before, false)
}

func testRoutineDomainIndependentDefaultPublication(t *testing.T) {
	e := engine.New()
	for _, q := range []string{
		"CREATE FUNCTION domain_seed() RETURNS integer LANGUAGE plpgsql IMMUTABLE AS $$BEGIN RETURN 1; END$$",
		"CREATE DOMAIN seeded_domain AS integer DEFAULT domain_seed() CONSTRAINT positive CHECK (VALUE > 0)",
		"CREATE TABLE seeded_rows(v seeded_domain)",
	} {
		enginetest.Run(t, e, q)
	}
	source := e.CatalogRead()
	table := transformStoredRelation(t, source, "seeded_rows")
	address := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(table.Columns[0].Usage.Type.ID())}
	old := source.MustType(address)
	if len(old.DomainChecks) != 1 || !old.DomainDefaultOwn {
		t.Fatal("missing independent CHECK and own DEFAULT recipes")
	}
	checks := old.DomainChecks
	check := checks[0]
	checkDependencies := check.Dependencies
	check.Dependencies = slices.Clone(checkDependencies)
	before := checkedDefaultOwnerProcedure(t, source, "domain_seed")
	defaultRecipe := observeDomainReplacementDefault(t, source, old, before)

	enginetest.Run(t, e, "CREATE OR REPLACE FUNCTION domain_seed() RETURNS integer LANGUAGE plpgsql STABLE AS $$BEGIN RETURN 2; END$$")
	published := e.CatalogRead()
	after := checkedDefaultOwnerProcedure(t, published, "domain_seed")
	next := published.MustType(address)
	if after.Address() != before.Address() || after.Revision() <= before.Revision() {
		t.Fatal("missing compatible DEFAULT routine successor")
	}
	if next == old || next.SQLType != old.SQLType || next.Revision() <= old.Revision() || next.EffectiveDomainPlanStamp() != next.Revision() {
		t.Fatal("DEFAULT-only refresh did not revise the checked domain's recipe owner")
	}
	if len(next.DomainChecks) != 1 || &next.DomainChecks[0] != &checks[0] || !reflect.DeepEqual(next.DomainChecks[0], check) {
		t.Fatal("DEFAULT-only refresh changed the independent CHECK")
	}
	if len(checkDependencies) != 0 && &next.DomainChecks[0].Dependencies[0] != &checkDependencies[0] {
		t.Fatal("DEFAULT-only refresh copied the independent CHECK manifest")
	}
	defaultRecipe.assert(t, next, after, true)
	defaultRecipe.assert(t, source.MustType(address), before, false)
}

func testRoutineDomainOmittedArgumentPublication(t *testing.T) {
	e := engine.New()
	for _, q := range []string{
		"CREATE FUNCTION domain_old_cutoff() RETURNS integer LANGUAGE plpgsql IMMUTABLE AS $$BEGIN RETURN 0; END$$",
		"CREATE FUNCTION domain_new_cutoff() RETURNS integer LANGUAGE plpgsql IMMUTABLE AS $$BEGIN RETURN 1; END$$",
		"CREATE FUNCTION domain_omitted_guard(n integer, cutoff integer DEFAULT domain_old_cutoff()) RETURNS boolean LANGUAGE plpgsql IMMUTABLE AS $$BEGIN RETURN n>cutoff; END$$",
		"CREATE DOMAIN omitted_domain AS integer CONSTRAINT guarded CHECK (domain_omitted_guard(VALUE))",
		"CREATE TABLE omitted_rows(v omitted_domain)",
	} {
		enginetest.Run(t, e, q)
	}
	source := e.CatalogRead()
	table := transformStoredRelation(t, source, "omitted_rows")
	address := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(table.Columns[0].Usage.Type.ID())}
	old := source.MustType(address)
	if len(old.DomainChecks) != 1 {
		t.Fatal("missing CHECK with a hidden argument")
	}
	checks := old.DomainChecks
	check := checks[0]
	frozen := slices.Clone(check.Dependencies)
	before := checkedDefaultOwnerProcedure(t, source, "domain_omitted_guard")
	oldHelper := checkedDefaultOwnerProcedure(t, source, "domain_old_cutoff")
	newHelper := checkedDefaultOwnerProcedure(t, source, "domain_new_cutoff")
	capture := func(view catalog.Read, p *catalog.Procedure) catalog.ExpressionDependency {
		return catalog.ExpressionDependency{
			Ref:      view.CatalogOwner().Domain.Ref(view.Epoch(), p.Address()),
			Revision: p.Revision(),
			Purpose:  catalog.DefinitionDependency,
		}
	}
	oldGuardDep, oldHelperDep := capture(source, before), capture(source, oldHelper)
	guardIndex, helperIndex := slices.Index(frozen, oldGuardDep), slices.Index(frozen, oldHelperDep)
	if guardIndex < 0 || helperIndex < 0 || slices.Contains(frozen, capture(source, newHelper)) {
		t.Fatal("source CHECK did not capture the predecessor and only its selected helper")
	}
	assertCall := func(recipe catalog.DomainCheckConstraint, guard, helper *catalog.Procedure, guardRef, helperRef ids.ObjectRef) plan.SQLRoutineExpr {
		t.Helper()
		call := domainReplacementCall(t, recipe.Expression, guard.Address(), recipe.Name)
		if call.WrittenCount != 1 || len(call.Args) != 2 || call.Ref != guardRef ||
			call.Procedure != guard || call.RoutineReference != guard || call.ValidateStoredProvider() != nil {
			t.Fatal("CHECK lost the authenticated invocation or its written/hidden argument shape")
		}
		hidden := domainReplacementCall(t, call.Args[1], helper.Address(), "hidden argument")
		if hidden.Ref != helperRef || hidden.Procedure != helper || hidden.RoutineReference != helper || hidden.ValidateStoredProvider() != nil {
			t.Fatal("hidden argument did not capture the selected helper")
		}
		return call
	}
	oldCall := assertCall(check, before, oldHelper, oldGuardDep.Ref, oldHelperDep.Ref)
	frozenArgs := slices.Clone(oldCall.Args)

	enginetest.Run(t, e, "CREATE OR REPLACE FUNCTION domain_omitted_guard(n integer, cutoff integer DEFAULT domain_new_cutoff()) RETURNS boolean LANGUAGE plpgsql IMMUTABLE AS $$BEGIN RETURN n>cutoff; END$$")
	published := e.CatalogRead()
	after := checkedDefaultOwnerProcedure(t, published, "domain_omitted_guard")
	if after.Address() != before.Address() || after.Revision() <= before.Revision() || published.Get(newHelper.Address()) != newHelper {
		t.Fatal("missing compatible guard successor or genuine successor helper")
	}
	next := published.MustType(address)
	if len(next.DomainChecks) != 1 || &next.DomainChecks[0] == &checks[0] {
		t.Fatal("replacement did not publish a private CHECK recipe")
	}
	selected := next.DomainChecks[0]
	newGuardDep, newHelperDep := capture(published, after), capture(published, newHelper)
	want := slices.Clone(frozen)
	want[guardIndex], want[helperIndex] = newGuardDep, newHelperDep
	if !slices.Equal(selected.Dependencies, want) || &selected.Dependencies[0] == &check.Dependencies[0] {
		t.Fatal("successor manifest did not replace exactly the guard and hidden helper captures")
	}
	call := assertCall(selected, after, newHelper, newGuardDep.Ref, newHelperDep.Ref)
	if !reflect.DeepEqual(call.Args[0], frozenArgs[0]) || &call.Args[0] == &oldCall.Args[0] {
		t.Fatal("successor did not retain the written argument in separate backing")
	}
	sourceType := source.MustType(address)
	if sourceType != old || len(sourceType.DomainChecks) != 1 || &sourceType.DomainChecks[0] != &checks[0] {
		t.Fatal("refresh replaced the source CHECK recipe backing")
	}
	sourceCheck := sourceType.DomainChecks[0]
	sourceCall := assertCall(sourceCheck, before, oldHelper, oldGuardDep.Ref, oldHelperDep.Ref)
	if !slices.Equal(sourceCheck.Dependencies, frozen) || &sourceCheck.Dependencies[0] != &check.Dependencies[0] ||
		!reflect.DeepEqual(sourceCall.Args, frozenArgs) || &sourceCall.Args[0] != &oldCall.Args[0] {
		t.Fatal("refresh mutated the predecessor's arguments or manifest")
	}
}

func testRoutineDomainDefaultCoercionPublication(t *testing.T) {
	e := engine.New()
	const guard = `FUNCTION domain_label_guard(n anycompatible, cutoff anycompatible DEFAULT %s, spare integer DEFAULT 1)
RETURNS boolean LANGUAGE SQL STABLE AS $$SELECT n = cutoff AND spare = 1$$`
	for _, q := range []string{
		"CREATE TYPE domain_src_label AS ENUM ('old', 'new')",
		"CREATE TYPE domain_dst_label AS ENUM ('old', 'new')",
		"CREATE FUNCTION domain_cast_label(v domain_src_label) RETURNS domain_dst_label LANGUAGE SQL STABLE AS $$SELECT v::text::domain_dst_label$$",
		"CREATE CAST (domain_src_label AS domain_dst_label) WITH FUNCTION domain_cast_label(domain_src_label) AS IMPLICIT",
		"CREATE " + fmt.Sprintf(guard, "(CASE WHEN domain_cast_label('old'::domain_src_label) IS NULL THEN 'new'::domain_src_label ELSE 'old'::domain_src_label END)"),
		"CREATE DOMAIN cast_label AS domain_dst_label CHECK (domain_label_guard(VALUE))",
		"CREATE TABLE cast_label_rows(v cast_label)",
	} {
		enginetest.Run(t, e, q)
	}
	source := e.CatalogRead()
	address := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(transformStoredRelation(t, source, "cast_label_rows").Columns[0].Usage.Type.ID())}
	before := checkedDefaultOwnerProcedure(t, source, "domain_label_guard")
	cast := checkedDefaultOwnerProcedure(t, source, "domain_cast_label")
	exact := catalog.ExpressionDependency{
		Ref:      source.Domain().Ref(source.Epoch(), cast.Address()),
		Revision: cast.Revision(),
		Purpose:  catalog.DefinitionDependency,
	}
	old := source.MustType(address)
	oldCheck := old.DomainChecks[0]
	oldCall := domainReplacementCall(t, oldCheck.Expression, before.Address(), "original CHECK")
	frozen := slices.Clone(oldCall.Args)
	oldSlot := oldCall.DefaultDependencies(1)
	if !slices.Contains(before.SQLDefaults.Dependencies(), exact) || !slices.Contains(oldSlot, exact) {
		t.Fatal("original declaration and selected hidden child should both capture the converter")
	}

	enginetest.Run(t, e, "CREATE OR REPLACE "+fmt.Sprintf(guard, "'new'::domain_src_label"))
	published := e.CatalogRead()
	after := checkedDefaultOwnerProcedure(t, published, "domain_label_guard")
	next := published.MustType(address)
	check := next.DomainChecks[0]
	call := domainReplacementCall(t, check.Expression, after.Address(), "refreshed CHECK")
	hidden := domainReplacementCall(t, call.Args[call.InputMap[1].Start], cast.Address(), "coerced hidden argument")
	if next == old || call.Procedure != after || hidden.Procedure != cast ||
		slices.Contains(after.SQLDefaults.Dependencies(), exact) || !slices.Contains(check.Dependencies, exact) ||
		!slices.Contains(call.DefaultDependencies(1), exact) || slices.Contains(call.DefaultDependencies(2), exact) {
		t.Fatal("the converter must be captured in the installed CHECK and only the selected hidden slot, not the declaration")
	}
	// A correct outer CHECK manifest cannot authorize a malformed inner slot.
	bad := call
	bad.DefaultCaptures = plan.RoutineDefaultCaptures{}
	wrong := exact
	wrong.Revision++
	bad.DefaultCaptures.Add(1, after.SQLDefaults.Dependencies(), []catalog.ExpressionDependency{wrong})
	base := next.SQLType.DomainBase()
	r := stored.ScalarRenderer{Validation: true, DomainValue: &base, CapturedChecks: check.Dependencies}
	if _, err := r.SQL(t.Context(), published, bad); err == nil {
		t.Fatal("an enclosing CHECK capture authorized the wrong coercion revision")
	}
	if !slices.Contains(call.DefaultDependencies(1), exact) {
		t.Fatal("altering a private copy changed the installed capture")
	}
	if source.MustType(address) != old || !reflect.DeepEqual(oldCall.Args, frozen) ||
		!slices.Contains(oldCall.DefaultDependencies(1), exact) || &oldCall.DefaultDependencies(1)[0] != &oldSlot[0] {
		t.Fatal("successor rewrote the frozen predecessor's arguments or default authority")
	}
}

func testRoutineDomainRemovedVariadicPublication(t *testing.T) {
	e := engine.New()
	for _, q := range []string{
		"CREATE FUNCTION domain_pack(VARIADIC n integer[]) RETURNS boolean LANGUAGE SQL STABLE AS 'SELECT n[1] > 0'",
		"CREATE DOMAIN packed_domain AS integer CONSTRAINT expanded CHECK (domain_pack(VALUE, NULL::integer)) CONSTRAINT explicit CHECK (domain_pack(VARIADIC ARRAY[VALUE, NULL::integer]))",
		"CREATE TABLE packed_rows(v packed_domain)",
	} {
		enginetest.Run(t, e, q)
	}
	source := e.CatalogRead()
	address := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(transformStoredRelation(t, source, "packed_rows").Columns[0].Usage.Type.ID())}
	before := checkedDefaultOwnerProcedure(t, source, "domain_pack")
	old := source.MustType(address)
	enginetest.Run(t, e, "CREATE OR REPLACE FUNCTION domain_pack(n integer[]) RETURNS boolean LANGUAGE SQL STABLE AS 'SELECT n[1] > 1'")
	published := e.CatalogRead()
	after := checkedDefaultOwnerProcedure(t, published, "domain_pack")
	next := published.MustType(address)
	if next == old || len(next.DomainChecks) != 2 || len(old.DomainChecks) != 2 {
		t.Fatal("replacement must publish both CHECKs in a new wrapper")
	}
	for i, check := range next.DomainChecks {
		oldCheck := old.DomainChecks[i]
		if check.OID != oldCheck.OID || check.Name != oldCheck.Name {
			t.Fatal("packing changed the CHECK identity")
		}
		original := domainReplacementCall(t, oldCheck.Expression, before.Address(), oldCheck.Name)
		call := domainReplacementCall(t, check.Expression, after.Address(), check.Name)
		if len(call.Args) != 1 {
			t.Fatalf("%s: successor must pass a single selected array", check.Name)
		}
		packed, ok := call.Args[0].(plan.ArrayExpr)
		if !ok || packed.ResultUsage() != original.Signature.Inputs[0] || len(packed.Elements) != 2 ||
			call.Procedure != after || call.Variadic || call.WrittenCount != 1 ||
			call.InputMap[0] != (plan.RoutineInput{Count: 1}) || call.ValidateStoredProvider() != nil {
			t.Fatalf("%s: successor must pass a single selected array", check.Name)
		}
		if oldCheck.Name == "expanded" {
			if !original.InputMap[0].Expanded || original.WrittenCount != 2 || !reflect.DeepEqual(packed.Elements, original.Args) {
				t.Fatal("packing changed the original map, element order, or NULL element")
			}
		} else if !original.Variadic || !reflect.DeepEqual(packed, original.Args[0]) {
			t.Fatal("already packed argument was replaced or packed twice")
		}
	}
}

type domainReplacementDefault struct {
	recipe  *catalog.ColumnDefault
	backing *ids.ObjectRef
	saved   catalog.ColumnDefault
	own     bool
	text    string
	ref     ids.ObjectRef
}

func observeDomainReplacementDefault(t *testing.T, source catalog.Read, owner *catalog.Type, before *catalog.Procedure) domainReplacementDefault {
	t.Helper()
	if owner.DomainDefault == nil || owner.DomainDefaultText == "" {
		t.Fatalf("%s: missing DEFAULT recipe", owner.Name())
	}
	ref := source.CatalogOwner().Domain.Ref(source.Epoch(), before.Address())
	if !slices.Contains(owner.DomainDefault.Dependencies, ref) {
		t.Fatalf("%s: DEFAULT is missing the selected lifetime ref", owner.Name())
	}
	witness := domainReplacementDefault{
		recipe:  owner.DomainDefault,
		backing: &owner.DomainDefault.Dependencies[0],
		saved:   *owner.DomainDefault,
		own:     owner.DomainDefaultOwn,
		text:    owner.DomainDefaultText,
		ref:     ref,
	}
	witness.saved.Dependencies = slices.Clone(witness.saved.Dependencies)
	witness.assert(t, owner, before, false)
	return witness
}

func (w domainReplacementDefault) assert(t *testing.T, owner *catalog.Type, p *catalog.Procedure, refreshed bool) {
	t.Helper()
	definition := owner.DomainDefault
	if definition == nil || (definition != w.recipe) != refreshed ||
		owner.DomainDefaultOwn != w.own || owner.DomainDefaultText != w.text || definition.OID != w.saved.OID ||
		definition.CatalogSnapshot != w.saved.CatalogSnapshot || definition.CatalogAliasReferences != w.saved.CatalogAliasReferences {
		t.Fatalf("%s: DEFAULT recipe ownership or presentation changed incorrectly", owner.Name())
	}
	if !slices.Equal(definition.Dependencies, w.saved.Dependencies) ||
		&definition.Dependencies[0] != w.backing {
		t.Fatalf("%s: DEFAULT lost selected manifest identity or backing", owner.Name())
	}
	volatility := expr.Immutable
	if refreshed {
		volatility = expr.Stable
	} else if !reflect.DeepEqual(definition.Expression, w.saved.Expression) {
		t.Fatalf("%s: source DEFAULT expression changed", owner.Name())
	}
	call := domainReplacementCall(t, definition.Expression, p.Address(), owner.Name()+" DEFAULT")
	if call.Ref != w.ref || call.Procedure != p || call.RoutineReference != p ||
		call.Property.Volatility != volatility || call.ValidateStoredProvider() != nil {
		t.Fatalf("%s: DEFAULT expression did not retain the expected authenticated carrier", owner.Name())
	}
}

func domainReplacementCall(t *testing.T, node expr.Expr, address ids.ObjectAddress, name string) plan.SQLRoutineExpr {
	t.Helper()
	var found plan.SQLRoutineExpr
	plan.WalkExpression(node, func(node expr.Expr) {
		if call, ok := node.(plan.SQLRoutineExpr); ok && call.Ref.Address == address {
			if found.Procedure != nil {
				t.Fatal("unexpected duplicate routine capture in", name)
			}
			found = call
		}
	})
	if found.Procedure == nil {
		t.Fatal("missing routine capture in", name)
	}
	return found
}
