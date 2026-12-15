package core

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/catalogreplace"
	"stuntgres/internal/engine/fdw"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/sqltype"
)

// Preserve session-owned temporary namespaces and generations during persistent
// replacement. Imported identity collisions are remapped, never temp identities.
func (e *Engine) preserveTemporaryRelock(
	ctx context.Context,
	next *catalog.State,
	relations map[ids.ObjectAddress]*storage.Relation,
	sequences map[ids.ObjectAddress]*storage.SequenceGenerator,
	restoreOp *session.Operation,
	indexes *index.Snapshot,
	principal catalog.ProcedureRemapper,
	oids *catalog.OIDReservation,
) error {
	e.Catalog.RetainDatabasesLocked(next)
	if principal == nil {
		tablespaces, err := takeReplacementTablespaces(next)
		if err != nil {
			return err
		}
		if err := e.retainTablespaceAuthorityLocked(next, tablespaces); err != nil {
			return err
		}
	}
	if e.Catalog.State.ParameterIncarnation() == ^uint64(0) {
		return ids.ErrCatalogReplaced
	}
	next.SetParameterIncarnation(e.Catalog.State.ParameterIncarnation() + 1)
	if err := e.remintParametersLocked(next, oids); err != nil {
		return err
	}
	if err := e.remintSubscriptionsLocked(ctx, next, oids); err != nil {
		return err
	}
	e.Catalog.RetainOtherSubscriptionsLocked(next)
	current := e.Catalog.Current()
	if err := e.checkTemporaryRelationSourcesReplacementLocked(); err != nil {
		return err
	}
	if err := catalogreplace.CheckTemporaryRuleSourcesLocked(current, e.Catalog.Read(next)); err != nil {
		return err
	}
	if err := fdw.RebindReplacementProviders(current, e.Foreign, next); err != nil {
		return err
	}
	temporary, err := catalogreplace.TemporarySet(current, next)
	if err != nil {
		return err
	}
	hstoreType, err := catalogreplace.CheckTemporaryHstoreType(current, next, temporary)
	if err != nil {
		return err
	}
	// Authenticate installations against the coherent imported type graph
	// before TEMP retention swaps in builtin codecs from the destination.
	fixed, err := catalogreplace.CompatibleInstallationIdentities(current, e.Catalog.Read(next))
	if err != nil {
		return err
	}
	fixed = hstoreType.AnchorIdentities(fixed)
	// Restore the exact live builtin codecs in this private candidate before
	// checking the full TEMP policy runtime manifest. No allocator/publication
	// work occurs before dependency compatibility is established.
	typesChanged, retainedTypes := catalogreplace.RetainTemporaryBuiltinTypes(current, next, temporary)
	if err := catalogreplace.CheckTemporaryDependencies(current, next, temporary); err != nil {
		return err
	}
	if err := catalogreplace.RetainTemporaryViewProvidersLocked(current, next, temporary); err != nil {
		return err
	}
	var constraints []catalog.AliasOrderConstraint
	if len(temporary) != 0 || len(fixed) != 0 {
		constraints, err = stored.RangeIdentityConstraints(ctx, next, relations)
		if err != nil {
			return err
		}
	}
	mapping, err := catalogreplace.ReplacementCollisionMapping(
		ctx,
		next,
		temporary,
		fixed,
		constraints,
		func(floor ids.OID) (ids.OID, error) { return e.Catalog.AllocateOIDFromLocked(&oids.Next, floor) },
	)
	if err != nil {
		return err
	}
	mapping, err = catalogreplace.ProvenanceCollisionMapping(
		next,
		temporary,
		mapping,
		func(floor ids.OID) (ids.OID, error) { return e.Catalog.AllocateOIDFromLocked(&oids.Next, floor) },
	)
	if err != nil {
		return err
	}
	if err := typedef.ImportScalarTypesLocked(next, mapping, e.Catalog.AllocateEnumMemberLocked); err != nil {
		return err
	}
	defer func() { next.SetScalarImports(nil) }()
	if err := hstoreType.RetainImportedGeneration(next, mapping, retainedTypes); err != nil {
		return err
	}
	domainsChanged, err := typedef.ReownDomainTypes(next, mapping, true, routine.RangeTypeRebinder(ctx, next, mapping), retainedTypes)
	if err != nil {
		return err
	}
	typedef.RefreshScalarImportDestinations(next)
	indexes.CaptureMapping(mapping, next.ScalarImports())
	if typesChanged || domainsChanged || len(mapping) != 0 || len(next.ScalarImports()) != 0 || next.ACLItemImport() != nil {
		if err := stored.ReownScalarTypes(next, relations, mapping); err != nil {
			return err
		}
	}
	next.SetEpoch(e.Catalog.State.Epoch() + 1)
	candidate := e.Catalog.Read(next)
	typ := func(old *sqltype.Descriptor) *sqltype.Descriptor {
		if old == nil {
			return nil
		}
		address := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(old.ID())}
		if target, ok := mapping[address]; ok {
			address = target
		}
		current, _ := candidate.LookupType(sqltype.ID(address.ObjectID))
		return current
	}
	routineRemap := stored.NewRoutineRemapContext(ctx, candidate, mapping, typ, principal, false)
	if err := catalogreplace.RemapReplacementIdentities(current, next, temporary, mapping, relations, sequences, routineRemap); err != nil {
		return err
	}
	if err := stored.ReownInstalledDomainChecks(candidate, next, mapping, false, routineRemap); err != nil {
		return err
	}
	if err := routine.RebindRoutineDefinitions(next, routineRemap); err != nil {
		return err
	}
	if err := stored.ReownExpressions(candidate, next, mapping, false, routineRemap); err != nil {
		return err
	}
	if err := reownReplayTreeRows(ctx, candidate, relations, mapping, routineRemap); err != nil {
		return err
	}
	if err := index.RebindImportedExclusions(candidate); err != nil {
		return err
	}
	if err := index.RebindImportedGinKeys(ctx, candidate); err != nil {
		return err
	}
	installedStage, err := e.repairRemappedGenerationsRelock(ctx, next, relations, sequences, mapping, restoreOp, indexes)
	if err != nil {
		return err
	}
	// Demanded repair handed off destination replacement authority. Its local
	// predecessors and this reservation's peer/shared frontiers must all remain
	// current before any live TEMP container is grafted into the private stage.
	if e.Catalog.NextOID() != oids.Base || !e.sharedOIDReservationCurrentLocked(*oids) {
		return ids.ErrCatalogReplaced
	}
	operators := catalog.OperatorIndexEdit{Index: next.OperatorNames()}
	procedures := catalog.ProcedureIndexEdit{Index: next.ProcedureNames()}
	for a, d := range temporary {
		operators.Replace(next.Get(a), d)
		procedures.Replace(next.Get(a), d)
		next.SetDescriptor(a, d)
		next.BindName(catalog.DescriptorNameKey(d), a)
		// Repair may have published these candidate containers into its engine.
		// The target mutex is already held. A distinct stage is isolated and
		// has finished provider evaluation; no callback runs under both locks.
		if installedStage != nil && installedStage != e {
			installedStage.Mu.Lock()
		}
		if rows := e.Storage.Relations[a]; rows != nil {
			if installedStage == nil {
				relations[a] = rows
			} else {
				installedStage.Storage.InstallRelationLocked(a, rows)
			}
		}
		if g := e.Storage.Sequences[a]; g != nil {
			if installedStage == nil {
				sequences[a] = g
			} else {
				installedStage.Storage.InstallSequenceLocked(a, g)
			}
		}
		if installedStage != nil && installedStage != e {
			installedStage.Mu.Unlock()
		}
	}
	if err := catalogreplace.RetainTemporaryInitialPrivileges(current, next, temporary); err != nil {
		return err
	}
	if err := catalogreplace.RetainTemporarySecurityLabels(current, next, temporary); err != nil {
		return err
	}
	next.SetOperatorNames(operators.Index)
	next.SetProcedureNames(procedures.Index)
	if err := e.remapRetainedTemporaryDescriptorsLocked(ctx, current, next, temporary); err != nil {
		return err
	}
	previous := make(map[ids.ObjectAddress]catalog.Descriptor, next.DescriptorCount())
	for address, descriptor := range next.Descriptors() {
		previous[address] = descriptor
	}
	if err := catalogreplace.RemapViewRuleOIDs(
		e.Catalog.Read(next),
		func() (ids.OID, error) { return e.Catalog.AllocateOIDFromLocked(&oids.Next, 0) },
	); err != nil {
		return err
	}
	if err := table.RemapInheritanceConstraintOrigins(next, previous); err != nil {
		return err
	}
	if err := table.RemapRetiredConstraints(e.Catalog.Domain, next, previous); err != nil {
		return err
	}
	if err := table.RemapPhysicalNotNull(e.Catalog.Read(next), previous); err != nil {
		return err
	}
	for _, descriptor := range next.Descriptors() {
		if relation, ok := descriptor.(*catalog.Relation); ok && len(relation.Security.Policies) != 0 {
			if err := view.ValidatePolicies(e.Catalog.Read(next), relation); err != nil {
				return err
			}
		}
		if relation, ok := descriptor.(*catalog.Relation); ok {
			if err := typedef.ValidateTypedAttachment(e.Catalog.Read(next), relation); err != nil {
				return err
			}
		}
		if relation, ok := descriptor.(*catalog.Relation); ok && relation.Inheritance != nil {
			if err := table.ValidateInheritance(e.Catalog.Read(next), relation); err != nil {
				return err
			}
		}
		if relation, ok := descriptor.(*catalog.Relation); ok && relation.View != nil {
			if err := view.ValidateViewDefinition(e.Catalog.Read(next), relation); err != nil {
				return err
			}
		}
	}
	return nil
}

