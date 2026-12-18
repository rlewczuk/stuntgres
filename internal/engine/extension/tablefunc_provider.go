package extension

import (
	"fmt"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

type TablefuncProvider struct {
	control catalog.ExtensionControl
}

func (*TablefuncProvider) checkTypeOrigin(in typeOriginInput) (typeOriginCheck, error) {
	if err := validateTablefuncTypeOrigin(in.v, in.t); err != nil {
		return typeOriginRejected, err
	}
	return typeOriginAccepted, nil
}

func (p *TablefuncProvider) usesInstalledTypes(*catalog.Procedure) bool { return p != nil }

var StockTablefunc = &TablefuncProvider{control: catalog.ExtensionControl{Version: "1.0", Superuser: true, Trusted: true, Relocatable: true, Comment: new("functions that manipulate whole tables, including crosstab")}}

type tablefuncMember struct {
	name, source string
	signature    catalog.ProcedureSignature
	result       ids.OID
	volatility   expr.Volatility
}

// Slot zero is incumbent normal_rand. Appended slots follow the release script.
var tablefuncMembers = [...]tablefuncMember{
	{"normal_rand", "normal_rand", "23,701,701", 701, expr.Volatile},
	{"connectby", "connectby_text", "25,25,25,25,23,25", 2249, expr.Stable},
	{"connectby", "connectby_text", "25,25,25,25,23", 2249, expr.Stable},
	{"connectby", "connectby_text_serial", "25,25,25,25,25,23,25", 2249, expr.Stable},
	{"connectby", "connectby_text_serial", "25,25,25,25,25,23", 2249, expr.Stable},
}

func tablefuncNormalDeclaration() catalog.InstalledRoutineDeclaration {
	return catalog.InstalledRoutineDeclaration{Parallel: 'u', ReturnsSet: true, Rows: 1000}
}

func (p *TablefuncProvider) Control() catalog.ExtensionControl { return p.control.Detached() }
func (p *TablefuncProvider) Versions() catalog.ExtensionVersions {
	return catalog.ExtensionVersions{Bases: []string{"1.0"}}
}
func TablefuncProviderOf(p *catalog.Procedure) *TablefuncProvider {
	if p == nil {
		return nil
	}
	provider, _ := p.Implementation.(*TablefuncProvider)
	return provider
}

func (p *TablefuncProvider) ValidateExtension(v catalog.Read, ext *catalog.Extension) error {
	return ValidateCurrentInstallation(v, ext, p)
}

func (p *TablefuncProvider) validateRecipe(v catalog.Read, ext *catalog.Extension) error {
	invalid := func() error { return fmt.Errorf("stuntgres: invalid tablefunc manifest") }
	if p != StockTablefunc ||
		v.CatalogOwner() == nil ||
		!currentManifest(v, ext) ||
		ext.Name() != "tablefunc" ||
		ext.Version != "1.0" ||
		len(ext.Members) != tablefuncMemberCount ||
		v.CatalogOwner().Extensions["tablefunc"] != p {
		return invalid()
	}
	for _, slot := range []int{0, 1, 2, 3, 4, 5, 12, 13, 14, 15, 16} {
		proc, ok := v.Procedure(ext.Members[slot])
		if !ok || proc.Extension != ext.Address() || proc.Implementation != p {
			return invalid()
		}
		if _, err := ProcedureSymbol(v, proc); err != nil {
			return err
		}
	}
	for n := 2; n <= 4; n++ {
		slot := tablefuncCrosstabStart + 1 + 2*(n-2)
		typ, ok := v.Type(ext.Members[slot])
		if !ok {
			return invalid()
		}
		array, ok := v.Type(ext.Members[slot+1])
		if !ok {
			return invalid()
		}
		for _, member := range []*catalog.Type{typ, array} {
			if member.SQLType == nil ||
				member.ObjectRevision == 0 ||
				!member.SQLType.Concrete() ||
				member.Dimensions != 0 ||
				len(member.DomainChecks) != 0 ||
				member.DomainNotNull != nil ||
				member.DomainDefault != nil ||
				member.DomainDefaultOwn ||
				member.DomainDefaultText != "" {
				return invalid()
			}
			if err := ValidateProviderHeader(v, member, ids.TypeClassID); err != nil {
				return err
			}
		}
		if typ.Address() != ext.Members[slot] || array.Address() != ext.Members[slot+1] || array.Array != 0 {
			return invalid()
		}
		if typ.Revision() == 0 ||
			array.Revision() == 0 ||
			typ.Extension != ext.Address() ||
			array.Extension != ext.Address() ||
			!typ.SQLType.IsComposite() ||
			!array.SQLType.IsArray() ||
			typ.Array != array.SQLType.ID() ||
			array.SQLType.Element() != typ.SQLType ||
			typ.Owner.ID() == 0 ||
			typ.Owner != v.CatalogOwner().Principals.Principal(typ.Owner.ID()) ||
			array.Owner != typ.Owner ||
			array.Namespace() != typ.Namespace() ||
			v.NameAddress(catalog.DescriptorNameKey(typ)) != typ.Address() ||
			v.NameAddress(catalog.DescriptorNameKey(array)) != array.Address() {
			return invalid()
		}
		relation, ok := v.Relation(typ.OwningRelation)
		if !ok ||
			relation.RelationKind != catalog.CompositeRelation ||
			relation.RowType != typ.SQLType.ID() ||
			relation.Owner != typ.Owner ||
			relation.Namespace() != typ.Namespace() ||
			relation.Name() != typ.Name() ||
			array.OwningRelation != relation.Address() ||
			relation.Revision() == 0 ||
			len(relation.Columns) != n+1 ||
			len(relation.Attributes) != n+1 ||
			v.NameAddress(catalog.DescriptorNameKey(relation)) != relation.Address() {
			return invalid()
		}
		if typ.SQLType.CompositeLen() != n+1 {
			return invalid()
		}
		text, ok := v.LookupType(sqltype.Text)
		if !ok {
			return invalid()
		}
		for i, column := range relation.Columns {
			name := tablefuncColumnNames[i]
			member := typ.SQLType.CompositeMember(i)
			if column.Name != name ||
				column.Usage != text.Usage() ||
				!column.Nullable ||
				!column.NullabilityKnown ||
				relation.Attributes[i] != int32(i+1) ||
				member.Name != name ||
				member.Attribute != relation.Attributes[i] ||
				member.Usage != column.Usage {
				return invalid()
			}
		}
	}
	return nil
}
func (p *TablefuncProvider) ValidateProcedure(v catalog.Read, proc *catalog.Procedure) error {
	return ValidateProcedureOrigin(v, proc, p)
}
func (*TablefuncProvider) InstalledTypeRoles(v catalog.Read, ext *catalog.Extension) ([]installedTypeRole, error) {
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
}
func (*TablefuncProvider) OwnsInstalledArrayRole(v catalog.Read, _ *catalog.Extension, t *catalog.Type, role installedTypeRole) (string, bool, error) {
	if t.Address() != (ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(role.Type.Array)}) {
		return "", false, nil
	}
	actual, ok := v.Type(t.Address())
	if !ok || t.SQLType != actual.SQLType {
		return "", false, fmt.Errorf("stuntgres: invalid installed type ownership role")
	}
	return role.Name + "[]", true, nil
}

