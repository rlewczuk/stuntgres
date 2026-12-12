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
	intarrayGiSTProcedureStart = 49
	intarrayGiSTBigProcedure   = 57
	intarrayGiSTRangeFamily    = 65
	intarrayGiSTRangeClass     = 66
	intarrayGiSTBigFamily      = 67
	intarrayGiSTBigClass       = 68
	intarrayGiSTMemberCount    = 69

	intarrayGiSTMethod ids.OID = 783
	intarrayGiSTArray  ids.OID = 1007
	intarrayAnyArray   ids.OID = 2277
	intarrayGiSTEqual  ids.OID = 1070
)

// IntarrayGiSTKind identifies the two sealed intarray GiST class declarations.
// Zero means no stock authority in the supplied catalog read.
type IntarrayGiSTKind uint8

const (
	IntarrayGiSTRange IntarrayGiSTKind = iota + 1
	IntarrayGiSTSignature
)

type intarrayGiSTClassSpec struct {
	kind                                 IntarrayGiSTKind
	name                                 string
	procedureSlot, familySlot, classSlot int
}

var intarrayGiSTClasses = [...]intarrayGiSTClassSpec{
	{IntarrayGiSTRange, "gist__int_ops", intarrayGiSTProcedureStart, intarrayGiSTRangeFamily, intarrayGiSTRangeClass},
	{IntarrayGiSTSignature, "gist__intbig_ops", intarrayGiSTBigProcedure, intarrayGiSTBigFamily, intarrayGiSTBigClass},
}

func (s intarrayGiSTClassSpec) storage(members []ids.ObjectAddress) ids.OID {
	if s.kind == IntarrayGiSTSignature {
		return members[3].ObjectID
	}
	return 0
}

// Support formals are independent of the integer[]/integer[] pg_amproc keys.
// A zero result or empty signature depends on the released key type.
var intarrayGiSTSupports = [...]struct {
	number    int16
	rangeName string
	bigName   string
	signature catalog.ProcedureSignature
	result    ids.OID
	hard      bool
}{
	{1, "g_int_consistent", "g_intbig_consistent", "2281,1007,21,26,2281", 16, true},
	{2, "g_int_union", "g_intbig_union", "2281,2281", 0, true},
	{3, "g_int_compress", "g_intbig_compress", "2281", 2281, false},
	{4, "g_int_decompress", "g_intbig_decompress", "2281", 2281, false},
	{5, "g_int_penalty", "g_intbig_penalty", "2281,2281,2281", 2281, true},
	{6, "g_int_picksplit", "g_intbig_picksplit", "2281,2281", 2281, true},
	{7, "g_int_same", "g_intbig_same", "", 2281, true},
	{10, "g_int_options", "g_intbig_options", "2281", ids.OID(sqltype.Void), false},
}

var intarrayGiSTSupportDeclaration = catalog.InstalledRoutineDeclaration{Parallel: 's'}

type intarrayGiSTSearchSpec struct {
	number       int16
	operatorSlot int // -1 denotes pg_catalog.=(anyarray,anyarray).
}

var intarrayGiSTSearch = [...]intarrayGiSTSearchSpec{
	{3, intarraySetOperatorStart},
	{6, -1},
	{7, intarraySetOperatorStart + 1},
	{20, IntarrayQueryOperatorStart},
}

func (s intarrayGiSTSearchSpec) operands(members []ids.ObjectAddress) (ids.OID, ids.OID, ids.ObjectAddress) {
	if s.operatorSlot < 0 {
		return intarrayAnyArray, intarrayAnyArray, ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: intarrayGiSTEqual}
	}
	right := intarrayGiSTArray
	if s.number == 20 {
		right = members[0].ObjectID
	}
	return intarrayGiSTArray, right, members[s.operatorSlot]
}

func appendIntarrayGiSTSameSignature(buf []byte, key ids.OID) []byte {
	buf = strconv.AppendUint(buf, uint64(key), 10)
	buf = strconv.AppendUint(append(buf, ','), uint64(key), 10)
	return append(buf, ",2281"...)
}

