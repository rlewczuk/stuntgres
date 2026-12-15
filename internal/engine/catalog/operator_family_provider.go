package catalog

import (
	"fmt"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqlstate"
)

type OperatorFamilyProvider struct{ Class ids.OID }

func (p OperatorFamilyProvider) ClassID() ids.OID { return p.Class }
func (p OperatorFamilyProvider) Validate(v Read, d Descriptor) error {
	if d == nil ||
		d.Address().ClassID != p.Class ||
		d.Address().ObjectID == 0 ||
		d.Address().SubID != 0 ||
		d.Revision() == 0 ||
		v.NameAddress(DescriptorNameKey(d)) != d.Address() {
		return fmt.Errorf("stuntgres: invalid operator family descriptor authority")
	}
	if err := ValidateExtensionMembership(v, d); err != nil {
		return err
	}
	if owner := OperatorFamilyMemberOwner(d); owner != (ids.ObjectAddress{}) {
		if owner.SubID != 0 {
			return fmt.Errorf("stuntgres: invalid internal member owner")
		}
		var family ids.OID
		switch member := d.(type) {
		case *OperatorFamilyOperator:
			family = member.Family
		case *OperatorFamilySupport:
			family = member.Family
		}
		switch owner.ClassID {
		case ids.OperatorClassCatalogID:
			class, ok := v.OperatorClass(owner.ObjectID)
			if !ok || class.Family != family {
				return fmt.Errorf("stuntgres: invalid internal class owner")
			}
		case ids.OperatorFamilyClassID:
			if _, ok := v.OperatorFamily(owner); !ok || owner.ObjectID != family {
				return fmt.Errorf("stuntgres: invalid internal family owner")
			}
		default:
			return fmt.Errorf("stuntgres: invalid internal member owner")
		}
	}
	switch d := d.(type) {
	case *OperatorFamily:
		if err := ValidateInstalledClassOrigin(v, d); err != nil {
			return err
		}
		method, exists := v.AccessMethod(d.Method)
		if _, ok := v.Namespace(d.Namespace()); !ok || d.Name() == "" || !exists || method.MethodKind() != "i" {
			return fmt.Errorf("stuntgres: invalid operator family")
		}
	case *OperatorFamilyOperator:
		f, ok := v.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: d.Family})
		if !ok ||
			f.Method != d.Method ||
			d.Left == 0 ||
			d.Right == 0 ||
			d.Operator == 0 ||
			d.Number <= 0 ||
			d.Purpose != 's' && d.Purpose != 'o' ||
			d.Purpose == 's' && d.SortFamily != 0 {
			return fmt.Errorf("stuntgres: invalid operator family operator")
		}
		method, exists := v.AccessMethod(f.Method)
		if !exists ||
			p.Class != ids.AccessMethodOperatorClassID ||
			(method.Native == BtreeAccessMethod || method.Native == BrinAccessMethod) && d.Number > 5 ||
			(method.Native == HashAccessMethod || method.Native == BloomAccessMethod) && d.Number > 1 ||
			d.Purpose == 'o' && (method.Native != GistAccessMethod && method.Native != SpgistAccessMethod || d.SortFamily == 0) {
			return fmt.Errorf("stuntgres: invalid family operator method")
		}
		if original, seeded := builtinFamilyOperatorsByOID[d.Address().ObjectID]; seeded {
			if *original != *d {
				return fmt.Errorf("stuntgres: altered original family operator")
			}
		} else {
			operator, ok := v.Operator(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: d.Operator})
			if !ok || operator.Left != d.Left || operator.Right != d.Right || d.Purpose == 's' && operator.Result != 16 {
				return fmt.Errorf("stuntgres: invalid family operator reference")
			}
			if duplicateFamilyOperator(v, d, method.Native) {
				return fmt.Errorf("stuntgres: duplicate family operator identity")
			}
		}
	case *OperatorFamilySupport:
		family, ok := v.OperatorFamily(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: d.Family})
		if !ok || p.Class != ids.AccessMethodProcedureClassID || d.Left == 0 || d.Right == 0 || d.Function == 0 || d.Number <= 0 {
			return fmt.Errorf("stuntgres: invalid operator family support")
		}
		method, exists := v.AccessMethod(family.Method)
		if !exists {
			return fmt.Errorf("stuntgres: invalid family method")
		}
		maximum := int16(12)
		if method.Native == BtreeAccessMethod {
			maximum = 6
		} else if method.Native == HashAccessMethod {
			maximum = 3
		} else if method.Native == BrinAccessMethod {
			maximum = 15
		} else if method.Native == SpgistAccessMethod {
			maximum = 7
		} else if method.Native == BloomAccessMethod {
			maximum = 2
		}
		if d.Number > maximum {
			return fmt.Errorf("stuntgres: invalid family support number")
		}
		if original, seeded := builtinFamilySupportsByOID[d.Address().ObjectID]; seeded {
			if *original != *d {
				return fmt.Errorf("stuntgres: altered original family support")
			}
		} else if _, ok := v.Procedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: d.Function}); !ok {
			if _, ok := BuiltinRoutineResultByOID(d.Function); !ok {
				return fmt.Errorf("stuntgres: invalid family support routine reference")
			}
		}
	default:
		return fmt.Errorf("stuntgres: invalid operator family descriptor kind")
	}
	return nil
}

