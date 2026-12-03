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

// ownedFields returns d, or a private shallow copy of it when private is set,
// with pointers to that value's ownership fields; false for an ownerless kind.
// Write through the pointers only on a private copy.
func ownedFields(d Descriptor, private bool) (Descriptor, ownedRefs, bool) {
	switch d := d.(type) {
	case *Namespace:
		d = privateCopy(d, private)
		return d, ownedRefs{&d.Owner, &d.ACL, &d.ObjectRevision}, true
	case *Relation:
		d = privateCopy(d, private)
		return d, ownedRefs{&d.Owner, &d.Security.ACL, &d.ObjectRevision}, true
	case *Type:
		d = privateCopy(d, private)
		return d, ownedRefs{&d.Owner, &d.ACL, &d.ObjectRevision}, true
	case *Procedure:
		d = privateCopy(d, private)
		return d, ownedRefs{&d.Owner, &d.ACL, &d.ObjectRevision}, true
	case *Operator:
		d = privateCopy(d, private)
		return d, ownedRefs{&d.Owner, nil, &d.ObjectRevision}, true
	case *OperatorClass:
		d = privateCopy(d, private)
		return d, ownedRefs{&d.Owner, nil, &d.ObjectRevision}, true
	case *OperatorFamily:
		d = privateCopy(d, private)
		return d, ownedRefs{&d.Owner, nil, &d.ObjectRevision}, true
	case *Collation:
		d = privateCopy(d, private)
		return d, ownedRefs{&d.Owner, nil, &d.ObjectRevision}, true
	case *Conversion:
		d = privateCopy(d, private)
		return d, ownedRefs{&d.Owner, nil, &d.ObjectRevision}, true
	case *Statistics:
		d = privateCopy(d, private)
		return d, ownedRefs{&d.Owner, nil, &d.ObjectRevision}, true
	case *Database:
		d = privateCopy(d, private)
		return d, ownedRefs{&d.Owner, &d.ACL, &d.ObjectRevision}, true
	case *Tablespace:
		d = privateCopy(d, private)
		return d, ownedRefs{&d.Owner, &d.ACL, &d.ObjectRevision}, true
	case *Parameter:
		d = privateCopy(d, private)
		return d, ownedRefs{&d.Owner, &d.ACL, &d.ObjectRevision}, true
	case *Language:
		d = privateCopy(d, private)
		return d, ownedRefs{&d.Owner, &d.ACL, &d.ObjectRevision}, true
	case *LargeObject:
		d = privateCopy(d, private)
		return d, ownedRefs{&d.Owner, &d.ACL, &d.ObjectRevision}, true
	case *ForeignObject:
		d = privateCopy(d, private)
		return d, ownedRefs{&d.Owner, &d.ACL, &d.ObjectRevision}, true
	case *Extension:
		d = privateCopy(d, private)
		return d, ownedRefs{&d.Owner, nil, &d.ObjectRevision}, true
	case *EventTrigger:
		d = privateCopy(d, private)
		return d, ownedRefs{&d.Owner, nil, &d.ObjectRevision}, true
	case *Publication:
		d = privateCopy(d, private)
		return d, ownedRefs{&d.Owner, nil, &d.ObjectRevision}, true
	case *Subscription:
		d = privateCopy(d, private)
		return d, ownedRefs{&d.Owner, nil, &d.ObjectRevision}, true
	case *TSConfiguration:
		d = privateCopy(d, private)
		return d, ownedRefs{&d.Owner, nil, &d.ObjectRevision}, true
	case *TSDictionary:
		d = privateCopy(d, private)
		return d, ownedRefs{&d.Owner, nil, &d.ObjectRevision}, true
	}
	return nil, ownedRefs{}, false
}

// OwnerOf returns the owner of d and its object ACL (the zero ACL for kinds
// without one), or false for an ownerless kind. It reads d in place.
func OwnerOf(d Descriptor) (authorization.PrincipalRef, authorization.ACLValue, bool) {
	_, f, ok := ownedFields(d, false)
	if !ok {
		return authorization.PrincipalRef{}, authorization.ACLValue{}, false
	}
	if f.acl == nil {
		return *f.owner, authorization.ACLValue{}, true
	}
	return *f.owner, *f.acl, true
}

// WithOwner returns a private shallow copy of d owned by owner, with pointers to
// the copy's object ACL (nil for kinds without one) and revision so the caller
// can carry them over; false for an ownerless kind.
func WithOwner(d Descriptor, owner authorization.PrincipalRef) (Descriptor, *authorization.ACLValue, *ids.DefinitionRevision, bool) {
	next, f, ok := ownedFields(d, true)
	if !ok {
		return nil, nil, nil, false
	}
	*f.owner = owner
	return next, f.acl, f.revision, true
}

// privateCopy returns a shallow copy of *d when private is set, else d.
func privateCopy[T any](d *T, private bool) *T {
	if !private {
		return d
	}
	c := *d
	return &c
}
