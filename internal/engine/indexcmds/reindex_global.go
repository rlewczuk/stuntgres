package indexcmds

import (
	"errors"
	"fmt"
	"slices"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/tablecmds"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

const pgClassOID ids.OID = 1259

func emitReindexInfo(scope *core.StatementScope, message string) {
	scope.Op.EmitNotice(session.LevelInfo, sqlstate.Error{
		Severity:            "INFO",
		SeverityUnlocalized: "INFO",
		Code:                "00000",
		Message:             message,
	})
}

func emitReindexWarning(scope *core.StatementScope, code, message, hint string) {
	scope.Op.EmitNotice(session.LevelWarning, sqlstate.Error{
		Severity:            "WARNING",
		SeverityUnlocalized: "WARNING",
		Code:                code,
		Message:             message,
		Hint:                hint,
	})
}

func reindexSystemCatalog(scope *core.StatementScope, parentOID ids.OID) error {
	e := scope.Engine()
	ctx := scope.Op.Context()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := func() error {
			rebuild, err := e.PrepareCatalogIndexRebuild(ctx, parentOID)
			if err != nil {
				return err
			}
			defer rebuild.Discard()
			if err := rebuild.Validate(ctx); err != nil {
				return err
			}
			return rebuild.Install()
		}()
		if err == nil {
			return nil
		}
		if errors.Is(err, ids.ErrCatalogReplaced) {
			e.Mu.Lock()
			sameEpoch := scope.TxRef.Epoch() == e.Catalog.State.Epoch()
			e.Mu.Unlock()
			if sameEpoch {
				continue
			}
		}
		return err
	}
}

func executeReindexGlobal(scope *core.StatementScope, s *parser.Reindex, params index.ReindexParams) (core.Result, error) {
	e := scope.Engine()
	ctx := scope.Op.Context()

	e.Mu.Lock()
	fail := func(err error) (core.Result, error) { e.Mu.Unlock(); return core.Result{}, err }
	if scope.TxRef.Epoch() != e.Catalog.State.Epoch() {
		return fail(ids.ErrCatalogReplaced)
	}
	auth, err := e.StatementAuthorizationLocked(scope.Op, s)
	if err != nil {
		return fail(err)
	}
	actor, err := auth.Roles.Descriptor(auth.State.CurrentUser)
	if err != nil {
		return fail(err)
	}
	principals, err := auth.Roles.RoleClosure(ctx, auth.State.CurrentUser, true)
	if err != nil {
		return fail(err)
	}
	hasMaintain := authorization.PredefinedPrivileges(principals)&authorization.MaintainPrivilege != 0

	var nsAddr ids.ObjectAddress
	switch s.Kind.Text {
	case "schema":
		nsName := s.Name.Parts[0].Text
		nsAddr = auth.Catalog.NameAddress(ids.NameKey{ClassID: ids.NamespaceClassID, Name: nsName})
		if nsAddr == (ids.ObjectAddress{}) {
			return fail(sqlstate.New("3F000", fmt.Sprintf(`schema "%s" does not exist`, nsName)))
		}
		ns, ok := auth.Catalog.Namespace(nsAddr)
		if !ok {
			return fail(sqlstate.New("3F000", fmt.Sprintf(`schema "%s" does not exist`, nsName)))
		}
		if !actor.Superuser && !hasMaintain && !slices.Contains(principals, ns.Owner) {
			return fail(sqlstate.New("42501", fmt.Sprintf("must be owner of schema %s", nsName)))
		}
	case "database", "system":
		db, ok := auth.Catalog.Database(auth.Catalog.CatalogOwner().DatabaseAddress())
		if !ok {
			return fail(ids.ErrCatalogReplaced)
		}
		dbName := db.Name()
		if len(s.Name.Parts) > 0 && s.Name.Parts[0].Text != dbName {
			return fail(sqlstate.New("0A000", "can only reindex the currently open database"))
		}
		if !actor.Superuser && !hasMaintain && !slices.Contains(principals, db.Owner) {
			return fail(sqlstate.New("42501", fmt.Sprintf("must be owner of database %s", dbName)))
		}
	default:
		return fail(sqlstate.New("42601", fmt.Sprintf("invalid REINDEX target %q", s.Kind.Text)))
	}

	candidates, skippedConcurrentSystem, skippedTablespaceSystem, err := selectReindexGlobalTargetsLocked(auth, scope.Op.Session.SessionToken, s.Kind.Text, nsAddr, params)
	if err != nil {
		return fail(err)
	}
	e.Mu.Unlock()

	if skippedConcurrentSystem {
		emitReindexWarning(scope, "0A000", "cannot reindex system catalogs concurrently, skipping all", "")
	}
	if skippedTablespaceSystem {
		emitReindexWarning(scope, "42501", "cannot move system relations, skipping all", "")
	}

	for _, targetRef := range candidates {
		if err := ctx.Err(); err != nil {
			return core.Result{}, err
		}
		checkpoint := e.Locks.Checkpoint(scope.LockTicket)
		e.Mu.Lock()
		if scope.TxRef.Epoch() != e.Catalog.State.Epoch() {
			e.Mu.Unlock()
			return core.Result{}, ids.ErrCatalogReplaced
		}
		d, ok := e.Catalog.State.Relation(targetRef.Address)
		e.Mu.Unlock()
		if !ok {
			continue
		}
		var targetErr error
		switch {
		case catalog.IsCatalogIndexParent(d):
			targetErr = reindexGlobalSystemTable(scope, targetRef, s, params, checkpoint)
		case params.Concurrent && d.Persistence != "temporary":
			targetErr = reindexRelationConcurrent(scope, targetRef, ids.ObjectRef{}, s, params, true)
		default:
			targetErr = reindexSingleTableOrdinary(scope, targetRef, ids.ObjectRef{}, s, params, true, checkpoint)
		}
		if targetErr != nil {
			e.Locks.Restore(scope.LockTicket, checkpoint)
			return core.Result{}, targetErr
		}
	}

	scope.CompleteUtility()
	return core.Result{}, nil
}

