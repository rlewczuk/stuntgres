package catalogreplace

import (
	"testing"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/stored"
)

func definitionOIDState() (*ids.Domain, *catalog.State, catalog.Read, ids.ObjectAddress, ids.ObjectAddress) {
	domain := new(ids.Domain)
	state := catalog.NewState(1)
	publicNS := &catalog.Namespace{
		ObjectAddress:  ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PublicNamespaceOID},
		ObjectName:     "public",
		ObjectRevision: 1,
	}
	tempNS := &catalog.Namespace{
		ObjectAddress:  ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 2201},
		ObjectName:     "pg_temp_1",
		ObjectRevision: 1,
		Temporary:      domain.Session(1),
	}
	state.SetDescriptor(publicNS.Address(), publicNS)
	state.SetDescriptor(tempNS.Address(), tempNS)
	return domain, state, catalog.NewRead(&catalog.Owner{Domain: domain}, state), publicNS.Address(), tempNS.Address()
}

func definitionOIDAllocator(start ids.OID) func() (ids.OID, error) {
	next := start
	return func() (ids.OID, error) {
		id := next
		next++
		return id, nil
	}
}

func TestRemapDefinitionOIDsForeignKeyTriggerOIDsCOW(t *testing.T) {
	_, state, view, publicNS, tempNS := definitionOIDState()

	blocker := &catalog.Relation{
		ObjectAddress:   ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 20001},
		ObjectNamespace: tempNS,
		ObjectName:      "temp_blocker",
		ObjectRevision:  1,
		Constraints: catalog.RelationConstraints{
			NotNull: []catalog.NotNullConstraint{
				{OID: 30001}, {OID: 30002}, {OID: 30003},
				{OID: 30004}, {OID: 30005}, {OID: 30006},
				{OID: 30007}, {OID: 30008}, {OID: 30009},
			},
		},
	}
	state.SetDescriptor(blocker.Address(), blocker)

	origChild := &catalog.Relation{
		ObjectAddress:   ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 20002},
		ObjectNamespace: publicNS,
		ObjectName:      "child",
		ObjectRevision:  1,
		Constraints: catalog.RelationConstraints{
			ForeignKeys: []catalog.ForeignKeyConstraint{
				{
					OID:         30001,
					Name:        "fk_root",
					TriggerOIDs: [4]ids.OID{30002, 30003, 30004, 30005},
				},
				{
					OID:         30006,
					ParentOID:   40001,
					Name:        "fk_part_clone",
					TriggerOIDs: [4]ids.OID{0, 0, 30007, 30008},
				},
				{
					OID:         30009,
					Name:        "fk_not_enforced",
					NotEnforced: true,
				},
			},
		},
	}
	origSnapshot := append([]catalog.ForeignKeyConstraint(nil), origChild.Constraints.ForeignKeys...)
	state.SetDescriptor(origChild.Address(), origChild)

	if err := RemapDefinitionOIDs(view, definitionOIDAllocator(50000)); err != nil {
		t.Fatal(err)
	}

	gotChild, ok := state.Relation(origChild.Address())
	if !ok {
		t.Fatal("missing remapped relation")
	}
	if gotChild == origChild {
		t.Fatal("expected copy-on-write replacement descriptor")
	}
	if &gotChild.Constraints.ForeignKeys[0] == &origChild.Constraints.ForeignKeys[0] {
		t.Fatal("expected copy-on-write ForeignKeys slice")
	}
	for i, want := range origSnapshot {
		if origChild.Constraints.ForeignKeys[i].OID != want.OID || origChild.Constraints.ForeignKeys[i].TriggerOIDs != want.TriggerOIDs {
			t.Fatalf("original ForeignKeys[%d] mutated: got OID=%d triggers=%v, want OID=%d triggers=%v",
				i, origChild.Constraints.ForeignKeys[i].OID, origChild.Constraints.ForeignKeys[i].TriggerOIDs, want.OID, want.TriggerOIDs)
		}
	}

	gotRoot := gotChild.Constraints.ForeignKeys[0]
	if gotRoot.OID < 50000 {
		t.Fatalf("root FK OID not reminted: %d", gotRoot.OID)
	}
	for slot, id := range gotRoot.TriggerOIDs {
		if id < 50000 {
			t.Fatalf("root FK TriggerOIDs[%d] not reminted: %d", slot, id)
		}
	}

	gotClone := gotChild.Constraints.ForeignKeys[1]
	if gotClone.OID < 50000 {
		t.Fatalf("partition-clone FK OID not reminted: %d", gotClone.OID)
	}
	if gotClone.TriggerOIDs[0] != 0 || gotClone.TriggerOIDs[1] != 0 {
		t.Fatalf("partition-clone zero trigger slots not preserved: %v", gotClone.TriggerOIDs)
	}
	if gotClone.TriggerOIDs[2] < 50000 || gotClone.TriggerOIDs[3] < 50000 {
		t.Fatalf("partition-clone colliding trigger slots not reminted: %v", gotClone.TriggerOIDs)
	}

	gotNotEnforced := gotChild.Constraints.ForeignKeys[2]
	if gotNotEnforced.OID < 50000 {
		t.Fatalf("not-enforced FK OID not reminted: %d", gotNotEnforced.OID)
	}
	if gotNotEnforced.TriggerOIDs != ([4]ids.OID{}) {
		t.Fatalf("not-enforced FK TriggerOIDs not preserved: %v", gotNotEnforced.TriggerOIDs)
	}

	if err := catalog.ValidateDefinitionOIDs(view); err != nil {
		t.Fatalf("ValidateDefinitionOIDs: %v", err)
	}
}

