package schemacmds_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/schemacmds"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func intarrayUnitStage(t *testing.T, e *core.Engine, op *session.Operation, name, schema string) *core.CatalogStage {
	t.Helper()
	creation := &parser.CreateExtension{Name: parser.Identifier{Text: name}}
	if schema != "" {
		creation.Options = []parser.ExtensionOption{{Name: "schema", Value: parser.Identifier{Text: schema}}}
	}
	e.Mu.Lock()
	stage, err := schemacmds.StageExtensionLocked(&core.StatementScope{Op: op}, creation)
	e.Mu.Unlock()
	t.Cleanup(func() { e.DiscardCatalogStage(stage) })
	if err != nil {
		t.Fatal(err)
	}
	return stage
}

func intarrayUnitInstalled(t *testing.T) (*core.Engine, *catalog.Extension, *catalog.Type) {
	t.Helper()
	e := engine.New()
	op, done := enginetest.RoleOperation(t, e, "postgres")
	t.Cleanup(done)
	enginetest.RoleExecute(t, e, op, "CREATE EXTENSION intarray")
	ext := e.Catalog.State.MustExtension(e.Catalog.State.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: "intarray"}))
	return e, ext, e.Catalog.State.MustType(ext.Members[0])
}

func TestIntarrayProviderIdentity(t *testing.T) {
	e, ext, base := intarrayUnitInstalled(t)
	view := e.CatalogRead()
	if err := (extension.CatalogProvider{Class: ids.ExtensionClassID}).Validate(view, ext); err != nil {
		t.Fatal(err)
	}
	if ext.Version != "1.5" || len(ext.Members) != extension.IntarrayMemberCount+extension.IntarrayCompanionCount ||
		len(ext.Installation.Members) != extension.IntarrayMemberCount || len(ext.Installation.Declarations) != extension.IntarrayMemberCount ||
		base.Extension != ext.Address() || !base.SQLType.IsQueryInt() || base.Owner != ext.Owner {
		t.Fatal("installed identity", ext, base)
	}
	array, ok := view.LookupArray(base.SQLType)
	if !ok || array.Concrete() || array.Element() != base.SQLType || array.ID() == base.SQLType.ID() {
		t.Fatal("lookup-only reciprocal array")
	}
	support := view.MustType(ext.Installation.Members[3])
	supportArray, ok := view.LookupArray(support.SQLType)
	if !support.SQLType.IsIntbigGkey() || support.Origin.Declaration != 3 || support.Origin.Installation != ext.Installation || !ok || !supportArray.Concrete() || supportArray.Element() != support.SQLType || supportArray.ID() != support.Array {
		t.Fatal("genuine support role and concrete reciprocal array", support, supportArray)
	}
	if !typedef.StoredArrayElement(support.SQLType) || !typedef.StoredArrayElement(supportArray) || typedef.StoredArrayElement(base.SQLType) || typedef.StoredArrayElement(array) {
		t.Fatal("support array storage admission or retained query_int boundary")
	}
	roles, err := extension.InstalledTypes(view, ext)
	if err != nil || len(roles) != 2 || roles[0].Name != "query_int" || roles[0].Type != base || roles[1].Name != "intbig_gkey" || roles[1].Type != support {
		t.Fatal("canonical installed type roles", roles, err)
	}
	arrayAddress := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(array.ID())}
	if stored.DependPinned(view, nil, base.Address()) || stored.DependPinned(view, nil, arrayAddress) {
		t.Fatal("installed base or automatic array classified as bootstrap-pinned")
	}
	if !stored.DependPinned(view, nil, ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: 1007}) {
		t.Fatal("builtin int4 array lost bootstrap pinning")
	}
	for _, address := range ext.Members {
		member := view.Get(address)
		if member == nil || member.Namespace() != ext.TargetNamespace || catalog.ExtensionMembership(member) != ext.Address() {
			t.Fatal("membership", address)
		}
		owner, _, _ := access.DescriptorACL(member)
		if owner != ext.Owner {
			t.Fatal("owner", address)
		}
		if err := view.CatalogOwner().Provider(address.ClassID).Validate(view, member); err != nil {
			t.Fatal(err)
		}
	}
	edges, err := pgcatalog.CollectDepend(context.Background(), view, core.NewCatalogRuntime(core.CatalogRuntimeFields{}))
	if err != nil {
		t.Fatal(err)
	}
	members := map[ids.ObjectAddress]bool{}
	arrayInternal := false
	for _, edge := range edges {
		if edge.Referenced == ext.Address() && edge.DepType == 'e' {
			members[edge.Dependent] = true
		}
		if edge.Dependent == (ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(array.ID())}) && edge.Referenced == base.Address() && edge.DepType == 'i' {
			arrayInternal = true
		}
	}
	if len(members) != extension.IntarrayMemberCount+extension.IntarrayCompanionCount || !arrayInternal || !members[arrayAddress] {
		t.Fatal("dependency ownership", members, arrayInternal)
	}
	for _, address := range ext.Members {
		if !members[address] {
			t.Fatal("missing extension edge", address)
		}
	}
	metadata, err := extension.OwnerMetadata(view, e.RoleStore.PublishedRead(&e.Catalog.Owner, view), ext)
	if err != nil {
		t.Fatal(err)
	}
	// Metadata is a complete SQL comment line; the decoder consumes the
	// lexer-provided comment body, exactly as the Restore pipeline does.
	var records []extension.OwnerRecord
	_, err = parser.ParseWithOptions("CREATE EXTENSION intarray;\n"+metadata, parser.Options{
		Context: context.Background(), StandardConformingStrings: true,
		LineComment: func(comment string, _ parser.Position) error {
			record, found, err := extension.DecodeOwners(comment)
			if err == nil && found {
				records = append(records, record)
			}
			return err
		},
	})
	if err != nil || len(records) != 1 {
		t.Fatal("owner metadata comments", records, err)
	}
	record := extensionOwnerRecipeOrder(records[0])
	if record.Name != "intarray" || record.Schema != "public" || record.Version != "1.5" || record.Owner != "postgres" ||
		record.Declarations != extension.IntarrayMemberCount || len(record.Members) != extension.IntarrayMemberCount+extension.IntarrayCompanionCount {
		t.Fatal("owner metadata", record)
	}
	for _, member := range record.Members {
		want := "postgres"
		if member.Declaration == nil {
			want = ""
		}
		if member.Owner != want {
			t.Fatal("member owner", member)
		}
	}
	for _, role := range [...]struct {
		slot int
		kind string
		name string
	}{
		{extension.IntarrayGINQueryExtractSlot, "procedure", "ginint4_queryextract"},
		{extension.IntarrayGINConsistentSlot, "procedure", "ginint4_consistent"},
		{extension.IntarrayGINClassSlot, "operator_class", "gin__int_ops"},
		{extension.IntarrayGINFamilySlot, "operator_family", "gin__int_ops"},
	} {
		member := record.Members[role.slot]
		if member.Declaration == nil || *member.Declaration != role.slot || member.Kind != role.kind || member.Name != role.name || member.Extension != "intarray" {
			t.Fatal("missing exact GIN owner record", role, member)
		}
	}
}

