package extension

import (
	"fmt"
	"strconv"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

const (
	cubeGiSTMethodOID   ids.OID    = 783
	cubeGiSTFloatFamily ids.OID    = 1970 // pg_catalog.float_ops USING btree
	cubeGiSTInternal    sqltype.ID = 2281
	cubeGiSTClassName              = "gist_cube_ops"
)

// Formal signatures are independent of the (cube,cube) pg_amproc keys.
// Zero in the formals, result, or strategy right operand is this recipe's cube.
type cubeGiSTSupportSpec struct {
	number int16
	name   string
	args   [5]sqltype.ID
	arity  int
	result sqltype.ID
}

// A uint32 OID uses at most ten decimal digits; only adjacent formals need commas.
const cubeGiSTSignatureSize = 5*11 - 1

var cubeGiSTSupports = [...]cubeGiSTSupportSpec{
	{1, "g_cube_consistent", [5]sqltype.ID{cubeGiSTInternal, 0, sqltype.Int2, sqltype.Oid, cubeGiSTInternal}, 5, sqltype.Bool},
	{2, "g_cube_union", [5]sqltype.ID{cubeGiSTInternal, cubeGiSTInternal}, 2, 0},
	{5, "g_cube_penalty", [5]sqltype.ID{cubeGiSTInternal, cubeGiSTInternal, cubeGiSTInternal}, 3, cubeGiSTInternal},
	{6, "g_cube_picksplit", [5]sqltype.ID{cubeGiSTInternal, cubeGiSTInternal}, 2, cubeGiSTInternal},
	{7, "g_cube_same", [5]sqltype.ID{0, 0, cubeGiSTInternal}, 3, cubeGiSTInternal},
	{8, "g_cube_distance", [5]sqltype.ID{cubeGiSTInternal, 0, sqltype.Int2, sqltype.Oid, cubeGiSTInternal}, 5, sqltype.Float8},
}

var cubeGiSTStrategies = [...]struct {
	number       int16
	operatorSlot int
	right        sqltype.ID
	result       sqltype.ID
	sortFamily   ids.OID
}{
	{3, cubeSpatialOperatorStart, 0, sqltype.Bool, 0},
	{6, 10, 0, sqltype.Bool, 0}, // equality in the comparison prefix
	{7, cubeSpatialOperatorStart + 1, 0, sqltype.Bool, 0},
	{8, cubeSpatialOperatorStart + 2, 0, sqltype.Bool, 0},
	{15, cubeCoordinateOperatorStart + 1, sqltype.Int4, sqltype.Float8, cubeGiSTFloatFamily},
	{16, cubeSpatialOperatorStart + 4, 0, sqltype.Float8, cubeGiSTFloatFamily},
	{17, cubeSpatialOperatorStart + 3, 0, sqltype.Float8, cubeGiSTFloatFamily},
	{18, cubeSpatialOperatorStart + 5, 0, sqltype.Float8, cubeGiSTFloatFamily},
}

func cubeGiSTType(id sqltype.ID, cube ids.OID) ids.OID {
	if id == 0 {
		return cube
	}
	return ids.OID(id)
}

func (s cubeGiSTSupportSpec) appendSignature(buf []byte, cube ids.OID) []byte {
	for i := range s.arity {
		if i != 0 {
			buf = append(buf, ',')
		}
		buf = strconv.AppendUint(buf, uint64(cubeGiSTType(s.args[i], cube)), 10)
	}
	return buf
}

func (s cubeGiSTSupportSpec) display() catalog.RoutineDisplay {
	return catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: s.name, Binary: "$libdir/cube", HasBinary: true}
}

var cubeGiSTSupportDeclaration = catalog.InstalledRoutineDeclaration{Parallel: 's'}

