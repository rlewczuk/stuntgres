package extension

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
)

// installedTypeRole pairs a canonical recipe key with its current descriptor.
type installedTypeRole struct {
	Name string
	Type *catalog.Type
}

// installedTypeRoleProvider is implemented by stock providers that declare
// installed type roles and their array companions.
type installedTypeRoleProvider interface {
	InstalledTypeRoles(catalog.Read, *catalog.Extension) ([]installedTypeRole, error)
	OwnsInstalledArrayRole(catalog.Read, *catalog.Extension, *catalog.Type, installedTypeRole) (string, bool, error)
}

// InstalledTypes resolves independently declared types from the validated
// manifest, not mutable names. Generated companions follow their primary type
// during SQL replay; MemberTypeRole also identifies direct-member companions.
func InstalledTypes(v catalog.Read, ext *catalog.Extension) ([]installedTypeRole, error) {
	if ext == nil || ext.Installation == nil {
		return nil, fmt.Errorf("stuntgres: missing installed type recipe")
	}
	if provider, ok := ext.Installation.Implementation.(installedTypeRoleProvider); ok {
		return provider.InstalledTypeRoles(v, ext)
	}
	t, ok := v.Type(ext.Installation.Members[0])
	if !ok || !catalog.SameInstallation(t, ext.Installation) {
		return nil, fmt.Errorf("stuntgres: missing installed type role")
	}
	return []installedTypeRole{{ext.Name(), t}}, nil
}

func MemberTypeRole(v catalog.Read, ext *catalog.Extension, t *catalog.Type) (string, error) {
	roles, err := InstalledTypes(v, ext)
	if err != nil {
		return "", err
	}
	provider, _ := ext.Installation.Implementation.(installedTypeRoleProvider)
	for _, role := range roles {
		if role.Type.SQLType.IsLtreeGiST() {
			if t == role.Type {
				return role.Name, nil
			}
			array := ext.Installation.Members[LtreeGiSTStorageArraySlot]
			if t.Address() == array && v.Get(array) == t {
				return role.Name + "[]", nil
			}
			continue
		}
		if t.Address() == role.Type.Address() && t.SQLType == role.Type.SQLType {
			return role.Name, nil
		}
		if provider != nil {
			name, ok, err := provider.OwnsInstalledArrayRole(v, ext, t, role)
			if err != nil {
				return "", err
			}
			if ok {
				return name, nil
			}
		}
	}
	return "", fmt.Errorf("stuntgres: invalid installed type ownership role")
}
