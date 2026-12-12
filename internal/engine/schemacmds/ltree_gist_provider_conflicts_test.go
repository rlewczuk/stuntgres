package schemacmds_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/schemacmds"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

func TestLtreeGiSTProviderConflicts(t *testing.T) {
	t.Run("private_installation", ltreeGiSTPrivateInstallation)
	e, op, ext, _ := lqueryProviderInstalled(t, false)
	captured := e.CatalogRead()
	path := captured.MustType(ext.Installation.Members[3])
	class, family, selected := ltreeGiSTClassFacts(t, captured, ext, path)
	inputOID := path.Address().ObjectID
	mustSupport := func(n int16) *catalog.OperatorFamilySupport {
		t.Helper()
		row, ok := captured.FamilySupport(class.Family, inputOID, inputOID, n)
		if !ok {
			t.Fatalf("missing genuine support %d", n)
		}
		return row
	}
	one, two, three, six, ten := mustSupport(1), mustSupport(2), mustSupport(3), mustSupport(6), mustSupport(10)
	consistent := captured.MustProcedure(ext.Installation.Members[98])
	options := captured.MustProcedure(ext.Installation.Members[ltreeGiSTOptionsSlot])

	otherEngine, _, otherExt, otherQuery := lqueryProviderInstalled(t, false)
	other := otherEngine.CatalogRead()
	if ext.Installation == otherExt.Installation || !slices.Equal(ext.Installation.Members, otherExt.Installation.Members) {
		t.Fatal("foreign fixture must match numeric roles, but have a separate installation")
	}
	for _, tc := range []struct {
		name string
		edit func(*catalog.State)
	}{
		{"missing_hard_support", func(s *catalog.State) { s.RemoveDescriptor(one.Address()) }},
		{"hard_support_assigned_to_family", func(s *catalog.State) {
			bad := *one
			bad.InternalOwner = family.Address()
			s.SetDescriptor(bad.Address(), &bad)
		}},
		{"authentic_callback_in_wrong_hard_role", func(s *catalog.State) {
			bad := *two
			bad.Function = six.Function // Same formals, but not the union role.
			s.SetDescriptor(bad.Address(), &bad)
		}},
		{"malformed_hard_procedure", func(s *catalog.State) {
			bad := *consistent
			bad.Strict = false
			s.SetDescriptor(bad.Address(), &bad)
		}},
		{"foreign_class_origin", func(s *catalog.State) {
			bad := *class
			bad.Origin = catalog.DescriptorOrigin(other.Get(class.Address()))
			s.SetDescriptor(bad.Address(), &bad)
		}},
		{"foreign_family_origin", func(s *catalog.State) {
			bad := *family
			bad.Origin = catalog.DescriptorOrigin(other.Get(family.Address()))
			s.SetDescriptor(bad.Address(), &bad)
		}},
		{"foreign_hard_procedure_origin", func(s *catalog.State) {
			bad := *consistent
			bad.Origin = other.MustProcedure(consistent.Address()).Origin
			s.SetDescriptor(bad.Address(), &bad)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := catalog.CloneState(captured.State())
			tc.edit(state)
			if _, err := routine.BindClassSupport(captured.WithState(state), selected); err == nil {
				t.Fatal("corrupt required GiST authority was admitted")
			}
		})
	}

	storage := captured.MustType(ext.Installation.Members[ltreeGiSTStorageSlot])
	array := captured.MustType(ext.Installation.Members[ltreeGiSTArraySlot])
	t.Run("forged_and_foreign_storage_array", func(t *testing.T) {
		for _, origin := range []*catalog.InstalledOrigin{nil, other.MustType(array.Address()).Origin} {
			bad := *array
			bad.Origin = origin // The public name, OID, base pointer and owner still match.
			state := catalog.CloneState(captured.State())
			state.SetDescriptor(bad.Address(), &bad)
			if err := extension.ValidateTypeOrigin(captured.WithState(state), &bad); err == nil {
				t.Fatal("forged or foreign storage array acquired the released associated type role")
			}
		}
	})
	t.Run("foreign_storage_codec", func(t *testing.T) {
		input := captured.MustProcedure(ext.Installation.Members[95])
		bad := *input
		bad.Origin = other.MustProcedure(input.Address()).Origin
		state := catalog.CloneState(captured.State())
		state.SetDescriptor(bad.Address(), &bad)
		if _, _, _, err := catalog.InstalledTypeIO(captured.WithState(state), storage); err == nil {
			t.Fatal("the foreign storage input acquired codec authority")
		}
	})
	t.Run("foreign_mixed_array_operand", func(t *testing.T) {
		query := captured.MustType(ext.Installation.Members[0])
		queryArray := captured.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(query.Array)})
		foreignArray := other.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(otherQuery.Array)})
		if foreignArray.Address() != queryArray.Address() || foreignArray.SQLType.Element() == queryArray.SQLType.Element() {
			t.Fatal("mixed array fixture did not separate nominal identity from equal OIDs")
		}
		row, ok := captured.FamilyOperator(class.Family, inputOID, queryArray.Address().ObjectID, 16, 's')
		if !ok {
			t.Fatal("missing scalar/lquery[] family member")
		}
		operator := captured.MustOperator(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: row.Operator})
		bad := *queryArray
		bad.SQLType = foreignArray.SQLType
		state := catalog.CloneState(captured.State())
		state.SetDescriptor(bad.Address(), &bad)
		if err := (routine.OperatorProvider{}).Validate(captured.WithState(state), operator); err == nil {
			t.Fatal("the installed mixed operator accepted a foreign array by its numeric OID")
		}
	})

	key := catalog.IndexKey{Class: selected}
	option := []parser.ViewOption{{Name: parser.Identifier{Text: "siglen"}, Value: "4", HasValue: true}}
	if n, ok := index.EffectiveClassSiglen(captured, key); !ok || n != 8 {
		t.Fatal("genuine class has no options authority", n, ok)
	}
	if _, err := index.BindClassOptions(captured, selected, option); err != nil {
		t.Fatal("genuine slot 10 was rejected", err)
	}
	for _, tc := range []struct {
		name string
		edit func(*catalog.State)
	}{
		{"missing_slot_10", func(s *catalog.State) { s.RemoveDescriptor(ten.Address()) }},
		{"slot_10_redirected_to_compress", func(s *catalog.State) {
			bad := *ten
			bad.Function = three.Function
			s.SetDescriptor(bad.Address(), &bad)
		}},
		{"malformed_slot_10_result", func(s *catalog.State) {
			bad := *options
			bad.Result = 2281
			s.SetDescriptor(bad.Address(), &bad)
		}},
		{"same_name_and_signature_without_origin", func(s *catalog.State) {
			bad := *options
			bad.Origin, bad.Extension = nil, ids.ObjectAddress{}
			next := *ext
			next.Members = slices.DeleteFunc(slices.Clone(ext.Members), func(a ids.ObjectAddress) bool { return a == bad.Address() })
			s.SetDescriptor(next.Address(), &next)
			s.SetDescriptor(bad.Address(), &bad)
		}},
		{"foreign_slot_10_origin", func(s *catalog.State) {
			bad := *options
			bad.Origin = other.MustProcedure(options.Address()).Origin
			s.SetDescriptor(bad.Address(), &bad)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := catalog.CloneState(captured.State())
			tc.edit(state)
			candidate := captured.WithState(state)
			if _, err := routine.BindClassSupport(candidate, selected); err != nil {
				t.Fatal("a loose options member affected the required class binding", err)
			}
			if n, ok := index.EffectiveClassSiglen(candidate, key); ok {
				t.Fatal("forged or unavailable slot 10 granted an effective siglen", n)
			}
			if _, err := index.BindClassOptions(candidate, selected, option); err == nil {
				t.Fatal("forged or unavailable slot 10 admitted an explicit siglen")
			}
		})
	}
	t.Run("same_name_replacement_class", func(t *testing.T) {
		state := catalog.CloneState(captured.State())
		state.RemoveDescriptor(class.Address())
		fake := *class
		fake.ObjectAddress.ObjectID = enginetest.CatalogUnitOID(t, e)
		fake.Origin, fake.Extension = nil, ids.ObjectAddress{}
		state.SetDescriptor(fake.Address(), &fake)
		state.BindName(catalog.DescriptorNameKey(&fake), fake.Address())
		candidate := captured.WithState(state)
		fresh, ok := candidate.IndexClass(fake.Address().ObjectID)
		if !ok || fresh.Name != selected.Name || fresh.SameIdentity(selected) {
			t.Fatal("fixture must select the lookalike by a different identity", fresh)
		}
		if _, err := routine.BindClassSupport(candidate, selected); err == nil {
			t.Fatal("a retained authentic capture was rebound by spelling")
		}
		if n, ok := index.EffectiveClassSiglen(candidate, catalog.IndexKey{Class: fresh}); ok {
			t.Fatal("a lookalike class borrowed the authentic family's options authority", n)
		}
		if _, err := index.BindClassOptions(candidate, fresh, option); err == nil {
			t.Fatal("a lookalike class admitted the stock class's siglen")
		}
	})

	t.Run("surviving_presentation_and_retained_view", func(t *testing.T) {
		// Ordinary extension membership DDL removes the current ownership, not
		// the sealed origin. Publish presentation edits via the real stage.
		member, err := extension.MemberSQL(captured, class)
		if err != nil {
			t.Fatal(err)
		}
		enginetest.RoleExecute(t, e, op, "ALTER EXTENSION ltree DROP "+member)
		enginetest.RoleExecute(t, e, op, "CREATE ROLE ltree_gist_owner LOGIN")
		owner, err := e.ResolveLogin("ltree_gist_owner")
		if err != nil {
			t.Fatal(err)
		}
		before := e.CatalogRead()
		stage := e.BeginCatalogStage(before)
		defer e.DiscardCatalogStage(stage)
		renamedClass := *before.Get(class.Address()).(*catalog.OperatorClass)
		renamedClass.ObjectName, renamedClass.Owner = "renamed_gist_ltree_ops", owner
		renamedClass.ObjectRevision++
		renamedOptions := *options
		renamedOptions.ObjectName = "renamed_ltree_gist_options"
		renamedOptions.ObjectRevision++
		for _, d := range []catalog.Descriptor{&renamedClass, &renamedOptions} {
			if err := stage.Replace(d); err != nil {
				t.Fatal(err)
			}
		}
		if err := stage.Remove(before.Domain().Ref(before.Epoch(), three.Address())); err != nil {
			t.Fatal(err)
		}
		extensionUnitPublish(t, e, op, stage)
		current := e.CatalogRead()
		live, ok := current.LookupOperatorClass(class.Namespace(), ltreeGiSTMethod, renamedClass.Name())
		if !ok || live.Origin != class.Origin || live.Owner != owner || live.Extension != (ids.ObjectAddress{}) || current.Get(three.Address()) != nil {
			t.Fatal("detach, rename, owner or loose-member change did not publish", live)
		}
		if bound, err := routine.BindClassSupport(current, selected); err != nil || !bound.SameIdentity(selected) || bound.Name != renamedClass.Name() {
			t.Fatal("lawful presentation and loose-member changes invalidated required authority", bound, err)
		}
		if n, ok := index.EffectiveClassSiglen(current, key); !ok || n != 8 {
			t.Fatal("renamed class or callback lost authentic options", n, ok)
		}
		if symbol, err := extension.ProcedureSymbol(current, current.MustProcedure(options.Address())); err != nil || symbol != "ltree_gist_options" {
			t.Fatal("callback presentation changed its sealed role", symbol, err)
		}
		if bound, err := routine.BindClassSupport(captured, selected); err != nil || bound.Name != class.Name() || captured.Get(class.Address()) != class || captured.Get(options.Address()) != options || captured.Get(three.Address()) != three {
			t.Fatal("new presentation mutated the retained provider graph", bound, err)
		}
	})
}

