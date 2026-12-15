package core

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/engine/view"
)

// Caller holds Engine.mu and the session's statement admission.
func (e *Engine) PrivateCatalogLocked(c *session.Journal) catalog.Read {
	return c.PrivateRead(&e.Catalog.Owner, e.Catalog.State)
}
func (e *Engine) CatalogChangeLocked(c *session.Journal, a ids.ObjectAddress, d catalog.Descriptor) {
	c.RecordDescriptor(e.Catalog.State, a, d)
}
func (e *Engine) SequenceGeneratorLocked(s *StatementScope, a ids.ObjectAddress) *storage.SequenceGenerator {
	if s.Catalog != nil {
		if descriptor, exists := s.Catalog.Descriptors[a]; exists && descriptor == nil {
			return nil
		}
		if g := s.Catalog.Generators[a]; g != nil {
			return g
		}
	}
	if c := s.PendingCatalog(); c != nil {
		if descriptor, exists := c.Descriptors[a]; exists && descriptor == nil {
			return nil
		}
		if g := c.Generators[a]; g != nil {
			return g
		}
	}
	return e.Storage.Sequences[a]
}
func (e *Engine) preparePrivateCatalog(ctx context.Context, c *session.Journal, epoch ids.CatalogEpoch) (*catalog.State, error) {
	e.Mu.Lock()
	view, err := e.fencePrivateCatalogLocked(c, epoch)
	e.Mu.Unlock()
	if err != nil {
		return nil, err
	}
	return e.validatePrivateCatalog(ctx, c, view)
}

func (e *Engine) validatePrivateCatalog(ctx context.Context, c *session.Journal, view catalog.Read) (*catalog.State, error) {
	validateOne := func(a ids.ObjectAddress, d catalog.Descriptor) error {
		if d == nil {
			return nil
		}
		if old, ok := c.Originals[a].(*catalog.Subscription); ok {
			if next, ok := d.(*catalog.Subscription); ok && next.ReplicationOriginID != old.ReplicationOriginID {
				return fmt.Errorf("stuntgres: immutable subscription replication origin identity")
			}
		}
		p := e.Catalog.Provider(a.ClassID)
		if p == nil {
			return fmt.Errorf("stuntgres: unregistered catalog class")
		}
		if err := catalog.ValidateExtensionMembership(view, d); err != nil {
			return err
		}
		if view.SeedIdentical(d) {
			return nil
		}
		// Originals are the published predecessors, fenced current above.
		// Unchanged descriptors visited during a domain-change sweep retain
		// themselves as their own predecessor.
		old := c.Originals[a]
		if _, changed := c.Descriptors[a]; !changed {
			old = d
		}
		return catalog.ValidateRevision(p, view, old, d)
	}
	if !c.DomainChanged {
		for a, d := range c.Descriptors {
			if err := validateOne(a, d); err != nil {
				return nil, err
			}
		}
	} else {
		for a, d := range view.UnseededDescriptors() {
			if err := validateOne(a, d); err != nil {
				return nil, err
			}
		}
		// Seed-identical descriptors are already validated with their seed,
		// except reciprocal extension membership if a seeded extension or
		// claim was affected in this transaction.
		checkedExt := make(map[ids.ObjectAddress]bool)
		checkSeededExt := func(extAddr ids.ObjectAddress) error {
			if extAddr == (ids.ObjectAddress{}) || checkedExt[extAddr] || view.Unseeded(extAddr) {
				return nil
			}
			checkedExt[extAddr] = true
			if ext := view.Get(extAddr); ext != nil {
				return catalog.ValidateExtensionMembership(view, ext)
			}
			return nil
		}
		for a, extAddr := range view.ExtensionClaims() {
			if !view.Unseeded(a) {
				if d := view.Get(a); d != nil {
					if err := catalog.ValidateExtensionMembership(view, d); err != nil {
						return nil, err
					}
				}
			}
			if err := checkSeededExt(extAddr); err != nil {
				return nil, err
			}
		}
		for _, orig := range c.Originals {
			if err := checkSeededExt(catalog.ExtensionMembership(orig)); err != nil {
				return nil, err
			}
		}
	}
	if err := catalog.ValidateReplicationOrigins(view); err != nil {
		return nil, err
	}
	return view.State(), ctx.Err()
}