func TestRemapDefinitionOIDsPreservesTempAndReturnRuleOIDs(t *testing.T) {
	_, state, view, publicNS, tempNS := definitionOIDState()

	origView := &catalog.Relation{
		ObjectAddress:   ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 20001},
		ObjectNamespace: publicNS,
		ObjectName:      "persisted_view",
		ObjectRevision:  1,
		View:            stored.ViewPayload(stored.NewView(stored.ViewParts{Rule: 31001})),
	}
	state.SetDescriptor(origView.Address(), origView)

	origTemp := &catalog.Relation{
		ObjectAddress:   ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 20002},
		ObjectNamespace: tempNS,
		ObjectName:      "temp_table",
		ObjectRevision:  1,
		Constraints: catalog.RelationConstraints{
			Check: []catalog.CheckConstraint{{OID: 31002, Name: "temp_chk"}},
			ForeignKeys: []catalog.ForeignKeyConstraint{{
				OID:         31003,
				Name:        "temp_fk",
				TriggerOIDs: [4]ids.OID{31004, 31005, 31006, 31007},
			}},
		},
		ColumnMeta: catalog.ColumnMetadata{
			Defaults:    map[int32]catalog.ColumnDefault{1: {OID: 31008}},
			Generations: map[int32]catalog.ColumnGeneration{2: {OID: 31009}},
		},
		Security: catalog.RelationSecurity{
			Policies: []catalog.PolicyDefinition{{OID: 31010, Name: "temp_pol"}},
		},
	}
	state.SetDescriptor(origTemp.Address(), origTemp)

	loAddr := ids.ObjectAddress{ClassID: ids.LargeObjectClassID, ObjectID: 32000}
	state.SetDescriptor(loAddr, &catalog.LargeObject{ObjectAddress: loAddr, ObjectName: "32000", ObjectRevision: 1})

	origPerm := &catalog.Relation{
		ObjectAddress:   ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 20003},
		ObjectNamespace: publicNS,
		ObjectName:      "perm_table",
		ObjectRevision:  1,
		Constraints: catalog.RelationConstraints{
			NotNull: []catalog.NotNullConstraint{{OID: 31001, Name: "collides_view_rule"}},
			Check: []catalog.CheckConstraint{
				{OID: 31002, Name: "collides_temp_chk"},
				{OID: 32000, Name: "overlaps_large_object"},
			},
			ForeignKeys: []catalog.ForeignKeyConstraint{{
				OID:         31003,
				Name:        "collides_temp_fk",
				TriggerOIDs: [4]ids.OID{31004, 31005, 31006, 31007},
			}},
		},
		ColumnMeta: catalog.ColumnMetadata{
			Defaults:    map[int32]catalog.ColumnDefault{1: {OID: 31008}},
			Generations: map[int32]catalog.ColumnGeneration{2: {OID: 31009}},
		},
		Security: catalog.RelationSecurity{
			Policies: []catalog.PolicyDefinition{{OID: 31010, Name: "collides_temp_pol"}},
		},
	}
	state.SetDescriptor(origPerm.Address(), origPerm)

	if err := RemapDefinitionOIDs(view, definitionOIDAllocator(31999)); err != nil {
		t.Fatal(err)
	}

	gotView, _ := state.Relation(origView.Address())
	if gotView != origView || gotView.ReturnRuleOID() != 31001 {
		t.Fatalf("persistent view ReturnRuleOID changed: got %d", gotView.ReturnRuleOID())
	}
	gotTemp, _ := state.Relation(origTemp.Address())
	if gotTemp != origTemp {
		t.Fatal("TEMP relation descriptor was replaced")
	}

	gotPerm, _ := state.Relation(origPerm.Address())
	if gotPerm == origPerm {
		t.Fatal("expected persistent relation to be remapped")
	}
	if gotPerm.Constraints.NotNull[0].OID == 31001 {
		t.Fatal("NotNull OID colliding with view ReturnRuleOID was not reminted")
	}
	if gotPerm.Constraints.Check[0].OID == 31002 {
		t.Fatal("Check OID colliding with TEMP check was not reminted")
	}
	if gotPerm.Constraints.Check[1].OID != 32000 {
		t.Fatalf("Check OID overlapping class-local LargeObject was unexpectedly reminted to %d", gotPerm.Constraints.Check[1].OID)
	}
	if gotPerm.Constraints.ForeignKeys[0].OID == 31003 {
		t.Fatal("FK OID colliding with TEMP FK was not reminted")
	}
	if gotPerm.ColumnMeta.Defaults[1].OID == 31008 {
		t.Fatal("Default OID colliding with TEMP default was not reminted")
	}
	if gotPerm.ColumnMeta.Generations[2].OID == 31009 {
		t.Fatal("Generation OID colliding with TEMP generation was not reminted")
	}
	if gotPerm.Security.Policies[0].OID == 31010 {
		t.Fatal("Policy OID colliding with TEMP policy was not reminted")
	}
	if err := catalog.ValidateDefinitionOIDs(view); err != nil {
		t.Fatalf("ValidateDefinitionOIDs: %v", err)
	}
}

