package catalog

import (
	"maps"
	"slices"
	"testing"

	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/sepgsql"
)

func testSepgsqlRuntime(t *testing.T) *sepgsql.Runtime {
	t.Helper()
	rt, err := sepgsql.Compile(sepgsql.SimulationConfig{
		Policy: sepgsql.Policy{
			ID:               "test-policy",
			Version:          "1",
			Contexts:         []string{"ctx_a", "ctx_b"},
			InitialContext:   "ctx_a",
			UnlabeledContext: "ctx_a",
		},
	})
	if err != nil {
		t.Fatalf("compile sepgsql runtime: %v", err)
	}
	return rt
}

func TestSharedSecurityLabelsIndexAndProjection(t *testing.T) {
	base, namespace, _ := catalogReadFixture()
	dbAddr := ids.ObjectAddress{ClassID: ids.DatabaseClassID, ObjectID: 5001}
	peerDBAddr := ids.ObjectAddress{ClassID: ids.DatabaseClassID, ObjectID: 5002}
	proc := aggregateHelperUnitProcedure(4101, namespace.Address(), "local_proc")
	base.SetDescriptor(proc.Address(), proc)
	base.BindName(DescriptorNameKey(proc), proc.Address())

	localKey := SecurityLabelKey{Object: proc.Address(), Provider: "selinux"}
	sharedKey := SecurityLabelKey{Object: dbAddr, Provider: "selinux"}
	peerSharedKey := SecurityLabelKey{Object: peerDBAddr, Provider: "selinux"}

	localA := &SecurityLabelRecord{Label: "ctx_a", PolicyID: "test-policy", PolicyVersion: "1"}
	localB := &SecurityLabelRecord{Label: "ctx_b", PolicyID: "test-policy", PolicyVersion: "1"}
	sharedA := &SecurityLabelRecord{Label: "ctx_a", PolicyID: "test-policy", PolicyVersion: "1"}
	sharedB := &SecurityLabelRecord{Label: "ctx_b", PolicyID: "test-policy", PolicyVersion: "1"}

	base.SetSecurityLabel(sharedKey, sharedA)
	base.SetSecurityLabel(localKey, localA)

	// Local-only mutation must keep sharedLabelsEqual true and ProjectSharedLocked nil.
	localOnly := CloneState(base)
	localOnly.SetSecurityLabel(localKey, localB)
	if !localOnly.sharedLabelsEqual(base) || !base.sharedLabelsEqual(localOnly) {
		t.Fatal("local-only label change reported shared label inequality")
	}
	storeA := &Store{State: base}
	storeB := &Store{State: CloneState(base)}
	if proj := storeA.ProjectSharedLocked(localOnly, slices.Values([]*Store{storeA, storeB})); proj != nil {
		t.Fatalf("expected nil shared projection for local-only label change, got %d roots", len(proj))
	}

	// Candidate.State and OverlaySecurityLabels must preserve and update shared labels.
	cand := NewCandidate(NewRead(nil, base))
	cand.RecordSecurityLabel(sharedKey, sharedB)
	cand.RecordSecurityLabel(peerSharedKey, sharedA)
	next := cand.State()
	if next.sharedLabelsEqual(base) || base.sharedLabelsEqual(next) {
		t.Fatal("shared label change reported equal")
	}
	if got := next.SecurityLabel(sharedKey); got == nil || got.Label != "ctx_b" {
		t.Fatalf("unexpected shared label after Candidate.State: %+v", got)
	}
	if base.SecurityLabel(sharedKey) != sharedA || base.SecurityLabel(peerSharedKey) != nil {
		t.Fatal("Candidate.State mutated base shared labels")
	}

	// ProjectSharedLocked must project shared labels to peers while keeping peer local labels.
	storeB.State.SetSecurityLabel(localKey, localB)
	proj := storeA.ProjectSharedLocked(next, slices.Values([]*Store{storeA, storeB}))
	if proj == nil || len(proj) != 2 {
		t.Fatalf("expected shared projection for 2 stores, got %d", len(proj))
	}
	peerRoot := proj[storeB].State
	if peerRoot.SecurityLabel(sharedKey) == nil || peerRoot.SecurityLabel(sharedKey).Label != "ctx_b" {
		t.Fatalf("peer did not receive updated shared label: %+v", peerRoot.SecurityLabel(sharedKey))
	}
	if peerRoot.SecurityLabel(peerSharedKey) == nil || peerRoot.SecurityLabel(peerSharedKey).Label != "ctx_a" {
		t.Fatalf("peer did not receive new shared label: %+v", peerRoot.SecurityLabel(peerSharedKey))
	}
	if peerRoot.SecurityLabel(localKey) != localB {
		t.Fatal("shared label projection overwrote peer local label")
	}

	// Deleting a shared label propagates via projectSharedLabels.
	clearedShared := CloneState(next)
	clearedShared.SetSecurityLabel(peerSharedKey, nil)
	peerRoot.projectSharedLabels(clearedShared)
	if peerRoot.SecurityLabel(peerSharedKey) != nil {
		t.Fatal("projectSharedLabels did not remove deleted shared label")
	}

	// InheritDatabaseSecurityLabelsLocked replaces database labels from destination store.
	template := CloneState(next)
	storeA.InheritDatabaseSecurityLabelsLocked(template)
	if template.SecurityLabel(sharedKey) != sharedA || template.SecurityLabel(peerSharedKey) != nil {
		t.Fatal("InheritDatabaseSecurityLabelsLocked did not restore destination database labels")
	}
	if template.SecurityLabel(localKey) != localA {
		t.Fatal("InheritDatabaseSecurityLabelsLocked disturbed local label")
	}

	// ClearSecurityLabels clears both maps.
	template.ClearSecurityLabels()
	if template.SecurityLabelCount() != 0 || !template.sharedLabelsEqual(&State{}) {
		t.Fatal("ClearSecurityLabels left entries behind")
	}
}

