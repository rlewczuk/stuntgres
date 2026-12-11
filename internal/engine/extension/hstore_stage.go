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

// Stage publishes the bounded hstore manifest through the shared atomic stage.
func (p *hstoreProvider) Stage(stage Stage, ext *catalog.Extension, owner authorization.PrincipalRef) error {
	ext.Members = make([]ids.ObjectAddress, HstoreMemberCount)
	for i := range ext.Members {
		class := hstoreMemberClass(i)
		oid, err := stage.AllocateOID()
		if err != nil {
			return err
		}
		ext.Members[i] = ids.ObjectAddress{ClassID: class, ObjectID: oid}
	}
	typ, err := stageHstoreType(stage, ext, owner, HstoreTypeSlot, "hstore", sqltype.Hstore)
	if err != nil {
		return err
	}
	key, err := stageHstoreType(stage, ext, owner, HstoreGistKeyTypeSlot, "ghstore", sqltype.Ghstore)
	if err != nil {
		return err
	}
	for _, recipes := range [2][]hstoreRoutine{hstoreRoutines[:], hstoreIndexRoutines[:]} {
		for _, recipe := range recipes {
			if err := p.stageHstoreRoutine(stage, ext, owner, recipe, typ.ID(), key.ID()); err != nil {
				return err
			}
		}
	}
	for _, recipe := range hstoreOperators {
		revision, err := stage.Revision()
		if err != nil {
			return err
		}
		left, right := recipe.operands(typ.ID())
		op := &catalog.Operator{
			ObjectAddress:   ext.Members[recipe.slot],
			ObjectNamespace: ext.TargetNamespace,
			Extension:       ext.Address(),
			ObjectRevision:  revision,
			ObjectName:      recipe.name,
			Owner:           owner,
			Left:            left,
			Right:           right,
			Result:          recipe.resultOID(typ.ID()),
			Function:        ext.Members[recipe.procedure].ObjectID,
			Commutator:      recipe.commutatorOID(ext),
			Restriction:     recipe.restriction,
			Join:            recipe.join,
		}
		if err := stage.Create(op); err != nil {
			return err
		}
	}
	revision, err := stage.Revision()
	if err != nil {
		return err
	}
	if err := stage.Create(
		&catalog.Cast{
			OID:            ext.Members[HstoreJSONBCastSlot].ObjectID,
			ObjectRevision: revision,
			Source:         typ.ID(),
			Target:         sqltype.JSONB,
			Function:       ext.Members[HstoreJSONBProcedureSlot],
			Context:        "e",
			Method:         "f",
			Extension:      ext.Address(),
		},
	); err != nil {
		return err
	}
	if err := p.stageComparisons(stage, ext, owner, typ); err != nil {
		return err
	}
	return stageHstoreSearchClasses(stage, ext, owner, ids.OID(typ.ID()), ids.OID(key.ID()))
}

func stageHstoreType(
	stage Stage,
	ext *catalog.Extension,
	owner authorization.PrincipalRef,
	slot int,
	name string,
	constructor func(sqltype.ID, string, string) (*sqltype.Descriptor, error),
) (*sqltype.Descriptor, error) {
	available, err := stage.DisplaceAssociatedArray(ext.TargetNamespace, name)
	if err != nil {
		return nil, err
	}
	if !available || catalog.RelationTypeNameOccupied(stage.Read(), ext.TargetNamespace, name) {
		return nil, sqlstate.New("42710", fmt.Sprintf(`type "%s" already exists`, name))
	}
	ns := stage.Read().Get(ext.TargetNamespace).Name()
	typ, err := constructor(sqltype.ID(ext.Members[slot].ObjectID), name, catalog.DependencyIdentifier(ns)+"."+name)
	if err != nil {
		return nil, err
	}
	arrayOID, err := stage.AllocateOID()
	if err != nil {
		return nil, err
	}
	array, err := sqltype.Array(sqltype.ID(arrayOID), stage.AssociatedArrayName(ext.TargetNamespace, name), typ)
	if err != nil {
		return nil, err
	}
	revision, err := stage.Revision()
	if err != nil {
		return nil, err
	}
	acl, synthetic := stage.CreationTypeACL(owner, ext.TargetNamespace)
	if err := stage.Create(&catalog.Type{
		SQLType:             typ,
		ObjectNamespace:     ext.TargetNamespace,
		Extension:           ext.Address(),
		ObjectRevision:      revision,
		Owner:               owner,
		ACL:                 acl,
		ACLSyntheticDefault: synthetic,
		Array:               array.ID(),
	}); err != nil {
		return nil, err
	}
	if err := stage.Create(&catalog.Type{
		SQLType:             array,
		ObjectNamespace:     ext.TargetNamespace,
		ObjectRevision:      revision,
		Owner:               owner,
		ACL:                 authorization.DefaultBaseline(owner, authorization.DefaultTypes, false),
		ACLSyntheticDefault: true,
	}); err != nil {
		return nil, err
	}
	return typ, nil
}

func (p *hstoreProvider) stageHstoreRoutine(stage Stage, ext *catalog.Extension, owner authorization.PrincipalRef, recipe hstoreRoutine, base, key sqltype.ID) error {
	revision, err := stage.Revision()
	if err != nil {
		return err
	}
	signature, result := recipe.declaration(base, key)
	proc := &catalog.Procedure{
		ObjectAddress:   ext.Members[recipe.slot],
		ObjectNamespace: ext.TargetNamespace,
		Extension:       ext.Address(),
		ObjectRevision:  revision,
		ObjectName:      recipe.name,
		Signature:       signature,
		RoutineKind:     catalog.FunctionRoutine,
		Owner:           owner,
		Result:          result,
		Volatility:      expr.Immutable,
		Strict:          recipe.strict,
		Display:         catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: recipe.symbol, Binary: "$libdir/hstore", HasBinary: true},
		Implementation:  p,
		Installed:       hstoreRoutineDeclaration(recipe.slot),
	}
	if stage.LookupName(catalog.DescriptorNameKey(proc)) != (ids.ObjectAddress{}) {
		return sqlstate.New("42723", fmt.Sprintf(`function "%s" already exists with same argument types`, recipe.name))
	}
	return stage.Create(proc)
}
