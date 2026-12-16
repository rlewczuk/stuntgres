package extension

import (
	"fmt"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
)

const (
	PgTrgmOperatorStart = len(functions.PgTrgmMembers)
	pgTrgmOperatorEnd   = PgTrgmOperatorStart + len(pgTrgmOperators)
)

type pgTrgmProvider struct{ control catalog.ExtensionControl }

func (*pgTrgmProvider) checkTypeOrigin(in typeOriginInput) (typeOriginCheck, error) {
	accepted := in.i.Provider == "pg_trgm" && in.i.Version == "1.6" && len(in.i.Members) == PgTrgmMemberCount &&
		in.slot == PgTrgmGtrgmTypeSlot && in.t.SQLType.IsGtrgm() && in.t.SQLType.Concrete() && in.t.Array != 0
	if accepted {
		a, ok := in.v.Type(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(in.t.Array)})
		accepted = ok && a.SQLType != nil && !a.SQLType.Concrete() && a.Origin == nil
	}
	if accepted {
		return typeOriginAccepted, nil
	}
	return typeOriginRejected, nil
}

func (p *pgTrgmProvider) usesInstalledTypes(d *catalog.Procedure) bool {
	return pgTrgmProcedureUsesKeyType(d)
}

var StockPgTrgm = &pgTrgmProvider{control: catalog.ExtensionControl{
	Version: "1.6", Trusted: true, Superuser: true, Relocatable: true,
	Comment: new("text similarity measurement and index searching based on trigrams"),
}}

func (p *pgTrgmProvider) Control() catalog.ExtensionControl { return p.control.Detached() }
func (p *pgTrgmProvider) Versions() catalog.ExtensionVersions {
	return catalog.ExtensionVersions{Bases: []string{"1.6"}}
}
func (p *pgTrgmProvider) ValidateProcedure(v catalog.Read, procedure *catalog.Procedure) error {
	return ValidateProcedureOrigin(v, procedure, p)
}
func (*pgTrgmProvider) InstalledTypeRoles(v catalog.Read, ext *catalog.Extension) ([]installedTypeRole, error) {
	if err := StockPgTrgm.ValidateExtension(v, ext); err != nil {
		return nil, err
	}
	typ, ok := v.Type(ext.Installation.Members[PgTrgmGtrgmTypeSlot])
	if !ok || !pgTrgmExactOrigin(typ, ext.Installation, PgTrgmGtrgmTypeSlot) {
		return nil, fmt.Errorf("stuntgres: missing installed pg_trgm type role")
	}
	return []installedTypeRole{{"gtrgm", typ}}, nil
}
func (*pgTrgmProvider) OwnsInstalledArrayRole(v catalog.Read, _ *catalog.Extension, t *catalog.Type, role installedTypeRole) (string, bool, error) {
	if t.Address() != (ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(role.Type.Array)}) {
		return "", false, nil
	}
	actual, ok := v.Type(t.Address())
	if !ok || t.SQLType != actual.SQLType {
		return "", false, fmt.Errorf("stuntgres: invalid installed type ownership role")
	}
	return role.Name + "[]", true, nil
}
func (p *pgTrgmProvider) ValidateExtension(v catalog.Read, ext *catalog.Extension) error {
	if ext == nil || ext.Installation == nil || len(ext.Installation.Members) != PgTrgmMemberCount {
		return InvalidProviderDescriptor()
	}
	return ValidateCurrentInstallation(v, ext, p)
}
func PgTrgmProviderOf(procedure *catalog.Procedure) *pgTrgmProvider {
	p, _ := procedure.Implementation.(*pgTrgmProvider)
	return p
}

var pgTrgmOperators = [...]struct {
	name       string
	procedure  int
	commutator int
	line       int
}{
	{"%", 4, 0, 33},
	{"<%", 5, 2, 57},
	{"%>", 6, 1, 66},
	{"<<%", 7, 4, 21},
	{"%>>", 8, 3, 30},
	{"<->", 9, 5, 80},
	{"<<->", 10, 7, 97},
	{"<->>", 11, 6, 104},
	{"<<<->", 12, 9, 49},
	{"<->>>", 13, 8, 56},
}

