package extension

import (
	"fmt"
	"strconv"
	"strings"
	"stuntgres/internal/engine/expr"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

type cubeProvider struct {
	defaultOwnerImportPolicy
	control catalog.ExtensionControl
}

func (*cubeProvider) countedRelease(name, version string) (catalog.ExtensionImplementation, int, bool) {
	if name == "cube" && version == StockCube.control.Version {
		return StockCube, CubeMemberCount, true
	}
	return nil, 0, false
}

func (*cubeProvider) prepareRecord(state *ownerImportState) bool {
	if state.implementation == StockCube && state.record.Name == "cube" && state.record.Version == StockCube.control.Version &&
		state.ext != nil && state.record.Declarations == 0 {
		state.legacy = true
	}
	return true
}

func (*cubeProvider) validLegacyMember(state *ownerImportState, declaration int) bool {
	return !state.legacy || declaration < cubeGiSTProcedureStart
}

func (*cubeProvider) validateLegacyCohort(state *ownerImportState) bool {
	if !state.legacy {
		return true
	}
	// Only the installer can supply the entire appended suffix for a
	// predecessor. The normal scan still requires every old survivor.
	if err := validateLegacyCubeGiST(state.view, state.ext); err != nil {
		return false
	}
	for _, a := range state.ext.Installation.Members[cubeGiSTProcedureStart:CubeMemberCount] {
		if state.seen[a] {
			return false
		}
		state.seen[a] = true
	}
	return true
}

func (*cubeProvider) checkTypeOrigin(in typeOriginInput) (typeOriginCheck, error) {
	if in.slot == 0 && in.t.SQLType.IsCube() {
		return typeOriginAccepted, nil
	}
	return typeOriginRejected, nil
}

func (*cubeProvider) validateInstalledClass(v catalog.Read, class *catalog.OperatorClass) error {
	switch class.Origin.Declaration {
	case 17:
		if class.Method != 403 {
			return fmt.Errorf("stuntgres: invalid installed cube class method")
		}
		if err := validateCubeClassBindings(v, class, class.Origin.Installation.Members); err != nil {
			return err
		}
	case cubeGiSTClassSlot:
		family, _ := v.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: class.Family})
		if err := validateCubeGiSTClassBindings(v, class, family); err != nil {
			return err
		}
	default:
		return fmt.Errorf("stuntgres: invalid installed cube class declaration")
	}
	return nil
}

func (p *cubeProvider) usesInstalledTypes(*catalog.Procedure) bool { return p != nil }

func (p *cubeProvider) Control() catalog.ExtensionControl { return p.control.Detached() }
func (p *cubeProvider) Versions() catalog.ExtensionVersions {
	return catalog.ExtensionVersions{Bases: []string{"1.5"}}
}

var StockCube = &cubeProvider{control: catalog.ExtensionControl{Version: "1.5", Trusted: true, Superuser: true, Relocatable: true, Comment: new("data type for multidimensional cubes")}}

const CubeTypeContext = "SQL statement \"CREATE TYPE cube (\n\tINTERNALLENGTH = variable,\n\tINPUT = cube_in,\n\tOUTPUT = cube_out,\n\tALIGNMENT = double\n)\"\nextension script file \"cube--1.2.sql\", near line 26"
const cubeInputContext = "SQL statement \"CREATE FUNCTION cube_in(cstring)\nRETURNS cube\nAS '$libdir/cube'\nLANGUAGE C STRICT IMMUTABLE PARALLEL SAFE\"\nextension script file \"cube--1.2.sql\", near line 11"

func CubeSignature(id sqltype.ID) catalog.ProcedureSignature {
	return catalog.ProcedureSignature(strconv.FormatUint(uint64(id), 10))
}
func CubeComparisonSignature(id sqltype.ID) catalog.ProcedureSignature {
	s := string(CubeSignature(id))
	return catalog.ProcedureSignature(s + "," + s)
}

var CubeComparisonNames = [...]string{"cube_eq", "cube_ne", "cube_lt", "cube_le", "cube_gt", "cube_ge", "cube_cmp"}
var cubeOperatorNames = [...]string{"=", "<>", "<", "<=", ">", ">="}
var cubeCommutators = [...]int{0, 1, 4, 5, 2, 3}
var cubeNegators = [...]int{1, 0, 5, 4, 3, 2}
var cubeRestrictions = [...]ids.OID{101, 102, 103, 336, 104, 337}
var cubeJoins = [...]ids.OID{105, 106, 107, 386, 108, 398}
var cubeStrategies = [...]int{2, 3, 0, 5, 4}

func CubeComparisonName(name string) bool {
	for _, n := range CubeComparisonNames {
		if name == n {
			return true
		}
	}
	return false
}

