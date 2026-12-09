package sqltype

import "fmt"

// Gtrgm is the installed opaque GiST storage type. It admits typed NULL;
// logical GiST entries retain exact text and never produce gtrgm payloads.
func Gtrgm(id ID, name, declaration string) (*Descriptor, error) {
	if id == 0 || id == Unknown || name == "" || declaration == "" {
		return nil, fmt.Errorf("invalid gtrgm descriptor")
	}
	return &Descriptor{id: id, name: name, sql: declaration, database: "GTRGM", installed: installedGtrgm}, nil
}

func (d *Descriptor) IsGtrgm() bool { return d != nil && d.installed == installedGtrgm }

// RemapGtrgm translates NULL to the destination's already authorized type.
func (v Value) RemapGtrgm(target *Descriptor) (Value, error) {
	if !v.typ.IsGtrgm() || !target.IsGtrgm() || !v.null {
		return Value{}, fmt.Errorf("invalid imported gtrgm value")
	}
	return Null(target), nil
}
