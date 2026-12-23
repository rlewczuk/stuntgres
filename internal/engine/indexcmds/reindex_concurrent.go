package indexcmds

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"unicode/utf8"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

type concurrentReindexPair struct {
	oldRef   ids.ObjectRef
	newRef   ids.ObjectRef
	origName string
}

type concurrentReindexTarget struct {
	parentRef    ids.ObjectRef
	singleIdxRef ids.ObjectRef
	temporary    bool
}

type concurrentReindexTargets struct {
	schemaName   string
	parentName   string
	warnings     []reindexWarning
	oldIndexRefs []ids.ObjectRef
	totalIndexes int
}

type reindexWarning struct {
	code, msg, hint string
}

func admitConcurrentReindexLocked(
	scope *core.StatementScope,
	s *parser.Reindex,
	params index.ReindexParams,
) (concurrentReindexTarget, error) {
	e := scope.Engine()
	if scope.TxRef.Epoch() != e.Catalog.State.Epoch() {
		return concurrentReindexTarget{}, ids.ErrCatalogReplaced
	}
	auth, err := e.StatementAuthorizationLocked(scope.Op, s)
	if err != nil {
		return concurrentReindexTarget{}, err
	}
	ref, err := e.ResolveRelationReference(auth, s.Name, true)
	if err != nil {
		return concurrentReindexTarget{}, err
	}
	d := auth.Catalog.MustRelation(ref.Address)
	parent := d
	var singleIdxRef ids.ObjectRef
	if s.Kind.Text == "index" {
		if d.RelationKind != catalog.IndexRelation {
			return concurrentReindexTarget{}, sqlstate.New("42809", fmt.Sprintf(`"%s" is not an index`, d.Name()))
		}
		parent = auth.Catalog.MustRelation(d.SQLIndex.Parent)
		singleIdxRef = ref
	} else if d.RelationKind != catalog.TableRelation && d.RelationKind != catalog.MaterializedViewRelation &&
		d.RelationKind != catalog.PartitionedRelation && !catalog.IsCatalogIndexParent(d) {
		return concurrentReindexTarget{}, sqlstate.New("42809", fmt.Sprintf(`"%s" is not a table or materialized view`, d.Name()))
	}
	parentRef := auth.Ref(parent.Address())
	rights, err := auth.Effective(parentRef, false)
	if err != nil {
		return concurrentReindexTarget{}, err
	}
	if rights&authorization.MaintainPrivilege == 0 {
		return concurrentReindexTarget{}, sqlstate.New("42501", fmt.Sprintf("permission denied for %s %s", s.Kind.Text, d.Name()))
	}
	if catalog.IsCatalogIndex(d) || catalog.IsCatalogIndexParent(d) {
		return concurrentReindexTarget{}, sqlstate.New("0A000", "cannot reindex system catalogs concurrently")
	}
	if parent.Partition != nil {
		return concurrentReindexTarget{}, sqlstate.New("0A000", "partitioned indexes are unsupported")
	}
	if table.VacuumForeignTemp(auth.Catalog, scope.Op.Session.SessionToken, parent) {
		return concurrentReindexTarget{}, sqlstate.New("0A000", "cannot reindex temporary tables of other sessions")
	}
	isTemp := parent.Persistence == "temporary"
	if params.HasTablespace {
		tsAddr := auth.Catalog.NameAddress(ids.NameKey{ClassID: ids.TablespaceClassID, Name: params.Tablespace})
		if tsAddr.ObjectID == 1664 {
			if isTemp {
				return concurrentReindexTarget{}, sqlstate.New("22023", "only shared relations can be placed in pg_global tablespace")
			}
			return concurrentReindexTarget{}, sqlstate.New("0A000", `cannot move non-shared relation to tablespace "pg_global"`)
		}
	}
	return concurrentReindexTarget{
		parentRef:    parentRef,
		singleIdxRef: singleIdxRef,
		temporary:    isTemp,
	}, nil
}

func executeReindexConcurrent(scope *core.StatementScope, s *parser.Reindex, params index.ReindexParams) (core.Result, error) {
	e := scope.Engine()
	checkpoint := e.Locks.Checkpoint(scope.LockTicket)

	e.Mu.Lock()
	target, err := admitConcurrentReindexLocked(scope, s, params)
	e.Mu.Unlock()
	if err != nil {
		return core.Result{}, err
	}

	if target.temporary {
		if err := reindexSingleTableOrdinary(scope, target.parentRef, target.singleIdxRef, s, params, false, checkpoint); err != nil {
			return core.Result{}, err
		}
		scope.CompleteUtility()
		scope.CommitAfterExecute()
		return core.Result{}, nil
	}

	if err := reindexRelationConcurrent(scope, target.parentRef, target.singleIdxRef, s, params, false); err != nil {
		return core.Result{}, err
	}
	scope.CompleteUtility()
	return core.Result{}, nil
}

