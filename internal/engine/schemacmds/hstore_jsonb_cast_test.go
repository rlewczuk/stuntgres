package schemacmds_test

import (
	"slices"
	"strings"
	"stuntgres/internal/engine"
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
	"testing"
)

func TestHstoreJSONBCastMembership(t *testing.T) {
	e := engine.New()
	op, done := enginetest.RoleOperation(t, e, "postgres")
	defer done()
	stage := hstoreArraysStage(t, e, op)
	publication, err := e.ValidateCatalogStage(t.Context(), stage)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.PublishCatalogOperation(op, nil, publication, core.PublishToken{Epoch: stage.Base.Epoch()}); err != nil {
		t.Fatal(err)
	}
	view := e.CatalogRead()
	ext := view.MustExtension(view.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: "hstore"}))
	if len(ext.Members) != extension.HstoreMemberCount+2 || len(ext.Installation.Members) != extension.HstoreMemberCount {
		t.Fatalf("current and released roles %d/%d", len(ext.Members), len(ext.Installation.Members))
	}
	unique := map[ids.ObjectAddress]bool{}
	for i, a := range ext.Installation.Members {
		class := ids.ProcedureClassID
		if i == extension.HstoreTypeSlot || i == extension.HstoreGistKeyTypeSlot {
			class = ids.TypeClassID
		}
		if extension.HstoreOperatorSlot(i) {
			class = ids.OperatorClassID
		}
		if i == 11 {
			class = ids.CastClassID
		}
		if i >= extension.HstoreComparisonOperatorStart && i < extension.HstoreBtreeFamilySlot {
			class = ids.OperatorClassID
		}
		if i == extension.HstoreBtreeFamilySlot || i == extension.HstoreHashFamilySlot || i == extension.HstoreGistFamilySlot || i == extension.HstoreGinFamilySlot {
			class = ids.OperatorFamilyClassID
		}
		if i == extension.HstoreBtreeClassSlot || i == extension.HstoreHashClassSlot || i == extension.HstoreGistClassSlot || i == extension.HstoreGinClassSlot {
			class = ids.OperatorClassCatalogID
		}
		if a.ObjectID == 0 || a.ClassID != class || unique[a] {
			t.Fatalf("invalid manifest role%d=%v", i, a)
		}
		unique[a] = true
	}
	base := view.MustType(ext.Members[0])
	cast, ok := view.Cast(base.SQLType.ID(), sqltype.JSONB)
	if !ok || cast.Address() != ext.Members[11] || cast.Function != ext.Members[9] || cast.Context != "e" || cast.Method != "f" || cast.GeneratedRange != (ids.ObjectAddress{}) || cast.InputCast != (ids.ObjectAddress{}) || cast.ResultCast != (ids.ObjectAddress{}) || cast.Namespace() != (ids.ObjectAddress{}) || cast.Revision() == 0 {
		t.Fatalf("installed cast %#v", cast)
	}
	if err := (catalog.CastProvider{}).Validate(view, cast); err != nil {
		t.Fatal(err)
	}
	membership := catalog.ExtensionMembership(cast)
	if membership != ext.Address() {
		t.Fatal("cast lacks reciprocal extension membership", membership)
	}
	owner, acl, columns := access.DescriptorACL(cast)
	if owner != (authorization.PrincipalRef{}) || acl.Explicit || len(acl.Entries) != 0 || columns != nil {
		t.Fatal("cast acquired owner/ACL", owner, acl, columns)
	}
	metadata, err := extension.OwnerMetadata(view, e.RoleStore.PublishedRead(&e.Catalog.Owner, view), ext)
	if err != nil {
		t.Fatal(err)
	}
	owners, found, err := extension.DecodeOwners(strings.TrimPrefix(strings.TrimSpace(metadata), "-- "))
	owners = extensionOwnerRecipeOrder(owners)
	if err != nil || !found || len(owners.Members) != extension.HstoreMemberCount+2 {
		t.Fatal("ownerless cast must retain symbolic identity without portable ownership", owners, err)
	}
	for i, member := range owners.Members {
		if i < extension.HstoreMemberCount {
			if member.Declaration == nil || *member.Declaration != i {
				t.Fatal("missing immutable declaration identity", i, member)
			}
		} else if member.Declaration != nil || member.Kind != "type" {
			t.Fatal("generated array acquired released declaration authority", member)
		}
		if member.Kind == "cast" && (member.Owner != "" || member.ACL != nil) {
			t.Fatal("cast acquired owner or ACL", member)
		}
	}
	foreign := engine.New()
	foreignOp, foreignDone := enginetest.RoleOperation(t, foreign, "postgres")
	defer foreignDone()
	foreignStage := hstoreArraysStage(t, foreign, foreignOp)
	foreignPublication, err := foreign.ValidateCatalogStage(t.Context(), foreignStage)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := foreign.PublishCatalogOperation(foreignOp, nil, foreignPublication, core.PublishToken{Epoch: foreignStage.Base.Epoch()}); err != nil {
		t.Fatal(err)
	}
	foreignCast, ok := foreign.CatalogRead().Cast(base.SQLType.ID(), sqltype.JSONB)
	if !ok || foreignCast.Address() != cast.Address() || foreignCast == cast {
		t.Fatal("foreign-catalog equal-OID fixture lost its distinguishing precondition")
	}
	if err := (catalog.CastProvider{}).Validate(foreign.CatalogRead(), cast); err == nil {
		t.Fatal("equal numeric identities authorized foreign cast descriptor")
	}
	for _, cause := range []string{"context", "target", "function", "adapter", "result_adapter", "generated", "extension", "revision", "member", "unsealed_origin"} {
		t.Run(cause, func(t *testing.T) {
			candidate := catalog.CloneState(view.State())
			bad := *cast
			manifest := *ext
			manifest.Members = slices.Clone(ext.Members)
			switch cause {
			case "context":
				bad.Context = "i"
			case "target":
				bad.Target = sqltype.JSON
			case "function":
				bad.Function = ext.Members[10]
			case "adapter":
				bad.InputCast = cast.Address()
			case "result_adapter":
				bad.ResultCast = cast.Address()
			case "generated":
				bad.GeneratedRange = ext.Members[0]
			case "extension":
				bad.Extension = ids.ObjectAddress{}
			case "revision":
				bad.ObjectRevision = 0
			case "member":
				manifest.Members[11] = ext.Members[9]
			case "unsealed_origin":
				origin := *bad.Origin
				installation := *origin.Installation
				origin.Installation = &installation
				bad.Origin = &origin
			}
			candidate.SetDescriptor(bad.Address(), &bad)
			candidate.SetDescriptor(manifest.Address(), &manifest)
			if err := extension.StockHstore.ValidateExtension(e.Catalog.Read(candidate), &manifest); err == nil {
				t.Fatal("corrupt installed cast accepted", cause)
			}
			current, ok := view.Cast(base.SQLType.ID(), sqltype.JSONB)
			if !ok || current != cast || view.MustExtension(ext.Address()) != ext {
				t.Fatal("candidate mutated retained catalog/index")
			}
		})
	}
}

