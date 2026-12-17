package extension

import (
	"fmt"
	"strings"
	"stuntgres/internal/engine/expr"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

type earthdistanceProvider struct{ control catalog.ExtensionControl }

func (*earthdistanceProvider) checkTypeOrigin(in typeOriginInput) (typeOriginCheck, error) {
	if in.slot == 0 {
		accepted := in.t.SQLType.IsDomain()
		if accepted && in.i.Implementation == StockEarthdistance {
			base := in.t.SQLType.DomainBase().Type
			current, ok := in.v.LookupType(base.ID())
			accepted = ok && current == base && base.IsCube() && base.ID() == in.canonical.SQLType.DomainBase().Type.ID()
			if accepted {
				if err := validateEarthDomainChecks(in.t, base.Usage()); err != nil {
					return typeOriginRejected, err
				}
			}
		}
		if accepted {
			return typeOriginAccepted, nil
		}
		return typeOriginRejected, nil
	}
	if installedArrayTypeOrigin(in) {
		return typeOriginAccepted, nil
	}
	return typeOriginRejected, nil
}

var StockEarthdistance = &earthdistanceProvider{control: catalog.ExtensionControl{Version: "1.2", Superuser: true, Relocatable: true, Requires: []string{"cube"}, Comment: new("calculate great-circle distances on the surface of the Earth")}}

func (p *earthdistanceProvider) usesInstalledTypes(*catalog.Procedure) bool { return p != nil }

func (p *earthdistanceProvider) Control() catalog.ExtensionControl {
	return p.control.Detached()
}
func (*earthdistanceProvider) Versions() catalog.ExtensionVersions {
	return catalog.ExtensionVersions{Bases: []string{"1.2"}}
}
func (*earthdistanceProvider) InstalledTypeRoles(v catalog.Read, ext *catalog.Extension) ([]installedTypeRole, error) {
	if err := StockEarthdistance.ValidateExtension(v, ext); err != nil {
		return nil, err
	}
	t, ok := v.Type(ext.Installation.Members[0])
	if !ok || !catalog.SameInstallation(t, ext.Installation) {
		return nil, fmt.Errorf("stuntgres: missing installed type role")
	}
	return []installedTypeRole{{"earth", t}}, nil
}
func (*earthdistanceProvider) OwnsInstalledArrayRole(v catalog.Read, _ *catalog.Extension, t *catalog.Type, role installedTypeRole) (string, bool, error) {
	if t.Address() != (ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(role.Type.Array)}) {
		return "", false, nil
	}
	return role.Name + "[]", true, nil
}

func earthCube(v catalog.Read) (*catalog.Type, error) {
	a := v.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: "cube"})
	ext, ok := v.Extension(a)
	if !ok || len(ext.Members) == 0 {
		return nil, fmt.Errorf("stuntgres: missing earth cube installation")
	}
	if err := StockCube.ValidateExtension(v, ext); err != nil {
		return nil, err
	}
	base, _ := v.Type(ext.Members[0])
	return base, nil
}

// EarthCheckHelper resolves the closed CHECK recipe's genuine cube declaration.
// The sealed base-type cohort, not installed names or current e-membership,
// selects its immutable role. Current declaration/principal validation remains.
func EarthCheckHelper(view catalog.Read, base *catalog.Type, kind sqltype.EarthCheck) (*catalog.Procedure, error) {
	if base == nil || !kind.Valid() || ValidateTypeOrigin(view, base) != nil {
		return nil, fmt.Errorf("stuntgres: invalid earth CHECK base")
	}
	installation, ok := catalog.OriginInstallation(base)
	if !ok || installation.Implementation != StockCube || base.Origin.Declaration != 0 {
		return nil, fmt.Errorf("stuntgres: missing earth CHECK cube installation")
	}
	var slot int
	var symbol string
	switch kind {
	case sqltype.EarthNotPoint:
		slot, symbol = cubeRoutineMember(cubePointRoutineIndex), "cube_is_point"
	case sqltype.EarthNot3D:
		slot, symbol = cubeRoutineMember(cubeDimensionRoutineIndex), "cube_dim"
	default:
		slot, symbol = cubeSpatialProcedureStart+int(sqltype.CubeDistance), sqltype.CubeDistance.Routine()
	}
	if slot >= len(installation.Members) {
		return nil, fmt.Errorf("stuntgres: missing earth CHECK helper role")
	}
	helper, ok := view.Procedure(installation.Members[slot])
	if !ok || !catalog.SameInstallation(helper, installation) {
		return nil, fmt.Errorf("stuntgres: missing earth CHECK helper")
	}
	actual, err := ProcedureSymbol(view, helper)
	if err != nil || actual != symbol {
		return nil, fmt.Errorf("stuntgres: invalid earth CHECK helper declaration")
	}
	return helper, nil
}

