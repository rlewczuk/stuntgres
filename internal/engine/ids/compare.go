package ids

import "cmp"

// CompareObjectID orders object addresses by ObjectID alone. ClassID and
// SubID do not take part, so addresses of different classes with one
// ObjectID compare equal.
func CompareObjectID(a, b ObjectAddress) int {
	return cmp.Compare(a.ObjectID, b.ObjectID)
}

// CompareClassObject orders object addresses by ClassID, then ObjectID.
// SubID does not take part.
func CompareClassObject(a, b ObjectAddress) int {
	if n := cmp.Compare(a.ClassID, b.ClassID); n != 0 {
		return n
	}
	return cmp.Compare(a.ObjectID, b.ObjectID)
}

// CompareRefObjectID orders object refs by the ObjectID of their address
// alone. Domain, epoch, ClassID and SubID do not take part.
func CompareRefObjectID(a, b ObjectRef) int {
	return cmp.Compare(a.Address.ObjectID, b.Address.ObjectID)
}
