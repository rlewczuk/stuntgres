package control

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
)

// Replaying an implicit FAMILY clause requires the original name at script
// entry. The class seal records the adopted OID without enrolling that family.
func adoptedInstallationFamilies(recipe *catalog.Installation) []*catalog.OperatorClass {
	if len(recipe.FamilyMembers) == 0 {
		return nil
	}
	var adopted []*catalog.OperatorClass
	for _, d := range recipe.Declarations {
		if class, ok := d.(*catalog.OperatorClass); ok && !slices.Contains(recipe.Members, familyAddress(class.Family)) {
			adopted = append(adopted, class)
		}
	}
	return adopted
}

func familyAddress(oid ids.OID) ids.ObjectAddress {
	return ids.ObjectAddress{ClassID: ids.OperatorFamilyClassID, ObjectID: oid}
}

func qualifiedReplayFamily(schema, name string, method *catalog.AccessMethod) string {
	return catalog.QuoteIdentifier(schema) + "." + catalog.QuoteIdentifier(name) + " USING " + catalog.Identifier(method.Name())
}

func (s *dumpScript) stageInstallationFamilies(item replayInstallation) error {
	for _, class := range adoptedInstallationFamilies(item.recipe) {
		method, ok := s.catalog.AccessMethod(class.Method)
		if !ok {
			return fmt.Errorf("stuntgres: missing adopted family method")
		}
		if family, ok := s.catalog.OperatorFamily(familyAddress(class.Family)); ok {
			if temporaryDumpObject(s.catalog.State(), family) || catalog.OperatorFamilySeeded(family) || family.Origin != nil || s.installation.recreatedFamilies[class.Family] {
				return fmt.Errorf("stuntgres: adopted operator family has no standalone replay identity")
			}
			if s.installation.recreatedFamilies == nil {
				s.installation.recreatedFamilies = make(map[ids.OID]bool)
			}
			s.installation.recreatedFamilies[class.Family] = true
		}
		qualified := qualifiedReplayFamily(item.schema, class.Name(), method)
		s.installation.statements = append(s.installation.statements, "CREATE OPERATOR FAMILY "+qualified+";\n")
	}
	return nil
}

func (s *dumpScript) reconcileInstallationFamilies(item replayInstallation, baseline catalog.Read, reserved map[string]bool) error {
	if len(item.recipe.FamilyMembers) == 0 {
		return nil
	}
	adopted := adoptedInstallationFamilies(item.recipe)
	for _, member := range slices.SortedFunc(maps.Values(item.recipe.FamilyMembers), func(a, b catalog.Descriptor) int {
		return cmp.Compare(a.Address().ObjectID, b.Address().ObjectID)
	}) {
		if catalog.SameOperatorFamilyMember(member, s.catalog.Get(member.Address())) || catalog.OperatorFamilyMemberOwner(member) != (ids.ObjectAddress{}) {
			// Internally owned supports retire with the class, not via ALTER FAMILY.
			continue
		}
		var oid ids.OID
		switch m := member.(type) {
		case *catalog.OperatorFamilyOperator:
			oid = m.Family
		case *catalog.OperatorFamilySupport:
			oid = m.Family
		}
		var family *catalog.OperatorFamily
		for _, class := range adopted {
			if class.Family == oid {
				original, _ := baseline.OperatorClass(class.Address().ObjectID)
				family = &catalog.OperatorFamily{ObjectNamespace: original.Namespace(), ObjectName: original.Name(), Method: original.Method}
				break
			}
		}
		if family == nil {
			var ok bool
			family, ok = baseline.OperatorFamily(familyAddress(oid))
			if !ok {
				return fmt.Errorf("stuntgres: missing installed family for member replay")
			}
		}
		sql, err := index.OperatorFamilyMemberDropSQL(Presenter{}, baseline, family, member)
		if err != nil {
			return err
		}
		s.installation.statements = append(s.installation.statements, sql)
	}
	for _, class := range adopted {
		family, exists := s.catalog.OperatorFamily(familyAddress(class.Family))
		if !exists {
			// No current consumer can depend on a missing family. Defer its
			// cleanup until after the recipe's missing classes retire.
			continue
		}
		method, _ := s.catalog.AccessMethod(class.Method)
		dest := s.catalog.MustNamespace(family.Namespace()).Name()
		owner, err := s.domainRoles.Descriptor(family.Owner)
		if err != nil {
			return err
		}
		if item.schema != dest || family.Name() != class.Name() {
			// Park first: final names can overlap other script-entry names.
			// Use a deterministic serial rather than the raw family OID so
			// canonical Dump bytes are invariant across Reset/Restore remints.
			parked := ""
			for serial := 1; ; serial++ {
				parked = "__stuntgres_family_" + strconv.Itoa(serial)
				if !reserved[parked] {
					break
				}
			}
			reserved[parked] = true
			s.installation.statements = append(s.installation.statements,
				"ALTER OPERATOR FAMILY "+qualifiedReplayFamily(item.schema, class.Name(), method)+" RENAME TO "+catalog.QuoteIdentifier(parked)+";\n")
			if item.schema != dest {
				s.installation.statements = append(s.installation.statements,
					"ALTER OPERATOR FAMILY "+qualifiedReplayFamily(item.schema, parked, method)+" SET SCHEMA "+catalog.QuoteIdentifier(dest)+";\n")
			}
			s.installation.statements = append(s.installation.statements,
				"ALTER OPERATOR FAMILY "+qualifiedReplayFamily(dest, parked, method)+" RENAME TO "+catalog.QuoteIdentifier(family.Name())+";\n")
		}
		s.installation.statements = append(s.installation.statements,
			"ALTER OPERATOR FAMILY "+qualifiedReplayFamily(dest, family.Name(), method)+" OWNER TO "+catalog.QuoteIdentifier(owner.Name)+";\n")
	}
	return nil
}

func (s *dumpScript) retireMissingInstallationFamilies(item replayInstallation) {
	for _, class := range adoptedInstallationFamilies(item.recipe) {
		if _, ok := s.catalog.OperatorFamily(familyAddress(class.Family)); !ok {
			method, _ := s.catalog.AccessMethod(class.Method)
			s.installation.statements = append(s.installation.statements,
				"DROP OPERATOR FAMILY "+qualifiedReplayFamily(item.schema, class.Name(), method)+";\n")
		}
	}
}