// The actual extension host owns every write. Interpose only at a family-row
// insertion so the complete stock recipe must reject the otherwise well-formed
// candidate before publishing it.
type ltreeGiSTGraphEditHost struct {
	*schemacmds.ExtensionHost
	edit func(extension.Stage, ids.ObjectAddress, catalog.Descriptor) catalog.Descriptor
}

func (h ltreeGiSTGraphEditHost) BeginStage(namespace ids.ObjectAddress) extension.Stage {
	return ltreeGiSTGraphEditStage{Stage: h.ExtensionHost.BeginStage(namespace), namespace: namespace, edit: h.edit}
}

type ltreeGiSTGraphEditStage struct {
	extension.Stage
	namespace ids.ObjectAddress
	edit      func(extension.Stage, ids.ObjectAddress, catalog.Descriptor) catalog.Descriptor
}

func (s ltreeGiSTGraphEditStage) Create(d catalog.Descriptor) error {
	return s.Stage.Create(s.edit(s.Stage, s.namespace, d))
}

func ltreeGiSTPrivateInstallation(t *testing.T) {
	e := engine.New()
	op, done := enginetest.RoleOperation(t, e, "postgres")
	defer done()
	point, ok := e.CatalogRead().DefaultOperatorClass(ltreeGiSTMethod, ids.OID(sqltype.Point))
	if !ok {
		t.Fatal("missing incumbent point GiST class")
	}
	namespace := ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PublicNamespaceOID}
	incumbent := &catalog.OperatorClass{
		ObjectAddress:   ids.ObjectAddress{ClassID: ids.OperatorClassCatalogID, ObjectID: enginetest.CatalogUnitOID(t, e)},
		ObjectNamespace: namespace,
		ObjectRevision:  1,
		ObjectName:      ltreeGiSTClassName,
		Method:          ltreeGiSTMethod,
		Family:          point.Family,
		InputType:       point.InputType,
		Owner:           op.RoleState().CurrentUser,
	}
	before := enginetest.AccessMethodPublish(t, e, incumbent)
	creation := &parser.CreateExtension{Name: parser.Identifier{Text: "ltree"}, Options: []parser.ExtensionOption{{Name: "schema", Value: parser.Identifier{Text: "public"}}}}
	e.Mu.Lock()
	failed, err := schemacmds.StageExtensionLocked(&core.StatementScope{Op: op}, creation)
	e.Mu.Unlock()
	defer e.DiscardCatalogStage(failed)
	var diagnostic *sqlstate.Error
	if failed == nil || !errors.As(err, &diagnostic) || diagnostic.Code != "42710" ||
		diagnostic.Message != `operator class "gist_ltree_ops" for access method "gist" already exists` {
		t.Fatal("stock installer did not reach the late class name conflict", err)
	}
	if got := failed.LookupName(catalog.DescriptorNameKey(incumbent)); got != incumbent.Address() {
		t.Fatalf("conflicting class resolved to %v, want incumbent %v", got, incumbent.Address())
	}
	for _, key := range []ids.NameKey{
		ltreeGiSTExtensionName,
		{ClassID: ids.TypeClassID, Namespace: namespace, Name: "ltree_gist"},
		{ClassID: ids.ProcedureClassID, Namespace: namespace, Name: "ltree_gist_options", Signature: "2281"},
	} {
		if address := failed.LookupName(key); failed.Get(address) == nil {
			t.Fatal("class conflict did not reach the late staged declaration", key)
		}
	}
	// The class-name preflight follows the support declarations but precedes the family write.
	if got := failed.LookupName(catalog.FamilyNameKey(namespace, ltreeGiSTMethod, ltreeGiSTClassName)); got != (ids.ObjectAddress{}) {
		t.Fatal("class conflict unexpectedly staged the GiST family", got)
	}
	ltreeGiSTRejectPrivatePrefix(t, e, before, failed)
	if e.CatalogRead().Get(incumbent.Address()) != incumbent {
		t.Fatal("class conflict altered the incumbent")
	}
	enginetest.RoleExecute(t, e, op, "DROP OPERATOR CLASS public.gist_ltree_ops USING gist")
	clear := e.CatalogRead()

	for _, defect := range []string{"reversed_operator", "lost_internal_owner"} {
		t.Run(defect, func(t *testing.T) {
			var changed ids.ObjectAddress
			edit := func(s extension.Stage, ns ids.ObjectAddress, d catalog.Descriptor) catalog.Descriptor {
				switch row := d.(type) {
				case *catalog.OperatorFamilyOperator:
					if defect == "reversed_operator" && row.Method == ltreeGiSTMethod && row.Number == 13 {
						forward := s.LookupName(ids.NameKey{ClassID: ids.OperatorClassID, Namespace: ns, Name: "~", Signature: fmt.Sprintf("%d,%d", row.Right, row.Left)})
						if forward.ObjectID != 0 && forward.ObjectID != row.Operator {
							bad := *row
							bad.Operator = forward.ObjectID
							changed = bad.Address()
							return &bad
						}
					}
				case *catalog.OperatorFamilySupport:
					if defect == "lost_internal_owner" && row.Number == 7 && row.InternalOwner != (ids.ObjectAddress{}) {
						bad := *row
						bad.InternalOwner = ids.ObjectAddress{}
						changed = bad.Address()
						return &bad
					}
				}
				return d
			}
			e.Mu.Lock()
			auth, err := e.AuthorizationLocked(op)
			host := &schemacmds.ExtensionHost{DDLHost: core.DDLHost{E: e, Op: op}, Auth: auth}
			if err == nil {
				_, err = extension.StageCreate(ltreeGiSTGraphEditHost{ExtensionHost: host, edit: edit}, auth, auth.View, creation)
			}
			e.Mu.Unlock()
			defer e.DiscardCatalogStage(host.CatalogStage)
			if err == nil || host.CatalogStage == nil || changed == (ids.ObjectAddress{}) || host.CatalogStage.Get(changed) == nil {
				t.Fatal("complete recipe accepted a corrupt late GiST row or did not reach it", changed, err)
			}
			ltreeGiSTRejectPrivatePrefix(t, e, clear, host.CatalogStage)
		})
	}

	// Cancel at the publication fence, after a complete candidate validates.
	stage := lqueryProviderStage(t, e, op)
	private := e.StageRead(stage)
	candidate := private.MustExtension(private.NameAddress(ltreeGiSTExtensionName))
	ltreeGiSTClassFacts(t, private, candidate, private.MustType(candidate.Installation.Members[3]))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	prepared, err := e.ValidateCatalogStage(ctx, stage)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if _, err := e.PublishCatalogOperation(op, nil, prepared, core.PublishToken{Epoch: stage.Base.Epoch()}); !errors.Is(err, context.Canceled) {
		t.Fatal("validated GiST candidate did not honor publication cancellation", err)
	}
	ltreeGiSTRejectPrivatePrefix(t, e, clear, stage)

	enginetest.RoleExecute(t, e, op, "CREATE EXTENSION ltree WITH SCHEMA public")
	current := e.CatalogRead()
	installed := current.MustExtension(current.NameAddress(ltreeGiSTExtensionName))
	_, _, selected := ltreeGiSTClassFacts(t, current, installed, current.MustType(installed.Installation.Members[3]))
	if _, err := routine.BindClassSupport(current, selected); err != nil {
		t.Fatal("valid same-name retry did not publish usable GiST support", err)
	}
	if current.Get(point.Address()) != point || before.Get(incumbent.Address()) != incumbent || clear.NameAddress(ltreeGiSTExtensionName) != (ids.ObjectAddress{}) {
		t.Fatal("failure/retry changed an unrelated incumbent or retained view")
	}
}

func ltreeGiSTRejectPrivatePrefix(t *testing.T, e *core.Engine, before catalog.Read, stage *core.CatalogStage) {
	t.Helper()
	current := e.CatalogRead()
	if current.State() != before.State() {
		t.Fatal("failed or canceled installation changed the published catalog generation")
	}
	for _, d := range stage.Descriptors() {
		key := catalog.DescriptorNameKey(d)
		if current.Get(d.Address()) != nil || current.NameAddress(key) != (ids.ObjectAddress{}) {
			t.Fatal("failed or canceled installation leaked a staged member", d.Address(), key)
		}
	}
	extensionUnitDiscardFailed(t, e, stage)
}
