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
	LtreeGiSTStorageTypeSlot   = LtreeLtxtqueryMemberEnd
	LtreeGiSTStorageInputSlot  = LtreeGiSTStorageTypeSlot + 1
	LtreeGiSTStorageOutputSlot = LtreeGiSTStorageTypeSlot + 2
	LtreeGiSTStorageArraySlot  = LtreeGiSTStorageTypeSlot + 3

	// Support declarations 1 through 7 are contiguous, followed by slot 10.
	ltreeGiSTConsistentSlot = LtreeGiSTStorageArraySlot + 1
	LtreeGiSTDecompressSlot = ltreeGiSTConsistentSlot + 3
	ltreeGiSTOptionsSlot    = ltreeGiSTConsistentSlot + 7
	LtreeGiSTFamilySlot     = ltreeGiSTOptionsSlot + 1
	LtreeGiSTClassSlot      = LtreeGiSTFamilySlot + 1
	LtreeMemberCount        = LtreeGiSTClassSlot + 1
)

const (
	ltreeGiSTMethodOID    = 783
	ltreeGiSTClassName    = "gist_ltree_ops"
	ltreeGiSTTypeName     = "ltree_gist"
	ltreeGiSTTypeContext  = "SQL statement \"CREATE TYPE ltree_gist (\n\tinternallength = -1,\n\tinput = ltree_gist_in,\n\toutput = ltree_gist_out,\n\tstorage = plain\n)\"\nextension script file \"ltree--1.1.sql\", near line 491"
	ltreeGiSTInputContext = "SQL statement \"CREATE FUNCTION ltree_gist_in(cstring)\nRETURNS ltree_gist\nAS '$libdir/ltree'\nLANGUAGE C STRICT IMMUTABLE PARALLEL SAFE\"\nextension script file \"ltree--1.1.sql\", near line 481"
)

// The formals are independent of a support row's associated (ltree,ltree)
// pair. Negative roles are the installation's two nominal types, not OIDs.
type ltreeGiSTFormal int

const (
	ltreeGiSTInput         ltreeGiSTFormal = -1
	ltreeGiSTStorage       ltreeGiSTFormal = -2
	ltreeGiSTInternal      ltreeGiSTFormal = 2281
	ltreeGiSTCString       ltreeGiSTFormal = 2275
	ltreeGiSTSignatureSize                 = 5*11 - 1 // maximum five uint32 OIDs and four commas
)

func (f ltreeGiSTFormal) oid(input, storage ids.OID) ids.OID {
	switch f {
	case ltreeGiSTInput:
		return input
	case ltreeGiSTStorage:
		return storage
	default:
		return ids.OID(f)
	}
}

type ltreeGiSTProcedureSpec struct {
	name   string
	args   []ltreeGiSTFormal
	result ltreeGiSTFormal
}

var ltreeGiSTCodecs = [...]ltreeGiSTProcedureSpec{
	{"ltree_gist_in", []ltreeGiSTFormal{ltreeGiSTCString}, ltreeGiSTStorage},
	{"ltree_gist_out", []ltreeGiSTFormal{ltreeGiSTStorage}, ltreeGiSTCString},
}

var ltreeGiSTSupports = [...]struct {
	ltreeGiSTProcedureSpec
	number int16
	hard   bool
}{
	{ltreeGiSTProcedureSpec{"ltree_consistent", []ltreeGiSTFormal{ltreeGiSTInternal, ltreeGiSTInput, 21, 26, ltreeGiSTInternal}, 16}, 1, true},
	{ltreeGiSTProcedureSpec{"ltree_union", []ltreeGiSTFormal{ltreeGiSTInternal, ltreeGiSTInternal}, ltreeGiSTStorage}, 2, true},
	{ltreeGiSTProcedureSpec{"ltree_compress", []ltreeGiSTFormal{ltreeGiSTInternal}, ltreeGiSTInternal}, 3, false},
	{ltreeGiSTProcedureSpec{"ltree_decompress", []ltreeGiSTFormal{ltreeGiSTInternal}, ltreeGiSTInternal}, 4, false},
	{ltreeGiSTProcedureSpec{"ltree_penalty", []ltreeGiSTFormal{ltreeGiSTInternal, ltreeGiSTInternal, ltreeGiSTInternal}, ltreeGiSTInternal}, 5, true},
	{ltreeGiSTProcedureSpec{"ltree_picksplit", []ltreeGiSTFormal{ltreeGiSTInternal, ltreeGiSTInternal}, ltreeGiSTInternal}, 6, true},
	{ltreeGiSTProcedureSpec{"ltree_same", []ltreeGiSTFormal{ltreeGiSTStorage, ltreeGiSTStorage, ltreeGiSTInternal}, ltreeGiSTInternal}, 7, true},
	{ltreeGiSTProcedureSpec{"ltree_gist_options", []ltreeGiSTFormal{ltreeGiSTInternal}, 2278}, 10, false},
}

func (s ltreeGiSTProcedureSpec) display() catalog.RoutineDisplay {
	return catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: s.name, Binary: "$libdir/ltree", HasBinary: true}
}

