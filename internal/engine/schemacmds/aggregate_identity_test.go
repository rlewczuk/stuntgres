package schemacmds_test

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/core/catalogrt"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/engine/schemacmds"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func TestPGAggregateIntaggOwnership(t *testing.T) {
	e, ext := intaggUnitInstalled(t)
	view := e.CatalogRead()
	proc := view.MustProcedure(ext.Members[2])
	enum := view.MustProcedure(ext.Members[3])
	if len(ext.Members) != 4 || proc.Aggregate == nil || enum.Aggregate != nil {
		t.Fatal("callable/aggregate owner inventory")
	}
	if err := extension.StockIntagg.ValidateExtension(view, ext); err != nil {
		t.Fatal(err)
	}
	if err := catalog.ValidateDefinitionOIDs(view); err != nil {
		t.Fatal(err)
	}
	for i, helper := range proc.Aggregate.Helpers {
		if helper.ID == proc.Address().ObjectID || helper.ID == enum.Address().ObjectID || helper.ID == 2333 || helper.ID == 2334 || helper.ID == 0 {
			t.Fatal("helper identity substituted", helper)
		}
		identity, ok := regobj.RoutineIdentityByOID(view, helper.ID)
		current := view.MustProcedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: helper.ID})
		if !ok || identity != helper || regobj.RoutineDescriptorOwner(view, helper.ID) != current {
			t.Fatal("canonical helper lookup", i, identity)
		}
		selected, n := regobj.SelectExactRoutine(view, analyze.NamespaceSelection{Qualified: proc.Namespace()}, helper.Name, helper.Signature)
		if n != 1 || selected != helper {
			t.Fatal("owned exact signature", selected, n)
		}
		selected, n = regobj.SelectRoutine(view, analyze.NamespaceSelection{Qualified: proc.Namespace()}, helper.Name, nil)
		if n != 1 || selected != helper {
			t.Fatal("owned bare alias", selected, n)
		}
		if analyze.ProcedureInNamespaces(view, analyze.NamespaceSelection{Qualified: proc.Namespace()}, helper.Name, helper.Signature) != current {
			t.Fatal("canonical helper declaration was not selected")
		}
		reserved := make(map[ids.OID]bool)
		catalog.ReserveDefinitionOIDs(reserved, current)
		if reserved[helper.ID] || catalog.DefinitionOIDUsed(current, helper.ID) || catalog.DefinitionOIDUsed(proc, helper.ID) || view.Get(current.Address()) != current {
			t.Fatal("canonical helper descriptor must not be a hidden owned definition", helper.ID)
		}
		typ, _ := view.LookupType(sqltype.Regprocedure)
		value, err := sqltype.RegprocValue(typ, uint32(helper.ID))
		if err != nil {
			t.Fatal(err)
		}
		var refs []ids.ObjectAddress
		if err := regobj.WalkRoutineReferences(view, value, func(a ids.ObjectAddress) error { refs = append(refs, a); return nil }); err != nil || !reflect.DeepEqual(refs, []ids.ObjectAddress{current.Address()}) {
			t.Fatal("helper dependency is not its genuine procedure", refs, err)
		}
	}
	for i, text := range []string{"public.int_agg_state(internal,integer)", "public.int_agg_final_array(internal)"} {
		b := enginetest.ExpressionBinder(t, context.Background(), e, sqltype.InputEnvironment{}, nil)
		typ, _ := view.LookupType(sqltype.Regprocedure)
		value, err := b.RoutineConstant(text, typ.Usage(), parser.Position{Offset: 8, Character: 8})
		if err != nil {
			t.Fatal(err)
		}
		current := view.MustProcedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: proc.Aggregate.Helpers[i].ID})
		if oid, err := value.ProcedureOID(); err != nil || oid != uint32(current.Address().ObjectID) {
			t.Fatal("helper literal lost genuine selected identity", value, err)
		}
		if len(b.Prepared.RegtypeConstants) != 1 {
			t.Fatal("helper literal capture inventory", b.Prepared.RegtypeConstants)
		}
		// The literal's selected helper is data, not a callable stamp. Only
		// the actual parsed signature types belong to its ordered operands.
		arguments := []sqltype.ID{2281} // released INTERNAL pseudo-type
		if i == 0 {
			arguments = append(arguments, sqltype.Int4)
		}
		var want []catalog.ExpressionDependency
		for _, id := range arguments {
			d := view.Get(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(id)})
			want = append(want, catalog.ExpressionDependency{Ref: e.Catalog.Domain.Ref(view.Epoch(), d.Address()), Revision: d.Revision()})
		}
		constant := b.Prepared.RegtypeConstants[0]
		if !reflect.DeepEqual(constant.Operands, want) || !reflect.DeepEqual(constant.Qualified, []ids.ObjectAddress{proc.Namespace()}) {
			t.Fatal("helper literal lost exact signature or namespace provenance", constant, want)
		}
		for _, operand := range want {
			operand.Purpose = catalog.OperandDependency
			found := false
			for _, dependency := range b.Dependencies {
				found = found || dependency == operand
			}
			if !found {
				t.Fatal("helper literal omitted parsed type operand requirement", text, operand, b.Dependencies)
			}
		}
		for _, dependency := range b.Dependencies {
			if dependency.Ref.Address == current.Address() || dependency.Ref.Address == proc.Address() {
				t.Fatal("helper name datum acquired callable or aggregate dependency", dependency)
			}
		}
	}
	source := view.MustRelation(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 2600})
	ref := e.Catalog.Domain.Ref(view.Epoch(), source.Address())
	rows, err := catalogrt.CaptureRows(pgcatalog.Input{Context: context.Background(), Catalog: view, Ref: ref, Source: source, CatalogOwner: (view).CatalogOwner(), Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{})}, capturePGAggregate)
	wantRows := len(pgcatalog.AggregateDefinitions) + 1
	if err != nil || len(rows.Anonymous) != wantRows {
		t.Fatal("installed aggregate source", len(rows.Anonymous), wantRows, err)
	}
	removed := catalog.CloneState(view.State())
	for _, member := range ext.Members {
		removed.UnbindName(catalog.DescriptorNameKey(view.Get(member)))
		removed.RemoveDescriptor(member)
	}
	removed.UnbindName(catalog.DescriptorNameKey(ext))
	removed.RemoveDescriptor(ext.Address())
	retired := e.Catalog.Read(removed)
	for _, helper := range proc.Aggregate.Helpers {
		if _, ok := regobj.RoutineIdentityByOID(retired, helper.ID); ok {
			t.Fatal("retired helper still resolves")
		}
	}
	// Old capture ownership remains intact independently of current owner removal.
	if id, err := rows.Anonymous[len(rows.Anonymous)-1][0].ProcedureOID(); err != nil || id != uint32(proc.Address().ObjectID) {
		t.Fatal("retained aggregate row lost owner", id, err)
	}
}