func reindexRelationConcurrent(
	scope *core.StatementScope,
	parentRef ids.ObjectRef,
	singleIdxRef ids.ObjectRef,
	s *parser.Reindex,
	params index.ReindexParams,
	global bool,
) error {
	e := scope.Engine()
	checkpoint := e.Locks.Checkpoint(scope.LockTicket)
	prevLockedRef := scope.LockedRef
	prevLockedDesc := scope.LockedDescriptor
	defer func() {
		scope.LockedRef = prevLockedRef
		scope.LockedDescriptor = prevLockedDesc
		e.Locks.Restore(scope.LockTicket, checkpoint)
	}()

	if err := scope.AcquireCatalogResource(lock.Resource{ObjectRef: parentRef}, lock.ShareUpdateExclusive); err != nil {
		return err
	}
	scope.LockedRef = parentRef

	// Phase 1a: collect eligible indexes under Engine.Mu after acquiring heap SUE.
	e.Mu.Lock()
	collected, err := collectConcurrentReindexIndexesLocked(scope, s, parentRef, singleIdxRef, params, global)
	e.Mu.Unlock()
	if err != nil {
		return err
	}
	warnings, oldIndexRefs, totalIndexes := collected.warnings, collected.oldIndexRefs, collected.totalIndexes
	schemaName, parentName := collected.schemaName, collected.parentName

	for _, w := range warnings {
		emitReindexWarning(scope, w.code, w.msg, w.hint)
	}
	if len(oldIndexRefs) == 0 {
		if !global {
			msg := fmt.Sprintf(`table "%s" has no indexes that can be reindexed concurrently`, parentName)
			if totalIndexes == 0 {
				msg = fmt.Sprintf(`table "%s" has no indexes to reindex`, parentName)
			}
			scope.Op.EmitNotice(session.LevelNotice, sqlstate.Error{
				Severity:            "NOTICE",
				SeverityUnlocalized: "NOTICE",
				Code:                "00000",
				Message:             msg,
			})
			scope.CommitAfterExecute()
		}
		return nil
	}

	// Acquire SUE on each old index in OID order.
	for _, ref := range oldIndexRefs {
		if err := scope.AcquireCatalogResource(lock.Resource{ObjectRef: ref}, lock.ShareUpdateExclusive); err != nil {
			return err
		}
	}

	// Phase 1b: create _ccnew copies (Ready=false, Valid=false, Live=true).
	pairs, err := publishConcurrentReindexCopies(scope, s, parentRef, oldIndexRefs, global)
	if err != nil {
		return err
	}
	scope.RetireConcurrentIndexSiblingPortals()

	for _, pair := range pairs {
		if err := scope.AcquireCatalogResource(lock.Resource{ObjectRef: pair.newRef}, lock.ShareUpdateExclusive); err != nil {
			return err
		}
	}

	keep := make(lock.Checkpoint, len(checkpoint)+1+2*len(pairs))
	maps.Copy(keep, checkpoint)
	keep[lock.Resource{ObjectRef: parentRef}] = lock.CheckpointHold{Mode: lock.ShareUpdateExclusive}
	for _, pair := range pairs {
		keep[lock.Resource{ObjectRef: pair.oldRef}] = lock.CheckpointHold{Mode: lock.ShareUpdateExclusive}
		keep[lock.Resource{ObjectRef: pair.newRef}] = lock.CheckpointHold{Mode: lock.ShareUpdateExclusive}
	}
	e.Locks.Restore(scope.LockTicket, keep)

	// Phase 2: first build for each _ccnew index.
	for _, pair := range pairs {
		e.Mu.Lock()
		scope.BeginCreateIndexProgressLocked(parentRef.Address, pair.newRef.Address)
		e.Mu.Unlock()
		scope.IndexProgressCommand("REINDEX CONCURRENTLY", pair.newRef.Address.ObjectID)
		scope.IndexProgressPhase("waiting for writers before build")
		if err := waitIndexWriters(scope, pair.newRef.Address); err != nil {
			return err
		}
		if _, err := publishConcurrentReindexRoot(scope, s, parentRef.Address, pair.newRef.Address, true, global); err != nil {
			return err
		}
		e.Locks.Restore(scope.LockTicket, keep)
	}

	// Phase 3: validation & wait for older snapshots for each _ccnew index.
	for _, pair := range pairs {
		e.Mu.Lock()
		scope.BeginCreateIndexProgressLocked(parentRef.Address, pair.newRef.Address)
		e.Mu.Unlock()
		scope.IndexProgressCommand("REINDEX CONCURRENTLY", pair.newRef.Address.ObjectID)
		scope.IndexProgressPhase("waiting for writers before validation")
		if err := waitIndexWriters(scope, pair.newRef.Address); err != nil {
			return err
		}
		xmin, err := publishConcurrentReindexRoot(scope, s, parentRef.Address, pair.newRef.Address, false, global)
		if err != nil {
			return err
		}
		scope.IndexProgressPhase("waiting for old snapshots")
		if err := waitOlderIndexSnapshots(scope, xmin, pair.newRef.Address); err != nil {
			return err
		}
		e.Locks.Restore(scope.LockTicket, keep)
	}

	// Phase 4: atomic swap of each (old, new) pair.
	for _, pair := range pairs {
		if err := publishConcurrentReindexSwap(scope, s, parentRef.Address, pair, global); err != nil {
			return err
		}
		e.Locks.Restore(scope.LockTicket, keep)
	}

	// Phase 5: wait for readers, mark _ccold dead (Ready=false, Live=false).
	if err := waitConcurrentDropIndexHolders(scope, parentRef); err != nil {
		return err
	}
	for _, pair := range pairs {
		if err := publishConcurrentReindexDead(scope, s, parentRef.Address, pair.oldRef.Address, global); err != nil {
			return err
		}
		e.Locks.Restore(scope.LockTicket, keep)
	}

	// Phase 6: wait for readers, upgrade _ccold to AE, drop _ccold.
	if err := waitConcurrentDropIndexHolders(scope, parentRef); err != nil {
		return err
	}
	for _, pair := range pairs {
		if err := scope.AcquireCatalogResource(lock.Resource{ObjectRef: pair.oldRef}, lock.AccessExclusive); err != nil {
			return err
		}
		if err := e.Locks.ReleaseConcurrentDropIndexSUE(scope.LockTicket, pair.oldRef); err != nil {
			return err
		}
		if err := publishConcurrentReindexDropOld(scope, s, pair.oldRef); err != nil {
			return err
		}
		delete(keep, lock.Resource{ObjectRef: pair.oldRef})
		e.Locks.Restore(scope.LockTicket, keep)
		scope.RecordDDLCommand("REINDEX", pair.newRef.Address)
		if params.Verbose {
			emitReindexInfo(scope, fmt.Sprintf(`index "%s.%s" was reindexed`, schemaName, pair.origName))
		}
	}
	if params.Verbose && singleIdxRef == (ids.ObjectRef{}) {
		emitReindexInfo(scope, fmt.Sprintf(`table "%s.%s" was reindexed`, schemaName, parentName))
	}
	return nil
}

