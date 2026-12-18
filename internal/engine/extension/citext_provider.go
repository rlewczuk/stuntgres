package extension

import (
	"fmt"
	"strconv"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

type citextProvider struct{ control catalog.ExtensionControl }

func (*citextProvider) checkTypeOrigin(in typeOriginInput) (typeOriginCheck, error) {
	if in.slot == 0 && in.t.SQLType.IsCitext() {
		return typeOriginAccepted, nil
	}
	return typeOriginRejected, nil
}

// Control implements catalog.ExtensionImplementation.
func (p *citextProvider) Control() catalog.ExtensionControl { return p.control.Detached() }
func (p *citextProvider) Versions() catalog.ExtensionVersions {
	return catalog.ExtensionVersions{Bases: []string{"1.8"}}
}

var StockCitext = &citextProvider{control: catalog.ExtensionControl{Version: "1.8", Trusted: true, Superuser: true, Relocatable: true, Comment: new("data type for case-insensitive character strings")}}

const CitextTypeContext = "SQL statement \"CREATE TYPE citext\"\nextension script file \"citext--1.4.sql\", near line 17"
const citextInputContext = "SQL statement \"CREATE FUNCTION citextin(cstring)\nRETURNS citext\nAS 'textin'\nLANGUAGE internal IMMUTABLE STRICT PARALLEL SAFE\"\nextension script file \"citext--1.4.sql\", near line 22"

func CitextSignature(id sqltype.ID) catalog.ProcedureSignature {
	return catalog.ProcedureSignature(strconv.FormatUint(uint64(id), 10))
}

const citextCStringSignature = catalog.ProcedureSignature("2275")

var citextConversionSignatures = [...]catalog.ProcedureSignature{"1042", "16", "869"}

func (p *citextProvider) remapProcedure(n, d *catalog.Procedure, address func(ids.ObjectAddress) ids.ObjectAddress) {
	if p == nil {
		return
	}
	conversion := p == StockCitext && isCitextConversionSignature(d.Signature)
	if d.Signature == citextCStringSignature || conversion {
		n.Result = address(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: n.Result}).ObjectID
	}
	if d.Signature != citextCStringSignature && !conversion {
		n.Signature = remapSignatureTypeOIDs(n.Signature, address, true)
	}
}

func isCitextConversionSignature(signature catalog.ProcedureSignature) bool {
	for _, conversion := range citextConversionSignatures {
		if signature == conversion {
			return true
		}
	}
	return false
}

func (p *citextProvider) validateRecipe(v catalog.Read, ext *catalog.Extension) error {
	invalid := func() error { return fmt.Errorf("stuntgres: invalid citext manifest") }
	if !currentManifest(v, ext) {
		return invalid()
	}
	if p != StockCitext || ext.Name() != "citext" || ext.Version != p.control.Version || len(ext.Members) != CitextMemberCount {
		return invalid()
	}
	if ext.Members[0].ClassID != ids.TypeClassID || ext.Members[1].ClassID != ids.ProcedureClassID || ext.Members[2].ClassID != ids.ProcedureClassID {
		return invalid()
	}
	base, ok := v.Type(ext.Members[0])
	if !ok ||
		base.SQLType == nil ||
		base.Address() != ext.Members[0] ||
		!base.SQLType.IsCitext() ||
		base.Extension != ext.Address() ||
		base.ObjectRevision == 0 ||
		base.Array == 0 {
		return invalid()
	}
	array, ok := v.Type(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(base.Array)})
	if !ok ||
		array.SQLType == nil ||
		!array.SQLType.IsArray() ||
		array.SQLType.Concrete() ||
		array.SQLType.Element() != base.SQLType ||
		array.Namespace() != base.Namespace() ||
		array.Owner != base.Owner ||
		array.Extension != (ids.ObjectAddress{}) {
		return invalid()
	}
	if err := validateRegisteredType(v, array); err != nil {
		return err
	}
	for slot := 1; slot < CitextMemberCount; slot++ {
		if citextOperatorSlot(slot) {
			continue
		}
		proc, ok := v.Procedure(ext.Members[slot])
		if !ok {
			return invalid()
		}
		if _, err := ProcedureSymbol(v, proc); err != nil {
			return err
		}
	}
	for i := range CitextComparisonNames {
		if err := validateCitextOperator(v, ext, base, i); err != nil {
			return err
		}
	}
	for i := range 16 {
		if err := validateCitextPatternOperator(v, ext, base, i); err != nil {
			return err
		}
	}
	return nil
}

func (p *citextProvider) ValidateProcedure(v catalog.Read, proc *catalog.Procedure) error {
	return ValidateProcedureOrigin(v, proc, p)
}
func (*citextProvider) InstalledTypeRoles(v catalog.Read, ext *catalog.Extension) ([]installedTypeRole, error) {
	if err := StockCitext.ValidateExtension(v, ext); err != nil {
		return nil, err
	}
	t, ok := v.Type(ext.Installation.Members[0])
	if !ok || !catalog.SameInstallation(t, ext.Installation) {
		return nil, fmt.Errorf("stuntgres: missing installed type role")
	}
	return []installedTypeRole{{"citext", t}}, nil
}
func (*citextProvider) OwnsInstalledArrayRole(catalog.Read, *catalog.Extension, *catalog.Type, installedTypeRole) (string, bool, error) {
	return "", false, nil
}

func (*citextProvider) identifyProcedure(in identityInput) (procedureIdentity, bool) {
	return segCitextProcedureIdentity(in)
}