func selectReindexGlobalTargetsLocked(
	auth core.AuthorizationView,
	sessionToken ids.SessionToken,
	kind string,
	nsAddr ids.ObjectAddress,
	params index.ReindexParams,
) (targets []ids.ObjectRef, skippedConcurrentSystem, skippedTablespaceSystem bool, err error) {
	for _, d := range catalog.OfKind[*catalog.Relation](auth.Catalog.Descriptors()) {
		if d.VirtualView || d.Foreign != nil {
			continue
		}
		isCatParent := catalog.IsCatalogIndexParent(d)
		if d.RelationKind != catalog.TableRelation && d.RelationKind != catalog.MaterializedViewRelation && !isCatParent {
			continue
		}
		if table.VacuumForeignTemp(auth.Catalog, sessionToken, d) {
			continue
		}
		switch kind {
		case "schema":
			if d.Namespace() != nsAddr {
				continue
			}
		case "database":
			if isCatParent || d.RelationKind == catalog.CatalogRelation {
				continue
			}
		case "system":
			if !isCatParent {
				continue
			}
		}
		if catalog.SharedRelation(d) {
			rights, effErr := auth.Effective(auth.Ref(d.Address()), false)
			if effErr != nil {
				return nil, false, false, effErr
			}
			if rights&authorization.MaintainPrivilege == 0 {
				continue
			}
		}
		if isCatParent && params.Concurrent {
			skippedConcurrentSystem = true
			continue
		}
		if isCatParent && params.HasTablespace {
			skippedTablespaceSystem = true
			continue
		}
		targets = append(targets, auth.Ref(d.Address()))
	}
	slices.SortFunc(targets, ids.CompareRefObjectID)
	for i, ref := range targets {
		if ref.Address.ObjectID == pgClassOID && i > 0 {
			copy(targets[1:i+1], targets[0:i])
			targets[0] = ref
			break
		}
	}
	return targets, skippedConcurrentSystem, skippedTablespaceSystem, nil
}