func (p *pgTrgmProvider) validateRecipe(v catalog.Read, ext *catalog.Extension) error {
	if p != StockPgTrgm ||
		v.CatalogOwner() == nil ||
		!currentManifest(v, ext) ||
		ext.Name() != "pg_trgm" ||
		ext.Version != "1.6" ||
		len(ext.Members) != PgTrgmMemberCount {
		return fmt.Errorf("stuntgres: invalid pg_trgm manifest")
	}
	if err := validateInstallationHeader(v, ext, p); err != nil {
		return err
	}
	first, ok := v.Procedure(ext.Members[0])
	if !ok {
		return InvalidProviderDescriptor()
	}
	owner := first.Owner
	for slot, a := range ext.Members {
		d := v.Get(a)
		if d == nil || a.ClassID != pgTrgmMemberClass(slot) || !pgTrgmExactOrigin(d, ext.Installation, slot) ||
			d.Namespace() != ext.TargetNamespace || catalog.ExtensionMembership(d) != ext.Address() {
			return InvalidProviderDescriptor()
		}
		var memberOwner authorization.PrincipalRef
		var name string
		switch d := d.(type) {
		case *catalog.Procedure:
			memberOwner = d.Owner
			var err error
			name, err = ProcedureSymbol(v, d)
			if err != nil {
				return err
			}
		case *catalog.Operator:
			memberOwner = d.Owner
			name = pgTrgmOperators[slot-PgTrgmOperatorStart].name
		case *catalog.Type:
			memberOwner, name = d.Owner, "gtrgm"
		case *catalog.OperatorFamily:
			memberOwner = d.Owner
			if slot == pgTrgmGistFamily {
				name = pgTrgmGist.name
			} else {
				name = pgTrgmGin.name
			}
		case *catalog.OperatorClass:
			memberOwner = d.Owner
			if slot == pgTrgmGistClass {
				name = pgTrgmGist.name
			} else {
				name = pgTrgmGin.name
			}
		default:
			return InvalidProviderDescriptor()
		}
		if d.Name() != name || memberOwner != owner {
			return InvalidProviderDescriptor()
		}
	}
	for i, recipe := range pgTrgmOperators {
		op, ok := v.Operator(ext.Members[PgTrgmOperatorStart+i])
		member := functions.PgTrgmMembers[recipe.procedure]
		restriction, join := ids.OID(0), ids.OID(0)
		if member.Threshold != "" {
			restriction, join = 5040, 5041
		}
		if !ok ||
			op.Name() != recipe.name ||
			op.Namespace() != ext.TargetNamespace ||
			op.Extension != ext.Address() ||
			op.Left != 25 ||
			op.Right != 25 ||
			op.Result != member.Result ||
			op.Function != ext.Members[recipe.procedure].ObjectID ||
			op.Commutator != ext.Members[PgTrgmOperatorStart+recipe.commutator].ObjectID ||
			op.Negator != 0 ||
			op.Hash ||
			op.Merge ||
			op.Restriction != restriction ||
			op.Join != join {
			return InvalidProviderDescriptor()
		}
		if err := ValidateProviderHeader(v, op, ids.OperatorClassID); err != nil {
			return err
		}
	}
	base, ok := v.Type(ext.Members[PgTrgmGtrgmTypeSlot])
	if !ok {
		return InvalidProviderDescriptor()
	}
	if _, _, installed, err := catalog.InstalledTypeIO(v, base); !installed || err != nil {
		return InvalidProviderDescriptor()
	}
	array, ok := v.Type(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(base.Array)})
	if !ok || array.Extension != (ids.ObjectAddress{}) || array.Origin != nil {
		return InvalidProviderDescriptor()
	}
	if err := validateRegisteredType(v, array); err != nil {
		return err
	}
	// The stage is still unpublished. Seal the dependency-owned family rows
	// only after checking each released signature and dependency.
	ext.Installation.FamilyMembers = make(map[ids.ObjectAddress]catalog.Descriptor, pgTrgmFamilyMemberCount)
	for _, slot := range [...]int{pgTrgmGistClass, pgTrgmGinClass} {
		class, ok := v.OperatorClass(ext.Members[slot].ObjectID)
		if !ok {
			return InvalidProviderDescriptor()
		}
		if _, err := pgTrgmClassBindings(v, class, true); err != nil {
			return err
		}
	}
	return nil
}

func (*pgTrgmProvider) identifyProcedure(in identityInput) (procedureIdentity, bool) {
	id := procedureIdentity{kind: catalog.FunctionRoutine, volatility: expr.Immutable, strict: true}
	id.count = PgTrgmMemberCount
	if in.ext.Provider != "pg_trgm" || in.ext.Version != "1.6" || len(in.ext.Members) != PgTrgmMemberCount {
		return id, false
	}
	parallel := byte('s')
	if in.slot < PgTrgmOperatorStart {
		member := functions.PgTrgmMembers[in.slot]
		id.name, id.signature, id.result, id.volatility = member.Name, catalog.ProcedureSignature(member.Signature), member.Result, member.Volatility
		parallel = member.Parallel
	} else {
		spec, ok := pgTrgmIndexProcedureAt(in.slot)
		if !ok {
			return id, false
		}
		if spec.usesKeyType() {
			key, ok := in.v.Type(in.ext.Members[PgTrgmGtrgmTypeSlot])
			if !ok || !pgTrgmExactOrigin(key, in.ext, PgTrgmGtrgmTypeSlot) || ValidateTypeOrigin(in.v, key) != nil {
				return id, false
			}
			spec = spec.withKeyType(in.slot, key.Address().ObjectID)
		}
		id.name, id.signature, id.result, id.strict = spec.name, spec.signature, spec.result, in.slot != pgTrgmGistOptions
	}
	if in.p.Installed != (catalog.InstalledRoutineDeclaration{Parallel: parallel}) ||
		in.p.Display != pgTrgmRoutineDisplay(id.name) {
		return id, false
	}
	return id, true
}

func pgTrgmRoutineDisplay(name string) catalog.RoutineDisplay {
	return catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: name, Binary: "$libdir/pg_trgm", HasBinary: true}
}