func intarrayGiSTSupportDisplay(name string) catalog.RoutineDisplay {
	return catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: name, Binary: "$libdir/_int", HasBinary: true}
}

// These are the spellings and start lines of the REL_18_6 statements, in
// support-number order rather than script order.
var intarrayGiSTSupportScript = [...]struct {
	args, result, bigArgs, bigResult string
	rangeLine, bigLine               int
}{
	{"internal,_int4,smallint,oid,internal", "bool", "", "", 361, 438},
	{"internal, internal", "_int4", "", "intbig_gkey", 386, 463},
	{"internal", "internal", "", "", 366, 443},
	{"internal", "internal", "", "", 371, 448},
	{"internal,internal,internal", "internal", "", "", 376, 453},
	{"internal, internal", "internal", "", "", 381, 458},
	{"_int4, _int4, internal", "internal", "intbig_gkey, intbig_gkey, internal", "", 391, 468},
}

func intarrayGiSTSupportCollision(name string, i int, big bool) error {
	err := sqlstate.New("42723", fmt.Sprintf(`function "%s" already exists with same argument types`, name))
	if intarrayGiSTSupports[i].number == 10 {
		line := 6
		if big {
			line = 11
		}
		err.Context = fmt.Sprintf("SQL statement \"CREATE FUNCTION %s(internal)\nRETURNS void\nAS '$libdir/_int', '%s'\nLANGUAGE C IMMUTABLE PARALLEL SAFE\"\nextension script file \"intarray--1.2--1.3.sql\", near line %d", name, name, line)
		return err
	}
	script := intarrayGiSTSupportScript[i]
	args, result, line := script.args, script.result, script.rangeLine
	if big {
		line = script.bigLine
		if script.bigArgs != "" {
			args = script.bigArgs
		}
		if script.bigResult != "" {
			result = script.bigResult
		}
	}
	err.Context = fmt.Sprintf("SQL statement \"CREATE FUNCTION %s(%s)\nRETURNS %s\nAS '$libdir/_int'\nLANGUAGE C IMMUTABLE STRICT PARALLEL SAFE\"\nextension script file \"intarray--1.2.sql\", near line %d", name, args, result, line)
	return err
}

func (p *intarrayProvider) stageGiST(stage Stage, ext *catalog.Extension, owner authorization.PrincipalRef) error {
	for _, spec := range intarrayGiSTClasses {
		storage := spec.storage(ext.Members)
		key := storage
		if key == 0 {
			key = intarrayGiSTArray
		}
		for i, support := range intarrayGiSTSupports {
			name, signature, result := support.rangeName, support.signature, support.result
			if spec.kind == IntarrayGiSTSignature {
				name = support.bigName
			}
			if signature == "" {
				var scratch [26]byte // two decimal OIDs and ,2281
				signature = catalog.ProcedureSignature(appendIntarrayGiSTSameSignature(scratch[:0], key))
			}
			if result == 0 {
				result = key
			}
			revision, err := stage.Revision()
			if err != nil {
				return err
			}
			proc := &catalog.Procedure{
				ObjectAddress:   ext.Members[spec.procedureSlot+i],
				ObjectNamespace: ext.TargetNamespace,
				Extension:       ext.Address(),
				ObjectRevision:  revision,
				ObjectName:      name,
				Signature:       signature,
				RoutineKind:     catalog.FunctionRoutine,
				Owner:           owner,
				ACL:             stage.CreationRoutineACL(owner, ext.TargetNamespace),
				Result:          result,
				Volatility:      expr.Immutable,
				Strict:          support.number != 10,
				Display:         intarrayGiSTSupportDisplay(name),
				Installed:       intarrayGiSTSupportDeclaration,
				Implementation:  p,
			}
			if stage.LookupName(catalog.DescriptorNameKey(proc)) != (ids.ObjectAddress{}) {
				return intarrayGiSTSupportCollision(name, i, spec.kind == IntarrayGiSTSignature)
			}
			if err := stage.Create(proc); err != nil {
				return err
			}
		}
		if err := stageIntarrayGiSTClass(stage, ext, owner, spec, storage); err != nil {
			return err
		}
	}
	return nil
}