func (p *cubeProvider) stageGiST(stage Stage, ext *catalog.Extension, owner authorization.PrincipalRef, cube ids.OID) error {
	var signature [cubeGiSTSignatureSize]byte
	for i, spec := range cubeGiSTSupports {
		revision, err := stage.Revision()
		if err != nil {
			return err
		}
		proc := &catalog.Procedure{
			ObjectAddress:   ext.Members[cubeGiSTProcedureStart+i],
			ObjectNamespace: ext.TargetNamespace,
			Extension:       ext.Address(),
			ObjectRevision:  revision,
			ObjectName:      spec.name,
			Signature:       catalog.ProcedureSignature(spec.appendSignature(signature[:0], cube)),
			RoutineKind:     catalog.FunctionRoutine,
			Owner:           owner,
			Result:          cubeGiSTType(spec.result, cube),
			Volatility:      expr.Immutable,
			Strict:          true,
			Display:         spec.display(),
			Installed:       cubeGiSTSupportDeclaration,
			Implementation:  p,
		}
		if stage.LookupName(catalog.DescriptorNameKey(proc)) != (ids.ObjectAddress{}) {
			return sqlstate.New("42723", fmt.Sprintf(`function "%s" already exists with same argument types`, spec.name))
		}
		if err := stage.Create(proc); err != nil {
			return err
		}
	}
	revision, err := stage.Revision()
	if err != nil {
		return err
	}
	family := &catalog.OperatorFamily{
		ObjectAddress:   ext.Members[cubeGiSTFamilySlot],
		ObjectNamespace: ext.TargetNamespace,
		Extension:       ext.Address(),
		ObjectRevision:  revision,
		ObjectName:      cubeGiSTClassName,
		Method:          cubeGiSTMethodOID,
		Owner:           owner,
	}
	if err := stage.Create(family); err != nil {
		return err
	}
	revision, err = stage.Revision()
	if err != nil {
		return err
	}
	class := &catalog.OperatorClass{
		ObjectAddress:   ext.Members[cubeGiSTClassSlot],
		ObjectNamespace: ext.TargetNamespace,
		Extension:       ext.Address(),
		ObjectRevision:  revision,
		ObjectName:      cubeGiSTClassName,
		Owner:           owner,
		Method:          cubeGiSTMethodOID,
		Family:          family.Address().ObjectID,
		InputType:       cube,
		Default:         true,
	}
	if stage.LookupName(catalog.DescriptorNameKey(class)) != (ids.ObjectAddress{}) {
		return sqlstate.New("42710", `operator class "gist_cube_ops" for access method "gist" already exists`)
	}
	if err := stage.Create(class); err != nil {
		return err
	}
	view := stage.CurrentRead()
	for _, spec := range cubeGiSTStrategies {
		oid, err := stage.AllocateOID()
		if err != nil {
			return err
		}
		revision, err := stage.Revision()
		if err != nil {
			return err
		}
		right := cubeGiSTType(spec.right, cube)
		purpose := byte('s')
		if spec.sortFamily != 0 {
			purpose = 'o'
		}
		if err := stage.Create(&catalog.OperatorFamilyOperator{
			ObjectAddress:  ids.ObjectAddress{ClassID: ids.AccessMethodOperatorClassID, ObjectID: oid},
			ObjectRevision: revision,
			Family:         class.Family,
			Left:           cube,
			Right:          right,
			Operator:       ext.Members[spec.operatorSlot].ObjectID,
			Method:         cubeGiSTMethodOID,
			SortFamily:     spec.sortFamily,
			InternalOwner:  catalog.FamilyMemberInternalOwner(view, class.Method, class.Family, cube, right, spec.number, false, class),
			Number:         spec.number,
			Purpose:        purpose,
		}); err != nil {
			return err
		}
	}
	for i, spec := range cubeGiSTSupports {
		oid, err := stage.AllocateOID()
		if err != nil {
			return err
		}
		revision, err := stage.Revision()
		if err != nil {
			return err
		}
		if err := stage.Create(&catalog.OperatorFamilySupport{
			ObjectAddress:  ids.ObjectAddress{ClassID: ids.AccessMethodProcedureClassID, ObjectID: oid},
			ObjectRevision: revision,
			Family:         class.Family,
			Left:           cube,
			Right:          cube,
			Function:       ext.Members[cubeGiSTProcedureStart+i].ObjectID,
			InternalOwner:  catalog.FamilyMemberInternalOwner(view, class.Method, class.Family, cube, cube, spec.number, true, class),
			Number:         spec.number,
			CatalogVisible: true,
		}); err != nil {
			return err
		}
	}
	return nil
}