func TestPGAggregateIntaggValidation(t *testing.T) {
	e, ext := intaggUnitInstalled(t)
	view := e.CatalogRead()
	proc := view.MustProcedure(ext.Members[2])
	for _, mutate := range []func(*catalog.OwnedAggregate){
		func(a *catalog.OwnedAggregate) { a.Helpers[0].ID = 0 },
		func(a *catalog.OwnedAggregate) {
			a.Helpers[0].ID = a.Helpers[1].ID
			a.Definition.Functions[0] = a.Helpers[0].ID
		},
		func(a *catalog.OwnedAggregate) { a.Helpers[0].ID = 2333; a.Definition.Functions[0] = 2333 },
		func(a *catalog.OwnedAggregate) {
			a.Helpers[0].ID = ext.Members[3].ObjectID
			a.Definition.Functions[0] = a.Helpers[0].ID
		},
		func(a *catalog.OwnedAggregate) { a.Helpers[0].Namespace = 0 },
		func(a *catalog.OwnedAggregate) { a.Helpers[0].Name = "array_agg_transfn" },
		func(a *catalog.OwnedAggregate) { a.Helpers[1].Signature = "23" },
		func(a *catalog.OwnedAggregate) { a.Definition.Function++ },
		func(a *catalog.OwnedAggregate) { a.Definition.Functions[2] = 463 },
		func(a *catalog.OwnedAggregate) { a.Definition.HasInitial = true },
	} {
		bad := *proc
		owned := *proc.Aggregate
		mutate(&owned)
		bad.Aggregate = &owned
		state := catalog.CloneState(view.State())
		state.SetDescriptor(proc.Address(), &bad)
		if err := extension.StockIntagg.ValidateExtension(e.Catalog.Read(state), ext); err == nil {
			t.Fatal("invalid owned aggregate admitted", owned)
		}
		if err := extension.StockIntagg.ValidateProcedure(e.Catalog.Read(state), &bad); err == nil {
			t.Fatal("invalid owned aggregate procedure admitted", owned)
		}
	}
	for _, member := range ext.Members {
		bad := *view.MustProcedure(member)
		if member == proc.Address() {
			bad.Aggregate = nil
		} else {
			bad.Aggregate = proc.Aggregate
		}
		state := catalog.CloneState(view.State())
		state.SetDescriptor(member, &bad)
		if err := extension.StockIntagg.ValidateExtension(e.Catalog.Read(state), ext); err == nil {
			t.Fatal("aggregate payload attached to wrong owner", member)
		}
	}
	collision := catalog.CloneState(view.State())
	helper := proc.Aggregate.Helpers[0]
	foundRule := false
	for address, descriptor := range view.Descriptors() {
		relation, ok := descriptor.(*catalog.Relation)
		if !ok || relation.View != nil || relation.ReturnRuleOID() == 0 {
			continue
		}
		bad := *relation
		bad.CatalogReturnRule = helper.ID
		collision.SetDescriptor(address, &bad)
		foundRule = true
		break
	}
	if !foundRule {
		t.Fatal("missing genuine catalog rule ownership witness")
	}
	if err := catalog.ValidateDefinitionOIDs(e.Catalog.Read(collision)); err == nil {
		t.Fatal("global definition collision omitted helper")
	}
	missingNamespace := catalog.CloneState(view.State())
	missingNamespace.RemoveDescriptor(proc.Namespace())
	if err := extension.StockIntagg.ValidateProcedure(e.Catalog.Read(missingNamespace), proc); err == nil {
		t.Fatal("live helper with retired namespace admitted")
	}
}