func collectConcurrentReindexIndexesLocked(
	scope *core.StatementScope,
	s *parser.Reindex,
	parentRef ids.ObjectRef,
	singleIdxRef ids.ObjectRef,
	params index.ReindexParams,
	global bool,
) (concurrentReindexTargets, error) {
	e := scope.Engine()
	if scope.TxRef.Epoch() != e.Catalog.State.Epoch() {
		return concurrentReindexTargets{}, ids.ErrCatalogReplaced
	}
	auth, err := e.StatementAuthorizationLocked(scope.Op, s)
	if err != nil {
		return concurrentReindexTargets{}, err
	}
	parent, ok := auth.Catalog.Relation(parentRef.Address)
	if !ok {
		if global {
			return concurrentReindexTargets{}, nil
		}
		return concurrentReindexTargets{}, ids.ErrCatalogReplaced
	}
	scope.LockedDescriptor = parent
	if !global {
		rights, effErr := auth.Effective(parentRef, false)
		if effErr != nil {
			return concurrentReindexTargets{}, effErr
		}
		if rights&authorization.MaintainPrivilege == 0 {
			targetName := parent.Name()
			if singleIdxRef != (ids.ObjectRef{}) {
				if idx, exists := auth.Catalog.Relation(singleIdxRef.Address); exists {
					targetName = idx.Name()
				}
			}
			return concurrentReindexTargets{}, sqlstate.New("42501", fmt.Sprintf("permission denied for %s %s", s.Kind.Text, targetName))
		}
	}
	if params.HasTablespace {
		tsAddr := auth.Catalog.NameAddress(ids.NameKey{ClassID: ids.TablespaceClassID, Name: params.Tablespace})
		if tsAddr.ObjectID == 1664 {
			return concurrentReindexTargets{}, sqlstate.New("0A000", `cannot move non-shared relation to tablespace "pg_global"`)
		}
	}
	schemaName := auth.Catalog.Get(parent.Namespace()).Name()
	parentName := parent.Name()
	var warnings []reindexWarning
	var oldIndexRefs []ids.ObjectRef
	totalIndexes := 0
	if singleIdxRef != (ids.ObjectRef{}) {
		idx, exists := auth.Catalog.Relation(singleIdxRef.Address)
		if !exists || idx.SQLIndex == nil || idx.SQLIndex.Parent != parentRef.Address {
			return concurrentReindexTargets{}, ids.ErrCatalogReplaced
		}
		if idx.SQLIndex.HasExclusion() {
			return concurrentReindexTargets{}, sqlstate.New("0A000", "concurrent index creation for exclusion constraints is not supported")
		}
		totalIndexes = 1
		oldIndexRefs = []ids.ObjectRef{singleIdxRef}
	} else {
		var all []*catalog.Relation
		for _, idx := range auth.Catalog.Relations() {
			if idx.SQLIndex == nil || idx.SQLIndex.Parent != parentRef.Address {
				continue
			}
			all = append(all, idx)
		}
		slices.SortFunc(all, func(a, b *catalog.Relation) int {
			return ids.CompareRefObjectID(auth.Ref(a.Address()), auth.Ref(b.Address()))
		})
		totalIndexes = len(all)
		for _, idx := range all {
			if !idx.SQLIndex.Valid {
				warnings = append(warnings, reindexWarning{
					code: "55000",
					msg:  fmt.Sprintf(`skipping reindex of invalid index "%s.%s"`, schemaName, idx.Name()),
					hint: "Use DROP INDEX or REINDEX INDEX.",
				})
				continue
			}
			if idx.SQLIndex.HasExclusion() {
				warnings = append(warnings, reindexWarning{
					code: "0A000",
					msg:  fmt.Sprintf(`cannot reindex exclusion constraint index "%s.%s" concurrently, skipping`, schemaName, idx.Name()),
				})
				continue
			}
			oldIndexRefs = append(oldIndexRefs, auth.Ref(idx.Address()))
		}
	}
	return concurrentReindexTargets{
		schemaName:   schemaName,
		parentName:   parentName,
		warnings:     warnings,
		oldIndexRefs: oldIndexRefs,
		totalIndexes: totalIndexes,
	}, nil
}