func TestRemapDefinitionOIDsParentAndIndexPointers(t *testing.T) {
	domain, state, view, publicNS, tempNS := definitionOIDState()

	blocker := &catalog.Relation{
		ObjectAddress:   ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 20000},
		ObjectNamespace: tempNS,
		ObjectName:      "temp_blocker",
		ObjectRevision:  1,
		Constraints: catalog.RelationConstraints{
			NotNull: []catalog.NotNullConstraint{
				{OID: 35001}, {OID: 35002}, {OID: 35003}, {OID: 35004},
				{OID: 35005}, {OID: 35006}, {OID: 35007}, {OID: 35008},
			},
		},
	}
	state.SetDescriptor(blocker.Address(), blocker)

	parentAddr := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 20010}
	parentUniqIdxAddr := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 20011}
	parentExclIdxAddr := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 20012}
	childAddr := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 20020}
	childUniqIdxAddr := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 20021}
	childExclIdxAddr := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 20022}
	procAddr := ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 20030}

	parentUniq := catalog.UniqueConstraint{OID: 35001, Name: "parent_u", Index: parentUniqIdxAddr, Primary: true}
	parentExcl := catalog.ExclusionConstraint{OID: 35002, Name: "parent_x", Index: parentExclIdxAddr}
	childUniq := catalog.UniqueConstraint{OID: 36001, Name: "child_u", Index: childUniqIdxAddr, Parent: 35001}
	childExcl := catalog.ExclusionConstraint{OID: 36002, Name: "child_x", Index: childExclIdxAddr, Parent: 35002}

	origParentUniqIdx := &catalog.Relation{
		ObjectAddress:   parentUniqIdxAddr,
		ObjectNamespace: publicNS,
		ObjectName:      "parent_u_idx",
		ObjectRevision:  1,
		SQLIndex: &catalog.IndexDefinition{
			Parent:     parentAddr,
			Unique:     true,
			Constraint: index.UniqueBacking(&parentUniq),
		},
	}
	origParentExclIdx := &catalog.Relation{
		ObjectAddress:   parentExclIdxAddr,
		ObjectNamespace: publicNS,
		ObjectName:      "parent_x_idx",
		ObjectRevision:  1,
		SQLIndex: &catalog.IndexDefinition{
			Parent:     parentAddr,
			Constraint: index.ExclusionBacking(&parentExcl),
		},
	}
	childUniqIdx := &catalog.Relation{
		ObjectAddress:   childUniqIdxAddr,
		ObjectNamespace: publicNS,
		ObjectName:      "child_u_idx",
		ObjectRevision:  1,
		SQLIndex: &catalog.IndexDefinition{
			Parent:     childAddr,
			Unique:     true,
			Constraint: index.UniqueBacking(&childUniq),
		},
	}
	childExclIdx := &catalog.Relation{
		ObjectAddress:   childExclIdxAddr,
		ObjectNamespace: publicNS,
		ObjectName:      "child_x_idx",
		ObjectRevision:  1,
		SQLIndex: &catalog.IndexDefinition{
			Parent:     childAddr,
			Constraint: index.ExclusionBacking(&childExcl),
		},
	}
	state.SetDescriptor(origParentUniqIdx.Address(), origParentUniqIdx)
	state.SetDescriptor(origParentExclIdx.Address(), origParentExclIdx)
	state.SetDescriptor(childUniqIdx.Address(), childUniqIdx)
	state.SetDescriptor(childExclIdx.Address(), childExclIdx)

	parentTrig, err := stored.NewTrigger(stored.TriggerParts{
		OID:        35008,
		Name:       "parent_trig",
		Relation:   domain.Ref(1, parentAddr),
		Procedure:  domain.Ref(1, procAddr),
		Events:     stored.TriggerInsert,
		Timing:     stored.TriggerAfter,
		Level:      stored.TriggerRow,
		References: []ids.ObjectAddress{procAddr},
	})
	if err != nil {
		t.Fatal(err)
	}
	childTrig, err := stored.NewTrigger(stored.TriggerParts{
		OID:        36006,
		Name:       "child_trig",
		Relation:   domain.Ref(1, childAddr),
		Procedure:  domain.Ref(1, procAddr),
		Parent:     ids.ObjectAddress{ClassID: ids.TriggerClassID, ObjectID: 35008},
		Events:     stored.TriggerInsert,
		Timing:     stored.TriggerAfter,
		Level:      stored.TriggerRow,
		References: []ids.ObjectAddress{procAddr},
	})
	if err != nil {
		t.Fatal(err)
	}

	origParent := &catalog.Relation{
		ObjectAddress:   parentAddr,
		ObjectNamespace: publicNS,
		ObjectName:      "parent_t",
		ObjectRevision:  1,
		Constraints: catalog.RelationConstraints{
			Unique:    []catalog.UniqueConstraint{parentUniq},
			Exclusion: []catalog.ExclusionConstraint{parentExcl},
			ForeignKeys: []catalog.ForeignKeyConstraint{{
				OID:         35003,
				Name:        "parent_fk",
				TriggerOIDs: [4]ids.OID{35004, 35005, 35006, 35007},
			}},
		},
		Triggers: stored.TriggersPayload([]stored.Trigger{parentTrig}),
	}
	origChild := &catalog.Relation{
		ObjectAddress:   childAddr,
		ObjectNamespace: publicNS,
		ObjectName:      "child_t",
		ObjectRevision:  1,
		Constraints: catalog.RelationConstraints{
			Unique:    []catalog.UniqueConstraint{childUniq},
			Exclusion: []catalog.ExclusionConstraint{childExcl},
			ForeignKeys: []catalog.ForeignKeyConstraint{{
				OID:         36003,
				ParentOID:   35003,
				Name:        "child_fk",
				TriggerOIDs: [4]ids.OID{0, 0, 36004, 36005},
			}},
		},
		Triggers: stored.TriggersPayload([]stored.Trigger{childTrig}),
	}
	state.SetDescriptor(origParent.Address(), origParent)
	state.SetDescriptor(origChild.Address(), origChild)

	if err := RemapDefinitionOIDs(view, definitionOIDAllocator(60000)); err != nil {
		t.Fatal(err)
	}

	gotParent, _ := state.Relation(parentAddr)
	gotChild, _ := state.Relation(childAddr)
	gotParentUniqIdx, _ := state.Relation(parentUniqIdxAddr)
	gotParentExclIdx, _ := state.Relation(parentExclIdxAddr)

	newUniqOID := gotParent.Constraints.Unique[0].OID
	newExclOID := gotParent.Constraints.Exclusion[0].OID
	newFKOID := gotParent.Constraints.ForeignKeys[0].OID
	newTrigOID := stored.TriggersOf(gotParent)[0].OID()

	if newUniqOID < 60000 || newExclOID < 60000 || newFKOID < 60000 || newTrigOID < 60000 {
		t.Fatalf("parent OIDs not reminted: unique=%d excl=%d fk=%d trig=%d", newUniqOID, newExclOID, newFKOID, newTrigOID)
	}
	if !index.BackingConstraintPresent(gotParent, gotParentUniqIdx) || gotParentUniqIdx.SQLIndex.Constraint.OID != newUniqOID {
		t.Fatalf("unique backing index not updated: %+v vs %d", gotParentUniqIdx.SQLIndex.Constraint, newUniqOID)
	}
	if !index.BackingConstraintPresent(gotParent, gotParentExclIdx) || gotParentExclIdx.SQLIndex.Constraint.OID != newExclOID {
		t.Fatalf("exclusion backing index not updated: %+v vs %d", gotParentExclIdx.SQLIndex.Constraint, newExclOID)
	}
	if gotChild.Constraints.Unique[0].Parent != newUniqOID {
		t.Fatalf("child Unique.Parent = %d, want %d", gotChild.Constraints.Unique[0].Parent, newUniqOID)
	}
	if gotChild.Constraints.Exclusion[0].Parent != newExclOID {
		t.Fatalf("child Exclusion.Parent = %d, want %d", gotChild.Constraints.Exclusion[0].Parent, newExclOID)
	}
	if gotChild.Constraints.ForeignKeys[0].ParentOID != newFKOID {
		t.Fatalf("child ForeignKeys.ParentOID = %d, want %d", gotChild.Constraints.ForeignKeys[0].ParentOID, newFKOID)
	}
	if gotParentTrig := stored.TriggersOf(gotChild)[0].Parts().Parent.ObjectID; gotParentTrig != newTrigOID {
		t.Fatalf("child Trigger.Parent = %d, want %d", gotParentTrig, newTrigOID)
	}

	if origParentUniqIdx.SQLIndex.Constraint.OID != 35001 || origParentExclIdx.SQLIndex.Constraint.OID != 35002 {
		t.Fatal("original backing index descriptors were mutated")
	}
	if origChild.Constraints.Unique[0].Parent != 35001 || origChild.Constraints.Exclusion[0].Parent != 35002 || origChild.Constraints.ForeignKeys[0].ParentOID != 35003 {
		t.Fatal("original child constraint descriptors were mutated")
	}
	if stored.TriggersOf(origChild)[0].Parts().Parent.ObjectID != 35008 {
		t.Fatal("original child trigger descriptor was mutated")
	}
	if err := catalog.ValidateDefinitionOIDs(view); err != nil {
		t.Fatalf("ValidateDefinitionOIDs: %v", err)
	}
}
