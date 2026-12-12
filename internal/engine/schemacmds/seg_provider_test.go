package schemacmds_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/schemacmds"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
	"testing"
)

func segProviderStage(t *testing.T, e *core.Engine, op *session.Operation) *core.CatalogStage {
	t.Helper()
	e.Mu.Lock()
	stage, err := schemacmds.StageExtensionLocked(&core.StatementScope{Op: op}, &parser.CreateExtension{Name: parser.Identifier{Text: "seg"}})
	e.Mu.Unlock()
	t.Cleanup(func() { e.DiscardCatalogStage(stage) })
	if err != nil {
		t.Fatal(err)
	}
	return stage
}
func segProviderInstalled(t *testing.T) (*core.Engine, *session.Operation, *catalog.Extension, *catalog.Type) {
	t.Helper()
	e := engine.New()
	op, done := enginetest.RoleOperation(t, e, "postgres")
	t.Cleanup(done)
	stage := segProviderStage(t, e, op)
	publication, err := e.ValidateCatalogStage(t.Context(), stage)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.PublishCatalogOperation(op, nil, publication, core.PublishToken{Epoch: stage.Base.Epoch()}); err != nil {
		t.Fatal(err)
	}
	v := e.CatalogRead()
	ext := v.MustExtension(v.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: "seg"}))
	return e, op, ext, v.MustType(ext.Members[0])
}
func TestSegProviderIdentity(t *testing.T) {
	e, _, ext, base := segProviderInstalled(t)
	view := e.CatalogRead()
	if ext.Version != "1.4" || extension.SegMemberCount != 26 || len(ext.Members) != 27 || len(ext.Installation.Members) != 26 || len(ext.Installation.Declarations) != 26 || len(ext.Installation.FamilyMembers) != 13 || !base.SQLType.IsSeg() {
		t.Fatal("manifest")
	}
	if err := (stored.TypeProvider{}).Validate(view, base); err != nil {
		t.Fatal(err)
	}
	array, ok := view.LookupArray(base.SQLType)
	if !ok || array.Concrete() || array.Element() != base.SQLType || array.ID() != base.Array {
		t.Fatal("companion")
	}
	arrayAddress := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(array.ID())}
	companion := view.MustType(arrayAddress)
	if companion.SQLType != array || companion.Origin != nil || companion.Extension != ext.Address() || companion.Owner != base.Owner || companion.Namespace() != base.Namespace() ||
		ext.Members[len(ext.Members)-1] != arrayAddress || slices.Contains(ext.Installation.Members, arrayAddress) {
		t.Fatal("generated companion acquired a recipe role or lost ownership")
	}
	if !(base.Address().ObjectID < ext.Installation.Members[1].ObjectID && ext.Installation.Members[1].ObjectID < ext.Installation.Members[2].ObjectID && ext.Installation.Members[2].ObjectID < arrayAddress.ObjectID) {
		t.Fatal("type/I/O/array construction order")
	}
	for i, address := range ext.Installation.Members {
		origin := catalog.DescriptorOrigin(view.Get(address))
		class := ids.ProcedureClassID
		if i == 0 {
			class = ids.TypeClassID
		} else if i >= 11 && i <= 18 {
			class = ids.OperatorClassID
		} else if i == 24 {
			class = ids.OperatorFamilyClassID
		} else if i == 25 {
			class = ids.OperatorClassCatalogID
		}
		if address.ClassID != class || ext.Members[i] != address || origin == nil || !origin.Valid(address) || origin.Installation != ext.Installation || origin.Declaration != i {
			t.Fatal("logical declaration authority changed", i, address, origin)
		}
		if i >= 3 && arrayAddress.ObjectID >= address.ObjectID {
			t.Fatal("predicate/operator identity precedes generated array", i, address, arrayAddress)
		}
	}
	for i, name := range []string{"seg_in", "seg_out"} {
		p := view.MustProcedure(ext.Members[i+1])
		symbol, err := extension.ProcedureSymbol(view, p)
		if err != nil || symbol != name || extension.SegProviderOf(p) != extension.StockSeg {
			t.Fatal("codec authority", symbol, err)
		}
	}
	facts, err := pgcatalog.TypeFacts(t.Context(), view, base, sqltype.OutputEnvironment{})
	if err != nil {
		t.Fatal(err)
	}
	if facts.Input != uint32(ext.Members[1].ObjectID) || facts.Output != uint32(ext.Members[2].ObjectID) {
		t.Fatal("catalog codec identities do not name installed providers", facts)
	}
	assertSegProviderGiST(t, view, ext, base)
	metadata, err := extension.OwnerMetadata(view, e.RoleStore.PublishedRead(&e.Catalog.Owner, view), ext)
	if err != nil {
		t.Fatal(err)
	}
	owners, found, err := extension.DecodeOwners(strings.TrimSpace(strings.TrimPrefix(metadata, "-- ")))
	owners = extensionOwnerRecipeOrder(owners)
	if err != nil || !found || owners.Version != "1.4" || owners.Declarations != 26 || len(owners.Members) != 27 || owners.Members[2].Signature != "public.seg" {
		t.Fatal("portable roles", owners, err)
	}
	for slot, name := range []string{"gseg_consistent", "gseg_union", "gseg_penalty", "gseg_picksplit", "gseg_same", "gist_seg_ops", "gist_seg_ops"} {
		member := owners.Members[19+slot]
		if member.Declaration == nil || *member.Declaration != 19+slot || member.Name != name || member.Schema != "public" || member.Extension != "seg" ||
			slot >= 5 && member.Signature != "gist" {
			t.Fatalf("wrong portable GiST declaration %d: %+v", 19+slot, member)
		}
	}
	for index, corrupt := range []func(*catalog.State, *catalog.Extension){
		func(_ *catalog.State, d *catalog.Extension) { d.Members = d.Members[:2] },
		func(_ *catalog.State, d *catalog.Extension) { d.Members[2] = d.Members[1] },
		func(_ *catalog.State, d *catalog.Extension) { d.Version = "1.3" },
		func(s *catalog.State, d *catalog.Extension) {
			p := *s.MustProcedure(d.Members[1])
			p.Result = 25
			s.SetDescriptor(p.Address(), &p)
		},
		func(s *catalog.State, d *catalog.Extension) {
			p := *s.MustProcedure(d.Members[2])
			p.Signature = "25"
			s.SetDescriptor(p.Address(), &p)
		},
		func(s *catalog.State, d *catalog.Extension) {
			p := *s.MustProcedure(d.Members[2])
			p.Display.Source = "seg_in"
			s.SetDescriptor(p.Address(), &p)
		},
		func(s *catalog.State, d *catalog.Extension) {
			p := *s.MustProcedure(d.Members[1])
			p.Implementation = extension.StockIntarray
			s.SetDescriptor(p.Address(), &p)
		},
		func(s *catalog.State, d *catalog.Extension) {
			b := *s.MustType(d.Members[0])
			b.Array = 0
			s.SetDescriptor(b.Address(), &b)
		},
		func(s *catalog.State, d *catalog.Extension) {
			b := *s.MustType(d.Members[0])
			b.SQLType, _ = sqltype.QueryInt(b.SQLType.ID(), b.Name(), b.SQLType.SQLName())
			s.SetDescriptor(b.Address(), &b)
		},
	} {
		candidate := catalog.CloneState(view.State())
		bad := *ext
		bad.Members = slices.Clone(ext.Members)
		candidate.SetDescriptor(bad.Address(), &bad)
		corrupt(candidate, &bad)
		if err := extension.StockSeg.ValidateExtension(e.Catalog.Read(candidate), &bad); err == nil {
			t.Fatal("corrupt provider accepted", index)
		}
		if view.MustType(base.Address()) != base {
			t.Fatal("validation mutated graph")
		}
	}
	t.Run("reused_family", func(t *testing.T) {
		e := engine.New()
		enginetest.Run(t, e, "CREATE OPERATOR FAMILY public.gist_seg_ops USING gist")
		ns := ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PublicNamespaceOID}
		preexisting, ok := e.CatalogRead().OperatorFamily(e.CatalogRead().NameAddress(catalog.FamilyNameKey(ns, 783, "gist_seg_ops")))
		if !ok || preexisting.Origin != nil {
			t.Fatal("missing ordinary preexisting family", preexisting)
		}
		op, done := enginetest.RoleOperation(t, e, "postgres")
		defer done()
		stage := segProviderStage(t, e, op)
		publication, err := e.ValidateCatalogStage(t.Context(), stage)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = e.PublishCatalogOperation(op, nil, publication, core.PublishToken{Epoch: stage.Base.Epoch()}); err != nil {
			t.Fatal(err)
		}
		view := e.CatalogRead()
		ext := view.MustExtension(view.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: "seg"}))
		base := view.MustType(ext.Members[0])
		if len(ext.Installation.Members) != 25 || len(ext.Installation.Declarations) != 25 || len(ext.Members) != 26 || len(ext.Installation.FamilyMembers) != 13 {
			t.Fatalf("reused-family manifest shape: members=%d decls=%d ext=%d familyMembers=%d",
				len(ext.Installation.Members), len(ext.Installation.Declarations), len(ext.Members), len(ext.Installation.FamilyMembers))
		}
		family, ok := view.OperatorFamily(preexisting.Address())
		class, okClass := view.LookupOperatorClass(ext.TargetNamespace, 783, "gist_seg_ops")
		if !ok || !okClass || family != preexisting || family.Origin != nil || family.Extension != (ids.ObjectAddress{}) ||
			slices.Contains(ext.Members, family.Address()) || slices.Contains(ext.Installation.Members, family.Address()) ||
			class.Address() != ext.Installation.Members[24] || class.Family != family.Address().ObjectID ||
			class.Origin == nil || class.Origin.Installation != ext.Installation || class.Origin.Declaration != 24 {
			t.Fatal("reused family or class ownership changed", family, class)
		}
		selected, ok, err := view.DefaultIndexClass(783, base.SQLType)
		if err != nil || !ok || selected.OID() != uint32(class.Address().ObjectID) || selected.IndexAuthority() == nil ||
			selected.IndexAuthority() != ext.Installation.IndexAuthority() {
			t.Fatal("reused-family default class authority", selected, err)
		}
		if bound, err := routine.BindClassSupport(view, selected); err != nil || !bound.SameIdentity(selected) {
			t.Fatal("reused-family default class did not bind", bound, err)
		}
		metadata, err := extension.OwnerMetadata(view, e.RoleStore.PublishedRead(&e.Catalog.Owner, view), ext)
		if err != nil {
			t.Fatal(err)
		}
		owners, found, err := extension.DecodeOwners(strings.TrimSpace(strings.TrimPrefix(metadata, "-- ")))
		if err != nil || !found || owners.Declarations != 25 || len(owners.Members) != 26 {
			t.Fatal("reused-family owner metadata", owners, err)
		}
	})
}

