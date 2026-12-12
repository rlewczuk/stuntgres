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
	segGiSTMethodOID         ids.OID    = 783
	segGiSTInternal          sqltype.ID = 2281
	segGiSTClassName                    = "gist_seg_ops"
	segGiSTProcedureStart               = 19
	segGiSTFamilySlot                   = segGiSTProcedureStart + len(segGiSTSupports)
	segGiSTClassSlot                    = segGiSTFamilySlot + 1
	segGiSTFamilyMemberCount            = len(segGiSTOperatorSlots) + len(segGiSTSupports)
	segGiSTSignatureSize                = 5*11 - 1 // Five uint32 OIDs with separating commas.
)

// The formal signatures are independent of the (seg,seg) pg_amproc key.
// A zero type in the formals or result denotes the installation's seg type.
type segGiSTSupportSpec struct {
	number int16
	name   string
	args   [5]sqltype.ID
	arity  int
	result sqltype.ID
}

var segGiSTSupports = [...]segGiSTSupportSpec{
	{1, "gseg_consistent", [5]sqltype.ID{segGiSTInternal, 0, sqltype.Int2, sqltype.Oid, segGiSTInternal}, 5, sqltype.Bool},
	{2, "gseg_union", [5]sqltype.ID{segGiSTInternal, segGiSTInternal}, 2, 0},
	{5, "gseg_penalty", [5]sqltype.ID{segGiSTInternal, segGiSTInternal, segGiSTInternal}, 3, segGiSTInternal},
	{6, "gseg_picksplit", [5]sqltype.ID{segGiSTInternal, segGiSTInternal}, 2, segGiSTInternal},
	{7, "gseg_same", [5]sqltype.ID{0, 0, segGiSTInternal}, 3, segGiSTInternal},
}

// Indexed by strategy minus one; the scalar inventory has a different order.
var segGiSTOperatorSlots = [...]int{
	segIntervalOperatorStart,     // <<
	segIntervalOperatorStart + 2, // &<
	segIntervalOperatorStart + 5, // &&
	segIntervalOperatorStart + 3, // &>
	segIntervalOperatorStart + 1, // >>
	segIntervalOperatorStart + 4, // =
	segIntervalOperatorStart + 6, // @>
	segIntervalOperatorStart + 7, // <@
}

var segGiSTSupportDeclaration = catalog.InstalledRoutineDeclaration{Parallel: 's'}

func (s segGiSTSupportSpec) appendSignature(buf []byte, seg ids.OID) []byte {
	for i := range s.arity {
		if i != 0 {
			buf = append(buf, ',')
		}
		arg := ids.OID(s.args[i])
		if arg == 0 {
			arg = seg
		}
		buf = strconv.AppendUint(buf, uint64(arg), 10)
	}
	return buf
}

func (s segGiSTSupportSpec) resultOID(seg ids.OID) ids.OID {
	if s.result == 0 {
		return seg
	}
	return ids.OID(s.result)
}