func TestPGAggregateIntaggRemap(t *testing.T) {
	e, ext := intaggUnitInstalled(t)
	view := e.CatalogRead()
	proc := view.MustProcedure(ext.Members[2])
	original := *proc.Aggregate
	mapping := map[ids.ObjectAddress]ids.ObjectAddress{
		proc.Address():   {ClassID: ids.ProcedureClassID, ObjectID: 900000},
		proc.Namespace(): {ClassID: ids.NamespaceClassID, ObjectID: 900001},
	}
	for i, helper := range proc.Aggregate.Helpers {
		mapping[ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: helper.ID}] = ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: ids.OID(900002 + i)}
	}
	remapped := enginetest.Must(extension.RemapDescriptor(t.Context(), proc, mapping)).(*catalog.Procedure)
	if remapped == proc || remapped.Aggregate == proc.Aggregate || remapped.Address().ObjectID != 900000 || remapped.Namespace().ObjectID != 900001 || !catalog.SameAggregateDefinition(proc.Aggregate, &original) {
		t.Fatal("copy-on-change metadata remap")
	}
	if remapped.Aggregate.Definition.Function != 900000 || remapped.Aggregate.Definition.Functions[0] != 900002 || remapped.Aggregate.Definition.Functions[1] != 900003 {
		t.Fatal("definition retained old helper IDs")
	}
	for i, h := range remapped.Aggregate.Helpers {
		if h.ID != ids.OID(900002+i) || h.Namespace != 900001 {
			t.Fatal("alias retained old namespace/identity")
		}
	}
	if enginetest.Must(extension.RemapDescriptor(t.Context(), proc, nil)) != proc {
		t.Fatal("unchanged remap copied immutable metadata")
	}
	typ, _ := view.LookupType(sqltype.Regproc)
	for _, id := range []ids.OID{original.Helpers[0].ID, original.Helpers[1].ID, 4294967295} {
		value, err := sqltype.RegprocValue(typ, uint32(id))
		if err != nil {
			t.Fatal(err)
		}
		mapped, err := regobj.RemapRoutineDatum(value, func(id ids.OID) ids.OID {
			if next, ok := mapping[ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: id}]; ok {
				return next.ObjectID
			}
			return id
		})
		want := id
		if next, ok := mapping[ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: id}]; ok {
			want = next.ObjectID
		}
		actual, _ := mapped.ProcedureOID()
		source, _ := value.ProcedureOID()
		if err != nil || actual != uint32(want) || source != uint32(id) {
			t.Fatal("routine datum mapping/source mutation", actual, want, err)
		}
	}
	// Genuine helper descriptors reserve their own identities, including when
	// the allocator frontier has been moved backward over installed members.
	e.Catalog.InstallOIDFrontierLocked(original.Helpers[0].ID)
	allocated, err := e.Catalog.AllocateOIDLocked()
	if err != nil || allocated == original.Helpers[0].ID || allocated == original.Helpers[1].ID {
		t.Fatal("allocator reused owned helper", allocated, err)
	}
}