func reindexGlobalSystemTable(
	scope *core.StatementScope,
	parentRef ids.ObjectRef,
	s *parser.Reindex,
	params index.ReindexParams,
	checkpoint lock.Checkpoint,
) error {
	e := scope.Engine()
	if err := scope.AcquireCatalogResource(lock.Resource{ObjectRef: parentRef}, lock.Share); err != nil {
		return err
	}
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
		e.Locks.Restore(scope.LockTicket, checkpoint)
		return nil
	}
	var indexRefs []ids.ObjectRef
	for addr, idx := range catalog.OfKind[*catalog.Relation](auth.Catalog.Descriptors()) {
		if idx.SQLIndex == nil || idx.SQLIndex.Parent != parentRef.Address {
			continue
		}
		indexRefs = append(indexRefs, auth.Ref(addr))
	}
	schemaName := auth.Catalog.Get(parent.Namespace()).Name()
	tableName := parent.Name()
	e.Mu.Unlock()

	slices.SortFunc(indexRefs, ids.CompareRefObjectID)
	for _, ref := range indexRefs {
		if err := scope.AcquireCatalogResource(lock.Resource{ObjectRef: ref}, lock.AccessExclusive); err != nil {
			return err
		}
	}
	if err := reindexSystemCatalog(scope, parentRef.Address.ObjectID); err != nil {
		return err
	}
	for _, ref := range indexRefs {
		scope.RecordDDLCommand("REINDEX", ref.Address)
		if params.Verbose {
			e.Mu.Lock()
			idx, ok := e.Catalog.State.Relation(ref.Address)
			e.Mu.Unlock()
			if ok {
				emitReindexInfo(scope, fmt.Sprintf(`index "%s" was reindexed`, idx.Name()))
			}
		}
	}
	if params.Verbose {
		emitReindexInfo(scope, fmt.Sprintf(`table "%s.%s" was reindexed`, schemaName, tableName))
	}
	e.Locks.Restore(scope.LockTicket, checkpoint)
	return nil
}

