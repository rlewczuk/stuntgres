package sqltype

import "fmt"

// LtreeGiST is the genuine extension-allocated ltree GiST storage identity.
// It represents metadata and typed NULLs, not a path or a public key payload.
func LtreeGiST(id ID, name, declaration string) (*Descriptor, error) {
	if id == 0 || id == Unknown || name == "" || declaration == "" {
		return nil, fmt.Errorf("invalid ltree_gist descriptor")
	}
	return &Descriptor{id: id, name: name, sql: declaration, database: "LTREE_GIST", installed: installedLtreeGiST}, nil
}

func (d *Descriptor) IsLtreeGiST() bool { return d != nil && d.installed == installedLtreeGiST }

// RemapLtreeGiST preserves a typed NULL after catalog import authorizes both roles.
// There is no nonnull logical ltree_gist payload to move between catalogs.
func (v Value) RemapLtreeGiST(target *Descriptor) (Value, error) {
	if !v.typ.IsLtreeGiST() || !target.IsLtreeGiST() || !v.null {
		return Value{}, fmt.Errorf("invalid imported ltree_gist value")
	}
	v.typ = target
	return v, nil
}