// Zero denotes this installation's cube identity, never a builtin OID.
type cubeRoutineSpec struct {
	name   string
	args   [3]sqltype.ID
	nargs  int
	result sqltype.ID
	source string
}

// Key released dependency and operator backing roles independently of later additions.
const (
	cubeFloat8RoutineIndex           = 9
	cubeAppendFloat8RoutineIndex     = 13
	cubeDimensionRoutineIndex        = 15
	cubePointRoutineIndex            = 16
	cubeLowerCoordinateRoutineIndex  = 17
	cubeRawCoordinateRoutineIndex    = 19
	cubeSignedCoordinateRoutineIndex = 20
	cubeEnlargeRoutineIndex          = 24
)

var cubeRoutines = [...]cubeRoutineSpec{
	{"cube_in", [3]sqltype.ID{2275}, 1, 0, "cube_in"},
	{"cube_out", [3]sqltype.ID{0}, 1, 2275, "cube_out"},
	{CubeComparisonNames[0], [3]sqltype.ID{0, 0}, 2, sqltype.Bool, "cube_eq"},
	{CubeComparisonNames[1], [3]sqltype.ID{0, 0}, 2, sqltype.Bool, "cube_ne"},
	{CubeComparisonNames[2], [3]sqltype.ID{0, 0}, 2, sqltype.Bool, "cube_lt"},
	{CubeComparisonNames[3], [3]sqltype.ID{0, 0}, 2, sqltype.Bool, "cube_le"},
	{CubeComparisonNames[4], [3]sqltype.ID{0, 0}, 2, sqltype.Bool, "cube_gt"},
	{CubeComparisonNames[5], [3]sqltype.ID{0, 0}, 2, sqltype.Bool, "cube_ge"},
	{CubeComparisonNames[6], [3]sqltype.ID{0, 0}, 2, sqltype.Int4, "cube_cmp"},
	cubeFloat8RoutineIndex: {"cube", [3]sqltype.ID{sqltype.Float8}, 1, 0, "cube_f8"},
	{"cube", [3]sqltype.ID{sqltype.Float8, sqltype.Float8}, 2, 0, "cube_f8_f8"},
	{"cube", [3]sqltype.ID{1022}, 1, 0, "cube_a_f8"},
	{"cube", [3]sqltype.ID{1022, 1022}, 2, 0, "cube_a_f8_f8"},
	cubeAppendFloat8RoutineIndex: {"cube", [3]sqltype.ID{0, sqltype.Float8}, 2, 0, "cube_c_f8"},
	{"cube", [3]sqltype.ID{0, sqltype.Float8, sqltype.Float8}, 3, 0, "cube_c_f8_f8"},
	cubeDimensionRoutineIndex:       {"cube_dim", [3]sqltype.ID{0}, 1, sqltype.Int4, "cube_dim"},
	cubePointRoutineIndex:           {"cube_is_point", [3]sqltype.ID{0}, 1, sqltype.Bool, "cube_is_point"},
	cubeLowerCoordinateRoutineIndex: {"cube_ll_coord", [3]sqltype.ID{0, sqltype.Int4}, 2, sqltype.Float8, "cube_ll_coord"},
	{"cube_ur_coord", [3]sqltype.ID{0, sqltype.Int4}, 2, sqltype.Float8, "cube_ur_coord"},
	cubeRawCoordinateRoutineIndex:    {"cube_coord", [3]sqltype.ID{0, sqltype.Int4}, 2, sqltype.Float8, "cube_coord"},
	cubeSignedCoordinateRoutineIndex: {"cube_coord_llur", [3]sqltype.ID{0, sqltype.Int4}, 2, sqltype.Float8, "cube_coord_llur"},
	{"cube_subset", [3]sqltype.ID{0, 1007}, 2, 0, "cube_subset"},
	{"cube_union", [3]sqltype.ID{0, 0}, 2, 0, "cube_union"},
	{"cube_inter", [3]sqltype.ID{0, 0}, 2, 0, "cube_inter"},
	cubeEnlargeRoutineIndex: {"cube_enlarge", [3]sqltype.ID{0, sqltype.Float8, sqltype.Int4}, 3, 0, "cube_enlarge"},
}

// The selected comparison graph keeps its stable prefix. Other installed
// routines follow it; each existing registry retains its feature authority.
const (
	cubeComparisonMemberCount   = 18
	cubeCoordinateOperatorStart = cubeComparisonMemberCount + len(cubeRoutines) - 2 - len(CubeComparisonNames)
	cubeSpatialProcedureStart   = cubeCoordinateOperatorStart + len(cubeCoordinateOperators)
	cubeSpatialOperatorStart    = cubeSpatialProcedureStart + len(cubeSpatialMembers)
	cubeGiSTProcedureStart      = cubeSpatialOperatorStart + len(cubeSpatialMembers)
	cubeGiSTFamilySlot          = cubeGiSTProcedureStart + len(cubeGiSTSupports)
	cubeGiSTClassSlot           = cubeGiSTFamilySlot + 1
	CubeMemberCount             = cubeGiSTClassSlot + 1
)