func TestPGAggregateIntaggAllocationFailure(t *testing.T) {
	e := engine.New()
	before := e.CatalogRead()
	stage := e.BeginCatalogStage(before)
	ext := &catalog.Extension{ObjectAddress: ids.ObjectAddress{ClassID: ids.ExtensionClassID, ObjectID: 200000}, ObjectName: "intagg", Version: "1.1", TargetNamespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PublicNamespaceOID}, Owner: e.RoleStore.Domain.Principal(10)}
	e.Catalog.InstallOIDFrontierLocked(^ids.OID(0) - 1) // state and final allocate; aggregate cannot.
	if err := extension.StockIntagg.Stage(&schemacmds.ExtensionHost{DDLHost: core.DDLHost{E: e, CatalogStage: stage}}, ext, ext.Owner); err == nil {
		t.Fatal("helper allocation exhaustion accepted")
	}
	if e.Catalog.State != before.State() {
		t.Fatal("failed provider published partial installation")
	}
	for _, d := range e.Catalog.State.Descriptors() {
		if p, ok := d.(*catalog.Procedure); ok && extension.IntaggProviderOf(p) != nil {
			t.Fatal("failed provider leaked a callable/aggregate owner")
		}
	}
}

func TestPGAggregateIntaggRelabelIdentity(t *testing.T) {
	e, ext := intaggUnitInstalled(t)
	view := e.CatalogRead()
	original := view.MustProcedure(ext.Members[2])
	if symbol, err := extension.ProcedureSymbol(view, original); err != nil || symbol != "int_array_aggregate" {
		t.Fatal("invalid relabel baseline", symbol, err)
	}
	renamed := *original
	renamed.ObjectName = "relabeled_intagg"
	renamed.ObjectNamespace = ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PGCatalogNamespaceOID}
	state := catalog.CloneState(view.State())
	state.UnbindName(catalog.DescriptorNameKey(original))
	state.SetDescriptor(renamed.Address(), &renamed)
	state.BindName(catalog.DescriptorNameKey(&renamed), renamed.Address())
	current := e.Catalog.Read(state)
	if symbol, err := extension.ProcedureSymbol(current, &renamed); err != nil || symbol != "int_array_aggregate" {
		t.Fatal(symbol, err)
	}
	if err := extension.StockIntagg.ValidateExtension(current, ext); err != nil {
		t.Fatal("moved aggregate rejected", err)
	}
	if renamed.Aggregate != original.Aggregate || renamed.Aggregate.Helpers[0].Namespace != ext.TargetNamespace.ObjectID {
		t.Fatal("aggregate move rewrote independent helper provenance")
	}
	for _, helper := range renamed.Aggregate.Helpers {
		helperNamespace := ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: helper.Namespace}
		for _, signature := range []*catalog.ProcedureSignature{nil, &helper.Signature} {
			selected, count := regobj.SelectRoutine(current, analyze.NamespaceSelection{Qualified: helperNamespace}, helper.Name, signature)
			if count != 1 || selected != helper {
				t.Fatal("parent-only move lost current helper identity", selected, count, helper)
			}
			if selected, count := regobj.SelectRoutine(current, analyze.NamespaceSelection{Qualified: renamed.Namespace()}, helper.Name, signature); count != 0 {
				t.Fatal("parent namespace invented a helper alias", selected, count)
			}
		}
		if got := regobj.ProcSpelling(current, []ids.ObjectAddress{helperNamespace}, helper.ID); got != helper.Name {
			t.Fatal("visible helper did not retain its own namespace", got)
		}
		if got := regobj.ProcSpelling(current, []ids.ObjectAddress{renamed.Namespace()}, helper.ID); got != "public."+helper.Name {
			t.Fatal("invisible live helper lost its qualified identity", got)
		}
	}
	mapped := enginetest.Must(extension.RemapDescriptor(t.Context(), &renamed, map[ids.ObjectAddress]ids.ObjectAddress{
		renamed.Namespace(): {ClassID: ids.NamespaceClassID, ObjectID: 910001},
	})).(*catalog.Procedure)
	if mapped.Namespace().ObjectID != 910001 || mapped.Aggregate != original.Aggregate {
		t.Fatal("routine-only namespace remap changed independent helpers")
	}
	copy := *ext
	copy.Members = append([]ids.ObjectAddress(nil), ext.Members...)
	if err := extension.StockIntagg.ValidateExtension(current, &copy); err != nil {
		t.Fatal("equivalent COW manifest rejected", err)
	}
	copy.Members[0], copy.Members[1] = copy.Members[1], copy.Members[0]
	if err := extension.StockIntagg.ValidateExtension(current, &copy); err != nil {
		t.Fatal("current member order became execution authority", err)
	}
	forged := *ext.Installation
	forged.Members = append([]ids.ObjectAddress(nil), forged.Members...)
	forged.Members[0], forged.Members[1] = forged.Members[1], forged.Members[0]
	copy.Installation = &forged
	if err := extension.StockIntagg.ValidateExtension(current, &copy); err == nil {
		t.Fatal("forged immutable aggregate recipe accepted")
	}
	if view.Get(original.Address()) != original || ext.TargetNamespace != original.Namespace() {
		t.Fatal("source installation mutated")
	}
}

