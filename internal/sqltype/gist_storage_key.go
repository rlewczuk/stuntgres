package sqltype

import (
	"fmt"
	"strings"

	"stuntgres/internal/sqlstate"
)

// GiSTStorageKey describes an opaque btree_gist catalog type. Its length is a
// released attribute fact, not an invitation to allocate a native key payload.
func GiSTStorageKey(id ID, name, declaration string, length int16) (*Descriptor, error) {
	if id == 0 || id == Unknown || name == "" || declaration == "" {
		return nil, fmt.Errorf("invalid GiST storage key descriptor")
	}
	switch length {
	case 2, 4, 8, 16, 32, -1:
		return &Descriptor{id: id, name: name, sql: declaration, database: strings.ToUpper(name), installed: installedGiSTStorageKey, gistKeyLength: length}, nil
	default:
		return nil, fmt.Errorf("invalid GiST storage key length")
	}
}

func (d *Descriptor) IsGiSTStorageKey() bool {
	return d != nil && d.installed == installedGiSTStorageKey
}

func (d *Descriptor) gistStorageKeyInputError(env InputEnvironment) error {
	name := d.Name()
	if env.TypeDiagnosticName != nil {
		if visible := env.TypeDiagnosticName(d.ID()); visible != "" {
			name = visible
		}
	}
	return sqlstate.New("0A000", "cannot accept a value of type "+name)
}

func gistStorageKeyOutputError() error {
	return sqlstate.New("0A000", "cannot display a value of type gbtreekey?")
}