func (*earthdistanceProvider) Stage(stage Stage, ext *catalog.Extension, owner authorization.PrincipalRef) error {
	read := stage.CurrentRead()
	cube, err := earthCube(read)
	if err != nil {
		return err
	}
	ns := read.Get(cube.Namespace()).Name()
	available, err := stage.DisplaceAssociatedArray(ext.TargetNamespace, "earth")
	if err != nil {
		return err
	}
	if !available || catalog.RelationTypeNameOccupied(stage.CurrentRead(), ext.TargetNamespace, "earth") {
		q := catalog.DependencyIdentifier(ns)
		context := "SQL statement \"CREATE DOMAIN earth AS public.cube\n  CONSTRAINT not_point CHECK(public.cube_is_point(VALUE))\n  CONSTRAINT not_3d CHECK(public.cube_dim(VALUE) <= 3)\n  CONSTRAINT on_surface CHECK(abs(public.cube_distance(VALUE, '(0)'::public.cube) /\n  earth() - '1'::float8) < '10e-7'::float8)\"\nextension script file \"earthdistance--1.1.sql\", near line 30"
		context = strings.ReplaceAll(context, "public.", q+".")
		return &sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42710", Message: `type "earth" already exists`, Context: context}
	}
	oid, err := stage.AllocateOID()
	if err != nil {
		return err
	}
	arrayOID, err := stage.AllocateOID()
	if err != nil {
		return err
	}
	declaration := catalog.DependencyIdentifier(read.Get(ext.TargetNamespace).Name()) + ".earth"
	typ, err := sqltype.Domain(sqltype.ID(oid), "earth", declaration, cube.SQLType.Usage(), true)
	if err != nil {
		return err
	}
	array := sqltype.LookupArray(sqltype.ID(arrayOID), stage.AssociatedArrayName(ext.TargetNamespace, "earth"), typ)
	revision, err := stage.Revision()
	if err != nil {
		return err
	}
	acl, synthetic := stage.CreationTypeACL(owner, ext.TargetNamespace)
	domain := &catalog.Type{
		SQLType:             typ,
		ObjectNamespace:     ext.TargetNamespace,
		Extension:           ext.Address(),
		ObjectRevision:      revision,
		Owner:               owner,
		ACL:                 acl,
		ACLSyntheticDefault: synthetic,
		Array:               array.ID(),
	}
	// PostgreSQL's script explicitly owns both the domain and companion array.
	ext.Members = make([]ids.ObjectAddress, EarthMemberCount)
	ext.Members[0] = domain.Address()
	ext.Members[1] = ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: arrayOID}
	if err := stage.Create(domain); err != nil {
		return err
	}
	if err := stage.Create(
		&catalog.Type{
			SQLType:             array,
			ObjectNamespace:     ext.TargetNamespace,
			Extension:           ext.Address(),
			ObjectRevision:      revision,
			Owner:               owner,
			ACL:                 authorization.DefaultBaseline(owner, authorization.DefaultTypes, false),
			ACLSyntheticDefault: true,
		},
	); err != nil {
		return err
	}
	if err := StockEarthdistance.stageRoutines(stage, ext, owner, typ); err != nil {
		return err
	}
	// Install all genuine identities in the private stage before freezing the
	// released CHECK payloads, which reference the actual radius routine.
	next := *domain
	earthStage, err := requireEarthCheckStager(stage)
	if err != nil {
		return err
	}
	if err := earthStage.EarthChecks(&next); err != nil {
		return err
	}
	return stage.Replace(&next)
}

func (p *earthdistanceProvider) validateRecipe(v catalog.Read, ext *catalog.Extension) error {
	invalid := func() error { return fmt.Errorf("stuntgres: invalid earthdistance manifest") }
	if p != StockEarthdistance || !currentManifest(v, ext) || ext.Name() != "earthdistance" || ext.Version != "1.2" || len(ext.Members) != EarthMemberCount {
		return invalid()
	}
	cube, err := earthCube(v)
	if err != nil {
		return err
	}
	d, ok := v.Type(ext.Members[0])
	if !ok || !d.SQLType.IsDomain() || d.Extension != ext.Address() || d.Revision() == 0 {
		return invalid()
	}
	a, ok := v.Type(ext.Members[1])
	if !ok ||
		a.Address().ObjectID != ids.OID(d.Array) ||
		!a.SQLType.IsArray() ||
		a.SQLType.Concrete() ||
		a.SQLType.Element() != d.SQLType ||
		a.Owner != d.Owner ||
		a.Namespace() != d.Namespace() ||
		a.Extension != ext.Address() {
		return invalid()
	}
	if err := validateEarthDomainChecks(d, cube.SQLType.Usage()); err != nil {
		return err
	}
	for slot := 2; slot < EarthMemberCount; slot++ {
		if slot == EarthPointOperatorSlot {
			continue
		}
		proc, ok := v.Procedure(ext.Members[slot])
		if !ok || proc.Implementation != p {
			return invalid()
		}
		if _, err := ProcedureSymbol(v, proc); err != nil {
			return err
		}
	}
	return p.validatePoint(v, ext)
}

