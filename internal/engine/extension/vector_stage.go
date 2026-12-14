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

// Stage installs the three scalar triples and their generated array companions.
func (p *VectorProvider) Stage(stage Stage, ext *catalog.Extension, owner authorization.PrincipalRef) error {
	ext.Members = make([]ids.ObjectAddress, VectorMemberCount)
	for slot := range ext.Members {
		class := ids.ProcedureClassID
		if slot%3 == 0 {
			class = ids.TypeClassID
		}
		oid, err := stage.AllocateOID()
		if err != nil {
			return err
		}
		ext.Members[slot] = ids.ObjectAddress{ClassID: class, ObjectID: oid}
	}
	for _, recipe := range vectorRecipes {
		available, err := stage.DisplaceAssociatedArray(ext.TargetNamespace, recipe.name)
		if err != nil {
			return err
		}
		if !available || catalog.RelationTypeNameOccupied(stage.CurrentRead(), ext.TargetNamespace, recipe.name) {
			return &sqlstate.Error{
				Severity:            "ERROR",
				SeverityUnlocalized: "ERROR",
				Code:                "42710",
				Message:             fmt.Sprintf(`type "%s" already exists`, recipe.name),
				Context:             recipe.typeContext,
			}
		}
		namespace := stage.CurrentRead().Get(ext.TargetNamespace).Name()
		typ, err := recipe.constructor(sqltype.ID(ext.Members[recipe.slot].ObjectID), recipe.name, catalog.DependencyIdentifier(namespace)+"."+recipe.name)
		if err != nil {
			return err
		}
		arrayOID, err := stage.AllocateOID()
		if err != nil {
			return err
		}
		array, err := sqltype.Array(sqltype.ID(arrayOID), stage.AssociatedArrayName(ext.TargetNamespace, typ.Name()), typ)
		if err != nil {
			return err
		}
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
			name, signature, result := recipe.name+"_in", catalog.ProcedureSignature("2275"), ids.OID(typ.ID())
			context := recipe.inputContext
			if i == 1 {
				name, signature, result = recipe.name+"_out", VectorSignature(typ.ID()), 2275
				context = recipe.outputContext
			}
			proc := &catalog.Procedure{
				ObjectAddress:   ext.Members[recipe.slot+i+1],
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
				Display:         catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: name, Binary: "$libdir/vector", HasBinary: true},
				Implementation:  p,
			}
			if stage.LookupName(catalog.DescriptorNameKey(proc)) != (ids.ObjectAddress{}) {
				err := sqlstate.New("42723", fmt.Sprintf(`function "%s" already exists with same argument types`, name))
				err.Context = context
				return err
			}
			if err := stage.Create(proc); err != nil {
				return err
			}
		}
	}
	return nil
}