// Called under Engine.Mu after procedure installation; it never locks.
func (e *Engine) remapRetainedTemporaryDescriptorsLocked(
	ctx context.Context,
	current catalog.Read,
	next *catalog.State,
	temporary map[ids.ObjectAddress]catalog.Descriptor,
) error {
	// These consumers originate in the captured destination, not the import.
	// Verify their principal provenance without applying source-name mapping.
	targetProcedure := e.retainedRoutineProcedureRemapper(current)
	remap := func(ref ids.ObjectRef) ids.ObjectRef { ref.Epoch = next.Epoch(); return ref }
	typ := func(typ *sqltype.Descriptor) *sqltype.Descriptor { return typ }
	for address, descriptor := range temporary {
		if statistics, ok := descriptor.(*catalog.Statistics); ok {
			// Genuine destination TEMP recipes keep object addresses, but every
			// expression/input/provider reference must join the new epoch too.
			relation := statistics.Relation.Address
			if statistics.Relation.Domain() != current.Domain() || statistics.Relation.Epoch != current.Epoch() ||
				temporary[relation] == nil && next.Get(relation) != current.Get(relation) {
				return fmt.Errorf("stuntgres: catalog replacement with incompatible live temporary statistics dependencies is unsupported")
			}
			view := e.Catalog.Read(next)
			collation := stored.NewRoutineRemapContext(ctx, view, nil, typ, targetProcedure, false).Collation
			replacement, err := stored.RemapStatisticsExpressions(view, statistics, remap, typ, targetProcedure, collation)
			if err != nil {
				return err
			}
			next.SetDescriptor(address, replacement)
			if err := (catalog.StatisticsProvider{}).Validate(view, replacement); err != nil {
				return err
			}
			continue
		}
		relation, ok := descriptor.(*catalog.Relation)
		if !ok || relation.View == nil && len(relation.Security.Policies) == 0 && len(stored.RulesOf(relation)) == 0 && !relation.HasTriggers() {
			continue
		}
		view := e.Catalog.Read(next)
		replacement, err := remapRetainedTemporaryRelation(view, relation, remap, typ, targetProcedure)
		if err != nil {
			return err
		}
		next.SetDescriptor(address, replacement)
	}
	return nil
}