// SameOperatorFamilyMember compares immutable pg_amop/pg_amproc facts. Identity
// remapping copies descriptors, so their backing does not identify a row.
func SameOperatorFamilyMember(a, b Descriptor) bool {
	switch a := a.(type) {
	case *OperatorFamilyOperator:
		b, ok := b.(*OperatorFamilyOperator)
		return ok && *a == *b
	case *OperatorFamilySupport:
		b, ok := b.(*OperatorFamilySupport)
		return ok && *a == *b
	}
	return false
}

// OperatorFamilyMemberCollision reports the catalog uniqueness violation for
// an operator-class declaration, including released extension scripts.
func OperatorFamilyMemberCollision(d Descriptor, repeatedOperator bool) error {
	var table, constraint, detail string
	switch m := d.(type) {
	case *OperatorFamilySupport:
		table, constraint = "pg_amproc", "pg_amproc_fam_proc_index"
		detail = fmt.Sprintf("Key (amprocfamily, amproclefttype, amprocrighttype, amprocnum)=(%d, %d, %d, %d) already exists.", m.Family, m.Left, m.Right, m.Number)
	case *OperatorFamilyOperator:
		table, constraint = "pg_amop", "pg_amop_fam_strat_index"
		detail = fmt.Sprintf("Key (amopfamily, amoplefttype, amoprighttype, amopstrategy)=(%d, %d, %d, %d) already exists.", m.Family, m.Left, m.Right, m.Number)
		if repeatedOperator {
			constraint = "pg_amop_opr_fam_index"
			detail = fmt.Sprintf("Key (amopopr, amoppurpose, amopfamily)=(%d, %c, %d) already exists.", m.Operator, m.Purpose, m.Family)
		}
	}
	return &sqlstate.Error{
		Severity:            "ERROR",
		SeverityUnlocalized: "ERROR",
		Code:                "23505",
		Message:             fmt.Sprintf(`duplicate key value violates unique constraint "%s"`, constraint),
		Detail:              detail,
		Schema:              "pg_catalog",
		Table:               table,
		Constraint:          constraint,
	}
}

// OperatorFamilySeeded identifies original initdb objects, not loose user
// additions to an initdb family. Original optional/cross-type rows are pinned.
func OperatorFamilySeeded(d Descriptor) bool {
	switch d := d.(type) {
	case *OperatorFamily:
		_, ok := builtinFamilyNamesByOID[d.Address().ObjectID]
		return ok
	case *OperatorFamilyOperator:
		original, ok := builtinFamilyOperatorsByOID[d.Address().ObjectID]
		return ok && original.Address() == d.Address()
	case *OperatorFamilySupport:
		original, ok := builtinFamilySupportsByOID[d.Address().ObjectID]
		return ok && original.Address() == d.Address()
	}
	return false
}

// OperatorFamilySeedName is the canonical release spelling used only to
// reconstruct admitted seed metadata changes, never to select runtime members.
func OperatorFamilySeedName(id ids.OID) (string, bool) {
	name, ok := builtinFamilyNamesByOID[id]
	return name, ok
}
func OperatorFamilySeedModified(d *OperatorFamily) bool {
	name, seeded := OperatorFamilySeedName(d.Address().ObjectID)
	return seeded && (d.Name() != name || d.Namespace().ObjectID != ids.PGCatalogNamespaceOID || d.Owner.ID() != 10)
}

// duplicateFamilyOperator reports another member of d's family that binds the
// same operator for the same purpose. A valid member's left and right types are
// its operator's, so such a member shares d's (family, left, right) name
// prefix: methods with a fixed strategy count probe those names instead of
// walking the whole catalog once per member.
func duplicateFamilyOperator(v Read, d *OperatorFamilyOperator, native NativeAccessMethod) bool {
	duplicate := func(other Descriptor) bool {
		member, ok := other.(*OperatorFamilyOperator)
		return ok && member.Address() != d.Address() && member.Family == d.Family && member.Operator == d.Operator && member.Purpose == d.Purpose
	}
	var strategies int16
	switch native {
	case BtreeAccessMethod, BrinAccessMethod:
		strategies = 5
	case HashAccessMethod, BloomAccessMethod:
		strategies = 1
	default:
		descriptors := v.Descriptors()
		if !v.SeedMayReference(ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: d.Family}) {
			descriptors = v.UnseededDescriptors()
		}
		for _, other := range descriptors {
			if duplicate(other) {
				return true
			}
		}
		return false
	}
	for number := int16(1); number <= strategies; number++ {
		key := ids.NameKey{ClassID: ids.AccessMethodOperatorClassID, Name: familyMemberName(d.Family, d.Left, d.Right, number, 0)}
		if a, ok := v.LookupName(key); ok && duplicate(v.Get(a)) {
			return true
		}
	}
	return false
}
