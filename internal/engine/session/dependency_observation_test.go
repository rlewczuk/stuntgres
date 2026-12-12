package session

import (
	"errors"
	"slices"
	"testing"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
)

func TestDependencyObservationCommittedOwners(t *testing.T) {
	owner := &catalog.Owner{Domain: &ids.Domain{}}
	base := catalog.NewRead(owner, catalog.NewState(1))
	state := catalog.CloneState(base.State())
	for _, oid := range []ids.OID{20101, 20102, 20103} {
		address := ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: oid}
		state.SetDescriptor(address, &catalog.Namespace{ObjectAddress: address})
	}
	current := base.WithState(state)
	observation := NewDependencyObservation(base.CaptureDescriptorVersion(), nil)

	type pair struct {
		address    ids.ObjectAddress
		descriptor catalog.Descriptor
	}
	var want, visited []pair
	for address, descriptor := range current.Descriptors() {
		want = append(want, pair{address, descriptor})
	}
	visit := func(address ids.ObjectAddress, descriptor catalog.Descriptor) error {
		visited = append(visited, pair{address, descriptor})
		return nil
	}
	receipt, retained, err := observation.CheckCommittedOwners(current, true, visit)
	if err != nil || !retained || !slices.Equal(visited, want) || receipt.Base() != observation.Base() {
		t.Fatalf("nonempty traversal retention = %t, %v; owners %v", retained, err, visited)
	}

	parent := NewJournal()
	parent.Dependencies = append(parent.Dependencies, receipt)
	child := parent.Clone()
	shared := child.Dependencies[0]
	if len(shared.owners) != len(want) || &shared.owners[0] != &receipt.owners[0] || !shared.committed.Matches(current) {
		t.Fatal("journal clone did not share the exact immutable committed-owner receipt")
	}

	sentinel := errors.New("candidate conflict")
	visited = nil
	_, retained, err = receipt.CheckCommittedOwners(current, true, func(address ids.ObjectAddress, descriptor catalog.Descriptor) error {
		_ = visit(address, descriptor)
		if len(visited) == 2 {
			return sentinel
		}
		return nil
	})
	if err != sentinel || retained || !slices.Equal(visited, want[:2]) {
		t.Fatalf("receipt replay lost the first visitor failure: %t, %v; owners %v", retained, err, visited)
	}

	foreign := catalog.NewRead(&catalog.Owner{Domain: owner.Domain}, state)
	visited = nil
	_, retained, err = receipt.CheckCommittedOwners(foreign, true, visit)
	if err != nil || retained || !slices.Equal(visited, want) {
		t.Fatalf("foreign read retained authority or skipped reconciliation: %t, %v; owners %v", retained, err, visited)
	}

	originalOwners := slices.Clone(shared.owners)
	updated := catalog.CloneState(state)
	updated.RemoveDescriptor(want[0].address)
	address := ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 20104}
	updated.SetDescriptor(address, &catalog.Namespace{ObjectAddress: address})
	next := current.WithState(updated)
	visited, want = nil, nil
	for address, descriptor := range next.Descriptors() {
		want = append(want, pair{address, descriptor})
	}
	renewed, retained, err := shared.CheckCommittedOwners(next, true, visit)
	if err != nil || !retained || !slices.Equal(visited, want) || renewed.Base() != observation.Base() {
		t.Fatalf("advanced catalog reused the old owner list: %t, %v; owners %v", retained, err, visited)
	}
	child.Dependencies[0] = renewed
	original := parent.Dependencies[0]
	if !original.committed.Matches(current) || !renewed.committed.Matches(next) ||
		!slices.Equal(original.owners, originalOwners) || &original.owners[0] == &renewed.owners[0] {
		t.Fatal("receipt renewal replaced the parent journal's retained snapshot")
	}
}

func TestDependencyObservationRetainedOwnerLimit(t *testing.T) {
	owner := &catalog.Owner{Domain: &ids.Domain{}}
	base := catalog.NewRead(owner, catalog.NewState(1))
	state := catalog.CloneState(base.State())
	for i := range 1025 {
		address := ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.OID(20000 + i)}
		state.SetDescriptor(address, &catalog.Namespace{ObjectAddress: address})
	}
	current := base.WithState(state)
	var want, visited []ids.ObjectAddress
	for address := range current.Descriptors() {
		want = append(want, address)
	}
	observation := NewDependencyObservation(base.CaptureDescriptorVersion(), nil)
	_, retained, err := observation.CheckCommittedOwners(current, true, func(address ids.ObjectAddress, descriptor catalog.Descriptor) error {
		if descriptor != current.Get(address) {
			t.Fatalf("owner %v lost current descriptor identity", address)
		}
		visited = append(visited, address)
		return nil
	})
	if err != nil || retained || !slices.Equal(visited, want) {
		t.Fatalf("large delta retention = %t, %v; visited %d, want %d", retained, err, len(visited), len(want))
	}
}