func (s ltreeGiSTProcedureSpec) appendSignature(buf []byte, input, storage ids.OID) []byte {
	for i, formal := range s.args {
		if i != 0 {
			buf = append(buf, ',')
		}
		buf = strconv.AppendUint(buf, uint64(formal.oid(input, storage)), 10)
	}
	return buf
}

var ltreeGiSTRoutineDeclaration = catalog.InstalledRoutineDeclaration{Parallel: 's'}

type ltreeGiSTOperand int

const (
	ltreeGiSTPath ltreeGiSTOperand = iota
	ltreeGiSTQuery
	ltreeGiSTTextQuery
	ltreeGiSTQueryArray
)

var ltreeGiSTStrategies = [...]struct {
	number       int16
	operatorSlot int
	left, right  ltreeGiSTOperand
}{
	{1, LtreeComparisonOperatorStart + 2, ltreeGiSTPath, ltreeGiSTPath},
	{2, LtreeComparisonOperatorStart + 3, ltreeGiSTPath, ltreeGiSTPath},
	{3, LtreeComparisonOperatorStart, ltreeGiSTPath, ltreeGiSTPath},
	{4, LtreeComparisonOperatorStart + 5, ltreeGiSTPath, ltreeGiSTPath},
	{5, LtreeComparisonOperatorStart + 4, ltreeGiSTPath, ltreeGiSTPath},
	{10, LtreeHierarchyOperatorStart, ltreeGiSTPath, ltreeGiSTPath},
	{11, LtreeHierarchyOperatorStart + 1, ltreeGiSTPath, ltreeGiSTPath},
	{12, LtreeLqueryOperatorStart, ltreeGiSTPath, ltreeGiSTQuery},
	{13, LtreeLqueryOperatorStart + 1, ltreeGiSTQuery, ltreeGiSTPath},
	{14, LtreeLtxtqueryOperatorStart, ltreeGiSTPath, ltreeGiSTTextQuery},
	{15, LtreeLtxtqueryOperatorStart + 1, ltreeGiSTTextQuery, ltreeGiSTPath},
	{16, LtreeArrayOperatorStart + 6, ltreeGiSTPath, ltreeGiSTQueryArray}, // ?(ltree,lquery[])
	{17, LtreeArrayOperatorStart + 7, ltreeGiSTQueryArray, ltreeGiSTPath}, // ?(lquery[],ltree)
}

func stageLtreeGiSTStorage(stage Stage, ext *catalog.Extension, owner authorization.PrincipalRef) error {
	ns := ext.TargetNamespace
	available, err := stage.DisplaceAssociatedArray(ns, ltreeGiSTTypeName)
	if err != nil {
		return err
	}
	if !available || catalog.RelationTypeNameOccupied(stage.Read(), ns, ltreeGiSTTypeName) {
		err := sqlstate.New("42710", `type "ltree_gist" already exists`)
		err.Context = ltreeGiSTTypeContext
		return err
	}
	base, err := sqltype.LtreeGiST(sqltype.ID(ext.Members[LtreeGiSTStorageTypeSlot].ObjectID), ltreeGiSTTypeName,
		catalog.DependencyIdentifier(stage.Read().Get(ns).Name())+"."+ltreeGiSTTypeName)
	if err != nil {
		return err
	}
	array, err := sqltype.Array(sqltype.ID(ext.Members[LtreeGiSTStorageArraySlot].ObjectID), stage.AssociatedArrayName(ns, base.Name()), base)
	if err != nil {
		return err
	}
	revision, err := stage.Revision()
	if err != nil {
		return err
	}
	acl, synthetic := stage.CreationTypeACL(owner, ns)
	if err := stage.Create(&catalog.Type{
		SQLType: base, ObjectNamespace: ns, Extension: ext.Address(), ObjectRevision: revision,
		Owner: owner, ACL: acl, ACLSyntheticDefault: synthetic, Array: array.ID(),
	}); err != nil {
		return err
	}
	return stage.Create(&catalog.Type{
		SQLType: array, ObjectNamespace: ns, Extension: ext.Address(), ObjectRevision: revision,
		Owner: owner, ACL: authorization.DefaultBaseline(owner, authorization.DefaultTypes, false), ACLSyntheticDefault: true,
	})
}

func (p *ltreeProvider) stageGiSTProcedure(stage Stage, ext *catalog.Extension, owner authorization.PrincipalRef, slot int, spec ltreeGiSTProcedureSpec, input, storage ids.OID) error {
	revision, err := stage.Revision()
	if err != nil {
		return err
	}
	var signature [ltreeGiSTSignatureSize]byte
	proc := &catalog.Procedure{
		ObjectAddress:   ext.Members[slot],
		ObjectNamespace: ext.TargetNamespace,
		Extension:       ext.Address(),
		ObjectRevision:  revision,
		ObjectName:      spec.name,
		Signature:       catalog.ProcedureSignature(spec.appendSignature(signature[:0], input, storage)),
		RoutineKind:     catalog.FunctionRoutine,
		Owner:           owner,
		Result:          spec.result.oid(input, storage),
		Volatility:      expr.Immutable,
		Strict:          slot != ltreeGiSTOptionsSlot,
		Display:         spec.display(),
		Installed:       ltreeGiSTRoutineDeclaration,
		Implementation:  p,
	}
	if stage.LookupName(catalog.DescriptorNameKey(proc)) != (ids.ObjectAddress{}) {
		err := sqlstate.New("42723", fmt.Sprintf(`function "%s" already exists with same argument types`, spec.name))
		if slot == LtreeGiSTStorageInputSlot {
			err.Context = ltreeGiSTInputContext
		}
		return err
	}
	return stage.Create(proc)
}

