package extension

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
)

// installedTypeRole pairs a canonical recipe key with its current descriptor.
type installedTypeRole struct {
	Name string
	Type *catalog.Type
}

// InstalledTypes resolves independently declared types from the validated
// manifest, not mutable names. Generated companions follow their primary type
// during SQL replay; MemberTypeRole also identifies direct-member companions.
func InstalledTypes(v catalog.Read, ext *catalog.Extension) ([]installedTypeRole, error) {
	if ext == nil || ext.Installation == nil {
		return nil, fmt.Errorf("stuntgres: missing installed type recipe")
	}
	name := ""
	var err error
	switch ext.Name() {
	case "dblink":
		if err := StockDblink.ValidateExtension(v, ext); err != nil {
			return nil, err
		}
		typ, ok := v.Type(ext.Installation.Members[dblinkPkeyTypeSlot])
		if !ok || !catalog.SameInstallation(typ, ext.Installation) {
			return nil, fmt.Errorf("stuntgres: missing installed dblink type role")
		}
		return []installedTypeRole{{dblinkPkeyTypeRole, typ}}, nil
	case "tablefunc":
		if err := StockTablefunc.ValidateExtension(v, ext); err != nil {
			return nil, err
		}
		roles := make([]installedTypeRole, 0, 3)
		for n := 2; n <= 4; n++ {
			slot := tablefuncCrosstabStart + 1 + 2*(n-2)
			typ, ok := v.Type(ext.Installation.Members[slot])
			if !ok || !catalog.SameInstallation(typ, ext.Installation) {
				return nil, fmt.Errorf("stuntgres: missing installed type role")
			}
			roles = append(roles, installedTypeRole{tablefuncTypeRole(slot), typ})
		}
		return roles, nil
	case "pg_trgm":
		if err := StockPgTrgm.ValidateExtension(v, ext); err != nil {
			return nil, err
		}
		typ, ok := v.Type(ext.Installation.Members[PgTrgmGtrgmTypeSlot])
		if !ok || !pgTrgmExactOrigin(typ, ext.Installation, PgTrgmGtrgmTypeSlot) {
			return nil, fmt.Errorf("stuntgres: missing installed pg_trgm type role")
		}
		return []installedTypeRole{{"gtrgm", typ}}, nil
	case "cube":
		name = "cube"
		err = StockCube.ValidateExtension(v, ext)
	case "btree_gist":
		if err := StockBtreeGiST.ValidateExtension(v, ext); err != nil {
			return nil, err
		}
		roles := make([]installedTypeRole, 0, len(btreeGiSTKeys))
		for i, key := range btreeGiSTKeys {
			typ, ok := v.Type(ext.Installation.Members[btreeGiSTKeySlot(i)])
			if ok && catalog.SameInstallation(typ, ext.Installation) {
				roles = append(roles, installedTypeRole{key.name, typ})
			}
		}
		return roles, nil
	case "intarray":
		if err := StockIntarray.ValidateExtension(v, ext); err != nil {
			return nil, err
		}
		roles := make([]installedTypeRole, 2)
		for i, name := range intarrayTypeNames {
			typ, ok := v.Type(ext.Installation.Members[i*3])
			if !ok || !catalog.SameInstallation(typ, ext.Installation) {
				return nil, fmt.Errorf("stuntgres: missing installed intarray type role")
			}
			roles[i] = installedTypeRole{name, typ}
		}
		return roles, nil
	case "seg":
		name = "seg"
		err = StockSeg.ValidateExtension(v, ext)
	case "ltree":
		if err := StockLtree.ValidateExtension(v, ext); err != nil {
			return nil, err
		}
		roles := make([]installedTypeRole, len(ltreeRecipes)+1)
		for i, recipe := range ltreeRecipes {
			t, ok := v.Type(ext.Installation.Members[recipe.slot])
			if !ok {
				return nil, fmt.Errorf("stuntgres: missing installed type role")
			}
			roles[i] = installedTypeRole{recipe.name, t}
		}
		storage, ok := v.Type(ext.Installation.Members[LtreeGiSTStorageTypeSlot])
		if !ok || !storage.SQLType.IsLtreeGiST() || !catalog.SameInstallation(storage, ext.Installation) {
			return nil, fmt.Errorf("stuntgres: missing installed ltree GiST storage role")
		}
		roles[len(ltreeRecipes)] = installedTypeRole{ltreeGiSTTypeName, storage}
		return roles, nil
	case "hstore":
		if err := StockHstore.ValidateExtension(v, ext); err != nil {
			return nil, err
		}
		roles := make([]installedTypeRole, 0, 2)
		for _, role := range [...]struct {
			slot int
			name string
		}{{HstoreTypeSlot, "hstore"}, {HstoreGistKeyTypeSlot, "ghstore"}} {
			typ, err := hstoreInstalledType(v, ext.Installation, role.slot)
			if err != nil {
				return nil, err
			}
			roles = append(roles, installedTypeRole{role.name, typ})
		}
		return roles, nil
	case "citext":
		name = "citext"
		err = StockCitext.ValidateExtension(v, ext)
	case "isn":
		if err := StockIsn.ValidateExtension(v, ext); err != nil {
			return nil, err
		}
		roles := make([]installedTypeRole, len(isnRecipes))
		for i, recipe := range isnRecipes {
			t, ok := v.Type(ext.Installation.Members[recipe.slot])
			if !ok {
				return nil, fmt.Errorf("stuntgres: missing installed type role")
			}
			roles[i] = installedTypeRole{recipe.name, t}
		}
		return roles, nil
	case "earthdistance":
		name = "earth"
		err = StockEarthdistance.ValidateExtension(v, ext)
	case "lo":
		name = "lo"
		err = StockLo.ValidateExtension(v, ext)
	default:
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	t, ok := v.Type(ext.Installation.Members[0])
	if !ok || !catalog.SameInstallation(t, ext.Installation) {
		return nil, fmt.Errorf("stuntgres: missing installed type role")
	}
	return []installedTypeRole{{name, t}}, nil
}

func MemberTypeRole(v catalog.Read, ext *catalog.Extension, t *catalog.Type) (string, error) {
	roles, err := InstalledTypes(v, ext)
	if err != nil {
		return "", err
	}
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
		if (ext.Name() == "earthdistance" || ext.Name() == "lo" || ext.Name() == "tablefunc" || ext.Name() == "dblink" || ext.Name() == "btree_gist" || ext.Name() == "pg_trgm") &&
			t.Address() == (ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(role.Type.Array)}) {
			if ext.Name() == "tablefunc" || ext.Name() == "dblink" || ext.Name() == "pg_trgm" {
				actual, ok := v.Type(t.Address())
				if !ok || t.SQLType != actual.SQLType {
					return "", fmt.Errorf("stuntgres: invalid installed type ownership role")
				}
			}
			return role.Name + "[]", nil
		}
	}
	return "", fmt.Errorf("stuntgres: invalid installed type ownership role")
}