func cubeRoutineMember(index int) int {
	if index < 2+len(CubeComparisonNames) {
		return index + 1
	}
	return cubeComparisonMemberCount + index - 2 - len(CubeComparisonNames)
}

func cubeRoutineForMember(slot int) (cubeRoutineSpec, bool) {
	for i, spec := range cubeRoutines {
		if cubeRoutineMember(i) == slot {
			return spec, true
		}
	}
	return cubeRoutineSpec{}, false
}

func (s cubeRoutineSpec) signature(cube sqltype.ID) catalog.ProcedureSignature {
	var parts [3]string
	for i := range s.nargs {
		id := s.args[i]
		if id == 0 {
			id = cube
		}
		parts[i] = strconv.FormatUint(uint64(id), 10)
	}
	return catalog.ProcedureSignature(strings.Join(parts[:s.nargs], ","))
}

func (s cubeRoutineSpec) resultOID(cube sqltype.ID) ids.OID {
	if s.result == 0 {
		return ids.OID(cube)
	}
	return ids.OID(s.result)
}

func (p *cubeProvider) validateRecipe(v catalog.Read, ext *catalog.Extension) error {
	invalid := func() error { return fmt.Errorf("stuntgres: invalid cube manifest") }
	if !currentManifest(v, ext) {
		return invalid()
	}
	if p != StockCube || ext.Name() != "cube" || ext.Version != p.control.Version || len(ext.Members) != CubeMemberCount {
		return invalid()
	}
	if ext.Members[0].ClassID != ids.TypeClassID || ext.Members[1].ClassID != ids.ProcedureClassID || ext.Members[2].ClassID != ids.ProcedureClassID {
		return invalid()
	}
	base, ok := v.Type(ext.Members[0])
	if !ok ||
		base.SQLType == nil ||
		base.Address() != ext.Members[0] ||
		!base.SQLType.IsCube() ||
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
	for i := range cubeRoutines {
		address := ext.Members[cubeRoutineMember(i)]
		proc, ok := v.Procedure(address)
		if !ok || address.ClassID != ids.ProcedureClassID || proc.Address() != address {
			return invalid()
		}
		if _, err := ProcedureSymbol(v, proc); err != nil {
			return err
		}
	}
	for i, address := range ext.Members[10:16] {
		o, ok := v.Operator(address)
		if ok && o.Address() != address {
			return invalid()
		}
		if !ok ||
			o.Namespace() != ext.TargetNamespace ||
			o.Extension != ext.Address() ||
			o.Revision() == 0 ||
			o.Owner == (authorization.PrincipalRef{}) ||
			v.NameAddress(catalog.DescriptorNameKey(o)) != address ||
			o.Name() != cubeOperatorNames[i] ||
			o.Left != ids.OID(base.SQLType.ID()) ||
			o.Right != o.Left ||
			o.Result != 16 ||
			o.Function != ext.Members[i+3].ObjectID ||
			o.Commutator != ext.Members[10+cubeCommutators[i]].ObjectID ||
			o.Negator != ext.Members[10+cubeNegators[i]].ObjectID ||
			o.Hash ||
			o.Merge != (i == 0) ||
			o.Restriction != cubeRestrictions[i] ||
			o.Join != cubeJoins[i] {
			return invalid()
		}
	}
	family, ok := v.OperatorFamily(ext.Members[16])
	if ok && family.Address() != ext.Members[16] {
		return invalid()
	}
	if !ok ||
		family.Name() != "cube_ops" ||
		family.Method != 403 ||
		family.Extension != ext.Address() ||
		family.Namespace() != ext.TargetNamespace ||
		family.Owner == (authorization.PrincipalRef{}) ||
		family.Revision() == 0 ||
		v.NameAddress(catalog.DescriptorNameKey(family)) != family.Address() {
		return invalid()
	}
	class, ok := v.OperatorClass(ext.Members[17].ObjectID)
	if !ok ||
		class.Address() != ext.Members[17] ||
		class.Name() != "cube_ops" ||
		class.Method != 403 ||
		class.Family != family.Address().ObjectID ||
		class.InputType != ids.OID(base.SQLType.ID()) ||
		class.StorageType != 0 ||
		!class.Default ||
		class.Extension != ext.Address() ||
		class.Namespace() != ext.TargetNamespace ||
		class.Owner == (authorization.PrincipalRef{}) ||
		class.Revision() == 0 ||
		v.NameAddress(catalog.DescriptorNameKey(class)) != class.Address() {
		return invalid()
	}
	if err := validateCubeClassBindings(v, class, ext.Members); err != nil {
		return err
	}
	if err := p.validateCoordinates(v, ext, base); err != nil {
		return err
	}
	if err := p.validateSpatial(v, ext, base); err != nil {
		return err
	}
	return validateCubeGiSTRecipe(v, ext, false)
}

