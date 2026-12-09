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

const pgTrgmTypeContext = "SQL statement \"CREATE TYPE gtrgm (\n        INTERNALLENGTH = -1,\n        INPUT = gtrgm_in,\n        OUTPUT = gtrgm_out\n)\"\nextension script file \"pg_trgm--1.3.sql\", near line 122"

const pgTrgmGistClassContext = `SQL statement "CREATE OPERATOR CLASS gist_trgm_ops
FOR TYPE text USING gist
AS
        OPERATOR        1       % (text, text),
        FUNCTION        1       gtrgm_consistent (internal, text, smallint, oid, internal),
        FUNCTION        2       gtrgm_union (internal, internal),
        FUNCTION        3       gtrgm_compress (internal),
        FUNCTION        4       gtrgm_decompress (internal),
        FUNCTION        5       gtrgm_penalty (internal, internal, internal),
        FUNCTION        6       gtrgm_picksplit (internal, internal),
        FUNCTION        7       gtrgm_same (gtrgm, gtrgm, internal),
        STORAGE         gtrgm"
extension script file "pg_trgm--1.3.sql", near line 170`

const pgTrgmGinClassContext = `SQL statement "CREATE OPERATOR CLASS gin_trgm_ops
FOR TYPE text USING gin
AS
        OPERATOR        1       % (text, text),
        FUNCTION        1       btint4cmp (int4, int4),
        FUNCTION        2       gin_extract_value_trgm (text, internal),
        FUNCTION        3       gin_extract_query_trgm (text, internal, int2, internal, internal, internal, internal),
        FUNCTION        4       gin_trgm_consistent (internal, int2, text, int4, internal, internal, internal, internal),
        STORAGE         int4"
extension script file "pg_trgm--1.3.sql", near line 223`

func (p *pgTrgmProvider) stageBaseIndexes(stage Stage, ext *catalog.Extension, owner authorization.PrincipalRef) error {
	if err := stagePgTrgmKeyType(stage, ext, owner); err != nil {
		return err
	}
	for slot := PgTrgmGtrgmInputSlot; slot <= pgTrgmGistSame; slot++ {
		if err := p.stageIndexProcedure(stage, ext, owner, slot); err != nil {
			return err
		}
	}
	if err := stagePgTrgmClass(stage, ext, owner, &pgTrgmGist); err != nil {
		return err
	}
	for number := int16(1); number <= 8; number++ {
		if err := stagePgTrgmStrategy(stage, ext, &pgTrgmGist, number); err != nil {
			return err
		}
		if err := stagePgTrgmSupport(stage, ext, &pgTrgmGist, number); err != nil {
			return err
		}
	}
	for slot := pgTrgmGinExtractValue; slot <= pgTrgmGinConsistent; slot++ {
		if err := p.stageIndexProcedure(stage, ext, owner, slot); err != nil {
			return err
		}
	}
	if err := stagePgTrgmClass(stage, ext, owner, &pgTrgmGin); err != nil {
		return err
	}
	for _, number := range [...]int16{1, 3, 4, 5, 6} {
		if err := stagePgTrgmStrategy(stage, ext, &pgTrgmGin, number); err != nil {
			return err
		}
	}
	for number := int16(1); number <= 4; number++ {
		if err := stagePgTrgmSupport(stage, ext, &pgTrgmGin, number); err != nil {
			return err
		}
	}
	if err := p.stageIndexProcedure(stage, ext, owner, pgTrgmGinTriconsistent); err != nil {
		return err
	}
	if err := stagePgTrgmStrategy(stage, ext, &pgTrgmGin, 7); err != nil {
		return err
	}
	return stagePgTrgmSupport(stage, ext, &pgTrgmGin, 6)
}

func stagePgTrgmKeyType(stage Stage, ext *catalog.Extension, owner authorization.PrincipalRef) error {
	const name = "gtrgm"
	ns := ext.TargetNamespace
	available, err := stage.DisplaceAssociatedArray(ns, name)
	if err != nil {
		return err
	}
	if !available || catalog.RelationTypeNameOccupied(stage.CurrentRead(), ns, name) {
		return &sqlstate.Error{
			Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42710",
			Message: `type "gtrgm" already exists`, Context: pgTrgmTypeContext,
		}
	}
	typ, err := sqltype.Gtrgm(sqltype.ID(ext.Members[PgTrgmGtrgmTypeSlot].ObjectID), name, catalog.DependencyIdentifier(stage.CurrentRead().Get(ns).Name())+"."+name)
	if err != nil {
		return err
	}
	oid, err := stage.AllocateOID()
	if err != nil {
		return err
	}
	array := sqltype.LookupArray(sqltype.ID(oid), stage.AssociatedArrayName(ns, name), typ)
	revision, err := stage.Revision()
	if err != nil {
		return err
	}
	acl, synthetic := stage.CreationTypeACL(owner, ns)
	if err := stage.Create(&catalog.Type{
		SQLType: typ, ObjectNamespace: ns, ObjectRevision: revision, Extension: ext.Address(),
		Owner: owner, ACL: acl, ACLSyntheticDefault: synthetic, Array: array.ID(),
	}); err != nil {
		return err
	}
	return stage.Create(&catalog.Type{
		SQLType: array, ObjectNamespace: ns, ObjectRevision: revision, Owner: owner,
		ACL: authorization.DefaultBaseline(owner, authorization.DefaultTypes, false), ACLSyntheticDefault: true,
	})
}