func TestSecurityLabelsUnchangedWithAndWithoutRemovals(t *testing.T) {
	base, namespace, _ := catalogReadFixture()
	proc := aggregateHelperUnitProcedure(4201, namespace.Address(), "proc_a")
	base.SetDescriptor(proc.Address(), proc)
	base.BindName(DescriptorNameKey(proc), proc.Address())
	key := SecurityLabelKey{Object: proc.Address(), Provider: "selinux"}
	orig := &SecurityLabelRecord{Label: "ctx_a", PolicyID: "test-policy", PolicyVersion: "1"}
	base.SetSecurityLabel(key, orig)

	// No removals: fast path still checks labelReads.
	cand := NewCandidate(NewRead(nil, base))
	cand.ObserveSecurityLabel(key)
	if !cand.securityLabelsUnchanged(base, nil) {
		t.Fatal("unchanged base rejected without removals")
	}
	mutated := CloneState(base)
	mutated.SetSecurityLabel(key, &SecurityLabelRecord{Label: "ctx_b", PolicyID: "test-policy", PolicyVersion: "1"})
	if cand.securityLabelsUnchanged(mutated, nil) {
		t.Fatal("changed observed label accepted without removals")
	}

	// With removals: an unobserved label added concurrently to a removed object must be rejected.
	dropBase := CloneState(base)
	dropBase.ClearSecurityLabels()
	dropCand := NewCandidate(NewRead(nil, dropBase))
	dropCand.RecordRemoval(ids.ObjectRef{Address: proc.Address()}, proc)
	if !dropCand.securityLabelsUnchanged(dropBase, nil) {
		t.Fatal("clean removal rejected")
	}
	concurrentLabel := CloneState(dropBase)
	concurrentLabel.SetSecurityLabel(key, orig)
	if dropCand.securityLabelsUnchanged(concurrentLabel, nil) {
		t.Fatal("unobserved concurrent label on removed object accepted")
	}
}

func TestValidateSecurityLabelChanges(t *testing.T) {
	base, namespace, _ := catalogReadFixture()
	proc := aggregateHelperUnitProcedure(4301, namespace.Address(), "validated_proc")
	base.SetDescriptor(proc.Address(), proc)
	base.BindName(DescriptorNameKey(proc), proc.Address())

	owner := &Owner{Sepgsql: testSepgsqlRuntime(t)}
	read := NewRead(owner, base)
	key := SecurityLabelKey{Object: proc.Address(), Provider: "selinux"}
	valid := &SecurityLabelRecord{Label: "ctx_a", PolicyID: "test-policy", PolicyVersion: "1"}

	if err := ValidateSecurityLabel(read, key, valid); err != nil {
		t.Fatalf("valid label rejected: %v", err)
	}
	if err := ValidateSecurityLabelChanges(read, maps.All(map[SecurityLabelKey]*SecurityLabelRecord{
		key: valid,
	})); err != nil {
		t.Fatalf("valid label change rejected: %v", err)
	}

	// Deletions (nil record) are skipped even for missing objects.
	missingKey := SecurityLabelKey{Object: ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: 9999}, Provider: "selinux"}
	if err := ValidateSecurityLabelChanges(read, maps.All(map[SecurityLabelKey]*SecurityLabelRecord{
		missingKey: nil,
	})); err != nil {
		t.Fatalf("nil deletion rejected: %v", err)
	}

	// Invalid cases must fail.
	badCases := []struct {
		name   string
		view   Read
		key    SecurityLabelKey
		record *SecurityLabelRecord
	}{
		{"wrong provider", read, SecurityLabelKey{Object: proc.Address(), Provider: "other"}, valid},
		{"wrong policy id", read, key, &SecurityLabelRecord{Label: "ctx_a", PolicyID: "other", PolicyVersion: "1"}},
		{"wrong policy version", read, key, &SecurityLabelRecord{Label: "ctx_a", PolicyID: "test-policy", PolicyVersion: "2"}},
		{"unknown context", read, key, &SecurityLabelRecord{Label: "invalid_ctx", PolicyID: "test-policy", PolicyVersion: "1"}},
		{"missing descriptor", read, missingKey, valid},
		{"nil owner", NewRead(nil, base), key, valid},
		{"nil policy", NewRead(&Owner{}, base), key, valid},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateSecurityLabelChanges(tc.view, maps.All(map[SecurityLabelKey]*SecurityLabelRecord{
				tc.key: tc.record,
			})); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}