// Unit tests name producers by their former engine identifiers. Each one is
// resolved through the real pgcatalog registry, so a missing registration
// fails at package initialization instead of silently testing another path.
var (
	captureAvailableExtensions = registeredCatalogProducer(12081)
	captureDataTypePrivileges  = registeredCatalogProducer(16201)
	captureExtensionCatalog    = registeredCatalogProducer(1255)
	capturePGAM                = registeredCatalogProducer(2601)
	capturePGAggregate         = registeredCatalogProducer(2600)
	capturePGAttribute         = registeredCatalogProducer(1249)
	capturePGCast              = registeredCatalogProducer(2605)
	capturePGCollation         = registeredCatalogProducer(3456)
	capturePGConstraint        = registeredCatalogProducer(2606)
	capturePGCursors           = registeredCatalogProducer(12077)
	capturePGDatabase          = registeredCatalogProducer(1262)
	capturePGDefaultACL        = registeredCatalogProducer(826)
	capturePGDepend            = registeredCatalogProducer(2608)
	capturePGDescription       = registeredCatalogProducer(2609)
	capturePGEnum              = registeredCatalogProducer(3501)
	capturePGGroup             = registeredCatalogProducer(12008)
	capturePGIndexes           = registeredCatalogProducer(12002)
	capturePGNamespace         = registeredCatalogProducer(2615)
	capturePGOpclass           = registeredCatalogProducer(2616)
	capturePGOperator          = registeredCatalogProducer(2617)
	capturePGParameterACL      = registeredCatalogProducer(6243)
	capturePGRange             = registeredCatalogProducer(3541)
	capturePGRoles             = registeredCatalogProducer(12007)
	capturePGSequence          = registeredCatalogProducer(2224)
	capturePGSettings          = registeredCatalogProducer(16202)
	capturePGShDescription     = registeredCatalogProducer(2396)
	capturePGTablespace        = registeredCatalogProducer(1213)
	capturePGType              = registeredCatalogProducer(1247)
	capturePGUser              = registeredCatalogProducer(12014)
	capturePreparedSource      = registeredCatalogProducer(12001)
	captureTablePrivileges     = registeredCatalogProducer(16200)
	captureTableViewSummary    = registeredCatalogProducer(12000)
	captureTimezoneSource      = registeredCatalogProducer(12004)
)

func registeredCatalogProducer(oid ids.OID) pgcatalog.Producer {
	produce, ok := pgcatalog.ProducerFor(oid)
	if !ok {
		panic(fmt.Sprintf("no catalog producer registered for OID %d", oid))
	}
	return produce
}
