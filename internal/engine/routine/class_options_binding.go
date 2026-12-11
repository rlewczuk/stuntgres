package routine

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// ClassSiglenDefault reports the default of the live GiST options callback.
// Physical callbacks remain catalog metadata and are never executed here.
func ClassSiglenDefault(view catalog.Read, class sqltype.IndexClass) (int64, bool, error) {
	class, err := BindClassSupport(view, class)
	if err != nil || !class.IsGiST() {
		return 0, false, err
	}
	fact, _ := view.OperatorClass(ids.OID(class.OID()))
	member, ok := view.FamilySupport(fact.Family, fact.InputType, fact.InputType, 10)
	if !ok {
		return 0, false, nil
	}
	if isHstoreSearchClass(view, fact) {
		// BindClassSupport has authenticated this exact installed slot-10 row
		// and its ghstore_options declaration in the same immutable view.
		return 16, true, nil
	}
	if fact.InputType != ids.OID(sqltype.TSVector) || member.Function != 3434 {
		return 0, false, nil
	}
	if err := (catalog.OperatorFamilyProvider{Class: ids.AccessMethodProcedureClassID}).Validate(view, member); err != nil {
		return 0, false, err
	}
	identity, ok := catalog.BuiltinRoutineIdentityByOID(member.Function)
	result, exists := catalog.BuiltinRoutineResultByOID(member.Function)
	if !ok || !exists || identity.Namespace != ids.PGCatalogNamespaceOID || identity.Signature != "2281" || result != 2278 {
		return 0, false, nil
	}
	if proc, exists := view.Procedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: member.Function}); exists {
		if proc.Builtin == nil || proc.Builtin.Identity != identity || proc.Result != result || proc.Signature != identity.Signature {
			return 0, false, nil
		}
		owner := view.CatalogOwner()
		if owner == nil {
			return 0, false, nil
		}
		provider := owner.Provider(ids.ProcedureClassID)
		if provider == nil {
			return 0, false, nil
		}
		if err := provider.Validate(view, proc); err != nil {
			return 0, false, err
		}
	}
	return 124, true, nil
}