func (p *SegProvider) stageGiST(stage Stage, ext *catalog.Extension, owner authorization.PrincipalRef, seg ids.OID, familyAddress ids.ObjectAddress) error {
	var signature [segGiSTSignatureSize]byte
	for i, spec := range segGiSTSupports {
		revision, err := stage.Revision()
		if err != nil {
			return err
		}
		proc := &catalog.Procedure{
			ObjectAddress:   ext.Members[segGiSTProcedureStart+i],
			ObjectNamespace: ext.TargetNamespace,
			Extension:       ext.Address(),
			ObjectRevision:  revision,
			ObjectName:      spec.name,
			Signature:       catalog.ProcedureSignature(spec.appendSignature(signature[:0], seg)),
			RoutineKind:     catalog.FunctionRoutine,
			Owner:           owner,
			Result:          spec.resultOID(seg),
			Volatility:      expr.Immutable,
			Strict:          true,
			Display:         catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: spec.name, Binary: "$libdir/seg", HasBinary: true},
			Installed:       segGiSTSupportDeclaration,
			Implementation:  p,
		}
		if stage.LookupName(catalog.DescriptorNameKey(proc)) != (ids.ObjectAddress{}) {
			return sqlstate.New("42723", fmt.Sprintf(`function "%s" already exists with same argument types`, spec.name))
		}
		if err := stage.Create(proc); err != nil {
			return err
		}
	}
	if familyAddress == (ids.ObjectAddress{}) {
		revision, err := stage.Revision()
		if err != nil {
			return err
		}
		familyAddress = ext.Members[segGiSTFamilySlot]
		if err := stage.Create(&catalog.OperatorFamily{
			ObjectAddress:   familyAddress,
			ObjectNamespace: ext.TargetNamespace,
			Extension:       ext.Address(),
			ObjectRevision:  revision,
			ObjectName:      segGiSTClassName,
			Method:          segGiSTMethodOID,
			Owner:           owner,
		}); err != nil {
			return err
		}
	} else {
		family, ok := stage.CurrentRead().OperatorFamily(familyAddress)
		if !ok || family.Origin != nil || catalog.OperatorFamilySeeded(family) || family.Namespace() != ext.TargetNamespace ||
			family.Method != segGiSTMethodOID || family.Name() != segGiSTClassName {
			return sqlstate.New("42710", `operator family "gist_seg_ops" for access method "gist" already exists`)
		}
	}
	if stage.LookupName(catalog.ClassNameKey(ext.TargetNamespace, segGiSTMethodOID, segGiSTClassName)) != (ids.ObjectAddress{}) {
		return sqlstate.New("42710", `operator class "gist_seg_ops" for access method "gist" already exists`)
	}
	revision, err := stage.Revision()
	if err != nil {
		return err
	}
	class := &catalog.OperatorClass{
		ObjectAddress:   ext.Members[len(ext.Members)-1],
		ObjectNamespace: ext.TargetNamespace,
		Extension:       ext.Address(),
		ObjectRevision:  revision,
		ObjectName:      segGiSTClassName,
		Owner:           owner,
		Method:          segGiSTMethodOID,
		Family:          familyAddress.ObjectID,
		InputType:       seg,
		Default:         true,
	}
	if err := stage.Create(class); err != nil {
		return err
	}
	return stageSegGiSTMembers(stage, ext, class)
}

func stageSegGiSTMembers(stage Stage, ext *catalog.Extension, class *catalog.OperatorClass) error {
	view := stage.CurrentRead()
	seg := class.InputType
	for i, slot := range segGiSTOperatorSlots {
		oid, err := stage.AllocateOID()
		if err != nil {
			return err
		}
		revision, err := stage.Revision()
		if err != nil {
			return err
		}
		number := int16(i + 1)
		if err := stage.Create(&catalog.OperatorFamilyOperator{
			ObjectAddress:  ids.ObjectAddress{ClassID: ids.AccessMethodOperatorClassID, ObjectID: oid},
			ObjectRevision: revision,
			Family:         class.Family,
			Left:           seg,
			Right:          seg,
			Operator:       ext.Members[slot].ObjectID,
			Method:         class.Method,
			InternalOwner:  catalog.FamilyMemberInternalOwner(view, class.Method, class.Family, seg, seg, number, false, class),
			Number:         number,
			Purpose:        's',
		}); err != nil {
			return err
		}
	}
	for i, spec := range segGiSTSupports {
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
			Left:           seg,
			Right:          seg,
			Function:       ext.Members[segGiSTProcedureStart+i].ObjectID,
			InternalOwner:  catalog.FamilyMemberInternalOwner(view, class.Method, class.Family, seg, seg, spec.number, true, class),
			Number:         spec.number,
			CatalogVisible: true,
		}); err != nil {
			return err
		}
	}
	return nil
}
