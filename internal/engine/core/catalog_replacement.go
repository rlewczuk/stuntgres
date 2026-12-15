package core

import (
	"context"
	"errors"
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/catalogreplace"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/engine/remote"
	"stuntgres/internal/engine/sequence"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/engine/visibility"
)

// ReplaceCatalog installs replacement, a catalog view that source owns, with
// source's committed rows, sequences and roles. source may be e.
func (e *Engine) ReplaceCatalog(ctx context.Context, source *Engine, replacement catalog.Read) (ChangeSet, error) {
	return e.ReplaceCatalogInOperation(ctx, source, replacement, nil)
}

// Restore retains its genuine source-owned private operation through owner-cell
// validation. Ordinary replacement callers use ReplaceCatalog without an op.
func (e *Engine) ReplaceCatalogInOperation(ctx context.Context, source *Engine, replacement catalog.Read, restoreOp *session.Operation) (ChangeSet, error) {
	return e.replaceCatalogContents(ctx, source, replacement, restoreOp, false, nil)
}

func (e *Engine) replaceCatalogContents(
	ctx context.Context,
	source *Engine,
	replacement catalog.Read,
	restoreOp *session.Operation,
	template bool,
	controlAuthority *ControlSepgsqlAuthority,
) (change ChangeSet, resultErr error) {
	var installed ids.CatalogEpoch
	var dblinkCleanup []remote.DblinkCleanup
	var postgresCleanup []remote.PostgresCleanup
	defer func() {
		if installed != 0 {
			e.Locks.Fence(e.Catalog.Domain, installed)
		}
		for _, detached := range dblinkCleanup {
			detached.Cancel()
		}
		for _, detached := range dblinkCleanup {
			if err := detached.Close(); err != nil {
				resultErr = errors.Join(resultErr, err)
			}
		}
		if err := closePostgresCleanup(postgresCleanup); err != nil {
			resultErr = errors.Join(resultErr, err)
		}
	}()
	if replacement.State() == nil || replacement.CatalogOwner() == nil || source == nil || replacement.CatalogOwner() != &source.Catalog.Owner {
		return ChangeSet{}, fmt.Errorf("stuntgres: invalid replacement catalog")
	}
	if restoreOp != nil {
		if source == e {
			return ChangeSet{}, fmt.Errorf("stuntgres: replacement repair requires an isolated source operation")
		}
		if err := session.ValidateOperation(source.Catalog.Domain, restoreOp); err != nil {
			return ChangeSet{}, err
		}
		if EngineOf(restoreOp.Session) != source {
			return ChangeSet{}, fmt.Errorf("stuntgres: replacement operation does not belong to source")
		}
	}
	if err := ctx.Err(); err != nil {
		return ChangeSet{}, err
	}
	e.Mu.Lock()
	if err := e.CheckDatabaseLiveLocked(); err != nil {
		e.Mu.Unlock()
		return ChangeSet{}, err
	}
	parameterPredecessor := e.Catalog.State
	originPredecessor := e.originProgressPredecessorLocked()
	e.Mu.Unlock()
	if source.Import.ParameterPredecessor != nil {
		parameterPredecessor = source.Import.ParameterPredecessor
	}
	if source.Import.originProgressPredecessor != nil {
		originPredecessor = *source.Import.originProgressPredecessor
	}
	var err error
	if template {
		replacement, err = catalogreplace.DatabaseTemplateCatalog(replacement, true)
	} else {
		replacement, err = catalogreplace.PersistentReplacementCatalog(replacement)
	}
	if err != nil {
		return ChangeSet{}, err
	}
	if err := catalog.ValidateSecurityLabels(replacement); err != nil {
		return ChangeSet{}, err
	}
	if err := catalog.NormalizeReplacementIndexHistory(ctx, replacement); err != nil {
		return ChangeSet{}, err
	}
	if err := catalog.NormalizeReplacementSubclassHistory(ctx, replacement); err != nil {
		return ChangeSet{}, err
	}
	physical := replacement
	if template {
		physical, err = catalogreplace.DatabaseTemplateCatalog(replacement, false)
		if err != nil {
			return ChangeSet{}, err
		}
	}
	targetRoles := e.Roles()
	if err := catalog.ValidateDefinitionOIDs(replacement); err != nil {
		return ChangeSet{}, err
	}
	sharedRepairs, err := captureTablespaceRepairs(source, replacement, restoreOp)
	if err != nil {
		return ChangeSet{}, err
	}
	for _, d := range replacement.UnseededDescriptors() {
		p := e.Catalog.Provider(d.Address().ClassID)
		if p == nil {
			return ChangeSet{}, fmt.Errorf("stuntgres: unregistered catalog class %d", d.Address().ClassID)
		}
		if err := catalog.ValidateExtensionMembership(replacement, d); err != nil {
			return ChangeSet{}, err
		}
		if err := catalog.Validate(p, replacement, d); err != nil {
			return ChangeSet{}, err
		}
	}
	checkedSeededExt := map[ids.ObjectAddress]bool{}
	for a, extAddr := range replacement.ExtensionClaims() {
		if !replacement.Unseeded(a) {
			if d := replacement.Get(a); d != nil {
				if err := catalog.ValidateExtensionMembership(replacement, d); err != nil {
					return ChangeSet{}, err
				}
			}
		}
		if extAddr != (ids.ObjectAddress{}) && !checkedSeededExt[extAddr] && !replacement.Unseeded(extAddr) {
			checkedSeededExt[extAddr] = true
			if ext := replacement.Get(extAddr); ext != nil {
				if err := catalog.ValidateExtensionMembership(replacement, ext); err != nil {
					return ChangeSet{}, err
				}
			}
		}
	}
	var next *catalog.State
	relationAddresses, hasHierarchy := replacementRelationAddresses(physical)
	var relations map[ids.ObjectAddress]*storage.Relation
	var sequences map[ids.ObjectAddress]*storage.SequenceGenerator
	var indexes *index.Snapshot
	if replacement.CatalogOwner() == &e.Catalog.Owner {
		e.ReplacementMu.Lock()
		defer e.ReplacementMu.Unlock()
		e.Mu.Lock()
		defer e.Mu.Unlock()
		if err := e.CheckDatabaseLiveLocked(); err != nil {
			return ChangeSet{}, err
		}
		oids := e.Catalog.OIDReservationLocked()
		if e.twoPhase.Len() != 0 {
			return ChangeSet{}, fmt.Errorf("stuntgres: cannot replace catalog while prepared transactions exist")
		}
		if err := ctx.Err(); err != nil {
			return ChangeSet{}, err
		}
		if err := e.checkTemporaryRelationSourcesReplacementLocked(); err != nil {
			return ChangeSet{}, err
		}
		if replacement.Epoch() != e.Catalog.State.Epoch() {
			return ChangeSet{}, ids.ErrCatalogReplaced
		}
		next = catalog.CloneState(replacement.State())
		originProgress := e.captureReplacementOriginProgressLocked(replacement)
		relations, indexes, err = captureReplacementStorageLocked(ctx, e, physical, relationAddresses)
		if err != nil {
			return ChangeSet{}, err
		}
		var sequenceErr error
		sequences, sequenceErr = sequence.CopyGenerators(replacement, e.Storage.Sequences)
		if sequenceErr != nil {
			return ChangeSet{}, sequenceErr
		}
		if err := e.preserveTemporaryRelock(ctx, next, relations, sequences, restoreOp, indexes, nil, &oids); err != nil {
			return ChangeSet{}, err
		}
		nextRevision, err := e.replacementACLsLocked(next)
		if err != nil {
			return ChangeSet{}, err
		}
		if err := e.Storage.ReplacementCapacityLocked(relations, e.Catalog.State.Epoch(), e.Visibility.CommitSeq()); err != nil {
			return ChangeSet{}, err
		}
		if hasHierarchy {
			candidate := e.Catalog.Read(next)
			for _, relation := range next.Relations() {
				if catalog.HierarchyRelation(relation) {
					if err := partition.ValidateDescriptor(candidate, relation); err != nil {
						return ChangeSet{}, err
					}
				}
			}
		}
		roots, nextRow, nextVersion, err := e.prepareRemintedStorage(ctx, next, relations, indexes, true)
		if err != nil {
			return ChangeSet{}, err
		}
		metadata, err := e.prepareRetainedRelationMetadataLocked(ctx, next, relations)
		if err != nil {
			return ChangeSet{}, err
		}
		if e.originProgressPredecessorLocked() != originPredecessor ||
			!e.Catalog.State.StandaloneOriginsUnchanged(parameterPredecessor) ||
			!e.Catalog.State.ParametersUnchanged(parameterPredecessor) ||
			e.Catalog.NextOID() != oids.Base ||
			!e.sharedOIDReservationCurrentLocked(oids) {
			return ChangeSet{}, ids.ErrCatalogReplaced
		}
		if err := e.validateReplacementReplicationOriginsLocked(next); err != nil {
			return ChangeSet{}, err
		}
		if err := e.checkReplacementSlotsLocked(); err != nil {
			return ChangeSet{}, err
		}
		progress, err := e.prepareReplacementOriginProgressLocked(next, originProgress)
		if err != nil {
			return ChangeSet{}, err
		}
		if err := ctx.Err(); err != nil {
			return ChangeSet{}, err
		}
		if controlAuthority != nil {
			if err := e.checkControlSepgsqlLocked(ctx, next, controlAuthority); err != nil {
				return ChangeSet{}, err
			}
		}
		e.installReplacementLocked(installReplacementLockedInput{
			Next:         next,
			Relations:    relations,
			Sequences:    sequences,
			Metadata:     metadata,
			Roots:        roots,
			NextRow:      nextRow,
			NextVersion:  nextVersion,
			NextRevision: nextRevision,
			NextOID:      oids.Next,
			Progress:     progress,
		})
		dblinkCleanup = e.detachDblinkLocked()
		postgresCleanup = e.invalidatePostgresLocked(e.Catalog.Current(), true, nil)
		installed = next.Epoch()
		return ChangeSet{Replacement: true}, nil
	}
	source.Mu.Lock()
	if replacement.Epoch() != source.Catalog.State.Epoch() {
		source.Mu.Unlock()
		return ChangeSet{}, ids.ErrCatalogReplaced
	}
	relations, indexes, err = captureReplacementStorageLocked(ctx, source, physical, relationAddresses)
	if err == nil {
		sequences, err = sequence.CopyGenerators(physical, source.Storage.Sequences)
	}
	sourceRoles := source.RoleStore.PublishedRead(&source.Catalog.Owner, replacement)
	sourceForeign := source.Foreign
	originProgress := source.captureReplacementOriginProgressLocked(replacement)
	extendedStatistics, captureErr := storage.CaptureExtendedStatisticsSnapshots(
		ctx,
		physical,
		source.Storage.RelationMetadata,
		StatisticsSnapshotCodec(ctx, source, physical),
	)
	var attributeStatistics []storage.AttributeStatisticsSnapshot
	if captureErr == nil {
		attributeStatistics, captureErr = storage.CaptureAttributeStatisticsSnapshots(
			ctx,
			physical,
			source.Storage.RelationMetadata,
			StatisticsSnapshotCodec(ctx, source, physical),
		)
	}
	var relationStatistics []storage.RelationStatisticsSnapshot
	if captureErr == nil {
		relationStatistics, captureErr = storage.CaptureRelationStatisticsSnapshots(ctx, physical, source.Storage.RelationMetadata)
	}
	source.Mu.Unlock()
	if err != nil {
		return ChangeSet{}, err
	}
	if captureErr != nil {
		return ChangeSet{}, captureErr
	}
	e.ReplacementMu.Lock()
	defer e.ReplacementMu.Unlock()
	e.Mu.Lock()
	defer e.Mu.Unlock()
	if err := e.CheckDatabaseLiveLocked(); err != nil {
		return ChangeSet{}, err
	}
	oids := e.Catalog.OIDReservationLocked()
	if e.twoPhase.Len() != 0 {
		return ChangeSet{}, fmt.Errorf("stuntgres: cannot replace catalog while prepared transactions exist")
	}
	if err := ctx.Err(); err != nil {
		return ChangeSet{}, err
	}
	if err := e.checkTemporaryRelationSourcesReplacementLocked(); err != nil {
		return ChangeSet{}, err
	}
	if err := e.Storage.ReplacementCapacityLocked(relations, e.Catalog.State.Epoch(), e.Visibility.CommitSeq()); err != nil {
		return ChangeSet{}, err
	}
	replacement.State().SetACLItemImport(e.RoleStore.ACLItemImporter(source.RoleStore, &e.Catalog, sourceRoles, targetRoles, source.Import.Targets))
	defer func() { replacement.State().SetACLItemImport(nil) }()
	var procedure catalog.ProcedureRemapper
	next, procedure, err = e.remapPreparedCatalog(replacement, sourceRoles, targetRoles, source.Import.Targets, template && source.hiddenClusterSeed)
	if err != nil {
		return ChangeSet{}, err
	}
	if template {
		if err := e.prepareDatabaseTemplateMetadataLocked(ctx, next, relations, sequences); err != nil {
			return ChangeSet{}, err
		}
	}
	if err = e.preserveTemporaryRelock(ctx, next, relations, sequences, restoreOp, indexes, procedure, &oids); err != nil {
		return ChangeSet{}, err
	}
	if err := e.applyTablespaceRepairsLocked(next, sharedRepairs, sourceRoles, targetRoles, source.Import.Targets); err != nil {
		return ChangeSet{}, err
	}
	nextRevision, err := e.replacementACLsLocked(next)
	if err != nil {
		return ChangeSet{}, err
	}
	prepared, err := e.prepareForeignIndexStorage(ctx, next, relations, indexes)
	if err != nil {
		return ChangeSet{}, err
	}
	if !e.Catalog.State.StandaloneOriginsUnchanged(parameterPredecessor) || !e.Catalog.State.ParametersUnchanged(parameterPredecessor) {
		return ChangeSet{}, ids.ErrCatalogReplaced
	}
	if err := e.installForeignCatalogLocked(ctx, installForeignCatalogLockedInput{
		Next:                next,
		Relations:           relations,
		Sequences:           sequences,
		NextRevision:        nextRevision,
		Prepared:            prepared,
		Oids:                oids,
		ExtendedStatistics:  extendedStatistics,
		AttributeStatistics: attributeStatistics,
		RelationStatistics:  relationStatistics,
		OriginPredecessor:   originPredecessor,
		OriginProgress:      originProgress,
		ControlAuthority:    controlAuthority,
	}); err != nil {
		return ChangeSet{}, err
	}
	e.Foreign.AdoptNamespaces(sourceForeign)
	dblinkCleanup = e.detachDblinkLocked()
	postgresCleanup = e.invalidatePostgresLocked(e.Catalog.Current(), true, nil)
	installed = next.Epoch()
	return ChangeSet{Replacement: true}, nil
}