func stageIntarrayGiSTClass(stage Stage, ext *catalog.Extension, owner authorization.PrincipalRef, spec intarrayGiSTClassSpec, storage ids.OID) error {
	revision, err := stage.Revision()
	if err != nil {
		return err
	}
	family := &catalog.OperatorFamily{
		ObjectAddress:   ext.Members[spec.familySlot],
		ObjectNamespace: ext.TargetNamespace,
		Extension:       ext.Address(),
		ObjectRevision:  revision,
		ObjectName:      spec.name,
		Method:          intarrayGiSTMethod,
		Owner:           owner,
	}
	if stage.LookupName(catalog.DescriptorNameKey(family)) != (ids.ObjectAddress{}) {
		return sqlstate.New("42710", fmt.Sprintf(`operator family "%s" for access method "gist" already exists`, spec.name))
	}
	if err := stage.Create(family); err != nil {
		return err
	}
	revision, err = stage.Revision()
	if err != nil {
		return err
	}
	class := &catalog.OperatorClass{
		ObjectAddress:   ext.Members[spec.classSlot],
		ObjectNamespace: ext.TargetNamespace,
		Extension:       ext.Address(),
		ObjectRevision:  revision,
		ObjectName:      spec.name,
		Owner:           owner,
		Method:          intarrayGiSTMethod,
		Family:          family.Address().ObjectID,
		InputType:       intarrayGiSTArray,
		StorageType:     storage,
		Default:         spec.kind == IntarrayGiSTRange,
	}
	if stage.LookupName(catalog.DescriptorNameKey(class)) != (ids.ObjectAddress{}) {
		return sqlstate.New("42710", fmt.Sprintf(`operator class "%s" for access method "gist" already exists`, spec.name))
	}
	if class.Default {
		if old, exists := stage.Read().AnyDefaultOperatorClass(class.Method, class.InputType); exists {
			return &sqlstate.Error{
				Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42710",
				Message: fmt.Sprintf(`could not make operator class "%s" be default for type pg_catalog._int4`, spec.name),
				Detail:  fmt.Sprintf(`Operator class "%s" already is the default.`, old.Name()),
			}
		}
	}
	if err := stage.Create(class); err != nil {
		return err
	}
	view := stage.Read()
	for _, search := range intarrayGiSTSearch {
		left, right, operator := search.operands(ext.Members)
		oid, err := stage.AllocateOID()
		if err != nil {
			return err
		}
		revision, err := stage.Revision()
		if err != nil {
			return err
		}
		if err := stage.Create(&catalog.OperatorFamilyOperator{
			ObjectAddress:  ids.ObjectAddress{ClassID: ids.AccessMethodOperatorClassID, ObjectID: oid},
			ObjectRevision: revision,
			Family:         class.Family,
			Left:           left,
			Right:          right,
			Operator:       operator.ObjectID,
			Method:         class.Method,
			Number:         search.number,
			Purpose:        's',
			InternalOwner:  catalog.FamilyMemberInternalOwner(view, class.Method, class.Family, left, right, search.number, false, class),
		}); err != nil {
			return err
		}
	}
	for i, support := range intarrayGiSTSupports {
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
			Left:           class.InputType,
			Right:          class.InputType,
			Function:       ext.Members[spec.procedureSlot+i].ObjectID,
			Number:         support.number,
			InternalOwner:  catalog.FamilyMemberInternalOwner(view, class.Method, class.Family, class.InputType, class.InputType, support.number, true, class),
			CatalogVisible: true,
		}); err != nil {
			return err
		}
	}
	return nil
}