func stageConcurrentReindexCopiesLocked(
	scope *core.StatementScope,
	s *parser.Reindex,
	parentRef ids.ObjectRef,
	oldIndexRefs []ids.ObjectRef,
	global bool,
) (concurrentPhase, []concurrentReindexPair, error) {
	e := scope.Engine()
	parent, auth, err := concurrentReindexAuthorityLocked(scope, s, parentRef.Address, global)
	if err != nil {
		return concurrentPhase{}, nil, err
	}
	if err := e.VisibilityWriteLocked(scope.TxRef); err != nil {
		return concurrentPhase{}, nil, err
	}
	stage := e.BeginAuthorizedCatalogStage(auth, scope.Op.Session)
	stage.Indexes().Parents = map[ids.ObjectAddress]*catalog.Relation{parent.Address(): parent}
	stage.Indexes().ParentStorageIdentityOnly = true

	pairs := make([]concurrentReindexPair, 0, len(oldIndexRefs))
	var stageErr error
	for _, oldRef := range oldIndexRefs {
		oldIdx, ok := auth.Catalog.Relation(oldRef.Address)
		if !ok || oldIdx.SQLIndex == nil || oldIdx.SQLIndex.Parent != parent.Address() {
			stageErr = ids.ErrCatalogReplaced
			break
		}
		newOID, oidErr := e.Catalog.AllocateOIDLocked()
		if oidErr != nil {
			stageErr = oidErr
			break
		}
		rev, revErr := e.Catalog.RevisionLocked()
		if revErr != nil {
			stageErr = revErr
			break
		}
		ccnewName := pickConcurrentIndexName(&stage.Candidate, oldIdx.Namespace(), oldIdx.ObjectName, "ccnew")
		newIdx, newDef := *oldIdx, *oldIdx.SQLIndex
		newIdx.ObjectAddress = ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: newOID}
		newIdx.ObjectName = ccnewName
		newIdx.ObjectRevision = rev
		newIdx.StorageLocator = 0
		newIdx.Comment = ""
		newDef.Ready = false
		newDef.Valid = false
		newDef.Live = true
		newDef.Constraint = nil
		newDef.ReplicaIdentity = false
		newDef.Clustered = false
		newIdx.SQLIndex = &newDef
		if createErr := stage.Create(&newIdx); createErr != nil {
			stageErr = createErr
			break
		}
		pairs = append(pairs, concurrentReindexPair{
			oldRef:   oldRef,
			newRef:   auth.Ref(newIdx.Address()),
			origName: oldIdx.ObjectName,
		})
	}
	phase := concurrentPhase{stage: stage, auth: auth}
	if stageErr != nil {
		return phase, nil, stageErr
	}
	return phase, pairs, nil
}