func ValidateTablefuncIdentity(v catalog.Read, proc *catalog.Procedure, ref ids.ObjectRef) error {
	actual, ok := v.Procedure(ref.Address)
	if v.CatalogOwner() == nil ||
		!ok ||
		proc == nil ||
		actual != proc ||
		ref.Domain() != v.CatalogOwner().Domain ||
		ref.Epoch != v.Epoch() ||
		TablefuncProviderOf(proc) != StockTablefunc {
		return fmt.Errorf("stuntgres: invalid stored tablefunc identity")
	}
	return StockTablefunc.ValidateProcedure(v, proc)
}

// The three released result types and their arrays remain genuine nominal
// capabilities after membership, spelling or ownership changes. Their current
// backing relation and element generations, not historical owners, are authority.
func validateTablefuncTypeOrigin(v catalog.Read, t *catalog.Type) error {
	invalid := func() error { return fmt.Errorf("stuntgres: invalid installed tablefunc type declaration") }
	installation := t.Origin.Installation
	offset := t.Origin.Declaration - tablefuncCrosstabStart - 1
	if installation.Version != "1.0" || len(installation.Members) != tablefuncMemberCount || offset < 0 || offset >= 6 {
		return invalid()
	}
	slot := tablefuncCrosstabStart + 1 + 2*(offset/2)
	typ, ok := v.Type(installation.Members[slot])
	if !ok {
		return invalid()
	}
	array, ok := v.Type(installation.Members[slot+1])
	if !ok {
		return invalid()
	}
	for index, member := range [2]*catalog.Type{typ, array} {
		if member.SQLType == nil ||
			member.SQLType.ID() != sqltype.ID(member.Address().ObjectID) ||
			!member.SQLType.Concrete() ||
			member.Revision() == 0 ||
			!catalog.SameInstallation(member, installation) ||
			member.Origin.Declaration != slot+index ||
			member.Owner.ID() == 0 ||
			member.Owner != v.CatalogOwner().Principals.Principal(member.Owner.ID()) ||
			member.Dimensions != 0 ||
			len(member.DomainChecks) != 0 ||
			member.DomainNotNull != nil ||
			member.DomainDefault != nil ||
			member.DomainDefaultOwn ||
			member.DomainDefaultText != "" {
			return invalid()
		}
		if err := ValidateProviderHeader(v, member, ids.TypeClassID); err != nil {
			return err
		}
		if err := catalog.ValidateExtensionMembership(v, member); err != nil {
			return err
		}
	}
	width := 3 + offset/2
	if !typ.SQLType.IsComposite() ||
		typ.SQLType.CompositeLen() != width ||
		!array.SQLType.IsArray() ||
		array.SQLType.Element() != typ.SQLType ||
		typ.Array != array.SQLType.ID() ||
		array.Array != 0 ||
		array.Owner != typ.Owner ||
		array.Namespace() != typ.Namespace() {
		return invalid()
	}
	relation, ok := v.Relation(typ.OwningRelation)
	if !ok ||
		relation.RelationKind != catalog.CompositeRelation ||
		relation.RowType != typ.SQLType.ID() ||
		relation.Owner != typ.Owner ||
		relation.Namespace() != typ.Namespace() ||
		relation.Name() != typ.Name() ||
		array.OwningRelation != relation.Address() ||
		relation.Revision() == 0 ||
		len(relation.Columns) != width ||
		len(relation.Attributes) != width ||
		v.NameAddress(catalog.DescriptorNameKey(relation)) != relation.Address() {
		return invalid()
	}
	text, ok := v.LookupType(sqltype.Text)
	if !ok {
		return invalid()
	}
	for index, column := range relation.Columns {
		member := typ.SQLType.CompositeMember(index)
		if column.Name != tablefuncColumnNames[index] ||
			column.Usage != text.Usage() ||
			!column.Nullable ||
			!column.NullabilityKnown ||
			relation.Attributes[index] != int32(index+1) ||
			member.Name != column.Name ||
			member.Attribute != relation.Attributes[index] ||
			member.Usage != column.Usage {
			return invalid()
		}
	}
	return nil
}

