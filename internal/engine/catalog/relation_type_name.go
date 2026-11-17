package catalog

import (
	"stuntgres/internal/engine/ids"
)

// Existing row-bearing relations reserve their reciprocal type identity.
func RelationTypeNameOccupied(view Read, namespace ids.ObjectAddress, name string) bool {
	for _, address := range view.Lookup(ids.NameKey{ClassID: ids.RelationClassID, Namespace: namespace, Name: name}) {
		if relation, ok := view.Relation(address); ok &&
			(relation.RelationKind == TableRelation ||
				relation.RelationKind == PartitionedRelation ||
				relation.RelationKind == ViewRelation ||
				relation.RelationKind == CompositeRelation) {
			return true
		}
	}
	return false
}