func validateCubeClassBindings(v catalog.Read, class *catalog.OperatorClass, members []ids.ObjectAddress) error {
	invalid := func() error { return fmt.Errorf("stuntgres: invalid installed cube class binding") }
	if len(members) != CubeMemberCount {
		return invalid()
	}
	for i, operator := range cubeStrategies {
		m, ok := v.FamilyOperator(class.Family, class.InputType, class.InputType, int16(i+1), 's')
		if !ok ||
			m.Family != class.Family ||
			m.Left != class.InputType ||
			m.Right != class.InputType ||
			m.Number != int16(i+1) ||
			m.Purpose != 's' ||
			m.Operator != members[10+operator].ObjectID ||
			m.Method != 403 ||
			m.SortFamily != 0 ||
			m.InternalOwner != class.Address() ||
			m.Revision() == 0 {
			return invalid()
		}
	}
	support, ok := v.FamilySupport(class.Family, class.InputType, class.InputType, 1)
	if !ok ||
		support.Family != class.Family ||
		support.Left != class.InputType ||
		support.Right != class.InputType ||
		support.Number != 1 ||
		support.Function != members[9].ObjectID ||
		support.InternalOwner != class.Address() ||
		support.Revision() == 0 {
		return invalid()
	}
	return nil
}

func (p *cubeProvider) ValidateProcedure(v catalog.Read, proc *catalog.Procedure) error {
	return ValidateProcedureOrigin(v, proc, p)
}
func (*cubeProvider) InstalledTypeRoles(v catalog.Read, ext *catalog.Extension) ([]installedTypeRole, error) {
	if err := StockCube.ValidateExtension(v, ext); err != nil {
		return nil, err
	}
	t, ok := v.Type(ext.Installation.Members[0])
	if !ok || !catalog.SameInstallation(t, ext.Installation) {
		return nil, fmt.Errorf("stuntgres: missing installed type role")
	}
	return []installedTypeRole{{"cube", t}}, nil
}
func (*cubeProvider) OwnsInstalledArrayRole(catalog.Read, *catalog.Extension, *catalog.Type, installedTypeRole) (string, bool, error) {
	return "", false, nil
}

func (*cubeProvider) identifyProcedure(in identityInput) (procedureIdentity, bool) {
	id := procedureIdentity{kind: catalog.FunctionRoutine, volatility: expr.Immutable, strict: true}
	id.count = CubeMemberCount
	if in.ext.Version != StockCube.control.Version || in.slot < 1 || in.slot >= cubeGiSTFamilySlot {
		return id, false
	}
	base, ok := in.v.Type(in.ext.Members[0])
	if !ok ||
		base.SQLType == nil ||
		!base.SQLType.IsCube() ||
		base.Address() != in.ext.Members[0] ||
		!catalog.SameInstallation(base, in.ext) ||
		base.Namespace() == (ids.ObjectAddress{}) ||
		base.Revision() == 0 {
		return id, false
	}
	if err := ValidateProviderHeader(in.v, base, ids.TypeClassID); err != nil {
		return id, false
	}
	switch {
	case in.slot >= cubeGiSTProcedureStart:
		support := cubeGiSTSupports[in.slot-cubeGiSTProcedureStart]
		cube := base.Address().ObjectID
		var signature [cubeGiSTSignatureSize]byte
		if in.p.Display != support.display() || in.p.Installed != cubeGiSTSupportDeclaration ||
			in.p.Signature != catalog.ProcedureSignature(support.appendSignature(signature[:0], cube)) {
			return id, false
		}
		id.name, id.signature, id.result = support.name, in.p.Signature, cubeGiSTType(support.result, cube)
	case in.slot >= cubeSpatialOperatorStart:
		return id, false
	case in.slot >= cubeSpatialProcedureStart:
		member := cubeSpatialMembers[in.slot-cubeSpatialProcedureStart]
		id.name, id.signature, id.result = member.operation.Routine(), CubeBinarySignature(base.SQLType.ID()), ids.OID(member.operation.ResultID())
	default:
		spec, ok := cubeRoutineForMember(in.slot)
		if !ok {
			return id, false
		}
		id.name, id.signature, id.result = spec.name, spec.signature(base.SQLType.ID()), spec.resultOID(base.SQLType.ID())
	}
	return id, true
}
