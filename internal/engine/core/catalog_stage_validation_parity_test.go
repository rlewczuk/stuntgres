package core

import (
	"context"
	"fmt"
	"testing"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/sepgsql"
	"stuntgres/internal/engine/session"
)

func assertErrParity(t *testing.T, name string, got, want error) {
	t.Helper()
	if (got == nil) != (want == nil) {
		t.Fatalf("%s: incremental err = %v, full err = %v", name, got, want)
	}
	if got != nil && got.Error() != want.Error() {
		t.Fatalf("%s: incremental err = %q, full err = %q", name, got.Error(), want.Error())
	}
}

func testPublicTableRelation(addr ids.ObjectAddress, name string, owner authorization.PrincipalRef, attrs []int32) *catalog.Relation {
	cols := make([]catalog.Column, len(attrs))
	idx := make(map[string]int, len(attrs))
	for i, attnum := range attrs {
		colName := fmt.Sprintf("c%d", attnum)
		cols[i] = catalog.Column{Name: colName}
		idx[colName] = i
	}
	return &catalog.Relation{
		ObjectAddress:   addr,
		ObjectNamespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PublicNamespaceOID},
		ObjectName:      name,
		Owner:           owner,
		RelationKind:    catalog.TableRelation,
		Columns:         cols,
		Index:           idx,
		Attributes:      attrs,
	}
}

