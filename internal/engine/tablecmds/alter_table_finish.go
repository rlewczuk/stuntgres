package tablecmds

import (
	"maps"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func (r *alterTableRun) stageSerialsAndDefaults(actions []parser.AlterTableAction) error {
	var err error
	// ADD COLUMN serials stage their owned sequences after the ADD pass so the
	// SET DEFAULT pass below still observes the completed ADD definitions.
	if slices.ContainsFunc(r.additions, func(added table.AddedColumn) bool { return added.Declaration.Serial }) {
		r.stage = authorizedStage(r.e, r.stage, r.auth, r.op.Session)
		if err := stageAddedSerials(r.e, r.scope, r.op, r.auth, r.stage, r.old, r.next, r.additions); err != nil {
			return index.DefaultClassDiagnostic(core.DDLHost{E: r.e, Op: r.op, CatalogStage: r.stage}, r.auth, err)
		}
	}
	// SET DEFAULT is PostgreSQL's AT_PASS_ADD_OTHERCONSTR pass: it observes the
	// columns and final types earlier passes produced, in textual order, and its
	// change joins the same candidate, Finish and sole publication.
	for _, action := range actions {
		if action.Action != parser.SetColumnDefault {
			continue
		}
		if err := r.op.Context().Err(); err != nil {
			return err
		}
		before := r.next
		r.e.Mu.Lock()
		r.next, err = setColumnDefaultCandidate(r.e, r.scope, r.op, r.auth, r.next, action)
		r.e.Mu.Unlock()
		if err != nil {
			return index.DefaultClassDiagnostic(core.DDLHost{E: r.e, Op: r.op, CatalogStage: r.stage}, r.auth, err)
		}
		r.scope.RecordAlterDeletion(r.auth, before, r.next, action)
		inheritancePlan(r.scope).RecordAction(before, r.next, action)
	}
	return nil
}

// finishCandidate completes the candidate definition; done reports that nothing is left to publish.
func (r *alterTableRun) finishCandidate(actions []parser.AlterTableAction) (done bool, err error) {
	scope := r.scope
	r.finish, err = table.FinishAlterCandidate(table.AlterFinishInput{
		Old:             r.old,
		Next:            r.next,
		Actions:         actions,
		Prepared:        r.definition != nil,
		Transformations: r.transformations,
		Replacements:    r.replacements,
		FinishInheritance: func(o, n *catalog.Relation) (*catalog.Relation, error) {
			return finishInheritanceAlterCandidate(scope, o, n)
		},
		RelationshipOnly:    r.relationshipOnly,
		ForeignKeys:         r.hasForeignKeys,
		ValidateConstraints: r.hasValidations || r.hasRuleModes || r.hasTriggerModes || r.hasColumnStorage || r.hasColumnStatistics || r.hasReplicaIdentity,
		StageEmpty:          r.stage == nil || r.stage.DescriptorCount() == 0 && r.stage.RemovalCount() == 0 && len(r.stage.Sequence.StagedGenerators()) == 0,
		Destination:         r.destination,
	})
	if err != nil {
		return false, err
	}
	r.next, r.storedReplacements, r.changedValues = r.finish.Next, r.finish.StoredReplacements, r.finish.ChangedValues
	if r.relationshipOnly {
		r.stage.UpdateDescriptor(r.next)
		return true, nil
	}
	if r.finish.NoOp && !r.preparation.Persistence.Changed && !r.preparation.AccessMethod.Changed && !r.hasCluster && !r.materializedOptions {
		return true, nil
	}
	return false, nil
}

// installCandidate assigns definition OIDs and replaces the relation in the stage.
func (r *alterTableRun) installCandidate() error {
	var err error
	// The actual identity-AS validation/cache prephase has already run. Keep
	// its exact staged metadata/generators for the ordinary validated transfer
	// before rewrite callbacks and volatile DEFAULT/USING execution.
	r.e.Mu.Lock()
	err = r.adoptChangesLocked()
	r.e.Mu.Unlock()
	if err != nil {
		return err
	}
	if r.next != r.old {
		r.next.ColumnMeta.Defaults = maps.Clone(r.next.ColumnMeta.Defaults)
		r.next.Constraints.Check = slices.Clone(r.next.Constraints.Check)
		r.next.Constraints.NotNull = slices.Clone(r.next.Constraints.NotNull)
		r.e.Mu.Lock()
		err = table.AssignDefinitionOIDs(core.DDLHost{E: r.e}, r.next)
		r.e.Mu.Unlock()
		if err != nil {
			return err
		}
		inheritancePlan(r.scope).RecordAssignedConstraintModes(r.next)
		if len(r.transformations) != 0 {
			if err := table.RetireRebuiltCheckHistory(r.old, r.next); err != nil {
				return err
			}
		}
	}
	r.stage = authorizedStage(r.e, r.stage, r.auth, r.op.Session)
	if r.preparation.AccessMethod.Changed && r.old.TableMethod != 0 {
		method, ok := r.auth.Catalog.AccessMethod(r.old.TableMethod)
		if !ok {
			return ids.ErrCatalogReplaced
		}
		handler, ok := r.auth.Catalog.Procedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: method.Handler})
		if !ok {
			return ids.ErrCatalogReplaced
		}
		// The source provider is defining authority too, even when the final
		// candidate selects a different genuine method.
		r.stage.DomainBases = append(r.stage.DomainBases, method, handler)
	}
	if err := r.stage.Replace(r.next); err != nil {
		return err
	}
	return nil
}

