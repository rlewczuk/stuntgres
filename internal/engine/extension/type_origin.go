package extension

import (
	"fmt"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
)

type typeOriginValidator interface {
	checkTypeOrigin(typeOriginInput) (typeOriginCheck, error)
}

type typeOriginInput struct {
	v         catalog.Read
	t         *catalog.Type
	i         *catalog.Installation
	slot      int
	canonical *catalog.Type
}

type typeOriginCheck uint8

const (
	typeOriginRejected typeOriginCheck = iota
	typeOriginAccepted
	typeOriginComplete
)

func invalidTypeOrigin() error {
	return fmt.Errorf("stuntgres: invalid installed type declaration")
}

func installedArrayTypeOrigin(in typeOriginInput) bool {
	if in.slot == 1 && in.t.SQLType.IsArray() && len(in.i.Members) > 0 {
		base, ok := in.v.Type(in.i.Members[0])
		return ok && catalog.SameInstallation(base, in.i) && base.Array == in.t.SQLType.ID() && in.t.SQLType.Element() == base.SQLType
	}
	return false
}

// ValidateTypeOrigin checks this surviving released declaration and its actual
// companion/base identities. Neither current membership nor a live originating
// extension is required. Ordinary SQL types do not acquire this capability.
func ValidateTypeOrigin(v catalog.Read, t *catalog.Type) error {
	invalid := invalidTypeOrigin
	if t == nil ||
		t.SQLType == nil ||
		!t.Origin.Valid(t.Address()) ||
		v.CatalogOwner() == nil ||
		v.Get(t.Address()) != t ||
		t.ObjectRevision == 0 ||
		t.Owner.ID() == 0 ||
		t.Owner != v.CatalogOwner().Principals.Principal(t.Owner.ID()) {
		return invalid()
	}
	i := t.Origin.Installation
	if v.CatalogOwner().Extensions[i.Provider] != i.Implementation || i.Implementation == nil || !i.Implementation.Versions().CanInstall(i.Version) {
		return invalid()
	}
	slot := t.Origin.Declaration
	canonical, ok := i.Declarations[slot].(*catalog.Type)
	if !ok || t.Array != canonical.Array {
		return invalid()
	}
	in := typeOriginInput{v: v, t: t, i: i, slot: slot, canonical: canonical}
	validator, ok := i.Implementation.(typeOriginValidator)
	if !ok {
		return invalid()
	}
	check, err := validator.checkTypeOrigin(in)
	if err != nil {
		return err
	}
	if check == typeOriginComplete {
		return nil
	}
	if check != typeOriginAccepted {
		return invalid()
	}
	if t.Array != 0 {
		a, ok := v.Type(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(t.Array)})
		if !ok ||
			a.SQLType == nil ||
			!a.SQLType.IsArray() ||
			a.SQLType.Element() != t.SQLType ||
			a.Namespace() != t.Namespace() ||
			a.Owner != t.Owner ||
			a.ObjectRevision == 0 {
			return invalid()
		}
	}
	return ValidateProviderHeader(v, t, ids.TypeClassID)
}

func validateLtreeGiSTStorageOrigin(v catalog.Read, i *catalog.Installation, invalid func() error) error {
	if !isLtreeGiSTInstallation(i) {
		return invalid()
	}
	var types [2]*catalog.Type
	for index, slot := range [...]int{LtreeGiSTStorageTypeSlot, LtreeGiSTStorageArraySlot} {
		t, ok := v.Type(i.Members[slot])
		if !ok ||
			!t.SQLType.Concrete() ||
			!ltreeGiSTDeclaration(t, i, slot) ||
			t.Owner.ID() == 0 ||
			t.Owner != v.CatalogOwner().Principals.Principal(t.Owner.ID()) ||
			t.ObjectRevision == 0 ||
			t.OwningRelation != (ids.ObjectAddress{}) ||
			t.Dimensions != 0 {
			return invalid()
		}
		if err := ValidateProviderHeader(v, t, ids.TypeClassID); err != nil {
			return err
		}
		if err := catalog.ValidateExtensionMembership(v, t); err != nil {
			return err
		}
		types[index] = t
	}
	base, array := types[0], types[1]
	if !base.SQLType.IsLtreeGiST() ||
		!array.SQLType.IsArray() ||
		array.SQLType.Element() != base.SQLType ||
		array.SQLType.ID() != base.Array ||
		array.Array != 0 ||
		array.Namespace() != base.Namespace() ||
		array.Owner != base.Owner {
		return invalid()
	}
	return nil
}