// fencePrivateCatalogLocked is the lock window of preparePrivateCatalog.
// Engine.Mu is held on entry and on every return.
func (e *Engine) fencePrivateCatalogLocked(c *session.Journal, epoch ids.CatalogEpoch) (catalog.Read, error) {
	// Bind the overlay only to its owning incarnation. Replacement types must
	// never validate old descriptors before the publication epoch fence.
	if e.Catalog.State.Epoch() != epoch {
		return catalog.Read{}, ids.ErrCatalogReplaced
	}
	// Extension CREATE owns the public duplicate-name diagnostic. Check its
	// authority before the generic predecessor fence, just as final
	// publication does, without constructing a mixed private graph.
	if err := e.catalogFencesCurrentLocked(c, FenceExtensionAuthority); err != nil {
		return catalog.Read{}, err
	}
	// Shared parameter replacement can leave this database's epoch unchanged.
	// Reject its old authority before removed parameter descriptors look like
	// ordinary stale predecessors, matching final publication's incarnation fence.
	if c.ParameterWritten && c.ParameterIncarnation != e.Catalog.State.ParameterIncarnation() {
		return catalog.Read{}, ids.ErrCatalogReplaced
	}
	// Reject stale committed predecessors before overlaying them with private
	// descriptors. Otherwise provider validation sees a graph that never
	// existed (for example, an old extension plus a winner's new members).
	if err := e.catalogJournalPredecessorsCurrentLocked(c); err != nil {
		return catalog.Read{}, err
	}
	view := e.PrivateCatalogLocked(c)
	if err := catalogDependencyPreflight(e.Catalog.Current(), view, c.Dependencies, c.Originals, nil); err != nil {
		return catalog.Read{}, err
	}
	return view, nil
}
func (e *Engine) CatalogPreflightLocked(c *session.Journal) error {
	return e.catalogPreflightLocked(c, nil)
}

func (e *Engine) catalogPreflightLocked(c *session.Journal, successors *[]session.DependencyObservation) error {
	if c.ParameterWritten && c.ParameterIncarnation != e.Catalog.State.ParameterIncarnation() {
		return ids.ErrCatalogReplaced
	}
	if c.Roles != nil && c.RolesBase != nil && c.Roles.SameAuthority(c.RolesBase) {
		if _, err := e.journalRolePublishLocked(c, false); err != nil {
			return err
		}
	}
	if err := e.catalogFencesCurrentLocked(c, fenceCatalogRoleRead); err != nil {
		return err
	}
	roles := e.RoleStore.Published
	if c.Roles != nil {
		if c.Roles.SameAuthority(c.RolesBase) {
			// A completed ACL-only journal contributes no actual role delta.
			// Validate its catalog/default principal refs in current authority,
			// not in the completed statement's stale private snapshot.
			roles = e.RoleStore.Published
		} else if c.RolesBase != e.RoleStore.Published {
			var err error
			roles, err = e.mergedJournalRolesLocked(context.Background(), c)
			if err != nil {
				return err
			}
		} else {
			roles = c.Roles
		}
	}
	state := e.Catalog.State
	if !c.DefaultACLs.Unchanged(state.DefaultACL) || !c.InitialPrivileges.Unchanged(state.InitialPrivilege) ||
		!c.SecurityLabels.Unchanged(state.SecurityLabel) {
		return catalog.Conflict{}
	}
	view := e.PrivateCatalogLocked(c)
	read := e.RoleStore.Read(&e.Catalog.Owner, view, roles)
	if err := catalog.ValidateDefaultACLs(read, view); err != nil {
		return err
	}
	if roles != e.RoleStore.Published || len(c.RetiredRoles) != 0 {
		if err := catalog.ValidateInitialPrivileges(read, view); err != nil {
			return err
		}
	} else {
		if err := catalog.ValidateInitialPrivilegeDelta(read, view, maps.Keys(c.InitialPrivileges.Current), maps.Keys(c.Descriptors)); err != nil {
			return err
		}
	}
	if err := e.catalogReadPreflightLocked(c); err != nil {
		return err
	}
	if err := e.catalogFencesCurrentLocked(c, FenceExtensionAuthority); err != nil {
		return err
	}
	if err := catalogDependencyPreflight(e.Catalog.Current(), view, c.Dependencies, c.Originals, successors); err != nil {
		return err
	}
	if err := e.catalogFencesCurrentLocked(c, fenceAlterTypeUse); err != nil {
		return err
	}
	if err := e.catalogFencesCurrentLocked(c, fenceTruncateGraph); err != nil {
		return err
	}
	for address, change := range c.Statistics {
		original, _ := e.Catalog.State.Relation(address)
		if original != change.OriginalRelation {
			return catalog.Conflict{}
		}
		if e.Storage.Relations[address] != change.Original {
			return catalog.Conflict{}
		}
		if relation, exists := e.Catalog.State.Relation(address); exists && c.Descriptors[address] == nil {
			for key, fact := range change.Columns {
				slot := relation.IndexForAttribute(key.Attribute)
				if slot < 0 || fact != nil && !catalog.SamePartitionColumnUsage(relation.Columns[slot].Usage, fact.Usage) {
					return catalog.Conflict{}
				}
			}
		}
	}
	for a, shape := range c.Storage {
		store := e.Storage.Relations[a]
		if store != shape.Original ||
			store != nil &&
				(store.Generation != shape.Generation ||
					len(store.Versions) != len(shape.Root) ||
					store.Ends != shape.Ends ||
					!storage.SameVersionRoot(store.Versions, shape.Root)) {
			return catalog.Conflict{}
		}
	}
	if err := e.catalogFencesCurrentLocked(c, fenceMaterializedSource); err != nil {
		return err
	}
	if err := e.catalogJournalPredecessorsCurrentLocked(c); err != nil {
		return err
	}
	for _, d := range c.Descriptors {
		if d != nil {
			if err := access.ValidateACL(read, d); err != nil {
				return err
			}
		}
	}
	return nil
}