func TestPublishValidationInitialPrivilegesParity(t *testing.T) {
	e, err := NewEngine(nil, nil, "postgres", Startup{})
	if err != nil {
		t.Fatal(err)
	}
	roles := e.RoleStore.Read(&e.Catalog.Owner, e.CatalogRead(), e.RoleStore.Published)
	owner := roles.BootstrapRef()
	publicGrantee := authorization.ACLGrantee{Public: true}
	validTableACL := authorization.ACLValue{
		Explicit: true,
		Entries: []authorization.ACLEntry{{
			Grantee:    publicGrantee,
			Grantor:    owner,
			Privileges: authorization.SelectPrivilege,
		}},
	}
	validColACL := authorization.ACLValue{
		Explicit: true,
		Entries: []authorization.ACLEntry{{
			Grantee:    publicGrantee,
			Grantor:    owner,
			Privileges: authorization.SelectPrivilege,
		}},
	}
	badMaskACL := authorization.ACLValue{
		Explicit: true,
		Entries: []authorization.ACLEntry{{
			Grantee:    publicGrantee,
			Grantor:    owner,
			Privileges: authorization.ExecutePrivilege,
		}},
	}
	unknownRoleACL := authorization.ACLValue{
		Explicit: true,
		Entries: []authorization.ACLEntry{{
			Grantee:    authorization.ACLGrantee{},
			Grantor:    owner,
			Privileges: authorization.SelectPrivilege,
		}},
	}

	var nextOID ids.OID = 50000
	allocOID := func() ids.OID {
		nextOID++
		return nextOID
	}

	// Build a base state with both table-level and column-level initial privileges,
	// plus a custom namespace with an initial privilege.
	base := e.CatalogRead()
	tblAddr := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: allocOID()}
	colAddr := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: tblAddr.ObjectID, SubID: 1}
	nsAddr := ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: allocOID()}
	baseRel := testPublicTableRelation(tblAddr, "t_base", owner, []int32{1, 2})
	baseNS := &catalog.Namespace{
		ObjectAddress: nsAddr,
		ObjectName:    "ns_base",
		Owner:         owner,
	}

	setupStage := e.BeginCatalogStage(base)
	if err := setupStage.Create(baseRel); err != nil {
		t.Fatal(err)
	}
	if err := setupStage.Create(baseNS); err != nil {
		t.Fatal(err)
	}
	setupStage.RecordInitialPrivilege(tblAddr, 'e', validTableACL)
	setupStage.RecordInitialPrivilege(colAddr, 'e', validColACL)
	setupStage.RecordInitialPrivilege(nsAddr, 'e', authorization.ACLValue{
		Explicit: true,
		Entries: []authorization.ACLEntry{{
			Grantee:    publicGrantee,
			Grantor:    owner,
			Privileges: authorization.UsagePrivilege,
		}},
	})
	baseWithPrivs := setupStage.ApplyTo(base.State())
	baseRead := catalog.NewRead(&e.Catalog.Owner, baseWithPrivs)

	applyStage := func(s *CatalogStage) catalog.Read {
		return catalog.NewRead(&e.Catalog.Owner, s.ApplyTo(baseWithPrivs))
	}

	t.Run("fast_path_valid_new_object", func(t *testing.T) {
		s := e.BeginCatalogStage(baseRead)
		newAddr := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: allocOID()}
		if err := s.Create(testPublicTableRelation(newAddr, "t_new", owner, []int32{1})); err != nil {
			t.Fatal(err)
		}
		s.RecordInitialPrivilege(newAddr, 'e', validTableACL)
		next := applyStage(s)
		got := validateStageInitialPrivileges(s, baseWithPrivs, next, roles)
		want := catalog.ValidateInitialPrivileges(roles, next)
		assertErrParity(t, "valid_new_object", got, want)
		if got != nil {
			t.Fatalf("expected nil, got %v", got)
		}
	})

	t.Run("fast_path_invalid_privilege_mask", func(t *testing.T) {
		s := e.BeginCatalogStage(baseRead)
		newAddr := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: allocOID()}
		if err := s.Create(testPublicTableRelation(newAddr, "t_bad_mask", owner, []int32{1})); err != nil {
			t.Fatal(err)
		}
		s.RecordInitialPrivilege(newAddr, 'e', badMaskACL)
		next := applyStage(s)
		got := validateStageInitialPrivileges(s, baseWithPrivs, next, roles)
		want := catalog.ValidateInitialPrivileges(roles, next)
		assertErrParity(t, "invalid_mask", got, want)
		if got == nil {
			t.Fatal("expected error for invalid privilege mask")
		}
	})

	t.Run("fast_path_unknown_grantee_role", func(t *testing.T) {
		s := e.BeginCatalogStage(baseRead)
		newAddr := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: allocOID()}
		if err := s.Create(testPublicTableRelation(newAddr, "t_bad_role", owner, []int32{1})); err != nil {
			t.Fatal(err)
		}
		s.RecordInitialPrivilege(newAddr, 'e', unknownRoleACL)
		next := applyStage(s)
		got := validateStageInitialPrivileges(s, baseWithPrivs, next, roles)
		want := catalog.ValidateInitialPrivileges(roles, next)
		assertErrParity(t, "unknown_role", got, want)
		if got == nil {
			t.Fatal("expected error for unknown grantee role")
		}
	})

	t.Run("fast_path_removed_existing_non_relation_dangling_priv", func(t *testing.T) {
		s := e.BeginCatalogStage(baseRead)
		s.RecordRawRemoval(ids.ObjectRef{Address: nsAddr}, baseNS)
		next := applyStage(s)
		got := validateStageInitialPrivileges(s, baseWithPrivs, next, roles)
		want := catalog.ValidateInitialPrivileges(roles, next)
		assertErrParity(t, "removed_ns_dangling_priv", got, want)
		if got == nil {
			t.Fatal("expected error for dangling initial privilege on removed namespace")
		}
	})

	t.Run("fallback_relation_attributes_changed_dangling_col_priv", func(t *testing.T) {
		s := e.BeginCatalogStage(baseRead)
		// Drop attribute 1, then restore base initial privileges on nextState
		// so colAddr (SubID=1) remains dangling and only full fallback can catch it.
		if err := s.Replace(testPublicTableRelation(tblAddr, "t_base", owner, []int32{2})); err != nil {
			t.Fatal(err)
		}
		nextState := s.ApplyTo(baseWithPrivs)
		nextState.OverlayInitialPrivileges(baseWithPrivs, nil)
		next := catalog.NewRead(&e.Catalog.Owner, nextState)
		got := validateStageInitialPrivileges(s, baseWithPrivs, next, roles)
		want := catalog.ValidateInitialPrivileges(roles, next)
		assertErrParity(t, "attrs_changed_dangling_col", got, want)
		if got == nil {
			t.Fatal("expected error for dangling column initial privilege")
		}
	})

	t.Run("fallback_relation_kind_changed", func(t *testing.T) {
		s := e.BeginCatalogStage(baseRead)
		s.RemoveInitialPrivileges(colAddr)
		rel := testPublicTableRelation(tblAddr, "t_base", owner, []int32{1, 2})
		rel.RelationKind = catalog.IndexRelation
		if err := s.Replace(rel); err != nil {
			t.Fatal(err)
		}
		next := applyStage(s)
		got := validateStageInitialPrivileges(s, baseWithPrivs, next, roles)
		want := catalog.ValidateInitialPrivileges(roles, next)
		assertErrParity(t, "kind_changed", got, want)
		if got == nil {
			t.Fatal("expected error for initial privilege on index relation")
		}
	})

	t.Run("fallback_role_candidate_record", func(t *testing.T) {
		s := e.BeginCatalogStage(baseRead)
		s.RoleCandidateRecord = &access.RoleRecord{}
		s.RecordInitialPrivilege(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: ids.OID(888888)}, 'e', validTableACL)
		next := applyStage(s)
		got := validateStageInitialPrivileges(s, baseWithPrivs, next, roles)
		want := catalog.ValidateInitialPrivileges(roles, next)
		assertErrParity(t, "role_candidate_fallback", got, want)
		if got == nil {
			t.Fatal("expected error via role fallback")
		}
	})

	t.Run("fallback_nil_base", func(t *testing.T) {
		s := e.BeginCatalogStage(baseRead)
		s.RecordInitialPrivilege(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: ids.OID(888889)}, 'e', validTableACL)
		next := applyStage(s)
		got := validateStageInitialPrivileges(s, nil, next, roles)
		want := catalog.ValidateInitialPrivileges(roles, next)
		assertErrParity(t, "nil_base_fallback", got, want)
		if got == nil {
			t.Fatal("expected error via nil base fallback")
		}
	})
}

