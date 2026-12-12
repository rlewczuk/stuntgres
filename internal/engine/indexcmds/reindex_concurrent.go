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
	"stuntgres/internal/engine/exec"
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

func executeReindexConcurrent(scope *core.StatementScope, s *parser.Reindex, params index.ReindexParams) (core.Result, error) {
	e := scope.Engine()
	checkpoint := e.Locks.Checkpoint(scope.LockTicket)

	e.Mu.Lock()
	fail := func(err error) (core.Result, error) { e.Mu.Unlock(); return core.Result{}, err }
	if scope.TxRef.Epoch() != e.Catalog.State.Epoch() {
		return fail(ids.ErrCatalogReplaced)
	}
	auth, err := e.StatementAuthorizationLocked(scope.Op, s)
	if err != nil {
		return fail(err)
	}
	ref, err := e.ResolveRelationReference(auth, s.Name, true)
	if err != nil {
		return fail(err)
	}
	d := auth.Catalog.MustRelation(ref.Address)
	parent := d
	var singleIdxRef ids.ObjectRef
	if s.Kind.Text == "index" {
		if d.RelationKind != catalog.IndexRelation {
			return fail(sqlstate.New("42809", fmt.Sprintf(`"%s" is not an index`, d.Name())))
		}
		parent = auth.Catalog.MustRelation(d.SQLIndex.Parent)
		singleIdxRef = ref
	} else if d.RelationKind != catalog.TableRelation && d.RelationKind != catalog.MaterializedViewRelation &&
		d.RelationKind != catalog.PartitionedRelation && !catalog.IsCatalogIndexParent(d) {
		return fail(sqlstate.New("42809", fmt.Sprintf(`"%s" is not a table or materialized view`, d.Name())))
	}
	parentRef := auth.Ref(parent.Address())
	rights, err := auth.Effective(parentRef, false)
	if err != nil {
		return fail(err)
	}
	if rights&authorization.MaintainPrivilege == 0 {
		return fail(sqlstate.New("42501", fmt.Sprintf("permission denied for %s %s", s.Kind.Text, d.Name())))
	}
	if catalog.IsCatalogIndex(d) || catalog.IsCatalogIndexParent(d) {
		return fail(sqlstate.New("0A000", "cannot reindex system catalogs concurrently"))
	}
	if parent.Partition != nil {
		return fail(sqlstate.New("0A000", "partitioned indexes are unsupported"))
	}
	if table.VacuumForeignTemp(auth.Catalog, scope.Op.Session.SessionToken, parent) {
		return fail(sqlstate.New("0A000", "cannot reindex temporary tables of other sessions"))
	}
	isTemp := parent.Persistence == "temporary"
	if params.HasTablespace {
		tsAddr := auth.Catalog.NameAddress(ids.NameKey{ClassID: ids.TablespaceClassID, Name: params.Tablespace})
		if tsAddr.ObjectID == 1664 {
			if isTemp {
				return fail(sqlstate.New("22023", "only shared relations can be placed in pg_global tablespace"))
			}
			return fail(sqlstate.New("0A000", `cannot move non-shared relation to tablespace "pg_global"`))
		}
	}
	e.Mu.Unlock()

	if isTemp {
		if err := reindexSingleTableOrdinary(scope, parentRef, singleIdxRef, s, params, false, checkpoint); err != nil {
			return core.Result{}, err
		}
		scope.CompleteUtility()
		return core.Result{}, nil
	}

	if err := reindexRelationConcurrent(scope, parentRef, singleIdxRef, s, params, false); err != nil {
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
	if scope.TxRef.Epoch() != e.Catalog.State.Epoch() {
		e.Mu.Unlock()
		return ids.ErrCatalogReplaced
	}
	auth, err := e.StatementAuthorizationLocked(scope.Op, s)
	if err != nil {
		e.Mu.Unlock()
		return err
	}
	parent, ok := auth.Catalog.Relation(parentRef.Address)
	if !ok {
		e.Mu.Unlock()
		if global {
			return nil
		}
		return ids.ErrCatalogReplaced
	}
	scope.LockedDescriptor = parent
	if !global {
		rights, effErr := auth.Effective(parentRef, false)
		if effErr != nil {
			e.Mu.Unlock()
			return effErr
		}
		if rights&authorization.MaintainPrivilege == 0 {
			targetName := parent.Name()
			if singleIdxRef != (ids.ObjectRef{}) {
				if idx, exists := auth.Catalog.Relation(singleIdxRef.Address); exists {
					targetName = idx.Name()
				}
			}
			e.Mu.Unlock()
			return sqlstate.New("42501", fmt.Sprintf("permission denied for %s %s", s.Kind.Text, targetName))
		}
	}
	if params.HasTablespace {
		tsAddr := auth.Catalog.NameAddress(ids.NameKey{ClassID: ids.TablespaceClassID, Name: params.Tablespace})
		if tsAddr.ObjectID == 1664 {
			e.Mu.Unlock()
			return sqlstate.New("0A000", `cannot move non-shared relation to tablespace "pg_global"`)
		}
	}

	schemaName := auth.Catalog.Get(parent.Namespace()).Name()
	parentName := parent.Name()
	type warningItem struct {
		code, msg, hint string
	}
	var warnings []warningItem
	var oldIndexRefs []ids.ObjectRef
	totalIndexes := 0

	if singleIdxRef != (ids.ObjectRef{}) {
		idx, exists := auth.Catalog.Relation(singleIdxRef.Address)
		if !exists || idx.SQLIndex == nil || idx.SQLIndex.Parent != parentRef.Address {
			e.Mu.Unlock()
			return ids.ErrCatalogReplaced
		}
		if idx.SQLIndex.HasExclusion() {
			e.Mu.Unlock()
			return sqlstate.New("0A000", "concurrent index creation for exclusion constraints is not supported")
		}
		totalIndexes = 1
		oldIndexRefs = []ids.ObjectRef{singleIdxRef}
	} else {
		var all []*catalog.Relation
		for _, idx := range catalog.OfKind[*catalog.Relation](auth.Catalog.Descriptors()) {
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
				warnings = append(warnings, warningItem{
					code: "55000",
					msg:  fmt.Sprintf(`skipping reindex of invalid index "%s.%s"`, schemaName, idx.Name()),
					hint: "Use DROP INDEX or REINDEX INDEX.",
				})
				continue
			}
			if idx.SQLIndex.HasExclusion() {
				warnings = append(warnings, warningItem{
					code: "0A000",
					msg:  fmt.Sprintf(`cannot reindex exclusion constraint index "%s.%s" concurrently, skipping`, schemaName, idx.Name()),
				})
				continue
			}
			oldIndexRefs = append(oldIndexRefs, auth.Ref(idx.Address()))
		}
	}
	e.Mu.Unlock()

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
		parent, auth, err := concurrentReindexAuthorityLocked(scope, s, parentRef.Address, global)
		if err != nil {
			e.Mu.Unlock()
			return nil, err
		}
		if err := e.VisibilityWriteLocked(scope.TxRef); err != nil {
			e.Mu.Unlock()
			return nil, err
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
		e.Mu.Unlock()
		if stageErr != nil {
			e.DiscardCatalogStage(stage)
			if _, conflict := stageErr.(catalog.Conflict); conflict {
				if ctxErr := scope.Op.Context().Err(); ctxErr != nil {
					return nil, ctxErr
				}
				continue
			}
			return nil, stageErr
		}
		validated, err := e.ValidateCatalogStage(scope.Op.Context(), stage)
		if err == nil {
			err = e.PublishConcurrentIndexPhase(scope, validated, core.PublishToken{Epoch: auth.Catalog.Epoch()})
		}
		e.DiscardCatalogStage(stage)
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

func publishConcurrentReindexRoot(
	scope *core.StatementScope,
	s *parser.Reindex,
	parentAddr, indexAddr ids.ObjectAddress,
	first, global bool,
) (uint64, error) {
	e := scope.Engine()
	for {
		e.Mu.Lock()
		parent, auth, err := concurrentReindexAuthorityLocked(scope, s, parentAddr, global)
		if err != nil {
			e.Mu.Unlock()
			return 0, err
		}
		idx, ok := e.Catalog.State.Relation(indexAddr)
		if !ok || idx.SQLIndex == nil || idx.SQLIndex.Parent != parentAddr {
			e.Mu.Unlock()
			return 0, ids.ErrCatalogReplaced
		}
		if idx.SQLIndex.Valid || !idx.SQLIndex.Live || idx.SQLIndex.Ready == first {
			e.Mu.Unlock()
			return 0, fmt.Errorf("stuntgres: invalid concurrent reindex phase")
		}
		if err = e.VisibilityWriteLocked(scope.TxRef); err != nil {
			e.Mu.Unlock()
			return 0, err
		}
		e.Visibility.WithdrawSnapshotLocked(scope.TxRef)
		safe, err := index.SimpleConcurrentIndex(parent, idx.SQLIndex)
		if err != nil {
			e.Mu.Unlock()
			return 0, err
		}
		xmin, err := e.VisibilitySnapshotLocked(scope.TxRef, safe)
		if err != nil {
			e.Mu.Unlock()
			return 0, err
		}
		store := e.Storage.Relations[parent.Address()]
		if store == nil {
			e.Mu.Unlock()
			return 0, ids.ErrCatalogReplaced
		}
		snapshot := *store
		snapshot.IndexSource = store.IndexIdentity()
		next, definition := *idx, *idx.SQLIndex
		definition.Ready = true
		next.SQLIndex = &definition
		next.ObjectRevision, err = e.Catalog.RevisionLocked()
		if err != nil {
			e.Mu.Unlock()
			return 0, err
		}
		stage := e.BeginAuthorizedCatalogStage(auth, scope.Op.Session)
		stage.Indexes().Parents = map[ids.ObjectAddress]*catalog.Relation{parent.Address(): parent}
		stage.Indexes().Progress = scope.BeginCreateIndexProgressLocked(parent.Address(), indexAddr)
		scope.IndexProgressCommand("REINDEX CONCURRENTLY", indexAddr.ObjectID)
		namespace := auth.Catalog.Get(parent.Namespace()).Name()
		e.Mu.Unlock()

		evaluation := exec.Context{
			EvalStatement: exec.EvalStatement{
				Context: scope.ActivateRuntime(scope.Op.Context()),
				Host:    core.HostOf(scope),
				Input:   scope.Input,
				Output:  scope.Output,
				Catalog: auth.Catalog,
			},
			EvalFrame: exec.EvalFrame{Scope: 1, Frame: 1},
		}
		evaluation.RoutineAuthority = &auth
		method, err := exec.InitializeIndexMethod(&evaluation, next.SQLIndex.MethodIdentity())
		if err != nil {
			e.DiscardCatalogStage(stage)
			return 0, err
		}
		root, err := index.BuildRelationIndexRoot(&evaluation, parent, &next, method, &snapshot, stage.Indexes().Progress.Capture(indexAddr))
		if err == nil {
			err = index.ValidateUniqueRoot(
				scope.Op.Context(),
				parent,
				&next,
				root,
				namespace,
				scope.Output,
				&auth.View,
				core.DisclosureEnv(&auth),
				first,
				evaluation.FunctionInput(),
			)
		}
		if err != nil {
			e.DiscardCatalogStage(stage)
			return 0, err
		}
		stage.Indexes().Candidates = map[ids.ObjectAddress]index.RootCandidate{
			indexAddr: {Root: root, Index: &next, Storage: store, Generation: snapshot.Generation, Ends: snapshot.Ends, Length: len(snapshot.Versions)},
		}
		err = stage.Replace(&next)
		if err == nil {
			var validated *core.ValidatedCatalogPublish
			validated, err = e.ValidateCatalogStage(scope.Op.Context(), stage)
			if err == nil {
				err = e.PublishConcurrentIndexPhase(scope, validated, core.PublishToken{Epoch: auth.Catalog.Epoch()})
			}
		}
		e.DiscardCatalogStage(stage)
		if _, conflict := err.(catalog.Conflict); conflict {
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
		parent, auth, err := concurrentReindexAuthorityLocked(scope, s, parentAddr, global)
		if err != nil {
			e.Mu.Unlock()
			return err
		}
		oldIdx, okOld := e.Catalog.State.Relation(pair.oldRef.Address)
		newIdx, okNew := e.Catalog.State.Relation(pair.newRef.Address)
		if !okOld || !okNew || oldIdx.SQLIndex == nil || newIdx.SQLIndex == nil {
			e.Mu.Unlock()
			return ids.ErrCatalogReplaced
		}
		if !newIdx.SQLIndex.Ready || !newIdx.SQLIndex.Live || newIdx.SQLIndex.Valid || e.Storage.IndexRoots[newIdx.Address()] == nil {
			e.Mu.Unlock()
			return fmt.Errorf("stuntgres: invalid concurrent reindex swap phase")
		}
		if err := e.VisibilityWriteLocked(scope.TxRef); err != nil {
			e.Mu.Unlock()
			return err
		}
		revOld, err := e.Catalog.RevisionLocked()
		if err != nil {
			e.Mu.Unlock()
			return err
		}
		revNew, err := e.Catalog.RevisionLocked()
		if err != nil {
			e.Mu.Unlock()
			return err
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
		e.Mu.Unlock()
		if stageErr != nil {
			e.DiscardCatalogStage(stage)
			if _, conflict := stageErr.(catalog.Conflict); conflict {
				if ctxErr := scope.Op.Context().Err(); ctxErr != nil {
					return ctxErr
				}
				continue
			}
			return stageErr
		}
		validated, err := e.ValidateCatalogStage(scope.Op.Context(), stage)
		if err == nil {
			err = e.PublishConcurrentIndexPhase(scope, validated, core.PublishToken{Epoch: auth.Catalog.Epoch()})
		}
		e.DiscardCatalogStage(stage)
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

	for _, rel := range catalog.OfKind[*catalog.Relation](view.Descriptors()) {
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

func publishConcurrentReindexDead(
	scope *core.StatementScope,
	s *parser.Reindex,
	parentAddr, oldAddr ids.ObjectAddress,
	global bool,
) error {
	e := scope.Engine()
	for {
		e.Mu.Lock()
		parent, auth, err := concurrentReindexAuthorityLocked(scope, s, parentAddr, global)
		if err != nil {
			e.Mu.Unlock()
			return err
		}
		oldIdx, ok := e.Catalog.State.Relation(oldAddr)
		if !ok || oldIdx.SQLIndex == nil {
			e.Mu.Unlock()
			return ids.ErrCatalogReplaced
		}
		if err := e.VisibilityWriteLocked(scope.TxRef); err != nil {
			e.Mu.Unlock()
			return err
		}
		rev, err := e.Catalog.RevisionLocked()
		if err != nil {
			e.Mu.Unlock()
			return err
		}
		stage := e.BeginAuthorizedCatalogStage(auth, scope.Op.Session)
		stage.Indexes().Parents = map[ids.ObjectAddress]*catalog.Relation{parent.Address(): parent}
		stage.Indexes().ParentStorageIdentityOnly = true
		next, def := *oldIdx, *oldIdx.SQLIndex
		def.Valid, def.Ready, def.Live = false, false, false
		next.SQLIndex = &def
		next.ObjectRevision = rev
		e.Mu.Unlock()

		err = stage.Replace(&next)
		if err == nil {
			var validated *core.ValidatedCatalogPublish
			validated, err = e.ValidateCatalogStage(scope.Op.Context(), stage)
			if err == nil {
				err = e.PublishConcurrentIndexPhase(scope, validated, core.PublishToken{Epoch: auth.Catalog.Epoch()})
			}
		}
		e.DiscardCatalogStage(stage)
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

func publishConcurrentReindexDropOld(
	scope *core.StatementScope,
	s *parser.Reindex,
	oldRef ids.ObjectRef,
) error {
	e := scope.Engine()
	for {
		e.Mu.Lock()
		if scope.TxRef.Epoch() != e.Catalog.State.Epoch() {
			e.Mu.Unlock()
			return ids.ErrCatalogReplaced
		}
		auth, err := e.StatementAuthorizationLocked(scope.Op, s)
		if err != nil {
			e.Mu.Unlock()
			return err
		}
		if _, ok := e.Catalog.State.Relation(oldRef.Address); !ok {
			e.Mu.Unlock()
			return ids.ErrCatalogReplaced
		}
		stage := e.BeginAuthorizedCatalogStage(auth, scope.Op.Session)
		stage.MarkDrop(oldRef.Address, catalog.DropProvenance{Original: true})
		err = stage.RemoveObjectLocked(oldRef, false)
		e.Mu.Unlock()
		if err == nil {
			var validated *core.ValidatedCatalogPublish
			validated, err = e.ValidateCatalogStage(scope.Op.Context(), stage)
			if err == nil {
				err = e.PublishConcurrentIndexPhase(scope, validated, core.PublishToken{Epoch: auth.Catalog.Epoch()})
			}
		}
		e.DiscardCatalogStage(stage)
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