func publishConcurrentReindexCopies(
	scope *core.StatementScope,
	s *parser.Reindex,
	parentRef ids.ObjectRef,
	oldIndexRefs []ids.ObjectRef,
	global bool,
) ([]concurrentReindexPair, error) {
	e := scope.Engine()
	for {
		e.Mu.Lock()
		phase, pairs, stageErr := stageConcurrentReindexCopiesLocked(scope, s, parentRef, oldIndexRefs, global)
		e.Mu.Unlock()
		if stageErr != nil {
			if phase.stage == nil {
				return nil, stageErr
			}
			e.DiscardCatalogStage(phase.stage)
			if _, conflict := stageErr.(catalog.Conflict); conflict {
				if ctxErr := scope.Op.Context().Err(); ctxErr != nil {
					return nil, ctxErr
				}
				continue
			}
			return nil, stageErr
		}
		validated, err := e.ValidateCatalogStage(scope.Op.Context(), phase.stage)
		if err == nil {
			err = e.PublishConcurrentIndexPhase(scope, validated, core.PublishToken{Epoch: phase.auth.Catalog.Epoch()})
		}
		e.DiscardCatalogStage(phase.stage)
		if _, conflict := err.(catalog.Conflict); conflict {
			if ctxErr := scope.Op.Context().Err(); ctxErr != nil {
				return nil, ctxErr
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		e.Mu.Lock()
		e.Visibility.ResetPhaseLocked(scope.TxRef)
		e.Mu.Unlock()
		return pairs, nil
	}
}

func captureConcurrentReindexBuildLocked(
	scope *core.StatementScope,
	s *parser.Reindex,
	parentAddr, indexAddr ids.ObjectAddress,
	first, global bool,
) (concurrentIndexBuildAttempt, uint64, error) {
	e := scope.Engine()
	parent, auth, err := concurrentReindexAuthorityLocked(scope, s, parentAddr, global)
	if err != nil {
		return concurrentIndexBuildAttempt{}, 0, err
	}
	idx, ok := e.Catalog.State.Relation(indexAddr)
	if !ok || idx.SQLIndex == nil || idx.SQLIndex.Parent != parentAddr {
		return concurrentIndexBuildAttempt{}, 0, ids.ErrCatalogReplaced
	}
	if idx.SQLIndex.Valid || !idx.SQLIndex.Live || idx.SQLIndex.Ready == first {
		return concurrentIndexBuildAttempt{}, 0, fmt.Errorf("stuntgres: invalid concurrent reindex phase")
	}
	attempt, xmin, err := prepareConcurrentBuildLocked(scope, auth, parent, idx, indexAddr, first)
	if err != nil {
		return concurrentIndexBuildAttempt{}, 0, err
	}
	scope.IndexProgressCommand("REINDEX CONCURRENTLY", indexAddr.ObjectID)
	return attempt, xmin, nil
}

func publishConcurrentReindexRoot(
	scope *core.StatementScope,
	s *parser.Reindex,
	parentAddr, indexAddr ids.ObjectAddress,
	first, global bool,
) (uint64, error) {
	e := scope.Engine()
	for {
		e.Mu.Lock()
		attempt, xmin, err := captureConcurrentReindexBuildLocked(scope, s, parentAddr, indexAddr, first, global)
		e.Mu.Unlock()
		if err != nil {
			return 0, err
		}
		retry, err := runConcurrentIndexBuildAttempt(attempt)
		if retry {
			if ctxErr := scope.Op.Context().Err(); ctxErr != nil {
				return 0, ctxErr
			}
			continue
		}
		if err != nil {
			return 0, err
		}
		if first {
			e.Mu.Lock()
			e.Visibility.ResetPhaseLocked(scope.TxRef)
			e.Mu.Unlock()
		}
		return xmin, nil
	}
}

func stageConcurrentReindexSwapLocked(
	scope *core.StatementScope,
	s *parser.Reindex,
	parentAddr ids.ObjectAddress,
	pair concurrentReindexPair,
	global bool,
) (concurrentPhase, error) {
	e := scope.Engine()
	parent, auth, err := concurrentReindexAuthorityLocked(scope, s, parentAddr, global)
	if err != nil {
		return concurrentPhase{}, err
	}
	oldIdx, okOld := e.Catalog.State.Relation(pair.oldRef.Address)
	newIdx, okNew := e.Catalog.State.Relation(pair.newRef.Address)
	if !okOld || !okNew || oldIdx.SQLIndex == nil || newIdx.SQLIndex == nil {
		return concurrentPhase{}, ids.ErrCatalogReplaced
	}
	if !newIdx.SQLIndex.Ready || !newIdx.SQLIndex.Live || newIdx.SQLIndex.Valid || e.Storage.IndexRoots[newIdx.Address()] == nil {
		return concurrentPhase{}, fmt.Errorf("stuntgres: invalid concurrent reindex swap phase")
	}
	if err := e.VisibilityWriteLocked(scope.TxRef); err != nil {
		return concurrentPhase{}, err
	}
	revOld, err := e.Catalog.RevisionLocked()
	if err != nil {
		return concurrentPhase{}, err
	}
	revNew, err := e.Catalog.RevisionLocked()
	if err != nil {
		return concurrentPhase{}, err
	}
	stage := e.BeginAuthorizedCatalogStage(auth, scope.Op.Session)
	stage.Indexes().Parents = map[ids.ObjectAddress]*catalog.Relation{parent.Address(): parent}
	stage.Indexes().ParentStorageIdentityOnly = true

	ccoldName := pickConcurrentIndexName(&stage.Candidate, oldIdx.Namespace(), oldIdx.ObjectName, "ccold")
	oldNext, oldDef := *oldIdx, *oldIdx.SQLIndex
	oldNext.ObjectName = ccoldName
	oldNext.ObjectRevision = revOld
	oldNext.Comment = ""
	oldDef.Valid = false
	oldDef.ReplicaIdentity = false
	oldDef.Clustered = false
	oldDef.Constraint = nil
	oldNext.SQLIndex = &oldDef

	newNext, newDef := *newIdx, *newIdx.SQLIndex
	newNext.ObjectName = oldIdx.ObjectName
	newNext.ObjectRevision = revNew
	newNext.Comment = oldIdx.Comment
	newDef.Valid = true
	newDef.ReplicaIdentity = oldIdx.SQLIndex.ReplicaIdentity
	newDef.Clustered = oldIdx.SQLIndex.Clustered
	if oldIdx.SQLIndex.Constraint != nil {
		bc := *oldIdx.SQLIndex.Constraint
		bc.Index = newNext.Address()
		newDef.Constraint = &bc
	}
	newNext.SQLIndex = &newDef

	// Stage old -> _ccold first so original name is vacated for new -> orig.
	stageErr := stage.Replace(&oldNext)
	if stageErr == nil {
		stageErr = stage.Replace(&newNext)
	}
	if stageErr == nil {
		stageErr = remapSwappedIndexConstraintsLocked(e, auth.Catalog, stage, parent, oldIdx.Address(), newNext.Address())
	}
	return concurrentPhase{stage: stage, auth: auth}, stageErr
}

func publishConcurrentReindexSwap(
	scope *core.StatementScope,
	s *parser.Reindex,
	parentAddr ids.ObjectAddress,
	pair concurrentReindexPair,
	global bool,
) error {
	e := scope.Engine()
	for {
		e.Mu.Lock()
		phase, stageErr := stageConcurrentReindexSwapLocked(scope, s, parentAddr, pair, global)
		e.Mu.Unlock()
		if stageErr != nil {
			if phase.stage == nil {
				return stageErr
			}
			e.DiscardCatalogStage(phase.stage)
			if _, conflict := stageErr.(catalog.Conflict); conflict {
				if ctxErr := scope.Op.Context().Err(); ctxErr != nil {
					return ctxErr
				}
				continue
			}
			return stageErr
		}
		validated, err := e.ValidateCatalogStage(scope.Op.Context(), phase.stage)
		if err == nil {
			err = e.PublishConcurrentIndexPhase(scope, validated, core.PublishToken{Epoch: phase.auth.Catalog.Epoch()})
		}
		e.DiscardCatalogStage(phase.stage)
		if _, conflict := err.(catalog.Conflict); conflict {
			if ctxErr := scope.Op.Context().Err(); ctxErr != nil {
				return ctxErr
			}
			continue
		}
		if err != nil {
			return err
		}
		e.Mu.Lock()
		e.Visibility.ResetPhaseLocked(scope.TxRef)
		e.Mu.Unlock()
		return nil
	}
}

func remapSwappedIndexConstraintsLocked(
	e *core.Engine,
	view catalog.Read,
	stage *core.CatalogStage,
	parent *catalog.Relation,
	oldAddr, newAddr ids.ObjectAddress,
) error {
	parentNext := *parent
	parentChanged := false

	for i, u := range parentNext.Constraints.Unique {
		if u.Index == oldAddr {
			if !parentChanged {
				parentNext.Constraints.Unique = slices.Clone(parent.Constraints.Unique)
				parentChanged = true
			}
			parentNext.Constraints.Unique[i].Index = newAddr
		}
	}
	if len(parent.Constraints.PhysicalNotNull) > 0 {
		var pnnCopy map[int32]catalog.PhysicalNotNullProof
		for att, proof := range parent.Constraints.PhysicalNotNull {
			needCause := proof.Cause != nil && proof.Cause.Index == oldAddr
			needSupport := proof.Support != nil && proof.Support.Index == oldAddr
			if !needCause && !needSupport {
				continue
			}
			if pnnCopy == nil {
				pnnCopy = make(map[int32]catalog.PhysicalNotNullProof, len(parent.Constraints.PhysicalNotNull))
				maps.Copy(pnnCopy, parent.Constraints.PhysicalNotNull)
			}
			nextProof := proof
			if needCause {
				c := *proof.Cause
				c.Index = newAddr
				c.Self = &c
				nextProof.Cause = &c
			}
			if needSupport {
				sup := *proof.Support
				sup.Index = newAddr
				nextProof.Support = &sup
			}
			pnnCopy[att] = nextProof
		}
		if pnnCopy != nil {
			parentNext.Constraints.PhysicalNotNull = pnnCopy
			parentChanged = true
		}
	}
	for i, fk := range parentNext.Constraints.ForeignKeys {
		if fk.Index == oldAddr {
			if len(parentNext.Constraints.ForeignKeys) == len(parent.Constraints.ForeignKeys) &&
				&parentNext.Constraints.ForeignKeys[0] == &parent.Constraints.ForeignKeys[0] {
				parentNext.Constraints.ForeignKeys = slices.Clone(parent.Constraints.ForeignKeys)
			}
			parentNext.Constraints.ForeignKeys[i].Index = newAddr
			parentChanged = true
		}
	}
	if parentChanged {
		rev, err := e.Catalog.RevisionLocked()
		if err != nil {
			return err
		}
		parentNext.ObjectRevision = rev
		if err := stage.Replace(&parentNext); err != nil {
			return err
		}
	}

	for _, rel := range view.Relations() {
		if rel.Address() == parent.Address() || len(rel.Constraints.ForeignKeys) == 0 {
			continue
		}
		var fkCopy []catalog.ForeignKeyConstraint
		for i, fk := range rel.Constraints.ForeignKeys {
			if fk.Index == oldAddr {
				if fkCopy == nil {
					fkCopy = slices.Clone(rel.Constraints.ForeignKeys)
				}
				fkCopy[i].Index = newAddr
			}
		}
		if fkCopy == nil {
			continue
		}
		rev, err := e.Catalog.RevisionLocked()
		if err != nil {
			return err
		}
		relNext := *rel
		relNext.Constraints.ForeignKeys = fkCopy
		relNext.ObjectRevision = rev
		if err := stage.Replace(&relNext); err != nil {
			return err
		}
	}
	return nil
}

func stageConcurrentReindexDeadLocked(
	scope *core.StatementScope,
	s *parser.Reindex,
	parentAddr, oldAddr ids.ObjectAddress,
	global bool,
) (concurrentPhase, error) {
	e := scope.Engine()
	parent, auth, err := concurrentReindexAuthorityLocked(scope, s, parentAddr, global)
	if err != nil {
		return concurrentPhase{}, err
	}
	oldIdx, ok := e.Catalog.State.Relation(oldAddr)
	if !ok || oldIdx.SQLIndex == nil {
		return concurrentPhase{}, ids.ErrCatalogReplaced
	}
	if err := e.VisibilityWriteLocked(scope.TxRef); err != nil {
		return concurrentPhase{}, err
	}
	rev, err := e.Catalog.RevisionLocked()
	if err != nil {
		return concurrentPhase{}, err
	}
	stage := e.BeginAuthorizedCatalogStage(auth, scope.Op.Session)
	stage.Indexes().Parents = map[ids.ObjectAddress]*catalog.Relation{parent.Address(): parent}
	stage.Indexes().ParentStorageIdentityOnly = true
	next, def := *oldIdx, *oldIdx.SQLIndex
	def.Valid, def.Ready, def.Live = false, false, false
	next.SQLIndex = &def
	next.ObjectRevision = rev
	return concurrentPhase{stage: stage, auth: auth, next: &next}, nil
}

func publishConcurrentReindexDead(
	scope *core.StatementScope,
	s *parser.Reindex,
	parentAddr, oldAddr ids.ObjectAddress,
	global bool,
) error {
	e := scope.Engine()
	for {
		e.Mu.Lock()
		phase, err := stageConcurrentReindexDeadLocked(scope, s, parentAddr, oldAddr, global)
		e.Mu.Unlock()
		if err != nil {
			return err
		}
		err = phase.stage.Replace(phase.next)
		if err == nil {
			var validated *core.ValidatedCatalogPublish
			validated, err = e.ValidateCatalogStage(scope.Op.Context(), phase.stage)
			if err == nil {
				err = e.PublishConcurrentIndexPhase(scope, validated, core.PublishToken{Epoch: phase.auth.Catalog.Epoch()})
			}
		}
		e.DiscardCatalogStage(phase.stage)
		if _, conflict := err.(catalog.Conflict); conflict {
			if ctxErr := scope.Op.Context().Err(); ctxErr != nil {
				return ctxErr
			}
			continue
		}
		if err != nil {
			return err
		}
		e.Mu.Lock()
		e.Visibility.ResetPhaseLocked(scope.TxRef)
		e.Mu.Unlock()
		return nil
	}
}

func stageConcurrentReindexDropOldLocked(
	scope *core.StatementScope,
	s *parser.Reindex,
	oldRef ids.ObjectRef,
) (concurrentPhase, error) {
	e := scope.Engine()
	if scope.TxRef.Epoch() != e.Catalog.State.Epoch() {
		return concurrentPhase{}, ids.ErrCatalogReplaced
	}
	auth, err := e.StatementAuthorizationLocked(scope.Op, s)
	if err != nil {
		return concurrentPhase{}, err
	}
	if _, ok := e.Catalog.State.Relation(oldRef.Address); !ok {
		return concurrentPhase{}, ids.ErrCatalogReplaced
	}
	stage := e.BeginAuthorizedCatalogStage(auth, scope.Op.Session)
	stage.MarkDrop(oldRef.Address, catalog.DropProvenance{Original: true})
	err = stage.RemoveObjectLocked(oldRef, false)
	return concurrentPhase{stage: stage, auth: auth}, err
}

func publishConcurrentReindexDropOld(
	scope *core.StatementScope,
	s *parser.Reindex,
	oldRef ids.ObjectRef,
) error {
	e := scope.Engine()
	for {
		e.Mu.Lock()
		phase, err := stageConcurrentReindexDropOldLocked(scope, s, oldRef)
		e.Mu.Unlock()
		if err != nil && phase.stage == nil {
			return err
		}
		if err == nil {
			var validated *core.ValidatedCatalogPublish
			validated, err = e.ValidateCatalogStage(scope.Op.Context(), phase.stage)
			if err == nil {
				err = e.PublishConcurrentIndexPhase(scope, validated, core.PublishToken{Epoch: phase.auth.Catalog.Epoch()})
			}
		}
		e.DiscardCatalogStage(phase.stage)
		if _, conflict := err.(catalog.Conflict); conflict {
			if ctxErr := scope.Op.Context().Err(); ctxErr != nil {
				return ctxErr
			}
			continue
		}
		return err
	}
}

func concurrentReindexAuthorityLocked(
	scope *core.StatementScope,
	s *parser.Reindex,
	parentAddr ids.ObjectAddress,
	global bool,
) (*catalog.Relation, core.AuthorizationView, error) {
	e := scope.Engine()
	if scope.TxRef.Epoch() != e.Catalog.State.Epoch() {
		return nil, core.AuthorizationView{}, ids.ErrCatalogReplaced
	}
	auth, err := e.StatementAuthorizationLocked(scope.Op, s)
	if err != nil {
		return nil, auth, err
	}
	if err := scope.CaptureIdentityLocked(auth); err != nil {
		return nil, auth, err
	}
	parent, ok := e.Catalog.State.Relation(parentAddr)
	if !ok {
		return nil, auth, ids.ErrCatalogReplaced
	}
	if scope.LockedRef.Address == parentAddr {
		scope.LockedDescriptor = parent
	}
	if !global {
		rights, effErr := auth.Effective(auth.Ref(parentAddr), false)
		if effErr != nil {
			return nil, auth, effErr
		}
		if rights&authorization.MaintainPrivilege == 0 {
			return nil, auth, sqlstate.New("42501", fmt.Sprintf("permission denied for %s %s", s.Kind.Text, parent.Name()))
		}
	}
	return parent, auth, nil
}

func pickConcurrentIndexName(cand *catalog.Candidate, ns ids.ObjectAddress, base, suffix string) string {
	const maxLen = 63
	for counter := 0; ; counter++ {
		tail := "_" + suffix
		if counter > 0 {
			tail += strconv.Itoa(counter)
		}
		prefix := base
		if limit := maxLen - len(tail); len(prefix) > limit {
			if limit < 0 {
				limit = 0
			}
			for limit > 0 && !utf8.RuneStart(prefix[limit]) {
				limit--
			}
			prefix = prefix[:limit]
		}
		name := prefix + tail
		if cand.LookupName(ids.NameKey{ClassID: ids.RelationClassID, Namespace: ns, Name: name}) == (ids.ObjectAddress{}) {
			return name
		}
	}
}