func (p *pgTrgmProvider) stageIndexProcedure(stage Stage, ext *catalog.Extension, owner authorization.PrincipalRef, slot int) error {
	spec, ok := pgTrgmIndexProcedureAt(slot)
	if !ok {
		return InvalidProviderDescriptor()
	}
	spec = spec.withKeyType(slot, ext.Members[PgTrgmGtrgmTypeSlot].ObjectID)
	revision, err := stage.Revision()
	if err != nil {
		return err
	}
	d := &catalog.Procedure{
		ObjectAddress: ext.Members[slot], ObjectNamespace: ext.TargetNamespace, ObjectRevision: revision, ObjectName: spec.name,
		Extension: ext.Address(), Owner: owner, Signature: spec.signature, Result: spec.result,
		ACL:         stage.CreationRoutineACL(owner, ext.TargetNamespace),
		RoutineKind: catalog.FunctionRoutine, Volatility: expr.Immutable, Strict: slot != pgTrgmGistOptions, Implementation: p,
		Installed: catalog.InstalledRoutineDeclaration{Parallel: 's'}, Display: pgTrgmRoutineDisplay(spec.name),
	}
	if stage.LookupName(catalog.DescriptorNameKey(d)) != (ids.ObjectAddress{}) {
		err := sqlstate.New("42723", fmt.Sprintf("function %q already exists with same argument types", spec.name))
		switch slot {
		case PgTrgmGtrgmInputSlot:
			err.Context = "SQL statement \"CREATE FUNCTION gtrgm_in(cstring)\nRETURNS gtrgm\nAS '$libdir/pg_trgm'\nLANGUAGE C STRICT IMMUTABLE PARALLEL SAFE\"\nextension script file \"pg_trgm--1.3.sql\", near line 112"
		case PgTrgmGtrgmOutputSlot:
			err.Context = "SQL statement \"CREATE FUNCTION gtrgm_out(gtrgm)\nRETURNS cstring\nAS '$libdir/pg_trgm'\nLANGUAGE C STRICT IMMUTABLE PARALLEL SAFE\"\nextension script file \"pg_trgm--1.3.sql\", near line 117"
		}
		return err
	}
	return stage.Create(d)
}

func stagePgTrgmClass(stage Stage, ext *catalog.Extension, owner authorization.PrincipalRef, spec *pgTrgmClassRecipe) error {
	revision, err := stage.Revision()
	if err != nil {
		return err
	}
	family := &catalog.OperatorFamily{
		ObjectAddress: ext.Members[spec.familySlot], ObjectNamespace: ext.TargetNamespace, ObjectRevision: revision, ObjectName: spec.name,
		Extension: ext.Address(), Owner: owner, Method: spec.method,
	}
	class := &catalog.OperatorClass{
		ObjectAddress: ext.Members[spec.classSlot], ObjectNamespace: ext.TargetNamespace, ObjectName: spec.name,
		Extension: ext.Address(), Owner: owner, Method: spec.method, Family: family.Address().ObjectID,
		InputType: pgTrgmText, StorageType: spec.storage(ext.Members),
	}
	method, ok := stage.Read().AccessMethod(spec.method)
	if !ok || method.Native != spec.native {
		return InvalidProviderDescriptor()
	}
	if stage.LookupName(catalog.DescriptorNameKey(class)) != (ids.ObjectAddress{}) {
		err := sqlstate.New("42710", fmt.Sprintf(`operator class %q for access method %q already exists`, spec.name, method.Name()))
		if spec.native == catalog.GistAccessMethod {
			err.Context = pgTrgmGistClassContext
		} else {
			err.Context = pgTrgmGinClassContext
		}
		return err
	}
	if stage.LookupName(catalog.DescriptorNameKey(family)) != (ids.ObjectAddress{}) {
		return sqlstate.New("42710", fmt.Sprintf(`operator family %q for access method %q already exists`, spec.name, method.Name()))
	}
	if err := stage.Create(family); err != nil {
		return err
	}
	class.ObjectRevision, err = stage.Revision()
	if err != nil {
		return err
	}
	return stage.Create(class)
}

func stagePgTrgmStrategy(stage Stage, ext *catalog.Extension, spec *pgTrgmClassRecipe, number int16) error {
	oid, err := stage.AllocateOID()
	if err != nil {
		return err
	}
	revision, err := stage.Revision()
	if err != nil {
		return err
	}
	r := pgTrgmStrategies[number]
	return stage.Create(&catalog.OperatorFamilyOperator{
		ObjectAddress: ids.ObjectAddress{ClassID: ids.AccessMethodOperatorClassID, ObjectID: oid}, ObjectRevision: revision,
		Family: ext.Members[spec.familySlot].ObjectID, Left: pgTrgmText, Right: pgTrgmText, Method: spec.method,
		Operator: r.operator(ext.Members), Number: number, Purpose: r.purpose, SortFamily: r.sortFamily(),
	})
}

func stagePgTrgmSupport(stage Stage, ext *catalog.Extension, spec *pgTrgmClassRecipe, number int16) error {
	oid, err := stage.AllocateOID()
	if err != nil {
		return err
	}
	revision, err := stage.Revision()
	if err != nil {
		return err
	}
	r := spec.support[number]
	return stage.Create(&catalog.OperatorFamilySupport{
		ObjectAddress: ids.ObjectAddress{ClassID: ids.AccessMethodProcedureClassID, ObjectID: oid}, ObjectRevision: revision,
		Family: ext.Members[spec.familySlot].ObjectID, Left: pgTrgmText, Right: pgTrgmText,
		Function: r.function(ext.Members), InternalOwner: r.owner(ext.Members[spec.classSlot]), Number: number, CatalogVisible: true,
	})
}
