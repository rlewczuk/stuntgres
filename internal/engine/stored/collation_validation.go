package stored

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/sqltype"
)

// An immutable execution capability is not proof that its catalog identity is
// still live. Stored plans must retain both authorities through publication.
func ValidateUsageCollation(view catalog.Read, u sqltype.Usage) error {
	return validateUsageCollationAt(view, nil, u)
}

func validateUsageCollationAt(view catalog.Read, reader catalog.DefinitionReader, u sqltype.Usage) error {
	if u.Collation.ID == 0 {
		return nil
	}
	descriptor, _ := catalog.DescriptorAt(view, reader, ids.ObjectAddress{ClassID: ids.CollationClassID, ObjectID: ids.OID(u.Collation.ID)})
	d, ok := descriptor.(*catalog.Collation)
	if !ok {
		return fmt.Errorf("stuntgres: missing stored collation")
	}
	ref, err := d.Usage()
	if err != nil || ref != u.Collation {
		return fmt.Errorf("stuntgres: invalid stored collation authority")
	}
	return nil
}

// Catalog-valued REGCOLLATION constants retain identity, not a comparison
// capability. Other expressions and any actual use of this collation keep the
// existing provider validation, even if the same OID also appears as an alias.
func ValidateCollationDependency(view catalog.Read, ref ids.ObjectRef, node expr.Expr) error {
	err := typedef.ValidateCollationProvider(view, ref)
	if err == nil {
		return nil
	}
	if ref.Address.ClassID != ids.CollationClassID || ref.Address.SubID != 0 {
		return err
	}
	if _, exists := view.Collation(ref.Address); !exists {
		return err
	}
	identity, comparison := false, false
	plan.WalkExpression(node, func(child expr.Expr) {
		usage := child.ResultUsage()
		if ids.OID(usage.Collation.ID) == ref.Address.ObjectID {
			comparison = true
		}
		literal, ok := child.(plan.LiteralExpr)
		if !ok ||
			literal.Value.IsNull() ||
			literal.Value.Type() == nil ||
			literal.Value.Type().ID() != sqltype.Regcollation ||
			usage.Type == nil ||
			usage.Type.ID() != sqltype.Regcollation {
			return
		}
		if id, failure := literal.Value.ObjectOID(); failure == nil && ids.OID(id) == ref.Address.ObjectID {
			identity = true
		}
	})
	if identity && !comparison {
		return nil
	}
	return err
}