func assertSegProviderGiST(t *testing.T, view catalog.Read, ext *catalog.Extension, base *catalog.Type) {
	t.Helper()
	input := base.Address().ObjectID
	family, f := view.OperatorFamily(ext.Installation.Members[24])
	class, c := view.LookupOperatorClass(ext.TargetNamespace, 783, "gist_seg_ops")
	if !f || !c || class.Address() != ext.Installation.Members[25] || class.Family != family.Address().ObjectID ||
		family.Name() != "gist_seg_ops" || family.Method != 783 || class.Method != 783 || !class.Default || class.InputType != input || class.StorageType != 0 {
		t.Fatal("wrong sealed seg GiST family or class", family, class)
	}
	assertDeclaration := func(d catalog.Descriptor, slot int) {
		t.Helper()
		origin := catalog.DescriptorOrigin(d)
		if d.Address() != ext.Members[slot] || d.Namespace() != ext.TargetNamespace ||
			catalog.ExtensionMembership(d) != ext.Address() || !origin.Valid(d.Address()) ||
			origin.Installation != ext.Installation || origin.Declaration != slot || ext.Installation.Declarations[slot].Address() != d.Address() {
			t.Fatalf("not a live installed GiST declaration at slot %d: %+v", slot, d)
		}
	}
	assertDeclaration(family, 24)
	assertDeclaration(class, 25)
	if family.Owner != ext.Owner || class.Owner != ext.Owner {
		t.Fatal("wrong class or family owner")
	}
	selected, ok, err := view.DefaultIndexClass(783, base.SQLType)
	if err != nil || !ok || !selected.IsGiST() || selected.OID() != uint32(class.Address().ObjectID) {
		t.Fatal("wrong seg GiST default", selected, err)
	}
	if bound, err := routine.BindClassSupport(view, selected); err != nil || !bound.SameIdentity(selected) {
		t.Fatal("installed default did not bind", bound, err)
	}
	for i, spec := range []struct {
		number    int16
		name      string
		signature catalog.ProcedureSignature
		result    ids.OID
	}{
		{1, "gseg_consistent", catalog.ProcedureSignature(fmt.Sprintf("2281,%d,21,26,2281", input)), 16},
		{2, "gseg_union", "2281,2281", input},
		{5, "gseg_penalty", "2281,2281,2281", 2281},
		{6, "gseg_picksplit", "2281,2281", 2281},
		{7, "gseg_same", catalog.ProcedureSignature(fmt.Sprintf("%d,%d,2281", input, input)), 2281},
	} {
		slot := 19 + i
		proc := view.MustProcedure(ext.Installation.Members[slot])
		row, ok := view.FamilySupport(class.Family, input, input, spec.number)
		if !ok || row.Function != proc.Address().ObjectID || row.InternalOwner != class.Address() || !row.CatalogVisible ||
			row.Family != class.Family || row.Left != input || row.Right != input || row.Number != spec.number || slices.Contains(ext.Members, row.Address()) {
			t.Fatalf("wrong GiST support row %d: %+v", spec.number, row)
		}
		assertDeclaration(proc, slot)
		symbol, err := extension.ProcedureSymbol(view, proc)
		if err != nil || symbol != spec.name || proc.Name() != spec.name || proc.Signature != spec.signature || proc.Result != spec.result ||
			proc.Implementation != extension.StockSeg || proc.Owner != ext.Owner || proc.RoutineKind != catalog.FunctionRoutine ||
			!proc.Strict || proc.Volatility != expr.Immutable || proc.Installed.Parallel != 's' || proc.Installed.ReturnsSet ||
			proc.Display.Language != catalog.CRoutineLanguage || proc.Display.Source != spec.name || !proc.Display.HasBinary || proc.Display.Binary != "$libdir/seg" {
			t.Fatalf("wrong GiST procedure at slot %d: %+v, symbol %q: %v", slot, proc, symbol, err)
		}
	}
	for i, slot := range []int{11, 13, 16, 14, 12, 15, 17, 18} {
		row, ok := view.FamilyOperator(class.Family, input, input, int16(i+1), 's')
		if !ok || row.Operator != ext.Installation.Members[slot].ObjectID || row.Method != 783 || row.SortFamily != 0 ||
			row.InternalOwner != (ids.ObjectAddress{}) || slices.Contains(ext.Members, row.Address()) {
			t.Fatalf("wrong GiST strategy %d: %+v", i+1, row)
		}
	}
	var strategies, supports int
	for _, descriptor := range view.Descriptors() {
		switch d := descriptor.(type) {
		case *catalog.OperatorFamilyOperator:
			if d.Family == class.Family {
				strategies++
			}
		case *catalog.OperatorFamilySupport:
			if d.Family == class.Family {
				supports++
			}
		}
	}
	if strategies != 8 || supports != 5 {
		t.Fatalf("excess or missing family rows: %d strategies, %d supports", strategies, supports)
	}
}
func TestSegProviderPublication(t *testing.T) {
	e := engine.New()
	op, done := enginetest.RoleOperation(t, e, "postgres")
	defer done()
	before := e.CatalogRead().State()
	stage := segProviderStage(t, e, op)
	view := e.StageRead(stage)
	ext := view.MustExtension(view.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: "seg"}))
	view.MustProcedure(ext.Members[2]).Result = 25
	if _, err := e.ValidateCatalogStage(context.Background(), stage); err == nil {
		t.Fatal("invalid graph accepted")
	}
	if e.CatalogRead().State() != before {
		t.Fatal("partial publication")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := e.ValidateCatalogStage(ctx, stage); err == nil {
		t.Fatal("canceled graph accepted")
	}
}

