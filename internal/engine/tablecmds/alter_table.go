package tablecmds

import (
	"fmt"
	"slices"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/fdw"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

// The strictest captured ALTER grant protects the incarnation until Finish.
// The caller holds core.Engine.mu. Every return releases it before callbacks/scanning.
// admittedAdds optionally collects successful ADD indexes in the caller's action
// list. Callers must ignore the output on error; nil disables admission tracking.
func AlterTableAndUnlock(
	scope *core.StatementScope,
	auth core.AuthorizationView,
	s *parser.AlterTable,
	count int,
	physicalWork *[]AlterTablePhysical,
	admittedAdds *[]int,
) (outcome core.Result, failure error) {
	e := scope.Engine()
	op := scope.Op
	scope.RoutineAuth = auth
	fail := func(err error) (core.Result, error) { e.Mu.Unlock(); return core.Result{}, err }
	if count != 0 {
		return fail(fmt.Errorf("stuntgres: got %d arguments, want 0", count))
	}
	ref, err := e.ResolveRelationReference(auth, s.Name, true)
	if s.IfExists && table.RenameMissing(err) {
		return SkipMissingRelationAndUnlock(scope, s.Name.Parts[len(s.Name.Parts)-1].Text, false)
	}
	if err == nil && ref != scope.LockedRef {
		err = ids.ErrCatalogReplaced
	}
	if err == nil && !(scope.Inheritance.Alter != nil && scope.Inheritance.Alter.Descendant && table.ValidationOnly(s.Actions)) {
		err = auth.Check(access.Requirement{Object: ref, OwnerOnly: true})
	}
	if err != nil {
		return fail(err)
	}
	old := scope.LockedDescriptor.(*catalog.Relation)
	if old.RelationKind == catalog.ForeignRelation {
		for _, action := range s.Actions {
			if err := fdw.CheckConstraint(action.Unique, action.ForeignKey, action.Exclusion); err != nil {
				return fail(err)
			}
			if action.Action == parser.AddColumn {
				if err := fdw.CheckAddedColumn(action.Definition); err != nil {
					return fail(err)
				}
			}
		}
	}
	recordParent := false
	if scope.Inheritance.Alter == nil {
		defer func() {
			if failure == nil && recordParent {
				tag := "ALTER TABLE"
				if s.Materialized {
					tag = "ALTER MATERIALIZED VIEW"
				}
				scope.RecordDDLCommand(tag, ref.Address)
				if command := scope.EventCommand; command != nil && command.CollectDDL {
					command.Commands[len(command.Commands)-1].AlterActions = uint32(len(s.Actions))
				}
			}
		}()
	}
	if s.Materialized && old.RelationKind != catalog.MaterializedViewRelation {
		return fail(sqlstate.New("42809", fmt.Sprintf(`"%s" is not a materialized view`, old.Name())))
	}
	if err := scope.ConstraintPendingPreflight(auth.Catalog, old.Address(), "ALTER TABLE"); err != nil {
		return fail(err)
	}
	// A default action addresses the hierarchy itself; outside the partition
	// shape whitelist it keeps the hierarchy boundary even when another action
	// short-circuited admission.
	if catalog.HierarchyRelation(old) &&
		slices.ContainsFunc(s.Actions, func(action parser.AlterTableAction) bool {
			return action.Action == parser.SetColumnDefault || action.Action == parser.DropColumnDefault
		}) && !table.PartitionAlterActions(old, s.Actions) {
		return fail(sqlstate.New("0A000", "altering partition hierarchies is unsupported"))
	}
	if s.Only && scope.Inheritance.Alter == nil && !catalog.HierarchyRelation(old) {
		s = table.OnlySetNotNull(auth.Catalog, old, s)
	}
	if core.PartitionUniqueReplayAllowed(op, auth, s, old) {
		recordParent = true
		return executePartitionUniqueReplayAndUnlock(scope, auth, s, old)
	}
	if catalog.HierarchyRelation(old) && partition.ExclusionAddActions(s) {
		recordParent = true
		return executePartitionExclusionAddAndUnlock(scope, auth, s, old)
	}
	if catalog.HierarchyRelation(old) && index.PartitionConstraintDropActions(old, s.Actions) {
		recordParent = true
		return executePartitionConstraintDropAndUnlock(scope, auth, old, s)
	}
	if catalog.HierarchyRelation(old) && table.PartitionForeignKeyDropActions(old, s.Actions) {
		recordParent = true
		return executePartitionForeignKeyDropAndUnlock(scope, auth, old, s)
	}
	if len(s.Actions) == 0 {
		return fail(fmt.Errorf("stuntgres: empty ALTER TABLE"))
	}
	if err := typedef.TypedDirectActionsGuard(old, s.Actions); err != nil {
		return fail(err)
	}
	var preparation table.AlterTablePreparation
	if scope.Inheritance.Alter != nil && !scope.Inheritance.Alter.Descendant {
		preparation = table.AlterTablePreparation{Actions: s.Actions, Destination: scope.Inheritance.Alter.Tablespace, Types: scope.Inheritance.Alter.Types}
		preparation.AccessMethod = scope.Inheritance.Alter.AccessMethod
		for _, action := range s.Actions {
			if action.Action == parser.SetLogged || action.Action == parser.SetUnlogged {
				preparation.Persistence, err = table.PreparePersistence(auth.Catalog, old, action.Action, preparation.Persistence)
				if err != nil {
					return fail(err)
				}
			}
		}
	} else {
		preparation, err = prepareAlterTableActions(scope, auth, old, ref, s.Actions)
		if err != nil {
			if len(preparation.Types) == 0 {
				return fail(err)
			}
			// A completed admission followed by a coercion failure still runs
			// the real sequence-AS prephase. Its private stage is discarded,
			// while the caller's already-discarded cache tail stays discarded.
			e.Mu.Unlock()
			stage, stageErr := stageAlterIdentityTypes(scope, auth, old, s.Actions, preparation.Types)
			if scope.Inheritance.Alter == nil {
				e.DiscardCatalogStage(stage)
			}
			if stageErr != nil {
				return core.Result{}, stageErr
			}
			return core.Result{}, err
		}
	}
	// Check the original list before dispatch uses the prepared actions.
	// Relation options keep their ordered validation and final shape guard.
	if scope.Inheritance.Alter == nil && catalog.HierarchyRelation(old) &&
		slices.ContainsFunc(s.Actions, func(a parser.AlterTableAction) bool { return a.Action == parser.AddColumn }) &&
		!table.HasRelationOptions(s.Actions) && !table.PartitionAlterActions(old, s.Actions) {
		return fail(sqlstate.New("0A000", "altering partition hierarchies is unsupported"))
	}
	work, destination, prepared := preparation.Actions, preparation.Destination, preparation.Types
	if len(work) == 0 {
		if err := table.ValidateAlterTablespaceMove(destination); err != nil {
			return fail(err)
		}
		if destination != (ids.ObjectRef{}) {
			if err := auth.View.SepgsqlRelationPostAlter(old); err != nil {
				return fail(err)
			}
		}
		scope.CatalogAuthority = auth.CatalogAuthorityLocked(ref, e.Catalog.State.Get(ref.Address))
		e.Mu.Unlock()
		return core.Result{}, nil
	}
	recordParent = true
	if len(work) != len(s.Actions) {
		if admittedAdds != nil {
			originalActions := s.Actions
			first := len(*admittedAdds)
			defer func() {
				if failure == nil {
					failure = remapAdmittedAdds((*admittedAdds)[first:], work, originalActions)
				}
			}()
		}
		command := *s
		command.Actions = work
		s = &command
	}
	if scope.Inheritance.Alter == nil {
		noop, err := table.ConstraintModeNoOp(old, s.Actions, s.Only)
		if err != nil {
			return fail(err)
		}
		if noop {
			if err := op.Context().Err(); err != nil {
				return fail(err)
			}
			scope.CatalogAuthority = auth.CatalogAuthorityLocked(ref, e.Catalog.State.Get(ref.Address))
			e.Mu.Unlock()
			return core.Result{}, nil
		}
	}
	if table.ValidationOnly(s.Actions) {
		if scope.Inheritance.Alter != nil && scope.Inheritance.Alter.Descendant {
			command := *s
			command.Actions = slices.Clone(s.Actions)
			for i, action := range command.Actions {
				mapped, mapErr := table.ValidationChildAction(old, action)
				if mapErr != nil {
					return fail(mapErr)
				}
				command.Actions[i] = mapped
			}
			s = &command
		}
		allValid := true
		for _, action := range s.Actions {
			selected, selectErr := table.SelectAlterConstraintValidation(old, action.Constraint.Text)
			if selectErr != nil {
				return fail(selectErr)
			}
			allValid = allValid && !selected.Invalid()
		}
		if allValid {
			// Relay original descendant intent without scanning this valid node.
			if scope.Inheritance.Alter != nil && scope.Inheritance.Alter.Descendant {
				for _, action := range s.Actions {
					inheritancePlan(scope).RecordAction(old, old, action)
				}
			}
			e.Mu.Unlock()
			return core.Result{}, nil
		}
	}
	if scope.Inheritance.Alter == nil &&
		!table.ClusterActionsOnly(s.Actions) &&
		!table.ReplicaIdentityOnly(s.Actions) &&
		!access.RowSecurityActions(s.Actions) &&
		!table.TriggerModesOnly(s.Actions) &&
		!table.RuleModesOnly(s.Actions) &&
		!table.RelationOptionsOnly(s.Actions) &&
		(catalog.InheritanceParticipant(auth.Catalog, old) ||
			table.HasRelationshipActions(s.Actions) ||
			catalog.HierarchyRelation(old) && table.PartitionAlterActions(old, s.Actions)) {
		return alterInheritanceAndUnlock(scope, auth, s, count, destination, prepared, preparation.AccessMethod, admittedAdds)
	}
	if scope.Inheritance.Alter == nil || !scope.Inheritance.Alter.Descendant {
		if err := table.InheritanceAlterActionsGuard(auth.Catalog, old, s.Actions); err != nil {
			return fail(err)
		}
	}
	if err := table.VerifyAlterPrimaryPrerequisites(old, s.Actions); err != nil {
		return fail(err)
	}
	if access.RowSecurityActions(s.Actions) {
		if err := table.ValidateAlterTablespaceMove(destination); err != nil {
			return fail(err)
		}
		return stageRowSecurityFlagsAndUnlock(scope, auth, old, access.RowSecurityFlags(old, s.Actions), s.Actions)
	}
	if table.RelationOptionsOnly(s.Actions) {
		next, err := table.RelationOptionsOnlyCandidate(old, s.Actions, destination)
		if err != nil {
			return fail(err)
		}
		return stageRowSecurityFlagsAndUnlock(scope, auth, old, next, s.Actions)
	}
	if table.TriggerModesOnly(s.Actions) {
		if err := table.ValidateAlterTablespaceMove(destination); err != nil {
			return fail(err)
		}
		return triggerModesAndUnlock(scope, auth, old, s)
	}
	if table.RuleModesOnly(s.Actions) {
		if err := table.ValidateAlterTablespaceMove(destination); err != nil {
			return fail(err)
		}
		next := old
		for _, action := range s.Actions {
			if err := op.Context().Err(); err != nil {
				return fail(err)
			}
			next, err = table.RuleModeCandidate(next, action)
			if err != nil {
				return fail(err)
			}
		}
		return stageRowSecurityFlagsAndUnlock(scope, auth, old, next, s.Actions)
	}
	r := &alterTableRun{
		alterTableInputs: alterTableInputs{
			e:           e,
			scope:       scope,
			op:          op,
			auth:        auth,
			preparation: preparation,
			prepared:    prepared,
		},
		AlterTablePhysical: AlterTablePhysical{
			ref:         ref,
			old:         old,
			destination: destination,
		},
	}
	if err := r.captureLocked(s.Actions); err != nil {
		return fail(err)
	}
	if r.scope.Inheritance.Alter == nil || !r.scope.Inheritance.Alter.Descendant {
		r.scope.CatalogAuthority = r.auth.CatalogAuthorityLocked(r.ref, r.e.Catalog.State.Get(r.ref.Address))
	}
	r.e.Mu.Unlock()
	defer func() {
		if r.scope.Inheritance.Alter == nil {
			r.e.DiscardCatalogStage(r.stage)
		}
	}()
	originalDefinition := r.op.Definition
	if r.scope.Inheritance.Alter != nil {
		r.op.Definition = core.StageDefinitions(r.scope.Inheritance.Alter.Stage)
		r.auth.Definition = r.op.Definition
	}
	defer func() { r.op.Definition = originalDefinition }()
	preparedStage, err := stageAlterIdentityTypes(r.scope, r.auth, r.old, s.Actions, r.prepared)
	r.stage = preparedStage
	if r.stage == nil && r.scope.Inheritance.Alter != nil {
		r.stage = r.scope.Inheritance.Alter.Stage
	}
	if err != nil {
		return core.Result{}, err
	}
	r.beginCandidate(s.Actions)
	// Keep shape/generated/identity phases. Index metadata precedes other
	// constraint bindings; historical row checks run only after index builds.
	for pass := range alterPassCount {
		if err := r.runPass(pass, s.Actions, admittedAdds); err != nil {
			return core.Result{}, err
		}
	}
	if err := r.stageSerialsAndDefaults(s.Actions); err != nil {
		return core.Result{}, err
	}
	r.next = table.PreserveTriggerModes(r.stagedModes, r.next)
	r.op.Definition = originalDefinition
	r.auth.Definition = nil
	done, err := r.finishCandidate(s.Actions)
	if done || err != nil {
		return core.Result{}, err
	}
	if err := r.installCandidate(); err != nil {
		return core.Result{}, err
	}
	if err := r.rebuildConstraints(); err != nil {
		return core.Result{}, err
	}
	if err := r.stageForeignKeys(s.Actions); err != nil {
		return core.Result{}, err
	}
	// Misc resolves only after every ADD definition, including deferred FKs.
	if err := r.runMisc(s.Actions, s.Only); err != nil {
		return core.Result{}, err
	}
	done, err = r.settleCandidate(s.Actions)
	if done || err != nil {
		return core.Result{}, err
	}
	physical, err := r.planPhysical()
	if err != nil {
		return core.Result{}, err
	}
	if physicalWork != nil {
		*physicalWork = append(*physicalWork, physical)
		return core.Result{}, nil
	}
	layouts := r.stage.IndexesOrZero().Layouts
	phase, err := r.e.PublishAlterMetadata(
		r.scope,
		r.stage,
		map[ids.ObjectAddress]bool{r.ref.Address: true},
		map[ids.ObjectAddress]bool{r.ref.Address: r.validityOnly},
	)
	if err != nil {
		return core.Result{}, err
	}
	result, err := finishAlterPhysical(r.scope, phase, &physical, layouts)
	if err == nil {
		err = r.e.FinishAlterValidation(r.scope, phase)
	}
	if err == nil {
		view.EmitCascade(r.op, r.stage.Drop.CascadeNames)
	}
	return result, err
}
