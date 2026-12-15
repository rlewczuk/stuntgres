package core

import (
	"slices"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/engine/view"
)

// validatePublishedCatalog checks next, the stage applied to the published
// state current, before it is published.
//
// Type providers: every descriptor names the current generation of the types
// it uses. current was valid when published, so only staged descriptors can
// name a stale generation, unless the stage replaces a type that already
// exists or alters a domain: then every descriptor is checked. An authenticated
// domain recipe update preserves the type generation and only needs local
// validation. A type the stage adds has no users outside the stage.
//
// Stored definitions (inheritance, policies, rules, triggers, views, CHECK,
// defaults, generated columns) belong to relations and are checked for every
// relation.
func validatePublishedCatalog(read catalog.Read, current, next *catalog.State, s *CatalogStage) error {
	if s.DescriptorCount() == 0 && s.RemovalCount() == 0 && len(s.DomainTargets) == 0 && len(s.Alter.final) == 0 {
		return nil
	}
	typeReplaced := len(s.DomainTargets) != 0
	staged := make([]ids.ObjectAddress, 0, s.DescriptorCount())
	for address, d := range s.Descriptors() {
		if d == nil {
			continue
		}
		staged = append(staged, address)
		if t, ok := d.(*catalog.Type); ok && t.SQLType.IsUserDefined() && current.Get(address) != nil &&
			!s.isStoredDomainRecipeUpdate(current, next.Get, t) {
			typeReplaced = true
		}
	}
	if typeReplaced {
		for _, descriptor := range read.UnseededDescriptors() {
			if err := validateTypeUsers(read, descriptor); err != nil {
				return err
			}
		}
	} else {
		// Sorted so that the first failure does not depend on map order.
		slices.SortFunc(staged, ids.CompareClassObject)
		for _, address := range staged {
			if descriptor := next.Get(address); descriptor != nil {
				if err := validateTypeUsers(read, descriptor); err != nil {
					return err
				}
			}
		}
	}
	for _, relation := range next.Relations() {
		if err := validateStoredDefinitions(read, relation); err != nil {
			return err
		}
	}
	return nil
}

func validateTypeUsers(read catalog.Read, descriptor catalog.Descriptor) error {
	if relation, ok := descriptor.(*catalog.Relation); ok {
		if err := typedef.ValidateTypedAttachment(read, relation); err != nil {
			return err
		}
	}
	return stored.ValidateTypeProviders(read, descriptor)
}

func validateStoredDefinitions(read catalog.Read, relation *catalog.Relation) error {
	if relation.Inheritance != nil {
		if err := table.ValidateInheritance(read, relation); err != nil {
			return err
		}
	}
	if len(relation.Security.Policies) != 0 {
		if err := view.ValidatePolicies(read, relation); err != nil {
			return err
		}
	}
	if len(stored.RulesOf(relation)) != 0 {
		if err := stored.ValidateRules(read, relation); err != nil {
			return err
		}
	}
	if relation.HasTriggers() {
		if err := stored.ValidateTriggers(read, relation); err != nil {
			return err
		}
	}
	if relation.View != nil {
		if err := view.ValidateViewDefinition(read, relation); err != nil {
			return err
		}
	}
	if len(relation.Constraints.Check) != 0 {
		if err := table.ValidateCheckProviders(read, relation); err != nil {
			return err
		}
	}
	if len(relation.ColumnMeta.Defaults) != 0 {
		if err := table.ValidateDefaultProviders(read, relation); err != nil {
			return err
		}
	}
	if len(relation.ColumnMeta.Generations) != 0 {
		if err := table.ValidateGenerationProviders(read, relation); err != nil {
			return err
		}
	}
	return nil
}

// validateStageInitialPrivileges validates initial privileges incrementally when
// roles are unchanged and no existing relation's columns were altered/removed.
func validateStageInitialPrivileges(s *CatalogStage, base *catalog.State, next catalog.Read, roles authorization.Read) error {
	if s.RoleCandidateRecord != nil || len(s.Alter.final) != 0 || base == nil {
		return catalog.ValidateInitialPrivileges(roles, next)
	}
	for address, d := range s.Descriptors() {
		prev := base.Get(address)
		if prev == nil {
			continue
		}
		if prevRel, ok := prev.(*catalog.Relation); ok {
			nextRel, okNext := d.(*catalog.Relation)
			if !okNext || nextRel.RelationKind != prevRel.RelationKind || !slices.Equal(nextRel.Attributes, prevRel.Attributes) {
				return catalog.ValidateInitialPrivileges(roles, next)
			}
		}
		if rec := next.State().InitialPrivilege(address); rec != nil {
			if err := catalog.ValidateInitialPrivilege(roles, next, address, rec); err != nil {
				return err
			}
		}
	}
	for address := range s.Removals() {
		prev := base.Get(address)
		if prev == nil {
			continue
		}
		if _, ok := prev.(*catalog.Relation); ok {
			return catalog.ValidateInitialPrivileges(roles, next)
		}
		if rec := next.State().InitialPrivilege(address); rec != nil {
			if err := catalog.ValidateInitialPrivilege(roles, next, address, rec); err != nil {
				return err
			}
		}
	}
	for address, rec := range s.InitialPrivileges() {
		if rec == nil {
			continue
		}
		if err := catalog.ValidateInitialPrivilege(roles, next, address, rec); err != nil {
			return err
		}
	}
	return nil
}

// validateStageSecurityLabels validates security labels incrementally when the
// stage does not alter or remove any previously published descriptor.
func validateStageSecurityLabels(s *CatalogStage, base *catalog.State, next catalog.Read) error {
	if base == nil || s.RemovalCount() != 0 || len(s.Alter.final) != 0 {
		return catalog.ValidateSecurityLabels(next)
	}
	for address := range s.Descriptors() {
		if base.Get(address) != nil {
			return catalog.ValidateSecurityLabels(next)
		}
	}
	return catalog.ValidateSecurityLabelChanges(next, s.SecurityLabelChanges())
}
