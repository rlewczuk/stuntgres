package extension

import (
	"fmt"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
)

const (
	intarrayGINName     = "gin__int_ops"
	intarrayGINMethod   = 2742
	intarrayGINInput    = 1007
	intarrayGINStorage  = 23
	intarrayGINEquality = 1070
	intarrayGINAnyArray = 2277
	intarrayGINCompare  = 351
	intarrayGINExtract  = 2743
	intarrayArrayEqual  = 744
)

var intarrayGINRoutines = [...]struct {
	name      string
	signature catalog.ProcedureSignature
	result    ids.OID
	context   string
}{
	{
		"ginint4_queryextract", "1007,2281,21,2281,2281,2281,2281", 2281,
		"SQL statement \"CREATE FUNCTION ginint4_queryextract(_int4, internal, int2, internal, internal, internal, internal)\nRETURNS internal\nAS '$libdir/_int'\nLANGUAGE C IMMUTABLE STRICT PARALLEL SAFE\"\nextension script file \"intarray--1.2.sql\", near line 496",
	},
	{
		"ginint4_consistent", "2281,21,1007,23,2281,2281,2281,2281", 16,
		"SQL statement \"CREATE FUNCTION ginint4_consistent(internal, int2, _int4, int4, internal, internal, internal, internal)\nRETURNS bool\nAS '$libdir/_int'\nLANGUAGE C IMMUTABLE STRICT PARALLEL SAFE\"\nextension script file \"intarray--1.2.sql\", near line 501",
	},
}

type intarrayGINStrategy struct {
	number                   int16
	operatorSlot, backerSlot int // Not used for builtin equality.
}

var intarrayGINStrategies = [...]intarrayGINStrategy{
	{3, intarraySetOperatorStart, IntarraySetProcedureStart},
	{6, -1, -1},
	{7, intarraySetOperatorStart + 1, IntarraySetProcedureStart + 1},
	{8, intarraySetOperatorStart + 2, IntarraySetProcedureStart + 2},
	{20, IntarrayQueryOperatorStart, IntarrayQueryProcedureStart},
}

// IntarrayGINBindings are the current catalog IDs of the released callbacks
// (slots 1–4) and operators (strategies 3, 6, 7, 8, 20, in that order).
// QueryType is the installation's dynamic query_int operand of strategy 20.
type IntarrayGINBindings struct {
	QueryType ids.OID
	Support   [4]ids.OID
	Operators [5]ids.OID
}

func intarrayGINRecipe(members []ids.ObjectAddress) IntarrayGINBindings {
	out := IntarrayGINBindings{
		QueryType: members[0].ObjectID,
		Support: [4]ids.OID{
			intarrayGINCompare, intarrayGINExtract,
			members[IntarrayGINQueryExtractSlot].ObjectID, members[IntarrayGINConsistentSlot].ObjectID,
		},
	}
	for i, spec := range intarrayGINStrategies {
		if spec.operatorSlot < 0 {
			out.Operators[i] = intarrayGINEquality
		} else {
			out.Operators[i] = members[spec.operatorSlot].ObjectID
		}
	}
	return out
}

func (spec intarrayGINStrategy) member(query, operator, family ids.OID) catalog.OperatorFamilyOperator {
	left, right := ids.OID(intarrayGINInput), ids.OID(intarrayGINInput)
	switch spec.number {
	case 6:
		left, right = intarrayGINAnyArray, intarrayGINAnyArray
	case 20:
		right = query
	}
	return catalog.OperatorFamilyOperator{
		ObjectAddress: ids.ObjectAddress{ClassID: ids.AccessMethodOperatorClassID},
		Family:        family, Left: left, Right: right, Operator: operator, Method: intarrayGINMethod,
		Number: spec.number, Purpose: 's',
	}
}

func intarrayGINSupportMember(class *catalog.OperatorClass, number int16, function ids.OID) catalog.OperatorFamilySupport {
	member := catalog.OperatorFamilySupport{
		ObjectAddress: ids.ObjectAddress{ClassID: ids.AccessMethodProcedureClassID},
		Family:        class.Family, Left: intarrayGINInput, Right: intarrayGINInput, Function: function,
		Number: number, CatalogVisible: true,
	}
	if number == 2 || number == 3 {
		member.InternalOwner = class.Address()
	}
	return member
}

func intarrayInstalledRole(d catalog.Descriptor, i *catalog.Installation, slot int) bool {
	o := catalog.DescriptorOrigin(d)
	return o != nil && o.Installation == i && o.Declaration == slot && o.Valid(d.Address())
}