// replacementRelationAddresses returns the stored relation addresses of
// physical and whether any relation participates in a partition hierarchy.
func replacementRelationAddresses(physical catalog.Read) ([]ids.ObjectAddress, bool) {
	var addresses []ids.ObjectAddress
	hasHierarchy := false
	for a, relation := range physical.Relations() {
		if catalog.HierarchyRelation(relation) {
			hasHierarchy = true
		}
		if relation.RelationKind.Stored() {
			addresses = append(addresses, a)
		}
	}
	return addresses, hasHierarchy
}

// captureReplacementStorageLocked copies the committed rows of addresses and
// captures physical's index snapshot against one commit frontier. The owner's
// Engine.Mu is held on entry and on every return.
func captureReplacementStorageLocked(
	ctx context.Context,
	owner *Engine,
	physical catalog.Read,
	addresses []ids.ObjectAddress,
) (map[ids.ObjectAddress]*storage.Relation, *index.Snapshot, error) {
	stored, frontier := owner.Storage.Relations, owner.Visibility.CommitSeq()
	relations := make(map[ids.ObjectAddress]*storage.Relation, len(addresses))
	for _, a := range addresses {
		if stored[a] == nil {
			return nil, nil, fmt.Errorf("stuntgres: relation storage is missing")
		}
		relation, ok := owner.Catalog.Current().Relation(a)
		if !ok {
			return nil, nil, ids.ErrCatalogReplaced
		}
		heap, err := visibility.ResolveHeapAccess(owner.Catalog.Current(), relation.TableMethod)
		if err != nil {
			return nil, nil, err
		}
		selected, err := exec.SelectQuerySource(
			ctx,
			&exec.Source{Heap: exec.HeapRows{Committed: stored[a].Versions, Headers: stored[a].Headers, Repaired: stored[a].RepairedVersions()}},
			frontier,
			stored[a].Ends,
			nil,
			heap,
		)
		if err != nil {
			return nil, nil, err
		}
		versions := make([]storage.RowVersion, selected.Count())
		for i := range versions {
			versions[i] = selected.VersionAt(selected.RawIndex(i))
		}
		selected.Close()
		relations[a] = &storage.Relation{Versions: versions, Auxiliary: stored[a].Auxiliary}
	}
	indexes, err := owner.captureIndexSnapshot(ctx, physical, stored, owner.Storage.IndexRoots, frontier)
	if err != nil {
		return nil, nil, err
	}
	return relations, indexes, nil
}