// Pure relation transformation; uses no Engine state or lock.
func remapRetainedTemporaryRelation(
	view catalog.Read,
	relation *catalog.Relation,
	remap func(ids.ObjectRef) ids.ObjectRef,
	typ func(*sqltype.Descriptor) *sqltype.Descriptor,
	targetProcedure catalog.ProcedureRemapper,
) (*catalog.Relation, error) {
	// Replacement preflight certified these exact TEMP providers. They
	// enter the candidate after imported expressions have been remapped,
	// so advance their frozen definition refs without applying import IDs.
	if len(relation.Security.Policies) != 0 {
		replacement, err := stored.RemapPolicies(view, relation, nil, remap, typ, nil, targetProcedure)
		if err != nil {
			return nil, err
		}
		relation = replacement
	}
	if len(stored.RulesOf(relation)) != 0 {
		replacement, err := stored.RemapRules(view, relation, nil, remap, typ, nil, targetProcedure)
		if err != nil {
			return nil, err
		}
		relation = replacement
	}
	if relation.View != nil {
		original := stored.ViewOf(relation)
		retained := true
		for ref, captured := range original.References() {
			if procedure, ok := captured.(*catalog.Procedure); ok {
				if _, err := targetProcedure(procedure); err != nil {
					return nil, err
				}
			}
			retained = retained && stored.ViewReferenceValid(view, relation, ref)
		}
		// Preserve the exact contextual TEMP lifetime when its original
		// references already bridge this candidate. Only a real lifetime
		// conversion requires a new presentation/consumer descriptor.
		if !retained {
			definition, err := stored.RemapView(view, original, nil, remap, typ, nil, targetProcedure)
			if err != nil {
				return nil, err
			}
			updated := *relation
			updated.View = stored.ViewPayload(definition)
			relation = &updated
		}
	}
	if relation.HasTriggers() {
		replacement, err := stored.RemapTriggers(view, relation, nil, remap, typ, nil, targetProcedure)
		if err != nil {
			return nil, err
		}
		relation = replacement
	}
	return relation, nil
}

// Called under Engine.mu at preallocation and final replacement admission.
// Retained TEMP relations cannot substitute persistent inheritance or OF
// sources: control checks the inheritance parents, then the typed check runs.
func (e *Engine) checkTemporaryRelationSourcesReplacementLocked() error {
	if err := catalogreplace.CheckTemporaryRelationSourcesLocked(e.Catalog.State); err != nil {
		return err
	}
	return typedef.CheckTemporaryTypedReplacementLocked(e.Catalog.State)
}
