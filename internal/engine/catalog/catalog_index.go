package catalog

import "stuntgres/internal/engine/ids"

// CatalogIndexIdentity is immutable bootstrap provenance supplied by the
// catalog declaration owner (pgcatalog). It describes a declared system
// catalog index, never a stored relation. This package owns no release list.
type CatalogIndexIdentity struct {
	parent, index           ids.OID
	name                    string
	shared, unique, primary bool
	attributes              [4]int32
	classes                 [4]uint32
	count                   int
}

func NewCatalogIndexIdentity(parent, index ids.OID, name string, shared, unique, primary bool, attributes [4]int32, classes [4]uint32, count int) *CatalogIndexIdentity {
	return &CatalogIndexIdentity{parent: parent, index: index, name: name, shared: shared, unique: unique, primary: primary, attributes: attributes, classes: classes, count: count}
}

func (f *CatalogIndexIdentity) ParentOID() ids.OID { return f.parent }
func (f *CatalogIndexIdentity) IndexOID() ids.OID  { return f.index }
func (f *CatalogIndexIdentity) Shared() bool       { return f.shared }

// IsCatalogIndex checks declaration provenance and the complete bounded shape
// of a declared system catalog index descriptor.
func IsCatalogIndex(r *Relation) bool {
	if r == nil || r.RelationKind != IndexRelation || r.SQLIndex == nil || r.SQLIndex.Catalog == nil {
		return false
	}
	d := r.SQLIndex
	f := d.Catalog
	if f.count < 1 || f.count > 4 || r.Address().ObjectID != f.index || r.Name() != f.name ||
		r.Namespace().ObjectID != ids.PGCatalogNamespaceOID ||
		d.Parent != (ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: f.parent}) ||
		d.Method != BtreeMethod || d.MethodOID != 403 || d.Unique != f.unique || len(d.Keys) != f.count ||
		len(d.Include) != 0 || d.Predicate != nil || len(d.Exclusion) != 0 || d.PartitionParent != (ids.ObjectAddress{}) ||
		d.NullsNotDistinct || d.ReplicaIdentity || d.Clustered || !d.Ready || !d.Valid || !d.Live ||
		len(r.Columns) != f.count || r.StorageLocator != 0 {
		return false
	}
	if f.unique {
		if d.Constraint == nil || d.Constraint.OID == 0 || d.Constraint.Kind != UniqueBackingKind ||
			d.Constraint.Index != r.Address() || d.Constraint.Name != f.name || d.Constraint.Primary != f.primary {
			return false
		}
	} else if d.Constraint != nil {
		return false
	}
	for i, key := range d.Keys {
		if key.Attribute != f.attributes[i] || key.Class.OID() != f.classes[i] || key.Derived != nil ||
			key.Desc || key.NullsFirst || key.ClassOptions.Explicit {
			return false
		}
	}
	return true
}

// IsCatalogIndexParent reports whether r is a system catalog carrying the
// bootstrap marker of its declared indexes.
func IsCatalogIndexParent(r *Relation) bool {
	return r != nil && r.RelationKind == CatalogRelation && r.CatalogIndexParent != nil &&
		r.CatalogIndexParent.parent == r.Address().ObjectID && !r.VirtualView && !r.CatalogView
}