func (p *ltreeProvider) stageGiST(stage Stage, ext *catalog.Extension, owner authorization.PrincipalRef, operands [4]ids.OID) error {
	input, storage := operands[ltreeGiSTPath], ext.Members[LtreeGiSTStorageTypeSlot].ObjectID
	// The released script creates ltree_gist_in(cstring) before CREATE TYPE ltree_gist.
	// Preflight its signature collision inside the private stage before checking or displacing the type.
	var inputSignature [ltreeGiSTSignatureSize]byte
	inputKey := ids.NameKey{
		ClassID:   ids.ProcedureClassID,
		Namespace: ext.TargetNamespace,
		Name:      ltreeGiSTCodecs[0].name,
		Signature: string(ltreeGiSTCodecs[0].appendSignature(inputSignature[:0], input, storage)),
	}
	if stage.LookupName(inputKey) != (ids.ObjectAddress{}) {
		err := sqlstate.New("42723", fmt.Sprintf(`function "%s" already exists with same argument types`, ltreeGiSTCodecs[0].name))
		err.Context = ltreeGiSTInputContext
		return err
	}
	if err := stageLtreeGiSTStorage(stage, ext, owner); err != nil {
		return err
	}
	for i, spec := range ltreeGiSTCodecs {
		if err := p.stageGiSTProcedure(stage, ext, owner, LtreeGiSTStorageInputSlot+i, spec, input, storage); err != nil {
			return err
		}
	}
	for i, spec := range ltreeGiSTSupports {
		if err := p.stageGiSTProcedure(stage, ext, owner, ltreeGiSTConsistentSlot+i, spec.ltreeGiSTProcedureSpec, input, storage); err != nil {
			return err
		}
	}
	revision, err := stage.Revision()
	if err != nil {
		return err
	}
	family := &catalog.OperatorFamily{
		ObjectAddress: ext.Members[LtreeGiSTFamilySlot], ObjectNamespace: ext.TargetNamespace, Extension: ext.Address(),
		ObjectRevision: revision, ObjectName: ltreeGiSTClassName, Method: ltreeGiSTMethodOID, Owner: owner,
	}
	revision, err = stage.Revision()
	if err != nil {
		return err
	}
	class := &catalog.OperatorClass{
		ObjectAddress: ext.Members[LtreeGiSTClassSlot], ObjectNamespace: ext.TargetNamespace, Extension: ext.Address(),
		ObjectRevision: revision, ObjectName: ltreeGiSTClassName, Method: ltreeGiSTMethodOID, Owner: owner,
		Family: family.Address().ObjectID, InputType: input, StorageType: storage, Default: true,
	}
	if stage.LookupName(catalog.DescriptorNameKey(class)) != (ids.ObjectAddress{}) {
		return sqlstate.New("42710", `operator class "gist_ltree_ops" for access method "gist" already exists`)
	}
	if err := stage.Create(family); err != nil {
		return err
	}
	if err := stage.Create(class); err != nil {
		return err
	}
	for _, spec := range ltreeGiSTStrategies {
		oid, err := stage.AllocateOID()
		if err != nil {
			return err
		}
		revision, err := stage.Revision()
		if err != nil {
			return err
		}
		if err := stage.Create(&catalog.OperatorFamilyOperator{
			ObjectAddress: ids.ObjectAddress{ClassID: ids.AccessMethodOperatorClassID, ObjectID: oid}, ObjectRevision: revision,
			Family: class.Family, Left: operands[spec.left], Right: operands[spec.right], Operator: ext.Members[spec.operatorSlot].ObjectID,
			Method: ltreeGiSTMethodOID, Number: spec.number, Purpose: 's',
		}); err != nil {
			return err
		}
	}
	for i, spec := range ltreeGiSTSupports {
		oid, err := stage.AllocateOID()
		if err != nil {
			return err
		}
		revision, err := stage.Revision()
		if err != nil {
			return err
		}
		var internalOwner ids.ObjectAddress
		if spec.hard {
			internalOwner = class.Address()
		}
		if err := stage.Create(&catalog.OperatorFamilySupport{
			ObjectAddress: ids.ObjectAddress{ClassID: ids.AccessMethodProcedureClassID, ObjectID: oid}, ObjectRevision: revision,
			Family: class.Family, Left: input, Right: input, Function: ext.Members[ltreeGiSTConsistentSlot+i].ObjectID,
			InternalOwner: internalOwner, Number: spec.number, CatalogVisible: true,
		}); err != nil {
			return err
		}
	}
	return nil
}