// catalogVisibilityPreflightLocked fences only physical preserving-copy
// publication. Private statement adoption and PREPARE carry the first-copy
// observation unchanged; neither installs a physical VM over its predecessor.
func (e *Engine) catalogVisibilityPreflightLocked(c *session.Journal) error {
	for address, shape := range c.Storage {
		if !shape.PreservesVisibility ||
			shape.Rewritten ||
			shape.Original == nil ||
			shape.Replacement == nil ||
			shape.Replacement == shape.Original ||
			shape.Replacement.Generation != shape.Generation {
			continue
		}
		current := e.Storage.Relations[address]
		if current != shape.Original || current.Visibility != shape.ObservedVisibility || current.Auxiliary != shape.ObservedAuxiliary {
			return catalog.Conflict{}
		}
	}
	return nil
}

// Both private preparation and final publication fence the same committed
// originals and names. Private descriptors never replace these observations.
func (e *Engine) catalogJournalPredecessorsCurrentLocked(c *session.Journal) error {
	for a, original := range c.Originals {
		if e.Catalog.State.Get(a) != original {
			return catalog.Conflict{}
		}
	}
	for k, a := range c.Names {
		if e.Catalog.State.NameAddress(k) != a {
			return catalog.Conflict{}
		}
	}
	return nil
}