func TestHstoreJSONBCastMutableOriginAuthority(t *testing.T) {
	e, ext, base := hstoreUnitInstalled(t)
	before := e.CatalogRead()
	original, ok := before.Cast(base.SQLType.ID(), sqltype.JSONB)
	if !ok || !original.Origin.Valid(original.Address()) || original.Origin.Installation != ext.Installation || original.Origin.Declaration != extension.HstoreJSONBCastSlot {
		t.Fatal("cast lacks genuine released declaration authority")
	}
	op, done := enginetest.RoleOperation(t, e, "postgres")
	defer done()
	validate := func() {
		t.Helper()
		view := e.CatalogRead()
		current, ok := view.Cast(base.SQLType.ID(), sqltype.JSONB)
		if !ok || current.Address() != original.Address() || current.Origin != original.Origin || current.Function != original.Function {
			t.Fatal("membership mutation replaced cast or backing authority")
		}
		if err := (catalog.CastProvider{}).Validate(view, current); err != nil {
			t.Fatal("genuine surviving cast rejected", err)
		}
	}
	validate()
	for _, statement := range []string{
		"ALTER EXTENSION hstore DROP CAST (hstore AS jsonb)",
		"CREATE EXTENSION \"uuid-ossp\"",
		"ALTER EXTENSION \"uuid-ossp\" ADD CAST (hstore AS jsonb)",
		"ALTER EXTENSION hstore DROP FUNCTION hstore_to_jsonb(hstore)",
		"ALTER EXTENSION hstore DROP FUNCTION hstore_in(cstring)",
		"ALTER EXTENSION hstore DROP FUNCTION hstore_out(hstore)",
		"ALTER EXTENSION hstore DROP FUNCTION hstore_subscript_handler(internal)",
		"ALTER EXTENSION hstore DROP TYPE hstore",
		"DROP EXTENSION hstore",
	} {
		enginetest.RoleExecute(t, e, op, statement)
		validate()
	}
	if before.MustExtension(ext.Address()) != ext || before.Get(original.Address()) != original {
		t.Fatal("cast membership mutation changed retained catalog")
	}
}
