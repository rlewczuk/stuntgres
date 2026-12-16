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

type reindexGlobalTargets struct {
	candidates              []ids.ObjectRef
	skippedConcurrentSystem bool
	skippedTablespaceSystem bool
}

type systemTableIndexes struct {
	indexRefs  []ids.ObjectRef
	schemaName string
	tableName  string
	vanished   bool
}

type ordinaryReindexIndexes struct {
	indexRefs  []ids.ObjectRef
	parentName string
	vanished   bool
}

type ordinaryReindexStage struct {
	concurrentPhase
	grant      *index.MaintenanceGrant
	schemaName string
	tableName  string
	vanished   bool
	empty      bool
}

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

func admitReindexGlobalLocked(
	scope *core.StatementScope,
	s *parser.Reindex,
	params index.ReindexParams,
) (reindexGlobalTargets, error) {
	e := scope.Engine()
	ctx := scope.Op.Context()
	if scope.TxRef.Epoch() != e.Catalog.State.Epoch() {
		return reindexGlobalTargets{}, ids.ErrCatalogReplaced
	}
	auth, err := e.StatementAuthorizationLocked(scope.Op, s)
	if err != nil {
		return reindexGlobalTargets{}, err
	}
	actor, err := auth.Roles.Descriptor(auth.State.CurrentUser)
	if err != nil {
		return reindexGlobalTargets{}, err
	}
	principals, err := auth.Roles.RoleClosure(ctx, auth.State.CurrentUser, true)
	if err != nil {
		return reindexGlobalTargets{}, err
	}
	hasMaintain := authorization.PredefinedPrivileges(principals)&authorization.MaintainPrivilege != 0

	var nsAddr ids.ObjectAddress
	switch s.Kind.Text {
	case "schema":
		nsName := s.Name.Parts[0].Text
		nsAddr = auth.Catalog.NameAddress(ids.NameKey{ClassID: ids.NamespaceClassID, Name: nsName})
		if nsAddr == (ids.ObjectAddress{}) {
			return reindexGlobalTargets{}, sqlstate.New("3F000", fmt.Sprintf(`schema "%s" does not exist`, nsName))
		}
		ns, ok := auth.Catalog.Namespace(nsAddr)
		if !ok {
			return reindexGlobalTargets{}, sqlstate.New("3F000", fmt.Sprintf(`schema "%s" does not exist`, nsName))
		}
		if !actor.Superuser && !hasMaintain && !slices.Contains(principals, ns.Owner) {
			return reindexGlobalTargets{}, sqlstate.New("42501", fmt.Sprintf("must be owner of schema %s", nsName))
		}
	case "database", "system":
		db, ok := auth.Catalog.Database(auth.Catalog.CatalogOwner().DatabaseAddress())
		if !ok {
			return reindexGlobalTargets{}, ids.ErrCatalogReplaced
		}
		dbName := db.Name()
		if len(s.Name.Parts) > 0 && s.Name.Parts[0].Text != dbName {
			return reindexGlobalTargets{}, sqlstate.New("0A000", "can only reindex the currently open database")
		}
		if !actor.Superuser && !hasMaintain && !slices.Contains(principals, db.Owner) {
			return reindexGlobalTargets{}, sqlstate.New("42501", fmt.Sprintf("must be owner of database %s", dbName))
		}
	default:
		return reindexGlobalTargets{}, sqlstate.New("42601", fmt.Sprintf("invalid REINDEX target %q", s.Kind.Text))
	}

	candidates, skippedConcurrentSystem, skippedTablespaceSystem, err := selectReindexGlobalTargetsLocked(auth, scope.Op.Session.SessionToken, s.Kind.Text, nsAddr, params)
	if err != nil {
		return reindexGlobalTargets{}, err
	}
	return reindexGlobalTargets{
		candidates:              candidates,
		skippedConcurrentSystem: skippedConcurrentSystem,
		skippedTablespaceSystem: skippedTablespaceSystem,
	}, nil
}