func intarrayGINClassInstallation(v catalog.Read, class *catalog.OperatorClass) (*catalog.Installation, bool) {
	if class == nil || !class.Origin.Valid(class.Address()) || class.Origin.Declaration != IntarrayGINClassSlot {
		return nil, false
	}
	i := class.Origin.Installation
	if i.Implementation != StockIntarray || i.Provider != "intarray" || i.Version != "1.5" || !ValidIntarrayMemberCount(len(i.Members)) ||
		i.Declarations[IntarrayGINClassSlot].Name() != intarrayGINName ||
		class.Method != intarrayGINMethod || class.InputType != intarrayGINInput || class.StorageType != intarrayGINStorage || class.Default ||
		ValidateProviderHeader(v, class, ids.OperatorClassCatalogID) != nil || catalog.ValidateInstalledClassOrigin(v, class) != nil {
		return nil, false
	}
	method, ok := v.AccessMethod(class.Method)
	if !ok || method.Native != catalog.GinAccessMethod {
		return nil, false
	}
	family, ok := v.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: class.Family})
	if !ok || family.Method != class.Method || family.Owner.ID() == 0 || family.Owner != v.CatalogOwner().Principals.Principal(family.Owner.ID()) ||
		ValidateProviderHeader(v, family, ids.OperatorFamilyClassID) != nil || catalog.ValidateInstalledClassOrigin(v, family) != nil {
		return nil, false
	}
	if len(i.Members) == IntarrayMemberCount {
		if !intarrayInstalledRole(family, i, IntarrayGINFamilySlot) || i.Declarations[IntarrayGINFamilySlot].Name() != intarrayGINName {
			return nil, false
		}
	} else if family.Origin == nil && catalog.ValidateExtensionMembership(v, family) != nil {
		return nil, false
	}
	return i, true
}

// IntarrayGINClassRecipe authenticates the installed class and its family
// declaration without requiring every optional loose member row to still exist.
func IntarrayGINClassRecipe(v catalog.Read, class *catalog.OperatorClass) (IntarrayGINBindings, *catalog.OperatorFamily, error) {
	i, ok := intarrayGINClassInstallation(v, class)
	if !ok {
		return IntarrayGINBindings{}, nil, InvalidProviderDescriptor()
	}
	family, ok := v.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: class.Family})
	if !ok {
		return IntarrayGINBindings{}, nil, InvalidProviderDescriptor()
	}
	return intarrayGINRecipe(i.Members), family, nil
}

// IntarrayGINClassBindings authenticates the current class, its original
// installation, and every required family member and implementation. Names,
// namespaces, and extension attachment can change without selecting a recipe.
// Unrelated members of a reused family grant no capability to this class.
func IntarrayGINClassBindings(v catalog.Read, class *catalog.OperatorClass) (IntarrayGINBindings, error) {
	return intarrayGINClassBindings(v, class, nil)
}