// installForeignCatalogLockedInput carries the arguments of installForeignCatalogLocked.
type installForeignCatalogLockedInput struct {
	Next                *catalog.State
	Relations           map[ids.ObjectAddress]*storage.Relation
	Sequences           map[ids.ObjectAddress]*storage.SequenceGenerator
	NextRevision        ids.DefinitionRevision
	Prepared            index.RemintedIndexStorage
	Oids                catalog.OIDReservation
	ExtendedStatistics  []storage.ExtendedStatisticsSnapshot
	AttributeStatistics []storage.AttributeStatisticsSnapshot
	RelationStatistics  []storage.RelationStatisticsSnapshot
	OriginPredecessor   originProgressPredecessor
	OriginProgress      map[replicationOriginProgressKey]uint64
	ControlAuthority    *ControlSepgsqlAuthority
}

// installForeignCatalogLocked owns the final cancellation boundary and the
// indivisible installation of a prepared foreign generation. The caller holds
// replacementMu and mu and has validated capacity, descriptors and authority.
// Storage vectors and sequence generator scalars are private copies; payload
// values remain immutable. All prepared containers publish at the same boundary.
func (e *Engine) installForeignCatalogLocked(ctx context.Context, in installForeignCatalogLockedInput) error {
	if in.Prepared.Catalog != in.Next ||
		in.Prepared.BaseCatalog != e.Catalog.State ||
		in.Prepared.BaseRow != e.Storage.RowFrontier() ||
		in.Prepared.BaseVersion != e.Storage.VersionFrontier() ||
		in.Prepared.Frontier != e.Visibility.CommitSeq() ||
		e.Catalog.NextOID() != in.Oids.Base ||
		!e.sharedOIDReservationCurrentLocked(in.Oids) {
		return ids.ErrCatalogReplaced
	}
	if err := e.validateReplacementReplicationOriginsLocked(in.Next); err != nil {
		return err
	}
	if err := e.checkReplacementSlotsLocked(); err != nil {
		return err
	}
	metadata, err := e.prepareRetainedRelationMetadataLocked(ctx, in.Next, in.Relations)
	if err != nil {
		return err
	}
	read := e.Catalog.Read(in.Next)
	imported, err := storage.RestoreExtendedStatisticsSnapshots(ctx, read, in.ExtendedStatistics, StatisticsSnapshotCodec(ctx, e, read))
	if err != nil {
		return err
	}
	if len(imported) != 0 {
		if metadata == nil {
			metadata = make(map[ids.ObjectAddress]*storage.RelationMetadata, len(imported))
		}
		for address, entry := range imported {
			metadata[address] = entry
		}
	}
	attributes, err := storage.RestoreAttributeStatisticsSnapshots(ctx, read, in.AttributeStatistics, StatisticsSnapshotCodec(ctx, e, read))
	if err != nil {
		return err
	}
	if metadata == nil {
		metadata = attributes
	} else {
		for address, entry := range attributes {
			if previous := metadata[address]; previous != nil && previous.Statistics != nil {
				entry.Statistics = storage.MergeExtendedStatistics(entry.Statistics, previous.Statistics.Extended)
			}
			metadata[address] = entry
		}
	}
	relationMetadata, err := storage.RestoreRelationStatisticsSnapshots(ctx, read, in.RelationStatistics)
	if err != nil {
		return err
	}
	metadata = storage.MergeRelationStatisticsMetadata(metadata, relationMetadata)
	if e.originProgressPredecessorLocked() != in.OriginPredecessor ||
		in.Prepared.BaseCatalog != e.Catalog.State ||
		e.Catalog.NextOID() != in.Oids.Base ||
		!e.sharedOIDReservationCurrentLocked(in.Oids) {
		return ids.ErrCatalogReplaced
	}
	// External preparation may have released Engine.Mu.
	if err := e.validateReplacementReplicationOriginsLocked(in.Next); err != nil {
		return err
	}
	if err := e.checkReplacementSlotsLocked(); err != nil {
		return err
	}
	progress, err := e.prepareReplacementOriginProgressLocked(in.Next, in.OriginProgress)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if in.ControlAuthority != nil {
		if err := e.checkControlSepgsqlLocked(ctx, in.Next, in.ControlAuthority); err != nil {
			return err
		}
	}
	e.installReplacementLocked(installReplacementLockedInput{
		Next:         in.Next,
		Relations:    in.Relations,
		Sequences:    in.Sequences,
		Metadata:     metadata,
		Roots:        in.Prepared.Roots,
		NextRow:      in.Prepared.NextRow,
		NextVersion:  in.Prepared.NextVersion,
		NextRevision: in.NextRevision,
		NextOID:      in.Oids.Next,
		Progress:     progress,
	})
	return nil
}