func TestIntarrayProviderConflicts(t *testing.T) {
	t.Run("published_type_conflict", func(t *testing.T) {
		e := engine.New()
		op, done := enginetest.RoleOperation(t, e, "postgres")
		defer done()
		e.Mu.Lock()
		oid, err := e.Catalog.AllocateOIDLocked()
		if err != nil {
			e.Mu.Unlock()
			t.Fatal(err)
		}
		arrayOID, err := e.Catalog.AllocateOIDLocked()
		if err != nil {
			e.Mu.Unlock()
			t.Fatal(err)
		}
		memberID, err := e.Catalog.AllocateEnumMemberLocked()
		if err != nil {
			e.Mu.Unlock()
			t.Fatal(err)
		}
		revision, err := e.Catalog.RevisionLocked()
		e.Mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		typ, err := sqltype.EnumWithMembers(sqltype.ID(oid), "query_int", "public.query_int", []sqltype.EnumMember{{ID: memberID, Label: "occupied", SortOrder: 1}})
		if err != nil {
			t.Fatal(err)
		}
		array, err := sqltype.Array(sqltype.ID(arrayOID), "_query_int", typ)
		if err != nil {
			t.Fatal(err)
		}
		stage := e.BeginCatalogStage(e.CatalogRead())
		defer e.DiscardCatalogStage(stage)
		namespace := ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PublicNamespaceOID}
		owner := op.RoleState().CurrentUser
		for _, d := range []*catalog.Type{
			{SQLType: typ, ObjectNamespace: namespace, Owner: owner, ObjectRevision: revision, Array: array.ID()},
			{SQLType: array, ObjectNamespace: namespace, Owner: owner, ObjectRevision: revision},
		} {
			if err := stage.Create(d); err != nil {
				t.Fatal(err)
			}
		}
		extensionUnitPublish(t, e, op, stage)
		before := e.Catalog.State
		e.Mu.Lock()
		failed, err := schemacmds.StageExtensionLocked(&core.StatementScope{Op: op}, &parser.CreateExtension{Name: parser.Identifier{Text: "intarray"}})
		e.Mu.Unlock()
		extensionUnitDiscardFailed(t, e, failed)
		var diagnostic *sqlstate.Error
		want := &sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42710", Message: `type "query_int" already exists`, Context: extension.IntarrayTypeContext}
		if !errors.As(err, &diagnostic) || !reflect.DeepEqual(diagnostic, want) || e.Catalog.State != before {
			t.Fatal("type conflict was not atomic/exact", diagnostic, err)
		}
	})
	t.Run("manifest_validation_and_nonmutation", func(t *testing.T) {
		e, ext, base := intarrayUnitInstalled(t)
		original := slices.Clone(ext.Members)
		text, _ := e.CatalogRead().LookupType(sqltype.Text)
		for _, corrupt := range []func(*catalog.State, *catalog.Extension){
			func(_ *catalog.State, d *catalog.Extension) { d.Members[1] = d.Members[0] },
			func(_ *catalog.State, d *catalog.Extension) { d.Version = "1.2" },
			func(state *catalog.State, d *catalog.Extension) { state.RemoveDescriptor(d.Members[1]) },
			func(state *catalog.State, d *catalog.Extension) {
				proc := *state.MustProcedure(d.Members[1])
				proc.Result++
				state.SetDescriptor(proc.Address(), &proc)
			},
			func(state *catalog.State, d *catalog.Extension) {
				proc := *state.MustProcedure(d.Members[2])
				proc.Signature = "25"
				state.SetDescriptor(proc.Address(), &proc)
			},
			func(state *catalog.State, _ *catalog.Extension) {
				address := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(base.Array)}
				array := *state.MustType(address)
				array.SQLType = sqltype.LookupArray(array.SQLType.ID(), array.Name(), text)
				state.SetDescriptor(address, &array)
			},
			func(state *catalog.State, d *catalog.Extension) {
				typ := *state.MustType(d.Installation.Members[3])
				typ.SQLType, _ = sqltype.QueryInt(typ.SQLType.ID(), typ.Name(), typ.SQLType.SQLName())
				state.SetDescriptor(typ.Address(), &typ)
			},
			func(state *catalog.State, d *catalog.Extension) {
				typ := *state.MustType(d.Installation.Members[3])
				origin := *typ.Origin
				origin.Declaration = 0
				typ.Origin = &origin
				state.SetDescriptor(typ.Address(), &typ)
			},
			func(state *catalog.State, d *catalog.Extension) {
				proc := *state.MustProcedure(d.Installation.Members[4])
				proc.Implementation = extension.StockSeg
				state.SetDescriptor(proc.Address(), &proc)
			},
			func(state *catalog.State, d *catalog.Extension) {
				proc := *state.MustProcedure(d.Installation.Members[5])
				proc.Signature = extension.QueryIntSignature(base.SQLType.ID())
				state.SetDescriptor(proc.Address(), &proc)
			},
		} {
			candidate := catalog.CloneState(e.Catalog.State)
			bad := *ext
			bad.Members = slices.Clone(ext.Members)
			candidate.SetDescriptor(bad.Address(), &bad)
			corrupt(candidate, &bad)
			if err := (extension.CatalogProvider{Class: ids.ExtensionClassID}).Validate(e.Catalog.Read(candidate), &bad); err == nil {
				t.Fatal("invalid manifest accepted")
			}
			if !slices.Equal(original, ext.Members) {
				t.Fatal("negative validation mutated original manifest")
			}
		}
		mapped := enginetest.Must(extension.RemapDescriptor(t.Context(), ext, map[ids.ObjectAddress]ids.ObjectAddress{ext.Members[1]: {ClassID: ids.ProcedureClassID, ObjectID: 65000}})).(*catalog.Extension)
		if mapped.Members[1] == ext.Members[1] || !slices.Equal(original, ext.Members) {
			t.Fatal("remapping aliased source membership")
		}
		if err := (extension.CatalogProvider{Class: ids.ExtensionClassID}).Validate(e.CatalogRead(), ext); err != nil {
			t.Fatal("original manifest damaged", err)
		}
	})
}