// adoptChangesLocked checks the catalog epoch and the staged sequence
// originals, then makes the run's journal the statement's pending catalog and
// keeps the previous one, which a failed run restores.
// Engine.Mu is held on entry and on every return.
func (r *alterTableRun) adoptChangesLocked() error {
	if r.ref.Epoch != r.e.Catalog.State.Epoch() {
		return ids.ErrCatalogReplaced
	}
	if r.stage != nil {
		if err := validateAlterSequenceOriginalsLocked(r.e, r.stage, r.grantCatalog); err != nil {
			return err
		}
	}
	r.previousCatalog = r.scope.Catalog
	r.scope.Catalog = r.changes
	return nil
}

// rebuildConstraints rebinds keys, NOT NULLs and foreign keys to the changed column types under Engine.Mu.
func (r *alterTableRun) rebuildConstraints() error {
	var err error
	// Complete TYPE provider rebinding before adding queued FK definitions.
	// Their selected supporting keys now have the final private key shape.
	r.e.Mu.Lock()
	if r.ref.Epoch != r.e.Catalog.State.Epoch() {
		r.e.Mu.Unlock()
		return ids.ErrCatalogReplaced
	}
	h := NewTableHost(r.e, r.op, r.stage)
	r.next, err = index.RebuildAlterUniques(h, r.next, r.transformations)
	if err == nil {
		r.next, err = table.RebuildAlterNotNulls(core.DDLHost{E: r.e, CatalogStage: r.stage}, r.next, r.transformations)
	}
	if err == nil {
		r.next, err = index.RebuildAlterExclusions(h, r.next, r.transformations)
	}
	if err == nil {
		err = core.EvolveStageIndexesLocked(r.stage, r.ref.Address, r.transformations)
	}
	if err == nil {
		r.next, err = table.RebuildAlterForeignKeys(core.DDLHost{E: r.e, CatalogStage: r.stage}, r.next, r.transformations)
	}
	if err == nil {
		r.next, err = table.RebindPhysicalNotNullType(r.stage, r.next, r.transformations)
	}
	r.e.Mu.Unlock()
	if err != nil {
		return index.DefaultClassDiagnostic(h, r.auth, err)
	}
	return nil
}

// stageForeignKeys stages the foreign keys the statement adds.
func (r *alterTableRun) stageForeignKeys(actions []parser.AlterTableAction) error {
	var err error
	keys := foreignKeysOrZero(r.scope).AlterKeys
	if err := table.CheckAlterForeignKeyAdditions(actions, r.additions, keys); err != nil {
		return err
	}
	for i := range keys {
		capture := &keys[i]
		r.next, err = stageAddedForeignKey(r.e, r.scope, r.auth, r.stage, r.next, &capture.Definition, capture.Target.Address, capture.Index, capture.Name)
		if err != nil {
			return err
		}
		added := r.next.Constraints.ForeignKeys[len(r.next.Constraints.ForeignKeys)-1]
		// Capture ADD-pass eligibility before MISC can promote NOT VALID.
		if !added.NotValid {
			r.foreignKeyHistory = append(r.foreignKeyHistory, table.AlterForeignKeyScan{ForeignKeyConstraint: added})
		}
	}
	return nil
}