func intarrayGINClassBindings(v catalog.Read, class *catalog.OperatorClass, predecessor *catalog.Extension) (IntarrayGINBindings, error) {
	invalid := func() (IntarrayGINBindings, error) {
		return IntarrayGINBindings{}, fmt.Errorf("stuntgres: invalid intarray GIN class binding")
	}
	i, ok := intarrayGINClassInstallation(v, class)
	if !ok {
		return invalid()
	}
	out := intarrayGINRecipe(i.Members)
	if predecessor == nil || v.Get(i.Members[0]) != nil || !intarrayGiSTRetiredOperator(v, predecessor, IntarrayQueryOperatorStart) {
		query, ok := v.Type(i.Members[0])
		if !ok || !intarrayInstalledRole(query, i, 0) || query.SQLType == nil || ids.OID(query.SQLType.ID()) != out.QueryType ||
			!query.SQLType.IsQueryInt() || ValidateTypeOrigin(v, query) != nil || catalog.ValidateExtensionMembership(v, query) != nil {
			return invalid()
		}
	}
	procedures := v.CatalogOwner().Provider(ids.ProcedureClassID)
	if procedures == nil {
		return invalid()
	}
	for j, function := range out.Support {
		want := intarrayGINSupportMember(class, int16(j+1), function)
		support, ok := v.FamilySupport(want.Family, want.Left, want.Right, want.Number)
		if !ok || support.Address().ClassID != want.Address().ClassID || support.Address().ObjectID == 0 || support.Address().SubID != 0 || support.Revision() == 0 {
			return invalid()
		}
		want.ObjectAddress, want.ObjectRevision = support.ObjectAddress, support.ObjectRevision
		if *support != want {
			return invalid()
		}
		proc, ok := v.Procedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: function})
		if !ok {
			return invalid()
		}
		switch j {
		case 0:
			if proc.Builtin == nil {
				return invalid()
			}
		case 1:
			if !catalog.OriginalGinSupport(proc) {
				return invalid()
			}
		default:
			if !intarrayInstalledRole(proc, i, IntarrayGINQueryExtractSlot+j-2) || proc.Implementation != StockIntarray {
				return invalid()
			}
		}
		if err := procedures.Validate(v, proc); err != nil {
			return IntarrayGINBindings{}, err
		}
	}
	for j, strategy := range intarrayGINStrategies {
		want := strategy.member(out.QueryType, out.Operators[j], class.Family)
		member, ok := v.FamilyOperator(want.Family, want.Left, want.Right, want.Number, want.Purpose)
		if !ok {
			if predecessor != nil && strategy.operatorSlot >= 0 && intarrayGiSTRetiredOperator(v, predecessor, strategy.operatorSlot) {
				continue
			}
			return invalid()
		}
		if member.Address().ClassID != want.Address().ClassID || member.Address().ObjectID == 0 || member.Address().SubID != 0 || member.Revision() == 0 {
			return invalid()
		}
		want.ObjectAddress, want.ObjectRevision = member.ObjectAddress, member.ObjectRevision
		if *member != want {
			return invalid()
		}
		op, ok := v.Operator(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: want.Operator})
		if !ok || op.Left != want.Left || op.Right != want.Right || op.Result != 16 || ValidateProviderHeader(v, op, ids.OperatorClassID) != nil {
			return invalid()
		}
		if strategy.operatorSlot < 0 {
			if op.Name() != "=" || op.Namespace().ObjectID != ids.PGCatalogNamespaceOID || op.Origin != nil || op.Function != intarrayArrayEqual {
				return invalid()
			}
			backer, ok := v.Procedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: op.Function})
			if !ok || backer.Builtin == nil || procedures.Validate(v, backer) != nil {
				return invalid()
			}
			continue
		}
		if !intarrayInstalledRole(op, i, strategy.operatorSlot) || op.Function != i.Members[strategy.backerSlot].ObjectID {
			return invalid()
		}
		backer, ok := v.Procedure(i.Members[strategy.backerSlot])
		if !ok || !intarrayInstalledRole(backer, i, strategy.backerSlot) || backer.Implementation != StockIntarray {
			return invalid()
		}
		// Generic installed operator validation authenticates the sealed
		// binding and the actual backing procedure through its current provider.
		if err := catalog.ValidateInstalledClassOrigin(v, op); err != nil {
			return IntarrayGINBindings{}, err
		}
	}
	return out, nil
}

func validateLegacyIntarrayGIN(view catalog.Read, ext *catalog.Extension) error {
	if err := validateInstallationHeader(view, ext, StockIntarray); err != nil {
		return err
	}
	i := ext.Installation
	if !ValidIntarrayMemberCount(len(i.Members)) {
		return InvalidProviderDescriptor()
	}
	class, ok := view.OperatorClass(i.Members[IntarrayGINClassSlot].ObjectID)
	if !ok || !intarrayInstalledRole(class, i, IntarrayGINClassSlot) {
		return InvalidProviderDescriptor()
	}
	if _, err := intarrayGINClassBindings(view, class, ext); err != nil {
		return err
	}
	for slot := IntarrayGINQueryExtractSlot; slot < len(i.Members); slot++ {
		live, released := view.Get(i.Members[slot]), i.Declarations[slot]
		if released == nil || !intarrayInstalledRole(live, i, slot) || catalog.ExtensionMembership(live) != ext.Address() ||
			live.Namespace() != ext.TargetNamespace || live.Name() != released.Name() {
			return InvalidProviderDescriptor()
		}
		owner, acl, _ := access.DescriptorACL(live)
		releasedOwner, releasedACL, _ := access.DescriptorACL(released)
		if owner != releasedOwner || !authorization.EqualACL(acl, releasedACL) {
			return InvalidProviderDescriptor()
		}
		if p, ok := live.(*catalog.Procedure); ok {
			r, ok := released.(*catalog.Procedure)
			if !ok || p.Comment != r.Comment || p.Cost != r.Cost || p.Rows != r.Rows || p.Transforms != r.Transforms {
				return InvalidProviderDescriptor()
			}
		}
	}
	return nil
}