// Construct the namespace through the actual physical-session creation path,
// then validate/publish it. No fabricated TEMP token or helper-script parity.
func intarrayUnitTemporaryNamespace(t *testing.T, e *core.Engine, op *session.Operation) *catalog.Namespace {
	t.Helper()
	e.Mu.Lock()
	auth, err := e.AuthorizationLocked(op)
	if err != nil {
		e.Mu.Unlock()
		t.Fatal(err)
	}
	var changes session.Journal
	ref, err := e.RelationCreationNamespaceLocked(auth, parser.ObjectName{Parts: []parser.Identifier{{Text: "component"}}}, "temporary", &changes)
	if err != nil {
		e.Mu.Unlock()
		t.Fatal(err)
	}
	stage := e.BeginCatalogStage(auth.Catalog)
	stage.AuthorizeLocked(auth, op.Session)
	for _, descriptor := range changes.Descriptors {
		if err := stage.Create(descriptor); err != nil {
			e.Mu.Unlock()
			t.Fatal(err)
		}
	}
	e.Mu.Unlock()
	defer e.DiscardCatalogStage(stage)
	extensionUnitPublish(t, e, op, stage)
	return e.Catalog.State.MustNamespace(ref.Address)
}

func TestIntarrayProviderControls(t *testing.T) {
	t.Run("real_TEMP_validation_and_retirement", func(t *testing.T) {
		e := engine.New()
		op, close := extensionTemporaryOperation(t, e, "postgres")
		namespace := intarrayUnitTemporaryNamespace(t, e, op)
		extensionUnitPublish(t, e, op, intarrayUnitStage(t, e, op, "intarray", namespace.Name()))
		ext := e.Catalog.State.MustExtension(e.Catalog.State.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: "intarray"}))
		base := e.Catalog.State.MustType(ext.Members[0])
		array := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(base.Array)}
		if err := (extension.CatalogProvider{Class: ids.ExtensionClassID}).Validate(e.CatalogRead(), ext); err != nil {
			t.Fatal(err)
		}
		addresses := append([]ids.ObjectAddress{ext.Address(), array}, ext.Members...)
		close()
		assertTemporaryNamespacePair(t, e, namespace.Temporary, namespace.Address())
		for _, address := range addresses {
			if e.Catalog.State.Get(address) != nil {
				t.Fatal("retired TEMP identity retained", address)
			}
		}
		for key, address := range e.Catalog.State.Names() {
			if slices.Contains(addresses, address) || key.Namespace == namespace.Address() {
				t.Fatal("retired TEMP name retained", key)
			}
		}
	})
	t.Run("real_import_remapping_and_retained_codec", func(t *testing.T) {
		source, _, base := intarrayUnitInstalled(t)
		value, err := base.SQLType.Input(context.Background(), "1&(2|3)", -1)
		if err != nil {
			t.Fatal(err)
		}
		target := engine.New()
		owner, closeOwner := extensionTemporaryOperation(t, target, "postgres")
		namespace := intarrayUnitTemporaryNamespace(t, target, owner)
		installer, closeInstaller := extensionTemporaryOperation(t, target, "postgres")
		extensionUnitPublish(t, target, installer, intarrayUnitStage(t, target, installer, "unaccent", namespace.Name()))
		unaccent := target.Catalog.State.Get(target.Catalog.State.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: "unaccent"}))
		closeInstaller()
		if _, err := target.ReplaceCatalog(context.Background(), source, source.CatalogRead()); err != nil {
			t.Fatal(err)
		}
		ext := target.Catalog.State.MustExtension(target.Catalog.State.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: "intarray"}))
		imported := target.Catalog.State.MustType(ext.Members[0])
		if imported.SQLType == base.SQLType || imported.SQLType.ID() == base.SQLType.ID() {
			t.Fatal("setup failed to exercise a genuine retained-TEMP OID collision")
		}
		if err := (extension.CatalogProvider{Class: ids.ExtensionClassID}).Validate(target.CatalogRead(), ext); err != nil {
			t.Fatal(err)
		}
		if target.Catalog.State.Get(namespace.Address()) != namespace || target.Catalog.State.Get(unaccent.Address()) != unaccent {
			t.Fatal("import changed live TEMP provider authority")
		}
		mapped, err := typedef.ReownDomainDatum(value, imported.SQLType, nil, map[*sqltype.Descriptor]*sqltype.Descriptor{base.SQLType: imported.SQLType}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := value.Retag(imported.SQLType); err == nil {
			t.Fatal("ordinary Retag authorized cross-OID import")
		}
		if text, err := imported.SQLType.Output(context.Background(), mapped); err != nil || text != "1 & ( 2 | 3 )" {
			t.Fatal("imported codec", text, err)
		}
		if err := engine.Reset(context.Background(), source); err != nil {
			t.Fatal(err)
		}
		if text, err := base.SQLType.Output(context.Background(), value); err != nil || text != "1 & ( 2 | 3 )" {
			t.Fatal("retained codec", text, err)
		}
		closeOwner()
		assertTemporaryNamespacePair(t, target, namespace.Temporary, namespace.Address())
		if target.Catalog.State.Get(namespace.Address()) != namespace || target.Catalog.State.Get(unaccent.Address()) != nil {
			t.Fatal("original TEMP provider failed retirement after import")
		}
		if err := (extension.CatalogProvider{Class: ids.ExtensionClassID}).Validate(target.CatalogRead(), ext); err != nil {
			t.Fatal("persistent imported provider damaged by TEMP retirement", err)
		}
	})
}