func TestPublishValidationSecurityLabelsParity(t *testing.T) {
	policy, err := sepgsql.Compile(sepgsql.SimulationConfig{
		Policy: sepgsql.Policy{
			ID:               "test-policy",
			Version:          "1",
			Contexts:         []string{"admin", "public", "unlabeled"},
			InitialContext:   "admin",
			UnlabeledContext: "unlabeled",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	e, err := NewEngine(nil, nil, "postgres", Startup{})
	if err != nil {
		t.Fatal(err)
	}
	e.Catalog.Owner.Sepgsql = policy
	owner := e.RoleStore.Read(&e.Catalog.Owner, e.CatalogRead(), e.RoleStore.Published).BootstrapRef()

	var nextOID ids.OID = 60000
	allocOID := func() ids.OID {
		nextOID++
		return nextOID
	}

	base := e.CatalogRead()
	tblAddr := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: allocOID()}
	colAddr := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: tblAddr.ObjectID, SubID: 1}
	baseRel := testPublicTableRelation(tblAddr, "t_sec", owner, []int32{1, 2})
	validRec := &catalog.SecurityLabelRecord{
		Label:         "public",
		PolicyID:      policy.ID(),
		PolicyVersion: policy.Version(),
	}

	setupStage := e.BeginCatalogStage(base)
	if err := setupStage.Create(baseRel); err != nil {
		t.Fatal(err)
	}
	setupStage.RecordSecurityLabel(catalog.SecurityLabelKey{Provider: "selinux", Object: tblAddr}, validRec)
	setupStage.RecordSecurityLabel(catalog.SecurityLabelKey{Provider: "selinux", Object: colAddr}, validRec)
	baseWithLabels := setupStage.ApplyTo(base.State())
	baseRead := catalog.NewRead(&e.Catalog.Owner, baseWithLabels)

	applyStage := func(s *CatalogStage) catalog.Read {
		return catalog.NewRead(&e.Catalog.Owner, s.ApplyTo(baseWithLabels))
	}

	t.Run("fast_path_valid_new_label", func(t *testing.T) {
		s := e.BeginCatalogStage(baseRead)
		newAddr := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: allocOID()}
		if err := s.Create(testPublicTableRelation(newAddr, "t_sec_new", owner, []int32{1})); err != nil {
			t.Fatal(err)
		}
		s.RecordSecurityLabel(catalog.SecurityLabelKey{Provider: "selinux", Object: newAddr}, validRec)
		next := applyStage(s)
		got := validateStageSecurityLabels(s, baseWithLabels, next)
		want := catalog.ValidateSecurityLabels(next)
		assertErrParity(t, "valid_new_label", got, want)
		if got != nil {
			t.Fatalf("expected nil, got %v", got)
		}
	})

	t.Run("fast_path_invalid_label_context", func(t *testing.T) {
		s := e.BeginCatalogStage(baseRead)
		newAddr := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: allocOID()}
		if err := s.Create(testPublicTableRelation(newAddr, "t_sec_bad_ctx", owner, []int32{1})); err != nil {
			t.Fatal(err)
		}
		s.RecordSecurityLabel(catalog.SecurityLabelKey{Provider: "selinux", Object: newAddr}, &catalog.SecurityLabelRecord{
			Label:         "nonexistent",
			PolicyID:      policy.ID(),
			PolicyVersion: policy.Version(),
		})
		next := applyStage(s)
		got := validateStageSecurityLabels(s, baseWithLabels, next)
		want := catalog.ValidateSecurityLabels(next)
		assertErrParity(t, "invalid_label_context", got, want)
		if got == nil {
			t.Fatal("expected error for invalid label context")
		}
	})

	t.Run("fast_path_invalid_provider", func(t *testing.T) {
		s := e.BeginCatalogStage(baseRead)
		newAddr := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: allocOID()}
		if err := s.Create(testPublicTableRelation(newAddr, "t_sec_bad_prov", owner, []int32{1})); err != nil {
			t.Fatal(err)
		}
		s.RecordSecurityLabel(catalog.SecurityLabelKey{Provider: "other", Object: newAddr}, validRec)
		next := applyStage(s)
		got := validateStageSecurityLabels(s, baseWithLabels, next)
		want := catalog.ValidateSecurityLabels(next)
		assertErrParity(t, "invalid_provider", got, want)
		if got == nil {
			t.Fatal("expected error for invalid provider")
		}
	})

	t.Run("fallback_existing_relation_column_dropped", func(t *testing.T) {
		s := e.BeginCatalogStage(baseRead)
		// Drop attribute 1, then preserve the column security label on nextState
		// so only the full fallback catches the dangling column label.
		if err := s.Replace(testPublicTableRelation(tblAddr, "t_sec", owner, []int32{2})); err != nil {
			t.Fatal(err)
		}
		nextState := s.ApplyTo(baseWithLabels)
		nextState.OverlaySecurityLabels(baseWithLabels, nil)
		next := catalog.NewRead(&e.Catalog.Owner, nextState)
		got := validateStageSecurityLabels(s, baseWithLabels, next)
		want := catalog.ValidateSecurityLabels(next)
		assertErrParity(t, "existing_rel_col_dropped", got, want)
		if got == nil {
			t.Fatal("expected error for dangling column security label")
		}
	})

	t.Run("fallback_existing_relation_removed", func(t *testing.T) {
		s := e.BeginCatalogStage(baseRead)
		s.RecordRawRemoval(ids.ObjectRef{Address: tblAddr}, baseRel)
		next := applyStage(s)
		got := validateStageSecurityLabels(s, baseWithLabels, next)
		want := catalog.ValidateSecurityLabels(next)
		assertErrParity(t, "existing_rel_removed", got, want)
		if got == nil {
			t.Fatal("expected error for dangling relation security label")
		}
	})

	t.Run("fallback_nil_base", func(t *testing.T) {
		s := e.BeginCatalogStage(baseRead)
		s.RecordSecurityLabel(catalog.SecurityLabelKey{
			Provider: "selinux",
			Object:   ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: ids.OID(777777)},
		}, validRec)
		next := applyStage(s)
		got := validateStageSecurityLabels(s, nil, next)
		want := catalog.ValidateSecurityLabels(next)
		assertErrParity(t, "nil_base_seclabel", got, want)
		if got == nil {
			t.Fatal("expected error for missing object via nil base fallback")
		}
	})
}

