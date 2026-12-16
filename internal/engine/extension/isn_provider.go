package extension

import (
	"fmt"
	"strconv"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

type IsnProvider struct{ control catalog.ExtensionControl }

func (*IsnProvider) checkTypeOrigin(in typeOriginInput) (typeOriginCheck, error) {
	for _, r := range isnRecipes {
		if in.slot == r.slot && r.accept(in.t.SQLType) {
			return typeOriginAccepted, nil
		}
	}
	return typeOriginRejected, nil
}

func (*IsnProvider) validateInstalledClass(v catalog.Read, class *catalog.OperatorClass) error {
	if err := ValidateIsnClassBindings(v, class); err != nil {
		return err
	}
	return nil
}

func (p *IsnProvider) usesInstalledTypes(*catalog.Procedure) bool { return p != nil }

func (p *IsnProvider) Control() catalog.ExtensionControl { return p.control.Detached() }
func (p *IsnProvider) Versions() catalog.ExtensionVersions {
	return catalog.ExtensionVersions{Bases: []string{"1.3"}}
}

var StockIsn = &IsnProvider{control: catalog.ExtensionControl{Version: "1.3", Trusted: true, Superuser: true, Relocatable: true, Comment: new("data types for international product numbering standards")}}

type isnRecipe struct {
	slot                             int
	name, input, output, inputSource string
	construct                        func(sqltype.ID, string, string) (*sqltype.Descriptor, error)
	accept                           func(*sqltype.Descriptor) bool
}

var isnRecipes = [...]isnRecipe{
	{0, "ean13", "ean13_in", "ean13_out", "ean13_in", sqltype.Ean13, (*sqltype.Descriptor).IsEan13},
	{3, "isbn", "isbn_in", "isn_out", "isbn_in", sqltype.Isbn, (*sqltype.Descriptor).IsIsbn},
	{6, "isbn13", "isbn13_in", "ean13_out", "isbn_in", sqltype.Isbn13, (*sqltype.Descriptor).IsIsbn13},
	{9, "ismn", "ismn_in", "isn_out", "ismn_in", sqltype.Ismn, (*sqltype.Descriptor).IsIsmn},
	{12, "ismn13", "ismn13_in", "ean13_out", "ismn_in", sqltype.Ismn13, (*sqltype.Descriptor).IsIsmn13},
	{15, "issn", "issn_in", "isn_out", "issn_in", sqltype.Issn, (*sqltype.Descriptor).IsIssn},
	{18, "issn13", "issn13_in", "ean13_out", "issn_in", sqltype.Issn13, (*sqltype.Descriptor).IsIssn13},
	{21, "upc", "upc_in", "isn_out", "upc_in", sqltype.Upc, (*sqltype.Descriptor).IsUpc},
}

const isnMemberCount = IsnMemberCount

func IsnSignature(id sqltype.ID) catalog.ProcedureSignature {
	return catalog.ProcedureSignature(strconv.FormatUint(uint64(id), 10))
}

func (p *IsnProvider) validateRecipe(v catalog.Read, ext *catalog.Extension) error {
	invalid := func() error { return fmt.Errorf("stuntgres: invalid isn manifest") }
	if p != StockIsn || ext.Name() != "isn" || ext.Version != p.control.Version || len(ext.Members) != isnMemberCount {
		return invalid()
	}
	for i, address := range ext.Members {
		for _, earlier := range ext.Members[:i] {
			if address == earlier {
				return invalid()
			}
		}
	}
	for _, recipe := range isnRecipes {
		if ext.Members[recipe.slot].ClassID != ids.TypeClassID {
			return invalid()
		}
		base, ok := v.Type(ext.Members[recipe.slot])
		if !ok ||
			base.SQLType == nil ||
			base.Address() != ext.Members[recipe.slot] ||
			!recipe.accept(base.SQLType) ||
			base.Extension != ext.Address() ||
			base.ObjectRevision == 0 ||
			base.Array == 0 {
			return invalid()
		}
		if err := ValidateProviderHeader(v, base, ids.TypeClassID); err != nil {
			return err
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
		for i := range 2 {
			address := ext.Members[recipe.slot+1+i]
			proc, ok := v.Procedure(address)
			if !ok ||
				address.ClassID != ids.ProcedureClassID ||
				proc.Address() != address ||
				IsnProviderOf(proc) != p ||
				proc.Extension != ext.Address() ||
				proc.Namespace() == (ids.ObjectAddress{}) ||
				proc.Revision() == 0 {
				return invalid()
			}
			signature, result := catalog.ProcedureSignature("2275"), ids.OID(base.SQLType.ID())
			if i == 1 {
				signature, result = IsnSignature(base.SQLType.ID()), 2275
			}
			source := recipe.inputSource
			if i == 1 {
				source = recipe.output
			}
			if proc.Display.Source != source {
				return invalid()
			}
			if proc.Owner == (authorization.PrincipalRef{}) || v.NameAddress(catalog.DescriptorNameKey(proc)) != address {
				return invalid()
			}
			if proc.RoutineKind != catalog.FunctionRoutine ||
				proc.Aggregate != nil ||
				proc.Foreign != nil ||
				proc.Builtin != nil ||
				proc.SQL != nil ||
				proc.SQLBody != nil ||
				proc.SQLDefaults != nil ||
				proc.Language != (ids.ObjectAddress{}) ||
				proc.RangeConstructor != nil ||
				proc.PLHandler != catalog.NoPLHandler ||
				proc.AccessMethod != catalog.NoAccessMethod ||
				len(proc.Body) != 0 ||
				len(proc.DeclarationDependencies) != 0 ||
				proc.SecurityDefiner {
				return invalid()
			}
			if proc.Signature != signature ||
				proc.Result != result ||
				!proc.Strict ||
				proc.Volatility != expr.Immutable ||
				proc.Conversion.Name() != "" ||
				proc.Dictionary != (ids.ObjectAddress{}) ||
				proc.Display.Language != catalog.CRoutineLanguage {
				return invalid()
			}
		}
	}
	return validateIsnDeclarations(v, ext)
}

// IsnCodecType resolves immutable member slots, never mutable procedure names.
func IsnCodecType(v catalog.Read, proc *catalog.Procedure) (*catalog.Type, bool, error) {
	if proc == nil || v.Get(proc.Address()) != proc {
		return nil, false, fmt.Errorf("stuntgres: foreign isn codec")
	}
	if err := ValidateProcedureOrigin(v, proc, StockIsn); err != nil {
		return nil, false, err
	}
	ext := proc.Origin.Installation
	for _, recipe := range isnRecipes {
		for i := range 2 {
			if proc.Address() == ext.Members[recipe.slot+1+i] {
				return v.MustType(ext.Members[recipe.slot]), i == 0, nil
			}
		}
	}
	return nil, false, fmt.Errorf("stuntgres: foreign isn codec member")
}

func (p *IsnProvider) ValidateProcedure(v catalog.Read, proc *catalog.Procedure) error {
	if p != StockIsn {
		return fmt.Errorf("stuntgres: foreign isn provider")
	}
	return ValidateProcedureOrigin(v, proc, p)
}
func (*IsnProvider) InstalledTypeRoles(v catalog.Read, ext *catalog.Extension) ([]installedTypeRole, error) {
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
}
func (*IsnProvider) OwnsInstalledArrayRole(catalog.Read, *catalog.Extension, *catalog.Type, installedTypeRole) (string, bool, error) {
	return "", false, nil
}

// ValidateISNConversion authenticates the two current mapped released types,
// independently of their mutable membership and original header's lifetime.
func (p *IsnProvider) ValidateISNConversion(v catalog.Read, from, to *catalog.Type) error {
	invalid := func() error { return fmt.Errorf("stuntgres: foreign ISN conversion endpoints") }
	if p != StockIsn {
		return invalid()
	}
	for _, endpoint := range [...]*catalog.Type{from, to} {
		if err := ValidateTypeOrigin(v, endpoint); err != nil {
			return err
		}
		if endpoint.Origin.Installation.Implementation != p {
			return invalid()
		}
	}
	if !catalog.SameInstallation(to, from.Origin.Installation) {
		return invalid()
	}
	// Endpoint authenticity precedes edge admission, including unsupported pairs.
	for _, endpoint := range [...]*catalog.Type{from, to} {
		if _, err := isnTypeRole(v, endpoint, from.Origin.Installation); err != nil {
			return err
		}
	}
	return nil
}

// IsnInputProcedure authenticates the exact scalar generation and its released
// input slot, including detached cohorts whose original header was retired.
func IsnInputProcedure(v catalog.Read, typ *sqltype.Descriptor) (*catalog.Procedure, error) {
	if typ == nil {
		return nil, InvalidProviderDescriptor()
	}
	t, ok := v.Type(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(typ.ID())})
	if !ok || t.SQLType != typ || !typ.IsISN() {
		return nil, InvalidProviderDescriptor()
	}
	if err := ValidateTypeOrigin(v, t); err != nil {
		return nil, err
	}
	if t.Origin == nil || t.Origin.Installation.Implementation != StockIsn {
		return nil, InvalidProviderDescriptor()
	}
	p, _, installed, err := catalog.InstalledTypeIO(v, t)
	if err != nil {
		return nil, err
	}
	if !installed {
		return nil, InvalidProviderDescriptor()
	}
	codecType, input, err := IsnCodecType(v, p)
	if err != nil {
		return nil, err
	}
	if !input || codecType != t {
		return nil, InvalidProviderDescriptor()
	}
	return p, nil
}