// Inspect only committed descriptors changed since a captured retirement.
// Candidate overrides matter: an owner removed or rewired by this transaction
// must not impersonate a surviving edge into an absent provider. Both reads
// retain genuine authority; unchanged SQLBody proofs belong to current metadata,
// while replacements belong to candidate metadata.
// Existing expression/ownership observations also fence retained-message
// admission before removals are overlaid; new type/definition edges require absence.
func catalogDependencyPreflight(
	current, candidate catalog.Read,
	observations []session.DependencyObservation,
	originals map[ids.ObjectAddress]catalog.Descriptor,
	successors *[]session.DependencyObservation,
) error {
	var checked []session.DependencyObservation
	// Every observation in this pass reads the same candidate. Cache only the
	// descriptor lookup, including absence. Every target check still runs in
	// observation and committed-owner order.
	var ownerByAddress map[ids.ObjectAddress]catalog.Descriptor
	for i, observation := range observations {
		targets := observation.Targets()
		successor, certified, err := observation.CheckCommittedOwners(current, successors != nil, func(address ids.ObjectAddress, descriptor catalog.Descriptor) error {
			owner, found := ownerByAddress[address]
			if !found {
				owner = candidate.Get(address)
				if len(observations) > 1 {
					if ownerByAddress == nil {
						ownerByAddress = make(map[ids.ObjectAddress]catalog.Descriptor)
					}
					ownerByAddress[address] = owner
				}
			}
			if owner == nil {
				return nil
			}
			for target := range targets {
				if err := visitDefinitionProviders(candidate, owner, func(a ids.ObjectAddress) error {
					if a == target {
						return catalog.Conflict{}
					}
					return nil
				}); err != nil {
					return err
				}
				switch owner := owner.(type) {
				case *catalog.EventTrigger:
					if candidate.Get(target) == nil && owner.Function.Address == target {
						return catalog.Conflict{}
					}
				case *catalog.Procedure:
					if target.ClassID == ids.TypeClassID && candidate.Get(target) != nil {
						continue
					}
					bodyView := candidate
					if committed, ok := descriptor.(*catalog.Procedure); ok && owner.SQLBody == committed.SQLBody {
						// Retained checked bodies keep their committed proof authority,
						// even after candidate metadata removes the supporting key.
						bodyView = current
					}
					found := false
					complete := catalog.VisitProcedureDefinitionDependencies(candidate, bodyView, owner, func(a ids.ObjectAddress) bool {
						found = a == target
						return !found
					})
					if found || !complete {
						return catalog.Conflict{}
					}
				case *catalog.Operator:
					if (target.ClassID != ids.TypeClassID || candidate.Get(target) == nil) && routine.OperatorDependsOn(current, owner, target) {
						return catalog.Conflict{}
					}
				case *catalog.Type:
					if candidate.Get(target) != nil {
						continue
					}
					for _, check := range owner.DomainChecks {
						for _, dependency := range check.Dependencies {
							if dependency.Ref.Address == target {
								return catalog.Conflict{}
							}
						}
					}
					if owner.SQLType.IsDomain() && typedef.UsageDependsOn(owner.SQLType.DomainBase(), target) ||
						owner.SQLType.IsArray() && target == (ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(owner.SQLType.Element().ID())}) {
						return catalog.Conflict{}
					}
				case *catalog.Cast:
					if candidate.Get(target) == nil {
						for _, dependency := range catalog.CastDependencies(owner) {
							if dependency == target {
								return catalog.Conflict{}
							}
						}
					}
				case *catalog.Statistics:
					missing := false
					owner.VisitDependencies(func(dependency ids.ObjectAddress, _ byte) {
						if dependency == target || target.SubID == 0 && dependency.ClassID == target.ClassID && dependency.ObjectID == target.ObjectID {
							missing = candidate.Get(target) == nil
						}
					})
					if missing {
						return catalog.Conflict{}
					}
				case *catalog.Conversion:
					if candidate.Get(target) == nil && (owner.Handler == target || owner.Namespace() == target) {
						return catalog.Conflict{}
					}
				case *catalog.TSParser:
					if candidate.Get(target) == nil && slices.Contains(owner.Dependencies(), target) {
						return catalog.Conflict{}
					}
				case *catalog.TSConfiguration:
					if candidate.Get(target) == nil && slices.Contains(owner.Dependencies(), target) {
						return catalog.Conflict{}
					}
				case *catalog.TSDictionary:
					if candidate.Get(target) == nil && (owner.Template == target || owner.Namespace() == target) {
						return catalog.Conflict{}
					}
				case *catalog.TSTemplate:
					if candidate.Get(target) == nil && (owner.Init == target || owner.Lexize == target || owner.Namespace() == target) {
						return catalog.Conflict{}
					}
				case *catalog.Collation:
					if candidate.Get(target) == nil && owner.Namespace() == target {
						return catalog.Conflict{}
					}
				case *catalog.ForeignObject:
					for _, dependency := range pgcatalog.ForeignDependencies(owner) {
						if dependency != (ids.ObjectAddress{}) && dependency == target {
							return catalog.Conflict{}
						}
					}
				case *catalog.Relation:
					if view.ViewDepends(owner, target) ||
						view.MaterializedExtensionDepends(owner, target) ||
						table.CheckDepends(owner, target) ||
						table.DefaultDepends(owner, target) ||
						table.GenerationDepends(owner, target) ||
						index.ExpressionDepends(owner, target) {
						return catalog.Conflict{}
					}
					for _, rule := range stored.RulesOf(owner) {
						if view.RuleDepends(candidate, rule, target) {
							return catalog.Conflict{}
						}
					}
					if err := owner.VisitTriggers(func(trigger catalog.TriggerFact) error {
						for _, address := range trigger.AutoExtensions {
							if address == target {
								return catalog.Conflict{}
							}
						}
						return nil
					}); err != nil {
						return err
					}
					if candidate.Get(target) == nil {
						for _, column := range owner.Columns {
							if typedef.UsageDependsOn(column.Usage, target) {
								return catalog.Conflict{}
							}
						}
					}
					if owner.Sequence != nil && owner.Sequence.Owned == target {
						// Identity TYPE refreshes this exact internal link under
						// its SRX grant; preserve the existing original fence.
						if !owner.Sequence.Identity || originals[address] != descriptor {
							return catalog.Conflict{}
						}
					}
					if owner.Foreign != nil && owner.Foreign.Server == target {
						return catalog.Conflict{}
					}
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		if certified {
			if checked == nil {
				checked = slices.Clone(observations)
			}
			checked[i] = successor
		}
	}
	if checked != nil {
		*successors = checked
	}
	return nil
}
