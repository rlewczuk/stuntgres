package table

import (
	"errors"
	"slices"
	"testing"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/parser"
)

func TestPartitionForeignKeyAttachRootsOrdering(t *testing.T) {
	namespace := ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: 2300}
	relation := func(oid ids.OID) *catalog.Relation {
		return &catalog.Relation{
			ObjectAddress:   ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: oid},
			ObjectNamespace: namespace,
			RelationKind:    catalog.PartitionedRelation,
		}
	}
	key := func(oid ids.OID, target ids.ObjectAddress, action parser.ForeignKeyAction) catalog.ForeignKeyConstraint {
		return catalog.ForeignKeyConstraint{OID: oid, Target: target, DeleteAction: action}
	}
	targetLate := relation(300)
	targetEarly := relation(200)
	ownerEarly := relation(50)
	parent := relation(250)
	ownerLate := relation(400)
	// Parent declarations deliberately order the later object ID first.
	parent.Constraints.ForeignKeys = []catalog.ForeignKeyConstraint{
		key(1001, targetLate.Address(), parser.ForeignKeyCascade),
		key(1002, targetEarly.Address(), parser.ForeignKeyCascade),
		key(1003, targetLate.Address(), parser.ForeignKeyCascade),
	}
	ownerEarly.Constraints.ForeignKeys = []catalog.ForeignKeyConstraint{
		key(1004, parent.Address(), parser.ForeignKeyCascade),
	}
	ownerLate.Constraints.ForeignKeys = []catalog.ForeignKeyConstraint{
		key(1005, parent.Address(), parser.ForeignKeyCascade),
	}
	state := catalog.NewState(6)
	state.SetDescriptor(namespace, &catalog.Namespace{ObjectAddress: namespace})
	for _, d := range []*catalog.Relation{ownerLate, ownerEarly, targetLate, targetEarly, parent} {
		state.SetDescriptor(d.Address(), d)
	}
	got, err := PartitionForeignKeyAttachRoots(catalog.NewRead(nil, state), parent)
	if err != nil {
		t.Fatal(err)
	}
	want := []PartitionForeignKeyAttachRoot{
		{Address: ownerEarly.Address(), Target: false},
		{Address: targetEarly.Address(), Target: true},
		{Address: targetLate.Address(), Target: true},
		{Address: ownerLate.Address(), Target: false},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("roots %v, want %v", got, want)
	}

	missing := catalog.NewState(6)
	missing.SetDescriptor(namespace, &catalog.Namespace{ObjectAddress: namespace})
	for _, d := range []*catalog.Relation{ownerLate, ownerEarly, targetEarly, parent} {
		missing.SetDescriptor(d.Address(), d)
	}
	if _, err := PartitionForeignKeyAttachRoots(catalog.NewRead(nil, missing), parent); !errors.Is(err, ids.ErrCatalogReplaced) {
		t.Fatalf("missing target: %v", err)
	}
}