func executeReindexGlobal(scope *core.StatementScope, s *parser.Reindex, params index.ReindexParams) (core.Result, error) {
	e := scope.Engine()
	ctx := scope.Op.Context()

	e.Mu.Lock()
	targets, err := admitReindexGlobalLocked(scope, s, params)
	e.Mu.Unlock()
	if err != nil {
		return core.Result{}, err
	}

	if targets.skippedConcurrentSystem {
		emitReindexWarning(scope, "0A000", "cannot reindex system catalogs concurrently, skipping all", "")
	}
	if targets.skippedTablespaceSystem {
		emitReindexWarning(scope, "42501", "cannot move system relations, skipping all", "")
	}

	for _, targetRef := range targets.candidates {
		if err := ctx.Err(); err != nil {
			return core.Result{}, err
		}
		checkpoint := e.Locks.Checkpoint(scope.LockTicket)
		e.Mu.Lock()
		d, err := reindexGlobalTargetLocked(scope, targetRef)
		e.Mu.Unlock()
		if err != nil {
			return core.Result{}, err
		}
		if d == nil {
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

func reindexGlobalTargetLocked(scope *core.StatementScope, targetRef ids.ObjectRef) (*catalog.Relation, error) {
	e := scope.Engine()
	if scope.TxRef.Epoch() != e.Catalog.State.Epoch() {
		return nil, ids.ErrCatalogReplaced
	}
	d, ok := e.Catalog.State.Relation(targetRef.Address)
	if !ok {
		return nil, nil
	}
	return d, nil
}

func selectReindexGlobalTargetsLocked(
	auth core.AuthorizationView,
	sessionToken ids.SessionToken,
	kind string,
	nsAddr ids.ObjectAddress,
	params index.ReindexParams,
) (targets []ids.ObjectRef, skippedConcurrentSystem, skippedTablespaceSystem bool, err error) {
	for _, d := range auth.Catalog.Relations() {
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

func collectSystemTableIndexesLocked(
	scope *core.StatementScope,
	s *parser.Reindex,
	parentRef ids.ObjectRef,
) (systemTableIndexes, error) {
	e := scope.Engine()
	if scope.TxRef.Epoch() != e.Catalog.State.Epoch() {
		return systemTableIndexes{}, ids.ErrCatalogReplaced
	}
	auth, err := e.StatementAuthorizationLocked(scope.Op, s)
	if err != nil {
		return systemTableIndexes{}, err
	}
	parent, ok := auth.Catalog.Relation(parentRef.Address)
	if !ok {
		return systemTableIndexes{vanished: true}, nil
	}
	var indexRefs []ids.ObjectRef
	for addr, idx := range auth.Catalog.Relations() {
		if idx.SQLIndex == nil || idx.SQLIndex.Parent != parentRef.Address {
			continue
		}
		indexRefs = append(indexRefs, auth.Ref(addr))
	}
	return systemTableIndexes{
		indexRefs:  indexRefs,
		schemaName: auth.Catalog.Get(parent.Namespace()).Name(),
		tableName:  parent.Name(),
	}, nil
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
	collected, err := collectSystemTableIndexesLocked(scope, s, parentRef)
	e.Mu.Unlock()
	if err != nil {
		return err
	}
	if collected.vanished {
		e.Locks.Restore(scope.LockTicket, checkpoint)
		return nil
	}
	indexRefs := collected.indexRefs
	schemaName, tableName := collected.schemaName, collected.tableName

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

func collectOrdinaryReindexIndexesLocked(
	scope *core.StatementScope,
	s *parser.Reindex,
	parentRef ids.ObjectRef,
	singleIdxRef ids.ObjectRef,
	params index.ReindexParams,
) (ordinaryReindexIndexes, error) {
	e := scope.Engine()
	if scope.TxRef.Epoch() != e.Catalog.State.Epoch() {
		return ordinaryReindexIndexes{}, ids.ErrCatalogReplaced
	}
	auth, err := e.StatementAuthorizationLocked(scope.Op, s)
	if err != nil {
		return ordinaryReindexIndexes{}, err
	}
	parent, ok := auth.Catalog.Relation(parentRef.Address)
	if !ok {
		return ordinaryReindexIndexes{vanished: true}, nil
	}
	if params.HasTablespace {
		tsAddr := auth.Catalog.NameAddress(ids.NameKey{ClassID: ids.TablespaceClassID, Name: params.Tablespace})
		if tsAddr.ObjectID == 1664 {
			return ordinaryReindexIndexes{}, sqlstate.New("22023", "only shared relations can be placed in pg_global tablespace")
		}
	}
	var indexRefs []ids.ObjectRef
	if singleIdxRef != (ids.ObjectRef{}) {
		if _, exists := auth.Catalog.Relation(singleIdxRef.Address); !exists {
			return ordinaryReindexIndexes{vanished: true}, nil
		}
		indexRefs = []ids.ObjectRef{singleIdxRef}
	} else {
		for addr, idx := range auth.Catalog.Relations() {
			if idx.SQLIndex == nil || idx.SQLIndex.Parent != parentRef.Address {
				continue
			}
			indexRefs = append(indexRefs, auth.Ref(addr))
		}
	}
	return ordinaryReindexIndexes{
		indexRefs:  indexRefs,
		parentName: parent.Name(),
	}, nil
}

func stageOrdinaryReindexLocked(
	scope *core.StatementScope,
	s *parser.Reindex,
	parentRef ids.ObjectRef,
	singleIdxRef ids.ObjectRef,
	indexRefs []ids.ObjectRef,
) (ordinaryReindexStage, error) {
	e := scope.Engine()
	if scope.TxRef.Epoch() != e.Catalog.State.Epoch() {
		return ordinaryReindexStage{}, ids.ErrCatalogReplaced
	}
	auth, err := e.StatementAuthorizationLocked(scope.Op, s)
	if err != nil {
		return ordinaryReindexStage{}, err
	}
	parent, ok := auth.Catalog.Relation(parentRef.Address)
	if !ok {
		return ordinaryReindexStage{vanished: true}, nil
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
			return ordinaryReindexStage{empty: true}, nil
		}
	} else {
		idx, exists := auth.Catalog.Relation(singleIdxRef.Address)
		if !exists || idx.SQLIndex == nil || idx.SQLIndex.Parent != parentRef.Address {
			return ordinaryReindexStage{vanished: true}, nil
		}
		g.Indexes = []ids.ObjectRef{singleIdxRef}
		g.Descriptors[singleIdxRef.Address] = idx
	}
	schemaName := auth.Catalog.Get(parent.Namespace()).Name()
	tableName := parent.Name()
	stage := e.BeginAuthorizedCatalogStage(auth, scope.Op.Session)
	stage.Indexes().Output = scope.Output
	if err := index.StageMaintenance(tablecmds.NewTableHost(e, scope.Op, stage), g, s); err != nil {
		return ordinaryReindexStage{
			concurrentPhase: concurrentPhase{stage: stage, auth: auth},
			grant:           g,
			schemaName:      schemaName,
			tableName:       tableName,
		}, err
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
	return ordinaryReindexStage{
		concurrentPhase: concurrentPhase{stage: stage, auth: auth},
		grant:           g,
		schemaName:      schemaName,
		tableName:       tableName,
	}, nil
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
	collected, err := collectOrdinaryReindexIndexesLocked(scope, s, parentRef, singleIdxRef, params)
	e.Mu.Unlock()
	if err != nil {
		return err
	}
	if collected.vanished {
		e.Locks.Restore(scope.LockTicket, checkpoint)
		if global {
			return nil
		}
		return ids.ErrCatalogReplaced
	}
	indexRefs := collected.indexRefs
	parentName := collected.parentName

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
	phase, err := stageOrdinaryReindexLocked(scope, s, parentRef, singleIdxRef, indexRefs)
	e.Mu.Unlock()
	if err != nil {
		if phase.stage != nil {
			e.DiscardCatalogStage(phase.stage)
			return index.DefaultClassDiagnostic(core.DDLHost{E: e, Op: scope.Op, CatalogStage: phase.stage}, phase.auth, err)
		}
		return err
	}
	if phase.vanished {
		e.Locks.Restore(scope.LockTicket, checkpoint)
		if global {
			return nil
		}
		return ids.ErrCatalogReplaced
	}
	if phase.empty {
		e.Locks.Restore(scope.LockTicket, checkpoint)
		return nil
	}
	defer e.DiscardCatalogStage(phase.stage)

	validated, err := e.ValidateCatalogStage(scope.Op.Context(), phase.stage)
	if err == nil {
		err = e.PublishConcurrentIndexPhase(scope, validated, core.PublishToken{Epoch: phase.auth.Catalog.Epoch()})
	}
	e.Locks.Restore(scope.LockTicket, checkpoint)
	if err != nil {
		return err
	}
	for _, ref := range phase.grant.Indexes {
		scope.RecordDDLCommand("REINDEX", ref.Address)
		if params.Verbose {
			emitReindexInfo(scope, fmt.Sprintf(`index "%s" was reindexed`, phase.grant.Descriptors[ref.Address].Name()))
		}
	}
	if global && params.Verbose {
		emitReindexInfo(scope, fmt.Sprintf(`table "%s.%s" was reindexed`, phase.schemaName, phase.tableName))
	}
	return nil
}
