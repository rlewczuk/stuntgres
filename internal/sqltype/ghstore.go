package sqltype

import "fmt"

// Ghstore is the extension-allocated GiST storage type, not an hstore datum.
// Its released text I/O rejects every nonnull value.
func Ghstore(id ID, name, declaration string) (*Descriptor, error) {
	if id == 0 || id == Unknown || name == "" || declaration == "" {
		return nil, fmt.Errorf("invalid ghstore descriptor")
	}
	return &Descriptor{id: id, name: name, sql: declaration, database: "GHSTORE", installed: installedGhstore}, nil
}

func (d *Descriptor) IsGhstore() bool { return d != nil && d.installed == installedGhstore }

// RemapGhstore preserves a typed NULL after catalog import authorizes both roles.
// There is no nonnull logical ghstore payload to move between catalogs.
func (v Value) RemapGhstore(target *Descriptor) (Value, error) {
	if !v.typ.IsGhstore() || !target.IsGhstore() || !v.null {
		return Value{}, fmt.Errorf("invalid imported ghstore value")
	}
	v.typ = target
	return v, nil
}