// replacementACLsLocked validates the default ACLs and every descriptor ACL of
// a replacement catalog and returns the revision frontier it needs.
func (e *Engine) replacementACLsLocked(next *catalog.State) (ids.DefinitionRevision, error) {
	read := e.Catalog.Read(next)
	if err := e.RoleStore.ValidateReplacementACLsLocked(&e.Catalog.Owner, read, next); err != nil {
		return 0, err
	}
	return catalog.RevisionFrontier(max(e.Catalog.NextRevision(), 2), read.UnseededDescriptors()), nil
}

// installReplacementLockedInput carries the arguments of installReplacementLocked.
type installReplacementLockedInput struct {
	Next         *catalog.State
	Relations    map[ids.ObjectAddress]*storage.Relation
	Sequences    map[ids.ObjectAddress]*storage.SequenceGenerator
	Metadata     map[ids.ObjectAddress]*storage.RelationMetadata
	Roots        map[ids.ObjectAddress]*storage.IndexRoot
	NextRow      uint64
	NextVersion  uint64
	NextRevision ids.DefinitionRevision
	NextOID      ids.OID
	Progress     map[ids.OID]uint64
}

// installReplacementLocked installs a validated replacement generation: its
// catalog, rows, index roots and sequences publish at one boundary, and the
// reserved OID, row, version, commit and serializable frontiers publish together.
// The caller holds replacementMu and mu.
func (e *Engine) installReplacementLocked(in installReplacementLockedInput) {
	sharedRoots := e.Catalog.ProjectSharedLocked(in.Next, e.Cluster.Catalogs)
	e.invalidateReplacedOriginSessionsLocked()
	e.dropReplacedSlotsLocked()
	e.replaceStatsLocked(in.Next, in.Relations)
	e.Storage.SetFrontierLocked(in.NextRow, in.NextVersion)
	e.Storage.ReplaceIndexRootsLocked(in.Roots)
	e.Visibility.AdvanceCommitSeqLocked()
	retiredEpoch := e.Catalog.State.Epoch()
	in.Next.SetEpoch(retiredEpoch + 1)
	e.installCatalogLocked(catalogInstall{next: in.Next, relations: in.Relations, metadata: in.Metadata, database: DatabasePublish{Roots: sharedRoots}})
	if e.Cluster != nil {
		e.Cluster.retireAutoprewarmImageLocked(e.Catalog.Domain, retiredEpoch)
	}
	e.retireReplacedReplicationOriginsLocked()
	if e.Cluster != nil {
		e.Cluster.origins.progress = in.Progress
		e.Cluster.bumpOriginProgressScopeLocked(ids.ObjectAddress{})
		e.Cluster.bumpOriginProgressScopeLocked(e.Catalog.DatabaseAddress())
	}
	e.Catalog.InstallOIDFrontierLocked(in.NextOID)
	for store := range e.Cluster.Catalogs {
		store.InstallOIDFrontierLocked(max(store.NextOID(), in.NextOID))
	}
	e.DatabaseFrozenXID = 0
	e.Progress.VacuumByTx = nil
	e.Progress.ClusterByTx = nil
	for address, store := range in.Relations {
		if relation, ok := in.Next.Relation(address); ok && relation.RelationKind.Stored() {
			e.Visibility.InitializeMaintenanceLocked(store)
		}
	}
	e.UpdateDatabaseMaintenanceLocked()
	e.Exclusions.ResetLocked()
	e.Storage.ReplaceSequencesLocked(in.Sequences)
	e.clearPersistentSequenceMemoryLocked()
	e.Catalog.InstallRevisionFrontierLocked(in.NextRevision)
	e.fenceSerializableLocked()
	e.Visibility.RetireCommitTimestampsLocked()
}