func TestValidatePrivateCatalogDomainChangedParity(t *testing.T) {
	e, err := NewEngine(nil, nil, "postgres", Startup{})
	if err != nil {
		t.Fatal(err)
	}
	owner := e.RoleStore.Read(&e.Catalog.Owner, e.CatalogRead(), e.RoleStore.Published).BootstrapRef()
	var nextOID ids.OID = 70000
	allocOID := func() ids.OID {
		nextOID++
		return nextOID
	}

	fullValidate := func(c *session.Journal, view catalog.Read) error {
		for _, d := range view.Descriptors() {
			if d == nil {
				continue
			}
			a := d.Address()
			p := e.Catalog.Provider(a.ClassID)
			if err := catalog.ValidateExtensionMembership(view, d); err != nil {
				return err
			}
			if view.SeedIdentical(d) {
				continue
			}
			if err := catalog.ValidateRevision(p, view, c.Originals[a], d); err != nil {
				return err
			}
		}
		return catalog.ValidateReplicationOrigins(view)
	}

	t.Run("valid_domain_changed", func(t *testing.T) {
		c := session.NewJournal()
		c.DomainChanged = true
		nsAddr := ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: allocOID()}
		c.RecordDescriptor(e.Catalog.State, nsAddr, &catalog.Namespace{
			ObjectAddress:  nsAddr,
			ObjectName:     "ns_valid",
			ObjectRevision: 1,
			Owner:          owner,
		})
		view := c.PrivateRead(&e.Catalog.Owner, e.Catalog.State)
		_, got := e.validatePrivateCatalog(context.Background(), c, view)
		want := fullValidate(c, view)
		assertErrParity(t, "valid_domain_changed", got, want)
		if got != nil {
			t.Fatalf("expected nil, got %v", got)
		}
	})

	t.Run("unseeded_invalid_extension_claim", func(t *testing.T) {
		c := session.NewJournal()
		c.DomainChanged = true
		nsAddr := ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: allocOID()}
		missingExt := ids.ObjectAddress{ClassID: ids.ExtensionClassID, ObjectID: allocOID()}
		c.RecordDescriptor(e.Catalog.State, nsAddr, &catalog.Namespace{
			ObjectAddress: nsAddr,
			ObjectName:    "ns_bad_ext",
			Owner:         owner,
			Extension:     missingExt,
		})
		view := c.PrivateRead(&e.Catalog.Owner, e.Catalog.State)
		_, got := e.validatePrivateCatalog(context.Background(), c, view)
		want := fullValidate(c, view)
		assertErrParity(t, "unseeded_invalid_ext", got, want)
		if got == nil {
			t.Fatal("expected error for unseeded descriptor claiming nonexistent extension")
		}
	})

	t.Run("seeded_extension_member_removed_reciprocal_mismatch", func(t *testing.T) {
		var seededExt *catalog.Extension
		for _, d := range e.Catalog.State.Descriptors() {
			if ext, ok := d.(*catalog.Extension); ok && len(ext.Members) > 0 {
				seededExt = ext
				break
			}
		}
		if seededExt == nil {
			t.Fatal("no seeded extension with members")
		}
		c := session.NewJournal()
		c.DomainChanged = true
		c.RecordDescriptor(e.Catalog.State, seededExt.Members[0], nil)
		view := c.PrivateRead(&e.Catalog.Owner, e.Catalog.State)
		_, got := e.validatePrivateCatalog(context.Background(), c, view)
		want := fullValidate(c, view)
		assertErrParity(t, "seeded_ext_member_removed", got, want)
		if got == nil {
			t.Fatal("expected error for seeded extension reciprocal mismatch")
		}
	})
}
