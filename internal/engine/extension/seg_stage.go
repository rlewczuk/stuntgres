package extension

import (
	"fmt"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// Stage installs seg, its scalar routines/operators and its GiST class.
// The generated array identity still follows I/O and precedes predicates;
// it does not occupy a sealed declaration slot.
func (p *SegProvider) Stage(stage Stage, ext *catalog.Extension, owner authorization.PrincipalRef) error {
	available, err := stage.DisplaceAssociatedArray(ext.TargetNamespace, "seg")
	if err != nil {
		return err
	}
	if !available || catalog.RelationTypeNameOccupied(stage.Read(), ext.TargetNamespace, "seg") {
		return &sqlstate.Error{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42710", Message: `type "seg" already exists`, Context: segTypeContext}
	}
	familyKey := catalog.FamilyNameKey(ext.TargetNamespace, segGiSTMethodOID, segGiSTClassName)
	family := stage.LookupName(familyKey)
	count := SegMemberCount
	if family != (ids.ObjectAddress{}) {
		count = segReusedFamilyMemberCount
	}
	ext.Members = make([]ids.ObjectAddress, count)
	var arrayOID ids.OID
	for i := range ext.Members {
		if i == segIntervalProcedureStart {
			arrayOID, err = stage.AllocateOID()
			if err != nil {
				return err
			}
		}
		class := ids.ProcedureClassID
		switch {
		case i == 0:
			class = ids.TypeClassID
		case i >= segIntervalOperatorStart && i < segGiSTProcedureStart:
			class = ids.OperatorClassID
		case i == count-1:
			class = ids.OperatorClassCatalogID
		case i == segGiSTFamilySlot:
			class = ids.OperatorFamilyClassID
		}
		oid, err := stage.AllocateOID()
		if err != nil {
			return err
		}
		ext.Members[i] = ids.ObjectAddress{ClassID: class, ObjectID: oid}
	}
	ns := stage.Read().Get(ext.TargetNamespace).Name()
	typ, err := sqltype.Seg(sqltype.ID(ext.Members[0].ObjectID), "seg", catalog.DependencyIdentifier(ns)+".seg")
	if err != nil {
		return err
	}
	array := sqltype.LookupArray(sqltype.ID(arrayOID), stage.AssociatedArrayName(ext.TargetNamespace, typ.Name()), typ)
	revision, err := stage.Revision()
	if err != nil {
		return err
	}
	acl, synthetic := stage.CreationTypeACL(owner, ext.TargetNamespace)
	if err := stage.Create(
		&catalog.Type{
			SQLType:             typ,
			ObjectNamespace:     ext.TargetNamespace,
			Extension:           ext.Address(),
			ObjectRevision:      revision,
			Owner:               owner,
			ACL:                 acl,
			ACLSyntheticDefault: synthetic,
			Array:               array.ID(),
		},
	); err != nil {
		return err
	}
	if err := stage.Create(
		&catalog.Type{
			SQLType:             array,
			ObjectNamespace:     ext.TargetNamespace,
			ObjectRevision:      revision,
			Owner:               owner,
			ACL:                 authorization.DefaultBaseline(owner, authorization.DefaultTypes, false),
			ACLSyntheticDefault: true,
		},
	); err != nil {
		return err
	}
	for i := range 2 {
		revision, err := stage.Revision()
		if err != nil {
			return err
		}
		name, signature, result := "seg_in", catalog.ProcedureSignature("2275"), ids.OID(typ.ID())
		if i == 1 {
			name, signature, result = "seg_out", segSignature(typ.ID()), 2275
		}
		proc := &catalog.Procedure{
			ObjectAddress:   ext.Members[i+1],
			ObjectNamespace: ext.TargetNamespace,
			Extension:       ext.Address(),
			ObjectRevision:  revision,
			ObjectName:      name,
			Signature:       signature,
			RoutineKind:     catalog.FunctionRoutine,
			Owner:           owner,
			Result:          result,
			Volatility:      expr.Immutable,
			Strict:          true,
			Display:         catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: [2]string{"seg_in", "seg_out"}[i]},
			Implementation:  p,
		}
		proc.Display.Binary, proc.Display.HasBinary = "$libdir/seg", true
		if stage.LookupName(catalog.DescriptorNameKey(proc)) != (ids.ObjectAddress{}) {
			err := sqlstate.New("42723", fmt.Sprintf(`function "%s" already exists with same argument types`, name))
			if i == 0 {
				err.Context = segInputContext
			} else {
				err.Context = "SQL statement \"CREATE FUNCTION seg_out(seg)\nRETURNS cstring\nAS '$libdir/seg'\nLANGUAGE C STRICT IMMUTABLE PARALLEL SAFE\"\nextension script file \"seg--1.1.sql\", near line 16"
			}
			return err
		}
		if err := stage.Create(proc); err != nil {
			return err
		}
	}
	if err := p.stageInterval(stage, ext, owner, typ); err != nil {
		return err
	}
	return p.stageGiST(stage, ext, owner, ext.Members[0].ObjectID, family)
}