// settleCandidate bumps the revision and stages persistence and access-method changes; done reports a statement that changed nothing.
func (r *alterTableRun) settleCandidate(actions []parser.AlterTableAction) (done bool, err error) {
	if table.ConstraintModesOnly(actions) && r.next == r.old && r.stage.DescriptorCount() == 0 && r.stage.RemovalCount() == 0 {
		r.scope.Catalog = r.previousCatalog
		return true, nil
	}
	if (r.hasCluster || r.materializedOptions) && r.finish.NoOp && r.next == r.old && !r.preparation.Persistence.Changed && !r.preparation.AccessMethod.Changed {
		// Deferred metadata validated without changing the candidate.
		// Keep the private analysis environment's exact journal identity too.
		r.scope.Catalog = r.previousCatalog
		return true, nil
	}
	if (r.hasValidations || r.hasRuleModes || r.hasTriggerModes || r.hasColumnStorage || r.hasColumnStatistics || r.hasReplicaIdentity || r.materializedOptions) &&
		r.next != r.old {
		if err := r.stage.Replace(r.next); err != nil {
			return false, err
		}
		if r.next.Revision() == r.old.Revision() {
			if err := table.BumpAlterRevision(r.old, r.next); err != nil {
				return false, err
			}
		}
	}
	if r.hasForeignKeys && r.next.Revision() == r.old.Revision() {
		if err := table.BumpAlterRevision(r.old, r.next); err != nil {
			return false, err
		}
	}
	if r.preparation.Persistence.Changed {
		r.next, err = stageTablePersistence(r.e, r.scope, r.stage, r.next, r.preparation.Persistence.Destination)
		if err != nil {
			return false, err
		}
		if r.next.Revision() == r.old.Revision() {
			if err := table.BumpAlterRevision(r.old, r.next); err != nil {
				return false, err
			}
		}
	}
	if r.preparation.AccessMethod.Changed {
		changed := *r.next
		changed.TableMethod = r.preparation.AccessMethod.Method
		if err := table.BumpAlterRevision(r.old, &changed); err != nil {
			return false, err
		}
		r.next = &changed
		if err := r.stage.Replace(r.next); err != nil {
			return false, err
		}
		if r.next.RelationKind == catalog.PartitionedRelation {
			if err = r.stage.SepgsqlPostAlter(r.next, r.next.Address(), false); err != nil {
				return false, err
			}
		}
	}
	return false, nil
}

// planPhysical acquires providers and snapshots and returns the physical work of this relation.
func (r *alterTableRun) planPhysical() (AlterTablePhysical, error) {
	var err error
	if err := r.scope.AcquireDefinitionProviders(r.stage); err != nil {
		return AlterTablePhysical{}, err
	}
	if r.changedValues {
		if err := acquireForeignKeyTypeProviders(r.scope, r.auth.Catalog, r.old.Address()); err != nil {
			return AlterTablePhysical{}, err
		}
	}
	if len(r.replacements) != 0 {
		if err := CaptureCheckSnapshots(r.e, r.scope, r.next); err != nil {
			return AlterTablePhysical{}, err
		}
	}
	for _, added := range r.additions {
		if r.next.ColumnMeta.Defaults[added.Attribute].CatalogSnapshot || r.next.ColumnMeta.Generations[added.Attribute].CatalogSnapshot {
			r.e.Mu.Lock()
			err = r.e.CaptureCommentSnapshotLocked(r.scope)
			r.e.Mu.Unlock()
			if err != nil {
				return AlterTablePhysical{}, err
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
	if err := prepareAlterExpressionSnapshot(
		r.scope,
		r.e.StageRead(r.stage),
		r.next,
		r.additions,
		r.transformations,
		r.storedReplacements,
		r.addedIndexes,
		rowExpressions,
		defaultPreflight,
		r.typeChecks,
		r.addedChecks,
		r.validatedChecks,
	); err != nil {
		return AlterTablePhysical{}, err
	}
	var fills map[int32]sqltype.Value
	var perRowAdd bool
	if r.old.RelationKind != catalog.ForeignRelation {
		fills, perRowAdd, err = table.PlanAddedColumns(AlterRowEvaluation(r.scope, r.scope.Op, r.scope.RoutineAuth.Catalog), r.additions)
		if err != nil {
			return AlterTablePhysical{}, err
		}
	}
	rewrite, rowRewrite := table.AlterRewrites(r.transformations, r.storedReplacements, r.changedValues, perRowAdd, fills)
	if r.old.RelationKind == catalog.ForeignRelation {
		rewrite, rowRewrite = false, false
	}
	if rowRewrite {
		if err := typedef.RowRewriteError(r.auth.Catalog, r.old); err != nil {
			return AlterTablePhysical{}, err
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
			return AlterTablePhysical{}, err
		}
	}
	for _, captured := range r.stage.IndexesOrZero().ConstraintDrops {
		if err := captured.Apply(r.stage); err != nil {
			return AlterTablePhysical{}, err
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
	return physical, nil
}