func TestSegProviderPublicationConflict(t *testing.T) {
	e := engine.New()
	enginetest.Run(t, e, "CREATE EXTENSION intarray")
	enginetest.Run(t, e, "ALTER FUNCTION bqarr_in(cstring) RENAME TO seg_in")
	before := e.CatalogRead()
	collision := before.NameAddress(ids.NameKey{ClassID: ids.ProcedureClassID, Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PublicNamespaceOID}, Name: "seg_in", Signature: "2275"})
	original := before.Get(collision)
	if original == nil {
		t.Fatal("missing genuine collision")
	}
	op, done := enginetest.RoleOperation(t, e, "postgres")
	defer done()
	e.Mu.Lock()
	failed, err := schemacmds.StageExtensionLocked(&core.StatementScope{Op: op}, &parser.CreateExtension{Name: parser.Identifier{Text: "seg"}})
	e.Mu.Unlock()
	extensionUnitDiscardFailed(t, e, failed)
	if err == nil || e.CatalogRead().State() != before.State() || e.CatalogRead().Get(collision) != original {
		t.Fatal("collision published fragments", err)
	}
	if e.CatalogRead().NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: "seg"}) != (ids.ObjectAddress{}) {
		t.Fatal("failed provider installed")
	}
	t.Run("after_support_declarations", func(t *testing.T) {
		e := engine.New()
		enginetest.Run(t, e, "CREATE OPERATOR CLASS public.gist_seg_ops FOR TYPE point USING gist FAMILY pg_catalog.point_ops AS STORAGE box")
		before := e.CatalogRead()
		ns := ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PublicNamespaceOID}
		classKey := catalog.ClassNameKey(ns, 783, "gist_seg_ops")
		incumbent := before.Get(before.NameAddress(classKey))
		if incumbent == nil {
			t.Fatal("missing genuine class collision")
		}
		op, done := enginetest.RoleOperation(t, e, "postgres")
		defer done()
		e.Mu.Lock()
		failed, err := schemacmds.StageExtensionLocked(&core.StatementScope{Op: op}, &parser.CreateExtension{Name: parser.Identifier{Text: "seg"}})
		e.Mu.Unlock()
		var diagnostic *sqlstate.Error
		if failed == nil || !errors.As(err, &diagnostic) || diagnostic.Code != "42710" || failed.LookupName(classKey) != incumbent.Address() {
			e.DiscardCatalogStage(failed)
			t.Fatal("did not reach the real class conflict", err)
		}
		staged := e.StageRead(failed)
		keys := []ids.NameKey{
			{ClassID: ids.ExtensionClassID, Name: "seg"},
			{ClassID: ids.TypeClassID, Namespace: ns, Name: "seg"},
			{ClassID: ids.ProcedureClassID, Namespace: ns, Name: "gseg_penalty", Signature: "2281,2281,2281"},
			catalog.FamilyNameKey(ns, 783, "gist_seg_ops"),
		}
		extensionUnitDiscardFailed(t, e, failed)
		after := e.CatalogRead()
		if after.State() != before.State() || after.Get(incumbent.Address()) != incumbent || after.NameAddress(classKey) != incumbent.Address() {
			t.Fatal("failed install replaced the committed catalog or incumbent")
		}
		for _, key := range keys {
			address := staged.NameAddress(key)
			if address == (ids.ObjectAddress{}) || after.Get(address) != nil || after.NameAddress(key) != (ids.ObjectAddress{}) {
				t.Fatal("late conflict did not stage then discard the declaration", key, address)
			}
		}
	})
	t.Run("reused_family_class_conflict", func(t *testing.T) {
		e := engine.New()
		enginetest.Run(t, e, "CREATE OPERATOR FAMILY public.gist_seg_ops USING gist")
		enginetest.Run(t, e, "CREATE OPERATOR CLASS public.gist_seg_ops FOR TYPE point USING gist FAMILY public.gist_seg_ops AS STORAGE box")
		before := e.CatalogRead()
		ns := ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PublicNamespaceOID}
		familyKey := catalog.FamilyNameKey(ns, 783, "gist_seg_ops")
		classKey := catalog.ClassNameKey(ns, 783, "gist_seg_ops")
		family := before.Get(before.NameAddress(familyKey))
		incumbent := before.Get(before.NameAddress(classKey))
		if family == nil || incumbent == nil {
			t.Fatal("missing preexisting family or incumbent class")
		}
		op, done := enginetest.RoleOperation(t, e, "postgres")
		defer done()
		e.Mu.Lock()
		failed, err := schemacmds.StageExtensionLocked(&core.StatementScope{Op: op}, &parser.CreateExtension{Name: parser.Identifier{Text: "seg"}})
		e.Mu.Unlock()
		var diagnostic *sqlstate.Error
		if failed == nil || !errors.As(err, &diagnostic) || diagnostic.Code != "42710" {
			e.DiscardCatalogStage(failed)
			t.Fatal("reused-family class conflict did not fail with 42710", err)
		}
		extensionUnitDiscardFailed(t, e, failed)
		after := e.CatalogRead()
		if after.State() != before.State() || after.Get(family.Address()) != family || after.Get(incumbent.Address()) != incumbent ||
			after.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: "seg"}) != (ids.ObjectAddress{}) {
			t.Fatal("failed reused-family install changed preexisting family or catalog")
		}
	})
}