func (*TablefuncProvider) identifyProcedure(in identityInput) (procedureIdentity, bool) {
	id := procedureIdentity{kind: catalog.FunctionRoutine, volatility: expr.Immutable, strict: true}
	id.count = tablefuncMemberCount
	if len(in.ext.Members) != id.count || in.slot < 0 || in.slot >= id.count {
		return id, false
	}
	declaration, source := tablefuncDeclaration(), "crosstab"
	if in.slot < tablefuncCrosstabStart {
		member := tablefuncMembers[in.slot]
		id.name, id.signature, id.result, id.volatility = member.name, member.signature, member.result, member.volatility
		declaration, source = tablefuncNormalDeclaration(), member.source
	} else {
		recipe := catalog.Extension{Members: in.ext.Members}
		id.name, id.signature, id.result = tablefuncProcedure(in.slot, &recipe)
		if id.name == "" {
			return id, false
		}
		id.volatility = expr.Stable
		if in.slot >= tablefuncCrosstabStart+7 && in.slot <= tablefuncCrosstabStart+9 {
			typ, ok := in.v.Type(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: id.result})
			if !ok || !catalog.SameInstallation(typ, in.ext) {
				return id, false
			}
			if err := ValidateTypeOrigin(in.v, typ); err != nil {
				id.err = err
				return id, true
			}
		}
	}
	if in.slot == tablefuncCrosstabStart+11 {
		source = "crosstab_hash"
	}
	if in.p.Installed != declaration ||
		in.p.Display != (catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: source, Binary: "$libdir/tablefunc", HasBinary: true}) ||
		in.p.Language != (ids.ObjectAddress{}) ||
		in.p.SQLBody != nil ||
		in.p.SQLDefaults != nil ||
		in.p.LiteralDefaults != nil ||
		in.p.InputNames != nil ||
		len(in.p.Body) != 0 {
		return id, false
	}
	return id, true
}