func reindexSingleTableOrdinary(
	scope *core.StatementScope,
	parentRef ids.ObjectRef,
	singleIdxRef ids.ObjectRef,
	s *parser.Reindex,
	params index.ReindexParams,
	global bool,
	checkpoint lock.Checkpoint,
) error {
	e := scope.Engine()
	if err := scope.AcquireCatalogResource(lock.Resource{ObjectRef: parentRef}, lock.Share); err != nil {
		return err
	}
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
		e.Locks.Restore(scope.LockTicket, checkpoint)
		if global {
			return nil
		}
		return ids.ErrCatalogReplaced
	}
	if params.HasTablespace {
		tsAddr := auth.Catalog.NameAddress(ids.NameKey{ClassID: ids.TablespaceClassID, Name: params.Tablespace})
		if tsAddr.ObjectID == 1664 {
			e.Mu.Unlock()
			return sqlstate.New("22023", "only shared relations can be placed in pg_global tablespace")
		}
	}
	var indexRefs []ids.ObjectRef
	if singleIdxRef != (ids.ObjectRef{}) {
		if _, exists := auth.Catalog.Relation(singleIdxRef.Address); !exists {
			e.Mu.Unlock()
			e.Locks.Restore(scope.LockTicket, checkpoint)
			if global {
				return nil
			}
			return ids.ErrCatalogReplaced
		}
		indexRefs = []ids.ObjectRef{singleIdxRef}
	} else {
		for addr, idx := range catalog.OfKind[*catalog.Relation](auth.Catalog.Descriptors()) {
			if idx.SQLIndex == nil || idx.SQLIndex.Parent != parentRef.Address {
				continue
			}
			indexRefs = append(indexRefs, auth.Ref(addr))
		}
	}
	parentName := parent.Name()
	e.Mu.Unlock()

	if len(indexRefs) == 0 {
		e.Locks.Restore(scope.LockTicket, checkpoint)
		if !global {
			scope.Op.EmitNotice(session.LevelNotice, sqlstate.Error{
				Severity:            "NOTICE",
				SeverityUnlocalized: "NOTICE",
				Code:                "00000",
				Message:             fmt.Sprintf(`table "%s" has no indexes to reindex`, parentName),
			})
		}
		return nil
	}

	slices.SortFunc(indexRefs, ids.CompareRefObjectID)
	for _, ref := range indexRefs {
		if err := scope.AcquireCatalogResource(lock.Resource{ObjectRef: ref}, lock.AccessExclusive); err != nil {
			return err
		}
	}

	e.Mu.Lock()
	if scope.TxRef.Epoch() != e.Catalog.State.Epoch() {
		e.Mu.Unlock()
		return ids.ErrCatalogReplaced
	}
	auth, err = e.StatementAuthorizationLocked(scope.Op, s)
	if err != nil {
		e.Mu.Unlock()
		return err
	}
	parent, ok = auth.Catalog.Relation(parentRef.Address)
	if !ok {
		e.Mu.Unlock()
		e.Locks.Restore(scope.LockTicket, checkpoint)
		if global {
			return nil
		}
		return ids.ErrCatalogReplaced
	}
	g := &index.MaintenanceGrant{
		Parents:     []ids.ObjectRef{parentRef},
		Descriptors: map[ids.ObjectAddress]*catalog.Relation{parentRef.Address: parent},
	}
	if singleIdxRef == (ids.ObjectRef{}) {
		for _, ref := range indexRefs {
			idx, exists := auth.Catalog.Relation(ref.Address)
			if !exists || idx.SQLIndex == nil || idx.SQLIndex.Parent != parentRef.Address {
				continue
			}
			g.Indexes = append(g.Indexes, ref)
			g.Descriptors[ref.Address] = idx
		}
		if len(g.Indexes) == 0 {
			e.Mu.Unlock()
			e.Locks.Restore(scope.LockTicket, checkpoint)
			return nil
		}
	} else {
		idx, exists := auth.Catalog.Relation(singleIdxRef.Address)
		if !exists || idx.SQLIndex == nil || idx.SQLIndex.Parent != parentRef.Address {
			e.Mu.Unlock()
			e.Locks.Restore(scope.LockTicket, checkpoint)
			if global {
				return nil
			}
			return ids.ErrCatalogReplaced
		}
		g.Indexes = []ids.ObjectRef{singleIdxRef}
		g.Descriptors[singleIdxRef.Address] = idx
	}
	schemaName := auth.Catalog.Get(parent.Namespace()).Name()
	tableName := parent.Name()
	stage := e.BeginAuthorizedCatalogStage(auth, scope.Op.Session)
	stage.Indexes().Output = scope.Output
	if err := index.StageMaintenance(tablecmds.NewTableHost(e, scope.Op, stage), g, s); err != nil {
		e.Mu.Unlock()
		e.DiscardCatalogStage(stage)
		return index.DefaultClassDiagnostic(core.DDLHost{E: e, Op: scope.Op, CatalogStage: stage}, auth, err)
	}
	for _, ref := range g.Indexes {
		idx := g.Descriptors[ref.Address]
		if stage.Indexes().Progress.Observer == nil {
			stage.Indexes().Progress = scope.BeginCreateIndexProgressLocked(idx.SQLIndex.Parent, idx.Address())
			scope.IndexProgressCommand("REINDEX", idx.Address().ObjectID)
			stage.Indexes().Progress.Targets = make(map[ids.ObjectAddress]ids.ObjectAddress, len(g.Indexes))
		}
		stage.Indexes().Progress.Targets[idx.Address()] = idx.SQLIndex.Parent
	}
	e.Mu.Unlock()
	defer e.DiscardCatalogStage(stage)

	validated, err := e.ValidateCatalogStage(scope.Op.Context(), stage)
	if err == nil {
		err = e.PublishConcurrentIndexPhase(scope, validated, core.PublishToken{Epoch: auth.Catalog.Epoch()})
	}
	e.Locks.Restore(scope.LockTicket, checkpoint)
	if err != nil {
		return err
	}
	for _, ref := range g.Indexes {
		scope.RecordDDLCommand("REINDEX", ref.Address)
		if params.Verbose {
			emitReindexInfo(scope, fmt.Sprintf(`index "%s" was reindexed`, g.Descriptors[ref.Address].Name()))
		}
	}
	if global && params.Verbose {
		emitReindexInfo(scope, fmt.Sprintf(`table "%s.%s" was reindexed`, schemaName, tableName))
	}
	return nil
}