func TestSegProviderRemap(t *testing.T) {
	source, _, ext, base := segProviderInstalled(t)
	target := engine.New()
	enginetest.Run(t, target, "CREATE TABLE seg_remap_predecessor(id integer)")
	op, done := enginetest.RoleOperation(t, target, "postgres")
	defer done()
	stage := segProviderStage(t, target, op)
	publication, err := target.ValidateCatalogStage(t.Context(), stage)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = target.PublishCatalogOperation(op, nil, publication, core.PublishToken{Epoch: stage.Base.Epoch()}); err != nil {
		t.Fatal(err)
	}
	view := target.CatalogRead()
	destination := view.MustExtension(view.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: "seg"}))
	destBase := view.MustType(destination.Members[0])
	assertSegProviderGiST(t, source.CatalogRead(), ext, base)
	assertSegProviderGiST(t, view, destination, destBase)
	if base.Address() == destBase.Address() {
		t.Fatal("fixture did not remint the nominal seg type")
	}
	mapping := map[ids.ObjectAddress]ids.ObjectAddress{ext.Address(): destination.Address(), {ClassID: ids.TypeClassID, ObjectID: ids.OID(base.Array)}: {ClassID: ids.TypeClassID, ObjectID: ids.OID(destBase.Array)}}
	for i, a := range ext.Members {
		mapping[a] = destination.Members[i]
	}
	for _, a := range ext.Installation.Members[1:] {
		if a.ClassID != ids.ProcedureClassID {
			continue
		}
		old := source.CatalogRead().MustProcedure(a)
		next := enginetest.Must(extension.RemapDescriptor(t.Context(), old, mapping)).(*catalog.Procedure)
		if next.Implementation != extension.StockSeg || next.Extension != destination.Address() {
			t.Fatal("procedure remap authority")
		}
		expected := view.MustProcedure(mapping[a])
		if next.Signature != expected.Signature || next.Result != expected.Result || next.Address() != expected.Address() ||
			view.Get(next.Address()) != expected || !slices.Contains(destination.Members, next.Address()) ||
			source.CatalogRead().MustProcedure(a) != old || old.Extension != ext.Address() {
			t.Fatal("procedure signature/result/owner remap", old.Name(), next, expected)
		}
	}
}