// The surviving domain retains the released CHECK recipe independently of
// current extension membership and the originating extension's existence.
func validateEarthDomainChecks(d *catalog.Type, base sqltype.Usage) error {
	invalid := func() error { return fmt.Errorf("stuntgres: invalid earthdistance domain recipe") }
	if d.SQLType.DomainBase() != base || !d.SQLType.HasDomainChecks() || d.SQLType.OwnDomainNotNull() || len(d.DomainChecks) != 3 {
		return invalid()
	}
	for i, name := range []string{"not_3d", "not_point", "on_surface"} {
		check := d.DomainChecks[i]
		recipe, ok := check.Expression.(interface {
			EarthCheckRecipe() (sqltype.EarthCheck, sqltype.Usage, bool)
		})
		if !ok {
			return invalid()
		}
		actualKind, actualBase, valid := recipe.EarthCheckRecipe()
		kind, ordinal := sqltype.EarthNot3D, 1
		if i == 1 {
			kind, ordinal = sqltype.EarthNotPoint, 0
		}
		if i == 2 {
			kind, ordinal = sqltype.EarthOnSurface, 2
		}
		if !valid || actualBase != base || actualKind != kind || check.Name != name || check.Ordinal != ordinal || check.NotValid || check.OID == 0 {
			return invalid()
		}
		for _, previous := range d.DomainChecks[:i] {
			if previous.OID == check.OID {
				return invalid()
			}
		}
	}
	return nil
}

func (*earthdistanceProvider) identifyProcedure(in identityInput) (procedureIdentity, bool) {
	id := procedureIdentity{kind: catalog.FunctionRoutine, volatility: expr.Immutable, strict: true}
	id.count = EarthMemberCount
	if in.ext.Version != "1.2" || in.slot < 2 || in.slot >= EarthMemberCount || in.slot == EarthPointOperatorSlot {
		return id, false
	}
	if in.slot == EarthPointProcedureSlot {
		id.name, id.signature, id.result = "geo_distance", "600,600", ids.OID(sqltype.Float8)
	} else {
		op, selected := EarthSlotOperation(in.slot)
		if !selected {
			return id, false
		}
		if in.p.DeclarationBody == nil {
			return id, false
		}
		earthID := sqltype.ID(in.ext.Members[0].ObjectID)
		var cubeID sqltype.ID
		if op >= sqltype.EarthLL {
			base, ok := in.v.Type(in.ext.Members[0])
			if !ok || base.SQLType == nil || !base.SQLType.IsDomain() || !base.SQLType.DomainBase().Type.IsCube() || !catalog.SameInstallation(base, in.ext) {
				return id, false
			}
			if err := ValidateProviderHeader(in.v, base, ids.TypeClassID); err != nil {
				return id, false
			}
			cubeID = base.SQLType.DomainBase().Type.ID()
		}
		dependencies := 0
		valid := StockEarthdistance.VisitProcedureDependencies(in.v, in.p, func(dependency ids.ObjectAddress) bool {
			helper, ok := in.v.Procedure(dependency)
			if !ok {
				return false
			}
			symbol, err := ProcedureSymbol(in.v, helper)
			if err != nil {
				return false
			}
			if catalog.SameInstallation(helper, in.ext) {
				want := sqltype.EarthRadiusOperation
				if op == sqltype.EarthDistance {
					want = sqltype.EarthSecToGC
				} else if op == sqltype.EarthBox {
					want = sqltype.EarthGCToSec
				}
				role, _ := EarthOperationSlot(want)
				if dependency != in.ext.Members[role] || symbol != want.Name() {
					return false
				}
			} else {
				want := "cube_ll_coord"
				switch op {
				case sqltype.EarthLL:
					want = "cube"
				case sqltype.EarthDistance:
					want = "cube_distance"
				case sqltype.EarthBox:
					want = "cube_enlarge"
				}
				if helper.Implementation != StockCube || symbol != want {
					return false
				}
			}
			dependencies++
			return true
		})
		expected := 0
		switch op {
		case sqltype.EarthSecToGC, sqltype.EarthGCToSec, sqltype.EarthLongitude:
			expected = 1
		case sqltype.EarthLatitude, sqltype.EarthDistance, sqltype.EarthBox:
			expected = 2
		case sqltype.EarthLL:
			expected = 3
		}
		if !valid || dependencies != expected {
			return id, false
		}
		id.name, id.signature, id.result, id.strict = op.Name(), earthRoutineSignature(op, earthID), earthRoutineResult(
			op,
			earthID,
			cubeID,
		), op != sqltype.EarthRadiusOperation
	}
	return id, true
}
