package extension

import (
	"fmt"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqlstate"
)

const intarrayGINClassContext = `SQL statement "CREATE OPERATOR CLASS gin__int_ops
FOR TYPE _int4 USING gin
AS
	OPERATOR	3	&&,
	OPERATOR	6	= (anyarray, anyarray),
	OPERATOR	7	@>,
	OPERATOR	8	<@,
	OPERATOR	13	@,
	OPERATOR	14	~,
	OPERATOR	20	@@ (_int4, query_int),
	FUNCTION	1	btint4cmp (int4, int4),
	FUNCTION	2	ginarrayextract (anyarray, internal, internal),
	FUNCTION	3	ginint4_queryextract (_int4, internal, int2, internal, internal, internal, internal),
	FUNCTION	4	ginint4_consistent (internal, int2, _int4, int4, internal, internal, internal, internal),
	STORAGE		int4"
extension script file "intarray--1.2.sql", near line 506`

func (p *intarrayProvider) stageGIN(stage Stage, ext *catalog.Extension, owner authorization.PrincipalRef, family ids.ObjectAddress) error {
	for i, spec := range intarrayGINRoutines {
		revision, err := stage.Revision()
		if err != nil {
			return err
		}
		proc := &catalog.Procedure{
			ObjectAddress:   ext.Members[IntarrayGINQueryExtractSlot+i],
			ObjectNamespace: ext.TargetNamespace,
			Extension:       ext.Address(),
			ObjectRevision:  revision,
			ObjectName:      spec.name,
			Owner:           owner,
			Signature:       spec.signature,
			Result:          spec.result,
			RoutineKind:     catalog.FunctionRoutine,
			Volatility:      expr.Immutable,
			Strict:          true,
			Installed:       catalog.InstalledRoutineDeclaration{Parallel: 's'},
			Display:         catalog.RoutineDisplay{Language: catalog.CRoutineLanguage, Source: spec.name, Binary: "$libdir/_int", HasBinary: true},
			Implementation:  p,
		}
		if stage.LookupName(catalog.DescriptorNameKey(proc)) != (ids.ObjectAddress{}) {
			return &sqlstate.Error{
				Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42723",
				Message: fmt.Sprintf(`function "%s" already exists with same argument types`, spec.name),
				Context: spec.context,
			}
		}
		proc.ACL = stage.CreationRoutineACL(owner, ext.TargetNamespace)
		if err := stage.Create(proc); err != nil {
			return err
		}
	}
	if stage.LookupName(catalog.ClassNameKey(ext.TargetNamespace, intarrayGINMethod, intarrayGINName)) != (ids.ObjectAddress{}) {
		return &sqlstate.Error{
			Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42710",
			Message: `operator class "gin__int_ops" for access method "gin" already exists`,
			Context: intarrayGINClassContext,
		}
	}
	fresh := family == (ids.ObjectAddress{})
	var incumbent catalog.Read
	if fresh {
		family = ext.Members[IntarrayGINFamilySlot]
		revision, err := stage.Revision()
		if err != nil {
			return err
		}
		if err := stage.Create(&catalog.OperatorFamily{
			ObjectAddress: family, ObjectNamespace: ext.TargetNamespace, ObjectRevision: revision, ObjectName: intarrayGINName,
			Extension: ext.Address(), Owner: owner, Method: intarrayGINMethod,
		}); err != nil {
			return err
		}
	} else {
		incumbent = stage.CurrentRead()
		bound, ok := incumbent.OperatorFamily(family)
		if !ok || bound.Method != intarrayGINMethod || bound.Namespace() != ext.TargetNamespace || bound.Name() != intarrayGINName {
			return InvalidProviderDescriptor()
		}
	}
	revision, err := stage.Revision()
	if err != nil {
		return err
	}
	class := &catalog.OperatorClass{
		ObjectAddress: ext.Members[IntarrayGINClassSlot], ObjectNamespace: ext.TargetNamespace, ObjectRevision: revision, ObjectName: intarrayGINName,
		Extension: ext.Address(), Owner: owner, Method: intarrayGINMethod, Family: family.ObjectID,
		InputType: intarrayGINInput, StorageType: intarrayGINStorage,
	}
	if err := stage.Create(class); err != nil {
		return err
	}

	bindings := intarrayGINRecipe(ext.Members)
	for i, strategy := range intarrayGINStrategies {
		member := strategy.member(bindings.QueryType, bindings.Operators[i], class.Family)
		if !fresh && stage.LookupName(catalog.DescriptorNameKey(&member)) != (ids.ObjectAddress{}) {
			return catalog.OperatorFamilyMemberDuplicate(&member, intarrayGINClassContext)
		}
		if !fresh && member.Operator == intarrayGINEquality {
			// The other four operators were just allocated by this installation,
			// so only the builtin operator can collide at another strategy.
			for _, descriptor := range incumbent.Descriptors() {
				if other, ok := descriptor.(*catalog.OperatorFamilyOperator); ok &&
					other.Family == member.Family && other.Operator == member.Operator && other.Purpose == member.Purpose {
					return catalog.OperatorFamilyOperatorDuplicate(&member, intarrayGINClassContext)
				}
			}
		}
		oid, err := stage.AllocateOID()
		if err != nil {
			return err
		}
		member.ObjectAddress.ObjectID = oid
		member.ObjectRevision, err = stage.Revision()
		if err != nil {
			return err
		}
		if err := stage.Create(&member); err != nil {
			return err
		}
	}
	for i, function := range bindings.Support {
		member := intarrayGINSupportMember(class, int16(i+1), function)
		if !fresh && stage.LookupName(catalog.DescriptorNameKey(&member)) != (ids.ObjectAddress{}) {
			return catalog.OperatorFamilyMemberDuplicate(&member, intarrayGINClassContext)
		}
		oid, err := stage.AllocateOID()
		if err != nil {
			return err
		}
		member.ObjectAddress.ObjectID = oid
		member.ObjectRevision, err = stage.Revision()
		if err != nil {
			return err
		}
		if err := stage.Create(&member); err != nil {
			return err
		}
	}
	return nil
}
