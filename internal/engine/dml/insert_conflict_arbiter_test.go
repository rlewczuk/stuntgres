package dml

import (
	"errors"
	"testing"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
)

func TestInsertConflictArbiterMapping(t *testing.T) {
	owner := &catalog.Owner{Domain: &ids.Domain{}}
	state := catalog.NewState(7)
	rootAddr := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 100}
	midAddr := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 200}
	leafAddr := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 300}
	root := &catalog.Relation{ObjectAddress: rootAddr, ObjectRevision: 1, ObjectName: "root", RelationKind: catalog.PartitionedRelation, Partition: &catalog.PartitionDefinition{}}
	index := func(id ids.OID, parent ids.ObjectAddress, partitionParent ids.ObjectAddress) *catalog.Relation {
		return &catalog.Relation{
			ObjectAddress:  ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: id},
			ObjectRevision: 1,
			ObjectName:     "idx",
			RelationKind:   catalog.IndexRelation,
			SQLIndex: &catalog.IndexDefinition{
				Parent: parent, PartitionParent: partitionParent,
				Unique: true, Ready: true, Valid: true, Live: true,
			},
		}
	}
	rootIndex := index(110, rootAddr, ids.ObjectAddress{})
	midIndex := index(210, midAddr, rootIndex.Address())
	leafIndex := index(310, leafAddr, midIndex.Address())
	localIndex := index(320, leafAddr, ids.ObjectAddress{})
	orphanIndex := index(330, leafAddr, ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 999})
	for _, d := range []*catalog.Relation{root, rootIndex, midIndex, leafIndex, localIndex, orphanIndex} {
		state.SetDescriptor(d.Address(), d)
	}
	view := catalog.NewRead(owner, state)

	targetless := NewInsertConflictState(&analyze.InsertConflict{}, 0)
	if err := targetless.SelectArbiters(nil, root, view); err != nil {
		t.Fatal(err)
	}
	if len(targetless.Selected) != 1 || targetless.Selected[0] != rootIndex.Address() ||
		targetless.Target != root || targetless.TargetRef.Address != rootAddr || targetless.TargetRef.Epoch != 7 {
		t.Fatal("named target selection", targetless.Selected, targetless.Target, targetless.TargetRef)
	}
	binding, err := targetless.TargetBinding(view)
	if err != nil || binding.Relation != root || binding.Ref.Address != rootAddr || binding.Ref.Epoch != 7 {
		t.Fatal("named target binding", binding, err)
	}
	next := catalog.CloneState(state)
	next.SetEpoch(8)
	if replaced, err := targetless.TargetBinding(catalog.NewRead(owner, next)); !errors.Is(err, ids.ErrCatalogReplaced) {
		t.Fatal("named target ref minted in a replaced epoch was rebound", replaced, err)
	}
	if _, err := targetless.TargetBinding(catalog.NewRead(owner, catalog.NewState(9))); !errors.Is(err, ids.ErrCatalogReplaced) {
		t.Fatal("missing named target", err)
	}
	for _, idx := range []*catalog.Relation{rootIndex, midIndex, leafIndex, localIndex} {
		if ok, err := targetless.Arbitrates(idx, view); err != nil || !ok {
			t.Fatal("targetless leaf arbiter", idx.Address(), ok, err)
		}
	}

	explicit := NewInsertConflictState(&analyze.InsertConflict{Keys: []analyze.ConflictKey{{Attribute: 1}}}, 0)
	explicit.Selected = []ids.ObjectAddress{rootIndex.Address()}
	for _, tc := range []struct {
		name string
		idx  *catalog.Relation
		want bool
	}{
		{"self", rootIndex, true},
		{"one_level", midIndex, true},
		{"two_level", leafIndex, true},
		{"leaf_local", localIndex, false},
	} {
		got, err := explicit.Arbitrates(tc.idx, view)
		if err != nil || got != tc.want {
			t.Fatal(tc.name, got, err)
		}
	}
	if _, err := explicit.Arbitrates(orphanIndex, view); !errors.Is(err, ids.ErrCatalogReplaced) {
		t.Fatal("missing partition parent chain", err)
	}
}
