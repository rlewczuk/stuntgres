package catalog

import (
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/ids"
)

// The per-kind ownership table. Exactly these 22 descriptor kinds have an
// owning role; ten of them also carry an object ACL (a relation's lives in
// Security.ACL). Every other kind is ownerless.

// ownedRefs points at the ownership fields of one descriptor.
type ownedRefs struct {
	owner    *authorization.PrincipalRef
	acl      *authorization.ACLValue // nil for kinds without an object ACL
	revision *ids.DefinitionRevision
}

// ownedFields returns pointers to the ownership fields of d, or false for an
// ownerless kind. Write through them only on a private copy.
func ownedFields(d Descriptor) (ownedRefs, bool) {
	switch d := d.(type) {
	case *Namespace:
		return ownedRefs{&d.Owner, &d.ACL, &d.ObjectRevision}, true
	case *Relation:
		return ownedRefs{&d.Owner, &d.Security.ACL, &d.ObjectRevision}, true
	case *Type:
		return ownedRefs{&d.Owner, &d.ACL, &d.ObjectRevision}, true
	case *Procedure:
		return ownedRefs{&d.Owner, &d.ACL, &d.ObjectRevision}, true
	case *Operator:
		return ownedRefs{&d.Owner, nil, &d.ObjectRevision}, true
	case *OperatorClass:
		return ownedRefs{&d.Owner, nil, &d.ObjectRevision}, true
	case *OperatorFamily:
		return ownedRefs{&d.Owner, nil, &d.ObjectRevision}, true
	case *Collation:
		return ownedRefs{&d.Owner, nil, &d.ObjectRevision}, true
	case *Conversion:
		return ownedRefs{&d.Owner, nil, &d.ObjectRevision}, true
	case *Statistics:
		return ownedRefs{&d.Owner, nil, &d.ObjectRevision}, true
	case *Database:
		return ownedRefs{&d.Owner, &d.ACL, &d.ObjectRevision}, true
	case *Tablespace:
		return ownedRefs{&d.Owner, &d.ACL, &d.ObjectRevision}, true
	case *Parameter:
		return ownedRefs{&d.Owner, &d.ACL, &d.ObjectRevision}, true
	case *Language:
		return ownedRefs{&d.Owner, &d.ACL, &d.ObjectRevision}, true
	case *LargeObject:
		return ownedRefs{&d.Owner, &d.ACL, &d.ObjectRevision}, true
	case *ForeignObject:
		return ownedRefs{&d.Owner, &d.ACL, &d.ObjectRevision}, true
	case *Extension:
		return ownedRefs{&d.Owner, nil, &d.ObjectRevision}, true
	case *EventTrigger:
		return ownedRefs{&d.Owner, nil, &d.ObjectRevision}, true
	case *Publication:
		return ownedRefs{&d.Owner, nil, &d.ObjectRevision}, true
	case *Subscription:
		return ownedRefs{&d.Owner, nil, &d.ObjectRevision}, true
	case *TSConfiguration:
		return ownedRefs{&d.Owner, nil, &d.ObjectRevision}, true
	case *TSDictionary:
		return ownedRefs{&d.Owner, nil, &d.ObjectRevision}, true
	}
	return ownedRefs{}, false
}

// OwnerOf returns the owner of d and its object ACL (the zero ACL for kinds
// without one), or false for an ownerless kind. It reads d in place.
func OwnerOf(d Descriptor) (authorization.PrincipalRef, authorization.ACLValue, bool) {
	f, ok := ownedFields(d)
	if !ok {
		return authorization.PrincipalRef{}, authorization.ACLValue{}, false
	}
	if f.acl == nil {
		return *f.owner, authorization.ACLValue{}, true
	}
	return *f.owner, *f.acl, true
}
