package tablecmds

import (
	"fmt"
	"maps"
	"slices"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/fdw"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// The strictest captured ALTER grant protects the incarnation until Finish.
// The caller holds core.Engine.mu. Every return releases it before callbacks/scanning.
// admittedAdds optionally collects successful ADD indexes in the caller's action
// list. Callers must ignore the output on error; nil disables admission tracking.
func AlterTableLocked(e *core.Engine, scope *core.StatementScope, op *session.Operation, auth core.AuthorizationView, s *parser.AlterTable, count int, physicalWork *[]AlterTablePhysical, admittedAdds *[]int) (outcome core.Result, failure error) {
	scope.RoutineAuth = auth
	fail := func(err error) (core.Result, error) { e.Mu.Unlock(); return core.Result{}, err }
	if count != 0 {
		return fail(fmt.Errorf("stuntgres: got %d arguments, want 0", count))
	}
	ref, err := e.ResolveRelationReference(auth, s.Name, true)
	if s.IfExists && table.RenameMissing(err) {
		return SkipMissingRelationLocked(e, scope, op, s.Name.Parts[len(s.Name.Parts)-1].Text, false)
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
	// A default action addresses the hierarchy itself, so every list containing
	// one retains the standalone partition boundary even when its other actions
	// are individually admitted.
	if old.RelationKind != catalog.ForeignRelation && catalog.HierarchyRelation(old) {
		for _, action := range s.Actions {
			if action.Action == parser.SetColumnDefault || action.Action == parser.DropColumnDefault {
				return fail(sqlstate.New("0A000", "altering partition hierarchies is unsupported"))
			}
		}
	}
	if s.Only && scope.Inheritance.Alter == nil && !catalog.HierarchyRelation(old) {
		s = table.OnlySetNotNull(auth.Catalog, old, s)
	}
	if core.PartitionUniqueReplayAllowed(op, auth, s, old) {
		recordParent = true
		return executePartitionUniqueReplayLocked(e, scope, op, auth, s, old)
	}
	if catalog.HierarchyRelation(old) && partition.ExclusionAddActions(s) {
		recordParent = true
		return executePartitionExclusionAddLocked(e, scope, op, auth, s, old)
	}
	if catalog.HierarchyRelation(old) && index.PartitionConstraintDropActions(old, s.Actions) {
		recordParent = true
		return executePartitionConstraintDropLocked(e, scope, auth, old, s)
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
		preparation, err = prepareAlterTableActions(e, scope, op, auth, old, ref, s.Actions)
		if err != nil {
			if len(preparation.Types) == 0 {
				return fail(err)
			}
			// A completed admission followed by a coercion failure still runs
			// the real sequence-AS prephase. Its private stage is discarded,
			// while the caller's already-discarded cache tail stays discarded.
			e.Mu.Unlock()
			stage, stageErr := stageAlterIdentityTypes(e, scope, op, auth, old, s.Actions, preparation.Types)
			if scope.Inheritance.Alter == nil {
				e.DiscardCatalogStage(stage)
			}
			if stageErr != nil {
				return core.Result{}, stageErr
			}
			return core.Result{}, err
		}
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
	if scope.Inheritance.Alter == nil && !table.ClusterActionsOnly(s.Actions) && !table.ReplicaIdentityOnly(s.Actions) && !access.RowSecurityActions(s.Actions) && !table.TriggerModesOnly(s.Actions) && !table.RuleModesOnly(s.Actions) && !table.RelationOptionsOnly(s.Actions) && (catalog.InheritanceParticipant(auth.Catalog, old) || table.HasRelationshipActions(s.Actions) || catalog.HierarchyRelation(old) && table.PartitionConstraintActions(old, s.Actions)) {
		return alterInheritanceLocked(e, scope, op, auth, s, count, destination, prepared, preparation.AccessMethod, admittedAdds)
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
		return stageRowSecurityFlagsLocked(e, scope, op, auth, old, access.RowSecurityFlags(old, s.Actions), s.Actions)
	}
	if table.RelationOptionsOnly(s.Actions) {
		next, err := table.RelationOptionsOnlyCandidate(old, s.Actions, destination)
		if err != nil {
			return fail(err)
		}
		return stageRowSecurityFlagsLocked(e, scope, op, auth, old, next, s.Actions)
	}
	if table.TriggerModesOnly(s.Actions) {
		if err := table.ValidateAlterTablespaceMove(destination); err != nil {
			return fail(err)
		}
		return triggerModesLocked(e, scope, op, auth, old, s)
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
		return stageRowSecurityFlagsLocked(e, scope, op, auth, old, next, s.Actions)
	}
	r := &alterTableRun{e: e, scope: scope, op: op, auth: auth, ref: ref, old: old, preparation: preparation, destination: destination, prepared: prepared}
	r.validityOnly = table.ValidationOnly(s.Actions) || table.ColumnStorageOnly(s.Actions) || table.ColumnStatisticsOnly(s.Actions) || table.ReplicaIdentityOnly(s.Actions)
	r.changes = r.scope.PendingCatalog()
	if r.scope.Inheritance.Alter == nil {
		r.changes = r.changes.Clone()
	}
	for _, capture := range foreignKeysOrZero(r.scope).ValidationKeys {
		if r.e.PrivateStorageLocked(r.changes, capture.Target.Address) != capture.Storage {
			return fail(ids.ErrCatalogReplaced)
		}
		if r.validityOnly {
			r.changes.AddFence(session.NewStorageIdentityFence(capture.Target.Address, r.e.Storage.Relations[capture.Target.Address]))
		} else {
			r.changes.AddFence(session.NewStorageReadFence(capture.Target.Address, r.e.Storage.Relations[capture.Target.Address]))
		}
		for _, source := range []*catalog.Relation{capture.Parent, capture.Provider} {
			if source == nil || r.auth.Catalog.Get(source.Address()) != source {
				return fail(ids.ErrCatalogReplaced)
			}
			if _, recorded := r.changes.Originals[source.Address()]; !recorded {
				r.changes.Originals[source.Address()] = r.e.Catalog.State.Get(source.Address())
			}
		}
	}
	r.relationshipOnly = table.RelationshipOnly(s.Actions)
	// Virtual partition nodes share the candidate/provider/publication pipeline,
	// but have no heap. The inheritance plan visits physical descendants with
	// their own storage, validators and journal fences.
	r.physicalRows = r.old.RelationKind.Stored() && !table.MetadataOnlyActions(s.Actions)
	r.grantCatalog = r.e.Catalog.State
	if !r.relationshipOnly && r.physicalRows {
		r.original = r.e.Storage.Relations[r.ref.Address]
		r.store = r.e.PrivateStorageLocked(r.changes, r.ref.Address)
		if r.store == nil {
			return fail(fmt.Errorf("stuntgres: relation storage is missing"))
		}
		exists := false
		if r.changes != nil {
			r.shape, exists = r.changes.Storage[r.ref.Address]
		}
		if !exists {
			r.shape = session.StorageChange{Original: r.original, Root: r.original.Versions, Ends: r.original.Ends, ObservedVisibility: r.original.Visibility, ObservedAuxiliary: r.original.Auxiliary, Generation: r.original.Generation, Replacement: r.store, Relation: r.old}
		}
		if r.validityOnly {
			r.changes.AddFence(session.NewStorageIdentityFence(r.ref.Address, r.original))
		} else {
			r.changes.AddFence(session.NewStorageReadFence(r.ref.Address, r.original))
		}
		r.frontier = r.e.Visibility.CommitSeq()
		r.snapshot, r.snapshotExists = r.scope.Owner.Roots[r.ref.Address]
	}
	for _, action := range s.Actions {
		if action.Action == parser.DropColumn {
			r.columnDropPath, err = core.ReferencePath(r.auth)
			if err != nil {
				return fail(err)
			}
			break
		}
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
	preparedStage, err := stageAlterIdentityTypes(r.e, r.scope, r.op, r.auth, r.old, s.Actions, r.prepared)
	r.stage = preparedStage
	if r.stage == nil && r.scope.Inheritance.Alter != nil {
		r.stage = r.scope.Inheritance.Alter.Stage
	}
	if err != nil {
		return core.Result{}, err
	}
	r.next = r.old
	if state := r.scope.Inheritance.Alter; state != nil && state.Descendant {
		r.stagedModes, _ = state.Stage.Get(r.old.Address()).(*catalog.Relation)
	}
	r.definition = inheritancePreparedNode(r.scope)
	r.hasAttachments = false
	r.hasForeignKeys = len(foreignKeysOrZero(r.scope).AlterKeys) != 0
	r.hasValidations = slices.ContainsFunc(s.Actions, func(a parser.AlterTableAction) bool {
		return a.Action == parser.ValidateConstraint || parser.IsAlterConstraint(a.Action)
	})
	r.hasRuleModes = slices.ContainsFunc(s.Actions, func(a parser.AlterTableAction) bool { return table.RuleModeAction(a.Action) })
	r.hasTriggerModes = slices.ContainsFunc(s.Actions, func(a parser.AlterTableAction) bool { return table.TriggerModeAction(a.Action) })
	r.hasCluster = slices.ContainsFunc(s.Actions, func(a parser.AlterTableAction) bool {
		return a.Action == parser.ClusterOn || a.Action == parser.SetWithoutCluster
	})
	r.hasColumnStorage = slices.ContainsFunc(s.Actions, func(a parser.AlterTableAction) bool { return table.ColumnStorageAction(a.Action) })
	r.hasColumnStatistics = slices.ContainsFunc(s.Actions, func(a parser.AlterTableAction) bool { return table.ColumnStatisticsAction(a.Action) })
	r.hasReplicaIdentity = slices.ContainsFunc(s.Actions, func(a parser.AlterTableAction) bool { return a.Action == parser.SetReplicaIdentity })
	r.materializedOptions = false
	for _, action := range s.Actions {
		r.hasAttachments = r.hasAttachments || action.Action == parser.AddUsingIndex
		r.materializedOptions = r.materializedOptions || r.old.RelationKind == catalog.MaterializedViewRelation && table.RelationOptionsAction(action.Action)
	}
	// Keep shape/generated/identity phases. Index metadata precedes other
	// constraint bindings; historical row checks run only after index builds.
	for pass := range 10 {
		typeIndex := 0
		attachmentIndex := 0
		for actionIndex, action := range s.Actions {
			selected := table.AlterActionPhase(action.Action) == pass
			if selected && r.materializedOptions && table.RelationOptionsAction(action.Action) {
				// MV storage properties share source-ordered misc validation,
				// regardless of which ALTER spelling addressed the relation.
				selected = false
			}
			if !selected {
				continue
			}
			if err := r.op.Context().Err(); err != nil {
				return core.Result{}, err
			}
			before := r.next
			var added table.AddedColumn
			cachedNext, cachedAdded, cached, cachedErr := consumeInheritancePreparedAction(r.scope, r.stage, r.definition, actionIndex, r.next, r.ref, r.changes)
			if cached {
				r.next, added, err = cachedNext, cachedAdded, cachedErr
			} else if action.Action == parser.SetWithoutOIDs {
				// Accepted compatibility syntax; no physical OID column exists.
			} else if table.RelationOptionsAction(action.Action) {
				r.next, err = table.RelationOptionsCandidate(r.next, action)
			} else if table.RelationshipAction(action.Action) {
				r.next, err = inheritanceRelationshipCandidate(r.scope, r.stage, r.next, actionIndex, action)
			} else if action.Action == parser.AddIdentity || action.Action == parser.DropIdentity || action.Action == parser.SetIdentity {
				r.stage = authorizedStage(r.e, r.stage, r.auth, r.op.Session)
				r.next, err = identityCandidate(r.e, r.scope, r.auth, r.stage, r.next, action)
			} else if action.Action == parser.SetExpression || action.Action == parser.DropExpression {
				var attribute int32
				r.next, attribute, err = GenerationCandidate(r.e, r.scope, r.op, r.auth, r.next, action)
				if err == nil && attribute != 0 && !slices.Contains(r.replacements, attribute) {
					r.replacements = append(r.replacements, attribute)
				}
			} else if action.Action == parser.DropColumn {
				if _, exists := r.next.Index[action.Column.Text]; exists {
					r.stage = authorizedStage(r.e, r.stage, r.auth, r.op.Session)
					r.stage.DependencyPath = r.columnDropPath
				}
				r.next, err = DropColumnCandidate(r.scope, r.stage, r.next, r.ref, action, r.changes)
			} else if action.Action == parser.AddColumn {
				r.next, added, err = AddColumnCandidate(r.e, r.scope, r.op, r.auth, r.next, action, nil)
			} else if action.Action == parser.AlterColumnType {
				var transformation index.ColumnTransformation
				captured := r.prepared[typeIndex]
				typeIndex++
				r.next, transformation, err = AlterTypeCandidate(r.e, r.scope, r.op, r.auth, r.stage, r.old, r.next, r.ref, action, captured)
				if err == nil {
					r.transformations = append(r.transformations, transformation)
				}
			} else if action.Action == parser.AddUsingIndex {
				r.next, err = stageUsingIndex(r.e, r.op, r.stage, r.next, r.attachments[attachmentIndex])
				attachmentIndex++
			} else if action.Action == parser.AddUnique {
				if r.stage == nil {
					r.stage = r.e.BeginCatalogStage(r.auth.Catalog)
					r.stage.AuthorizeLocked(r.auth, r.op.Session)
				}
				r.next, err = stageAddedUnique(r.e, r.op, r.auth, r.stage, r.next, action.Unique)
				if err == nil {
					r.addedIndexes = append(r.addedIndexes, r.next.Constraints.Unique[len(r.next.Constraints.Unique)-1].Index)
				}
			} else if action.Action == parser.AddExclusion {
				r.stage = authorizedStage(r.e, r.stage, r.auth, r.op.Session)
				copy := *r.next
				copy.Constraints.Exclusion = slices.Clone(r.next.Constraints.Exclusion)
				r.next = &copy
				r.e.Mu.Lock()
				err = index.StageExclusion(TableHost{core.DDLHost{E: r.e, Op: r.op, CatalogStage: r.stage}}, r.auth, r.scope.Input, r.next, action.Exclusion, true)
				r.e.Mu.Unlock()
				if err == nil {
					r.addedIndexes = append(r.addedIndexes, r.next.Constraints.Exclusion[len(r.next.Constraints.Exclusion)-1].Index)
				}
			} else if action.Action == parser.DropColumnDefault {
				r.next, err = dropColumnDefaultCandidate(r.scope, r.next, action)
			} else {
				r.next, err = table.NotNullCandidate(r.op, r.auth.Catalog, r.next, action, inheritancePlan(r.scope).NotNullMode(action.Column.Text))
			}
			if err == nil && action.Action == parser.AddNotNull {
				err = inheritancePlan(r.scope).OnlyCreatedConstraint(before, r.next)
			}
			if err != nil {
				return core.Result{}, err
			}
			if r.e.Sepgsql != nil && action.Action == parser.AddColumn && added.Column != nil {
				r.stage = authorizedStage(r.e, r.stage, r.auth, r.op.Session)
				if err = r.stage.SepgsqlPostCreateColumn(r.next, added.Attribute); err != nil {
					return core.Result{}, err
				}
			}
			if r.e.Sepgsql != nil && (action.Action == parser.SetNotNull || action.Action == parser.DropNotNull) {
				if slot, exists := before.Index[action.Column.Text]; exists {
					attribute := before.Attributes[slot]
					had := slices.ContainsFunc(before.Constraints.NotNull, func(n catalog.NotNullConstraint) bool { return n.Attribute == attribute })
					has := slices.ContainsFunc(r.next.Constraints.NotNull, func(n catalog.NotNullConstraint) bool { return n.Attribute == attribute })
					if action.Action == parser.SetNotNull && !had && has || action.Action == parser.DropNotNull && had && !has {
						r.stage = authorizedStage(r.e, r.stage, r.auth, r.op.Session)
						address := r.next.Address()
						address.SubID = attribute
						if err = r.stage.SepgsqlPostAlter(r.next, address, false); err != nil {
							return core.Result{}, err
						}
					}
				}
			}
			if r.e.Sepgsql != nil && action.Action == parser.AlterColumnType {
				r.stage = authorizedStage(r.e, r.stage, r.auth, r.op.Session)
				address := r.next.Address()
				address.SubID = r.next.Attributes[r.next.Index[action.Column.Text]]
				if err = r.stage.SepgsqlPostAlter(r.next, address, false); err != nil {
					return core.Result{}, err
				}
			}
			if r.e.Sepgsql != nil && table.RelationOptionsAction(action.Action) && len(action.Options) != 0 {
				r.stage = authorizedStage(r.e, r.stage, r.auth, r.op.Session)
				if err = r.stage.SepgsqlPostAlter(r.next, r.next.Address(), false); err != nil {
					return core.Result{}, err
				}
			}
			if added.Column != nil {
				r.additions = append(r.additions, added)
				if added.Declaration.Generation != nil && !slices.Contains(r.replacements, added.Attribute) {
					r.replacements = append(r.replacements, added.Attribute)
				}
				if admittedAdds != nil {
					*admittedAdds = append(*admittedAdds, actionIndex)
				}
			}
			r.scope.RecordAlterDeletion(r.auth, before, r.next, action)
			inheritancePlan(r.scope).RecordAction(before, r.next, action)
		}
		if pass == 0 {
			if r.definition != nil {
				if r.definition.AfterDropOld != r.next {
					return core.Result{}, ids.ErrCatalogReplaced
				}
				if r.definition.AfterDropError != nil {
					err = r.definition.AfterDropError
				} else if r.definition.AfterDrop != nil {
					r.next, err = consumePreparedDrop(r.scope, r.stage, preparedDropOf(r.definition.AfterDrop), r.next, r.ref, r.changes)
				}
			} else {
				r.next, r.stage, err = stageDroppedConstraintIndexes(r.e, r.scope, r.auth, r.stage, r.old, r.next, s.Actions, r.changes)
			}
			if err == nil {
				cleanupView := r.auth.Catalog
				if r.stage != nil {
					cleanupView = r.e.StageRead(r.stage)
				}
				r.next = table.ReleaseRetiredTypeConstraints(cleanupView, r.next, s.Actions)
				r.next = table.ReleaseInheritedTypeConstraints(cleanupView, inheritancePlan(r.scope), r.next, s.Actions)
			}
			if err == nil {
				r.pendingChecks, err = table.CaptureAlterTypeChecks(r.op, r.auth.Catalog, r.old, r.next, s.Actions)
			}
			if err == nil {
				r.pendingIndexes, err = CaptureAlterTypeIndexes(r.scope, r.auth.Catalog, r.old, r.next, s.Actions)
			}
		} else if pass == 1 {
			r.next, r.typeChecks, err = RebindAlterTypeChecks(r.e, r.scope, r.op, r.auth, r.ref, r.next, r.pendingChecks)
			if err == nil && len(r.pendingIndexes) > 0 {
				r.stage = authorizedStage(r.e, r.stage, r.auth, r.op.Session)
				err = RebindAlterTypeIndexes(r.e, r.scope, r.auth, r.next, r.stage, r.pendingIndexes)
			}
		}
		if err == nil && pass == 1 && r.hasAttachments {
			if r.stage == nil {
				r.stage = r.e.BeginCatalogStage(r.auth.Catalog)
			}
			err = r.stage.Replace(r.next)
			if r.definition != nil && !r.definition.PhaseZeroOnly {
				if r.definition.UsingCaptureOld != r.next {
					return core.Result{}, ids.ErrCatalogReplaced
				}
				if r.definition.UsingCaptureError != nil {
					err = r.definition.UsingCaptureError
				} else {
					r.attachments = r.definition.UsingIndexes
				}
			} else {
				if err == nil {
					r.e.Mu.Lock()
					err = r.e.EvolveStageIndexesLocked(r.stage, r.ref.Address, r.transformations)
					if err == nil {
						r.attachments, err = index.CaptureUsingIndexes(TableHost{core.DDLHost{E: r.e, Op: r.op, CatalogStage: r.stage}}, r.next, s.Actions, r.transformations)
					}
					r.e.Mu.Unlock()
				}
			}
		}
		if err == nil && pass == 4 {
			r.next, err = table.AlterNotNullPass(r.op, r.auth.Catalog, core.StageDefinitions(r.stage), inheritancePlan(r.scope), r.definition, r.next, r.additions, r.attachments)
			if err == nil {
				for _, raw := range table.AddedUniqueSyntax(r.additions) {
					r.stage = authorizedStage(r.e, r.stage, r.auth, r.op.Session)
					r.next, err = stageAddedUnique(r.e, r.op, r.auth, r.stage, r.next, &raw)
					if err != nil {
						break
					}
					r.addedIndexes = append(r.addedIndexes, r.next.Constraints.Unique[len(r.next.Constraints.Unique)-1].Index)
				}
			}
		}
		if err == nil && pass == 6 {
			raw := table.AddedCheckSyntax(s.Actions, r.additions)
			if len(raw) != 0 && r.stage == nil {
				r.stage = r.e.BeginCatalogStage(r.auth.Catalog)
				r.stage.AuthorizeLocked(r.auth, r.op.Session)
			}
			r.next, err = stageAddedChecks(r.e, r.scope, r.op, r.auth, r.stage, r.next, raw, &r.addedChecks)
		}
		if err != nil {
			return core.Result{}, index.DefaultClassDiagnostic(core.DDLHost{E: r.e, Op: r.op, CatalogStage: r.stage}, r.auth, err)
		}
	}
	// ADD COLUMN serials stage their owned sequences after the ADD pass so the
	// SET DEFAULT pass below still observes the completed ADD definitions.
	if slices.ContainsFunc(r.additions, func(added table.AddedColumn) bool { return added.Declaration.Serial }) {
		r.stage = authorizedStage(r.e, r.stage, r.auth, r.op.Session)
		if err := stageAddedSerials(r.e, r.scope, r.op, r.auth, r.stage, r.old, r.next, r.additions); err != nil {
			return core.Result{}, index.DefaultClassDiagnostic(core.DDLHost{E: r.e, Op: r.op, CatalogStage: r.stage}, r.auth, err)
		}
	}
	// SET DEFAULT is PostgreSQL's AT_PASS_ADD_OTHERCONSTR pass: it observes the
	// columns and final types earlier passes produced, in textual order, and its
	// change joins the same candidate, Finish and sole publication.
	for _, action := range s.Actions {
		if action.Action != parser.SetColumnDefault {
			continue
		}
		if err := r.op.Context().Err(); err != nil {
			return core.Result{}, err
		}
		before := r.next
		r.e.Mu.Lock()
		r.next, err = setColumnDefaultCandidate(r.e, r.scope, r.op, r.auth, r.next, action)
		r.e.Mu.Unlock()
		if err != nil {
			return core.Result{}, index.DefaultClassDiagnostic(core.DDLHost{E: r.e, Op: r.op, CatalogStage: r.stage}, r.auth, err)
		}
		r.scope.RecordAlterDeletion(r.auth, before, r.next, action)
		inheritancePlan(r.scope).RecordAction(before, r.next, action)
	}
	r.next = table.PreserveTriggerModes(r.stagedModes, r.next)
	r.op.Definition = originalDefinition
	r.auth.Definition = nil
	r.finish, err = table.FinishAlterCandidate(table.AlterFinishInput{
		Old: r.old, Next: r.next, Actions: s.Actions, Prepared: r.definition != nil,
		Transformations: r.transformations, Replacements: r.replacements,
		FinishInheritance: func(o, n *catalog.Relation) (*catalog.Relation, error) {
			return finishInheritanceAlterCandidate(scope, o, n)
		},
		RelationshipOnly: r.relationshipOnly, ForeignKeys: r.hasForeignKeys, ValidateConstraints: r.hasValidations || r.hasRuleModes || r.hasTriggerModes || r.hasColumnStorage || r.hasColumnStatistics || r.hasReplicaIdentity,
		StageEmpty:  r.stage == nil || r.stage.DescriptorCount() == 0 && r.stage.RemovalCount() == 0 && len(r.stage.Sequence.StagedGenerators()) == 0,
		Destination: r.destination,
	})
	if err != nil {
		return core.Result{}, err
	}
	r.next, r.storedReplacements, r.changedValues = r.finish.Next, r.finish.StoredReplacements, r.finish.ChangedValues
	if r.relationshipOnly {
		r.stage.UpdateDescriptor(r.next)
		return core.Result{}, nil
	}
	if r.finish.NoOp && !r.preparation.Persistence.Changed && !r.preparation.AccessMethod.Changed && !r.hasCluster && !r.materializedOptions {
		return core.Result{}, nil
	}
	// The actual identity-AS validation/cache prephase has already run. Keep
	// its exact staged metadata/generators for the ordinary validated transfer
	// before rewrite callbacks and volatile DEFAULT/USING execution.
	r.e.Mu.Lock()
	if r.ref.Epoch != r.e.Catalog.State.Epoch() {
		r.e.Mu.Unlock()
		return core.Result{}, ids.ErrCatalogReplaced
	}
	if r.stage != nil {
		if err := validateAlterSequenceOriginalsLocked(r.e, r.stage, r.grantCatalog); err != nil {
			r.e.Mu.Unlock()
			return core.Result{}, err
		}
	}
	r.previousCatalog = r.scope.Catalog
	r.scope.Catalog = r.changes
	r.e.Mu.Unlock()
	if r.next != r.old {
		r.next.ColumnMeta.Defaults = maps.Clone(r.next.ColumnMeta.Defaults)
		r.next.Constraints.Check = slices.Clone(r.next.Constraints.Check)
		r.next.Constraints.NotNull = slices.Clone(r.next.Constraints.NotNull)
		r.e.Mu.Lock()
		err = table.AssignDefinitionOIDs(core.DDLHost{E: r.e}, r.next)
		r.e.Mu.Unlock()
		if err != nil {
			return core.Result{}, err
		}
		inheritancePlan(r.scope).RecordAssignedConstraintModes(r.next)
		if len(r.transformations) != 0 {
			if err := table.RetireRebuiltCheckHistory(r.old, r.next); err != nil {
				return core.Result{}, err
			}
		}
	}
	r.stage = authorizedStage(r.e, r.stage, r.auth, r.op.Session)
	if r.preparation.AccessMethod.Changed && r.old.TableMethod != 0 {
		method, ok := r.auth.Catalog.AccessMethod(r.old.TableMethod)
		if !ok {
			return core.Result{}, ids.ErrCatalogReplaced
		}
		handler, ok := r.auth.Catalog.Procedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: method.Handler})
		if !ok {
			return core.Result{}, ids.ErrCatalogReplaced
		}
		// The source provider is defining authority too, even when the final
		// candidate selects a different genuine method.
		r.stage.DomainBases = append(r.stage.DomainBases, method, handler)
	}
	if err := r.stage.Replace(r.next); err != nil {
		return core.Result{}, err
	}
	// Complete TYPE provider rebinding before adding queued FK definitions.
	// Their selected supporting keys now have the final private key shape.
	r.e.Mu.Lock()
	if r.ref.Epoch != r.e.Catalog.State.Epoch() {
		r.e.Mu.Unlock()
		return core.Result{}, ids.ErrCatalogReplaced
	}
	h := TableHost{core.DDLHost{E: r.e, Op: r.op, CatalogStage: r.stage}}
	r.next, err = index.RebuildAlterUniques(h, r.next, r.transformations)
	if err == nil {
		r.next, err = table.RebuildAlterNotNulls(core.DDLHost{E: r.e, CatalogStage: r.stage}, r.next, r.transformations)
	}
	if err == nil {
		r.next, err = index.RebuildAlterExclusions(h, r.next, r.transformations)
	}
	if err == nil {
		err = r.e.EvolveStageIndexesLocked(r.stage, r.ref.Address, r.transformations)
	}
	if err == nil {
		r.next, err = table.RebuildAlterForeignKeys(core.DDLHost{E: r.e, CatalogStage: r.stage}, r.next, r.transformations)
	}
	if err == nil {
		r.next, err = table.RebindPhysicalNotNullType(r.stage, r.next, r.transformations)
	}
	r.e.Mu.Unlock()
	if err != nil {
		return core.Result{}, index.DefaultClassDiagnostic(h, r.auth, err)
	}
	keys := foreignKeysOrZero(r.scope).AlterKeys
	if err := table.CheckAlterForeignKeyAdditions(s.Actions, r.additions, keys); err != nil {
		return core.Result{}, err
	}
	for i := range keys {
		capture := &keys[i]
		r.next, err = stageAddedForeignKey(r.e, r.scope, r.auth, r.stage, r.next, &capture.Definition, capture.Target.Address, capture.Index, capture.Name)
		if err != nil {
			return core.Result{}, err
		}
		added := r.next.Constraints.ForeignKeys[len(r.next.Constraints.ForeignKeys)-1]
		// Capture ADD-pass eligibility before MISC can promote NOT VALID.
		if !added.NotValid {
			r.foreignKeyHistory = append(r.foreignKeyHistory, table.AlterForeignKeyScan{ForeignKeyConstraint: added})
		}
	}
	// Misc resolves only after every ADD definition, including deferred FKs.
	for _, action := range s.Actions {
		if err := r.op.Context().Err(); err != nil {
			return core.Result{}, err
		}
		if r.materializedOptions && table.RelationOptionsAction(action.Action) {
			before := r.next
			r.next, err = table.RelationOptionsCandidate(r.next, action)
			if err != nil {
				return core.Result{}, err
			}
			if len(action.Options) != 0 {
				if err = r.stage.SepgsqlPostAlter(r.next, r.next.Address(), false); err != nil {
					return core.Result{}, err
				}
			}
			inheritancePlan(r.scope).RecordAction(before, r.next, action)
			continue
		}
		if action.Action == parser.ClusterOn || action.Action == parser.SetWithoutCluster {
			r.next, err = table.ClusterCandidate(core.DDLHost{E: r.e, CatalogStage: r.stage}, r.old, r.next, action)
			if err != nil {
				return core.Result{}, err
			}
			continue
		}
		if action.Action == parser.SetReplicaIdentity {
			if err := r.stage.ReplaceDescriptor(r.next, false, false); err != nil {
				return core.Result{}, err
			}
			r.next, err = stageReplicaIdentity(r.e, r.stage, r.next, action)
			if err != nil {
				return core.Result{}, err
			}
			continue
		}
		if table.TriggerModeAction(action.Action) {
			if err := r.stage.ReplaceDescriptor(r.next, false, false); err != nil {
				return core.Result{}, err
			}
			only := s.Only
			if state := inheritancePlan(r.scope); state != nil && !state.Descendant {
				only = state.Only
			}
			r.next, err = stageTriggerMode(r.e, r.scope, r.auth, r.stage, r.next, action, only)
			if err != nil {
				return core.Result{}, err
			}
			continue
		}
		if table.ColumnStatisticsAction(action.Action) {
			before := r.next
			r.next, err = table.ColumnStatisticsCandidate(r.next, action)
			if err != nil {
				return core.Result{}, err
			}
			if action.Action == parser.SetColumnStatistics && action.StatisticsTarget > 10000 {
				r.op.EmitNotice(session.LevelWarning, sqlstate.Error{Severity: "WARNING", SeverityUnlocalized: "WARNING", Code: "22023", Message: "lowering statistics target to 10000"})
			}
			address := r.next.Address()
			address.SubID = r.next.Attributes[r.next.Index[action.Column.Text]]
			if err = r.stage.SepgsqlPostAlter(r.next, address, false); err != nil {
				return core.Result{}, err
			}
			inheritancePlan(r.scope).RecordAction(before, r.next, action)
			continue
		}
		if table.ColumnStorageAction(action.Action) {
			before := r.next
			var slot int
			r.e.Mu.Lock()
			r.next, slot, err = table.ColumnStorageCandidate(r.stage.StageRead(), r.auth, r.next, action)
			r.e.Mu.Unlock()
			if err == nil {
				err = stageColumnStorageIndexes(r.stage, r.next, slot, action.Action)
			}
			if err != nil {
				return core.Result{}, err
			}
			address := r.next.Address()
			address.SubID = r.next.Attributes[slot]
			if err = r.stage.SepgsqlPostAlter(r.next, address, false); err != nil {
				return core.Result{}, err
			}
			inheritancePlan(r.scope).RecordAction(before, r.next, action)
			continue
		}
		if table.RuleModeAction(action.Action) {
			r.next, err = table.RuleModeCandidate(r.next, action)
			if err != nil {
				return core.Result{}, err
			}
			if err = r.stage.SepgsqlPostAlter(r.next, r.next.Address(), false); err != nil {
				return core.Result{}, err
			}
			continue
		}
		if parser.IsAlterConstraint(action.Action) {
			only := s.Only
			if plan := inheritancePlan(r.scope); plan != nil {
				only = plan.Only && !plan.Descendant
			}
			if err := table.CheckAlterConstraint(r.next, action, only); err != nil {
				return core.Result{}, err
			}
			if action.InheritabilitySet {
				before := r.next
				r.next, err = table.AlterConstraintInheritCandidate(r.next, action.Constraint.Text, action.NoInherit)
				if err != nil {
					return core.Result{}, err
				}
				inheritancePlan(r.scope).RecordAction(before, r.next, action)
			}
			if action.Action == parser.AlterConstraint || action.InheritabilitySet && !action.EnforcementSet && !action.DeferrabilitySet && !action.InitiallySet {
				continue
			}
		}
		if parser.IsAlterConstraint(action.Action) && (action.DeferrabilitySet || action.InitiallySet) && !action.EnforcementSet {
			r.next, err = table.AlterConstraintTimingCandidate(r.next, action.Constraint.Text, action.Deferrable, action.InitiallyDeferred)
			if err != nil {
				return core.Result{}, err
			}
			continue
		}
		if parser.IsAlterConstraint(action.Action) && action.EnforcementSet {
			var scan *catalog.ForeignKeyConstraint
			before := r.next
			r.e.Mu.Lock()
			r.next, scan, err = table.EnforceConstraintCandidate(core.DDLHost{E: r.e, CatalogStage: r.stage}, r.next, action.Constraint.Text, action.NotEnforced)
			r.e.Mu.Unlock()
			if err != nil {
				return core.Result{}, err
			}
			if scan != nil {
				r.foreignKeyHistory = append(r.foreignKeyHistory, table.AlterForeignKeyScan{ForeignKeyConstraint: *scan})
			}
			if r.next != before && action.NotEnforced {
				for _, key := range r.next.Constraints.ForeignKeys {
					if key.Name != action.Constraint.Text {
						continue
					}
					for i := range r.foreignKeyHistory {
						if r.foreignKeyHistory[i].OID == key.OID {
							r.foreignKeyHistory[i].Disabled = true
						}
					}
					break
				}
			}
			if action.DeferrabilitySet || action.InitiallySet {
				r.next, err = table.AlterConstraintTimingCandidate(r.next, action.Constraint.Text, action.Deferrable, action.InitiallyDeferred)
				if err != nil {
					return core.Result{}, err
				}
			}
			continue
		}
		if action.Action != parser.ValidateConstraint {
			continue
		}
		if plan := inheritancePlan(r.scope); plan != nil && plan.Descendant {
			mapped, mapErr := table.ValidationChildAction(r.next, action)
			if mapErr != nil {
				return core.Result{}, mapErr
			}
			action = mapped
		}
		before := r.next
		promoted, selected, selectErr := table.ValidateConstraintCandidate(r.next, action.Constraint.Text)
		if selectErr != nil {
			return core.Result{}, selectErr
		}
		plan := inheritancePlan(r.scope)
		if plan != nil && !plan.Descendant && plan.Only && len(plan.Targets) > 1 && selected.Recursive() {
			return core.Result{}, sqlstate.New("42P16", "constraint must be validated on child tables too")
		}
		r.next = promoted
		plan.RecordAction(before, r.next, action)
		if before == r.next {
			continue
		}
		switch {
		case selected.Check != nil:
			r.validatedChecks = append(r.validatedChecks, *selected.Check)
		case selected.NotNull != nil:
			r.validatedNotNull = append(r.validatedNotNull, *selected.NotNull)
		case selected.ForeignKey != nil:
			admitted := *selected.ForeignKey
			admitted.NotValid = false
			r.foreignKeyHistory = append(r.foreignKeyHistory, table.AlterForeignKeyScan{ForeignKeyConstraint: admitted})
		}
	}
	if table.ConstraintModesOnly(s.Actions) && r.next == r.old && r.stage.DescriptorCount() == 0 && r.stage.RemovalCount() == 0 {
		r.scope.Catalog = r.previousCatalog
		return core.Result{}, nil
	}
	if (r.hasCluster || r.materializedOptions) && r.finish.NoOp && r.next == r.old && !r.preparation.Persistence.Changed && !r.preparation.AccessMethod.Changed {
		// Deferred metadata validated without changing the candidate.
		// Keep the private analysis environment's exact journal identity too.
		r.scope.Catalog = r.previousCatalog
		return core.Result{}, nil
	}
	if (r.hasValidations || r.hasRuleModes || r.hasTriggerModes || r.hasColumnStorage || r.hasColumnStatistics || r.hasReplicaIdentity || r.materializedOptions) && r.next != r.old {
		if err := r.stage.Replace(r.next); err != nil {
			return core.Result{}, err
		}
		if r.next.Revision() == r.old.Revision() {
			if err := table.BumpAlterRevision(r.old, r.next); err != nil {
				return core.Result{}, err
			}
		}
	}
	if r.hasForeignKeys && r.next.Revision() == r.old.Revision() {
		if err := table.BumpAlterRevision(r.old, r.next); err != nil {
			return core.Result{}, err
		}
	}
	if r.preparation.Persistence.Changed {
		r.next, err = stageTablePersistence(r.e, r.scope, r.stage, r.next, r.preparation.Persistence.Destination)
		if err != nil {
			return core.Result{}, err
		}
		if r.next.Revision() == r.old.Revision() {
			if err := table.BumpAlterRevision(r.old, r.next); err != nil {
				return core.Result{}, err
			}
		}
	}
	if r.preparation.AccessMethod.Changed {
		changed := *r.next
		changed.TableMethod = r.preparation.AccessMethod.Method
		if err := table.BumpAlterRevision(r.old, &changed); err != nil {
			return core.Result{}, err
		}
		r.next = &changed
		if err := r.stage.Replace(r.next); err != nil {
			return core.Result{}, err
		}
		if r.next.RelationKind == catalog.PartitionedRelation {
			if err = r.stage.SepgsqlPostAlter(r.next, r.next.Address(), false); err != nil {
				return core.Result{}, err
			}
		}
	}
	if err := r.scope.AcquireDefinitionProviders(r.stage); err != nil {
		return core.Result{}, err
	}
	if r.changedValues {
		if err := acquireForeignKeyTypeProviders(r.scope, r.auth.Catalog, r.old.Address()); err != nil {
			return core.Result{}, err
		}
	}
	if len(r.replacements) != 0 {
		if err := CaptureCheckSnapshots(r.e, r.scope, r.next); err != nil {
			return core.Result{}, err
		}
	}
	for _, added := range r.additions {
		if r.next.ColumnMeta.Defaults[added.Attribute].CatalogSnapshot || r.next.ColumnMeta.Generations[added.Attribute].CatalogSnapshot {
			r.e.Mu.Lock()
			err = r.e.CaptureCommentSnapshotLocked(r.scope)
			r.e.Mu.Unlock()
			if err != nil {
				return core.Result{}, err
			}
			break
		}
	}
	snapshotWrites, _ := r.scope.ColumnProjectionRoots(r.ref.Address)
	rowExpressions := r.physicalRows && r.store != nil && (len(r.store.Versions) != 0 || len(snapshotWrites) != 0)
	defaultPreflight := false
	for _, added := range r.additions {
		defaultPreflight = defaultPreflight || added.Expression != nil
	}
	if err := prepareAlterExpressionSnapshot(r.scope, r.e.StageRead(r.stage), r.next, r.additions, r.transformations, r.storedReplacements, r.addedIndexes, rowExpressions, defaultPreflight, r.typeChecks, r.addedChecks, r.validatedChecks); err != nil {
		return core.Result{}, err
	}
	var fills map[int32]sqltype.Value
	var perRowAdd bool
	if r.old.RelationKind != catalog.ForeignRelation {
		fills, perRowAdd, err = table.PlanAddedColumns(AlterRowEvaluation(r.scope, r.scope.Op, r.scope.RoutineAuth.Catalog), r.additions)
		if err != nil {
			return core.Result{}, err
		}
	}
	rewrite, rowRewrite := table.AlterRewrites(r.transformations, r.storedReplacements, r.changedValues, perRowAdd, fills)
	if r.old.RelationKind == catalog.ForeignRelation {
		rewrite, rowRewrite = false, false
	}
	if rowRewrite {
		if err := typedef.RowRewriteError(r.auth.Catalog, r.old); err != nil {
			return core.Result{}, err
		}
	}
	if rewrite {
		r.scope.Owner.Mu.Lock()
		err = r.scope.AcquireSerializableSnapshot()
		if err == nil {
			r.e.Mu.Lock()
			err = r.e.SerializableReadLocked(r.scope, r.ref)
			r.e.Mu.Unlock()
		}
		r.scope.Owner.Mu.Unlock()
		if err != nil {
			return core.Result{}, err
		}
	}
	for _, captured := range r.stage.IndexesOrZero().ConstraintDrops {
		if err := captured.Apply(r.stage); err != nil {
			return core.Result{}, err
		}
	}
	r.changes = r.scope.PendingCatalog()
	dependencyTargets := table.DependencyTargets(r.ref.Address, r.old, r.next, r.transformations, r.replacements)
	stage := r.stage
	for a := range r.stage.Removals() {
		if _, identity := stage.Sequence.IdentityOriginal(a); !identity {
			dependencyTargets = append(dependencyTargets, a)
		}
	}
	if len(dependencyTargets) != 0 {
		r.changes.Dependencies = append(r.changes.Dependencies, session.DependencyObservation{r.grantCatalog, dependencyTargets})
	}
	storageOwner := r.old
	if accumulated, exists := r.changes.Storage[r.ref.Address]; r.physicalRows && exists {
		r.shape, r.store, storageOwner = accumulated, accumulated.Replacement, accumulated.Relation
	}
	var rewriteReason int32
	if r.old.RelationKind.Stored() {
		rewriteReason = table.AlterEventRewriteReason(r.transformations, r.storedReplacements, perRowAdd)
		if r.preparation.Persistence.Changed {
			rewriteReason |= 1
		}
		if r.preparation.AccessMethod.Changed {
			rewriteReason |= 8
		}
	}
	physical := AlterTablePhysical{
		mutation: r.scope.StatementMutation, ref: r.ref, old: r.old, storageOwner: storageOwner, store: r.store, shape: r.shape,
		frontier: r.frontier, snapshot: r.snapshot, snapshotExists: r.snapshotExists,
		transformations: r.transformations, additions: r.additions, storedReplacements: r.storedReplacements, replacements: r.replacements,
		typeChecks: r.typeChecks, addedChecks: r.addedChecks, addedIndexes: r.addedIndexes,
		validatedChecks: r.validatedChecks, validatedNotNull: r.validatedNotNull, foreignKeyHistory: r.foreignKeyHistory,
		fills: fills, rewrite: rewrite, rewriteReason: rewriteReason,
		physicalRows: r.physicalRows, hasAttachments: r.hasAttachments, changedValues: r.changedValues, destination: r.destination,
		validityOnly: r.validityOnly,
	}
	if physicalWork != nil {
		*physicalWork = append(*physicalWork, physical)
		return core.Result{}, nil
	}
	layouts := r.stage.IndexesOrZero().Layouts
	phase, err := r.e.PublishAlterMetadata(r.scope, r.stage, map[ids.ObjectAddress]bool{r.ref.Address: true}, map[ids.ObjectAddress]bool{r.ref.Address: r.validityOnly})
	if err != nil {
		return core.Result{}, err
	}
	result, err := finishAlterPhysical(r.e, r.scope, phase, &physical, layouts)
	if err == nil {
		err = r.e.FinishAlterValidation(r.scope, phase)
	}
	if err == nil {
		view.EmitCascade(r.op, r.stage.DropCascadeNames)
	}
	return result, err
}
