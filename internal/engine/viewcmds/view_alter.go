package viewcmds

import (
	"fmt"
	"sort"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/tablecmds"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

// ExecuteAlterView runs ALTER [MATERIALIZED] VIEW, handing OWNER TO to the
// shared relation ownership path and RENAME and SET SCHEMA to tablecmds.
//
// Utility admission pins the target identity before waiting. Shared rename and
// namespace operations retain their ordinary descriptor publication path.
func ExecuteAlterView(scope *core.StatementScope, s *parser.AlterView, count int) (core.Result, error) {
	if s.Action == parser.AlterViewActionOwner {
		kind := "view"
		if s.Materialized {
			kind = "materialized view"
		}
		return core.ExecuteRelationOwnership(scope, s.Name, s.Target.Text, s.OwnerIdentity, kind, s.IfExists, count)
	}
	e := scope.Engine()
	e.Mu.Lock()
	fail := func(err error) (core.Result, error) { e.Mu.Unlock(); return core.Result{}, err }
	if count != 0 {
		return fail(fmt.Errorf("stuntgres: got %d arguments, want 0", count))
	}
	if err := scope.ValidateLockedRelation(); err != nil {
		return fail(err)
	}
	auth, err := e.StatementAuthorizationLocked(scope.Op, s)
	if err != nil {
		return fail(err)
	}
	ref, err := e.ResolveRelationReference(auth, s.Name, true)
	if s.IfExists && table.RenameMissing(err) {
		return tablecmds.SkipMissingRelationAndUnlock(scope, s.Name.Parts[len(s.Name.Parts)-1].Text, false)
	}
	if err != nil {
		return fail(err)
	}
	if ref != scope.LockedRef {
		return fail(ids.ErrCatalogReplaced)
	}
	old := auth.Catalog.MustRelation(ref.Address)
	if err = view.AlterViewAuthority(auth.View, auth, ref, s); err != nil {
		return fail(err)
	}
	scope.ReleaseReplacementRead()
	switch s.Action {
	case parser.AlterViewActionRename, parser.AlterViewActionColumn:
		return tablecmds.RenameRelationAndUnlock(scope, auth, tablecmds.RenameRelationAndUnlockInput{
			Name:             s.Name,
			Column:           s.Column.Text,
			Destination:      s.Target.Text,
			IfExists:         s.IfExists,
			ColumnRename:     s.Action == parser.AlterViewActionColumn,
			AllowIndexColumn: s.Materialized && s.Action == parser.AlterViewActionColumn,
			Count:            count,
		})
	case parser.AlterViewActionSchema:
		return tablecmds.AlterSchemaAndUnlock(
			scope,
			auth,
			&parser.AlterTableSetSchema{Name: s.Name, Schema: s.Target, IfExists: s.IfExists, Pos: s.Pos},
			count,
		)
	}
	next, extension, err := view.AlterChange(core.DDLHost{E: e, Op: scope.Op}, auth.Catalog, old, s)
	if err != nil {
		return fail(err)
	}
	stage := e.BeginAuthorizedCatalogStage(auth, scope.Op.Session)
	if extension != nil {
		stage.QuerySources = []catalog.Descriptor{extension}
	}
	e.Mu.Unlock()
	scope.ReleaseReplacementRead()
	defer e.DiscardCatalogStage(stage)
	if next != nil {
		err = stage.Replace(next)
		if err == nil && (s.Action == parser.AlterViewActionSet || s.Action == parser.AlterViewActionReset) && len(s.Options) != 0 {
			err = stage.SepgsqlPostAlter(next, next.Address(), false)
		}
	}
	if err == nil {
		err = e.ValidateAndPublishCatalogStage(scope, stage, ref.Epoch)
	}
	if err == nil {
		tag := "ALTER VIEW"
		if s.Materialized {
			tag = "ALTER MATERIALIZED VIEW"
		}
		scope.RecordDDLCommand(tag, ref.Address)
		scope.CompleteUtility()
	}
	return core.Result{}, err
}

// ExecuteDropView runs DROP [MATERIALIZED] VIEW and its dependency closure.
//
// Resolve the complete group before locking; names are never replayed after a
// wait. The dependency closure and all removals publish as one catalog stage.
func ExecuteDropView(scope *core.StatementScope, s *parser.DropView, count int) (core.Result, error) {
	e := scope.Engine()
	if count != 0 {
		return core.Result{}, fmt.Errorf("stuntgres: got %d arguments, want 0", count)
	}
	e.Mu.Lock()
	refs, notices, epoch, err := resolveDropViewTargetsLocked(scope, s)
	e.Mu.Unlock()
	if err != nil {
		return core.Result{}, err
	}
	seen := make(map[ids.ObjectAddress]bool, len(refs))
	for _, ref := range refs {
		seen[ref.Address] = true
	}
	sort.Slice(refs, func(i, j int) bool { return refs[i].Address.ObjectID < refs[j].Address.ObjectID })
	policy := lock.Policy{
		TimeoutSlot:       &scope.Op.LockWait,
		Timeout:           scope.Op.LockTimeout,
		DeadlockDelay:     scope.Op.DeadlockDelay,
		StatementDeadline: scope.Op.StatementDeadline,
		Source:            scope.Op.SourceContext,
	}
	for _, ref := range refs {
		request, err := e.Locks.StartAcquire(scope.Op.Context(), scope.LockTicket, lock.Resource{ObjectRef: ref}, lock.AccessExclusive, policy)
		if request != nil {
			scope.ReleaseReplacementRead()
			err = request.Wait()
		}
		if err != nil {
			return core.Result{}, err
		}
	}
	scope.ReleaseReplacementRead()
	e.Mu.Lock()
	stage, err := stageDropViewLocked(scope, s, refs, epoch)
	e.Mu.Unlock()
	defer e.DiscardCatalogStage(stage)
	if err != nil {
		return core.Result{}, err
	}
	targets := make([]ids.ObjectAddress, len(refs))
	for i, ref := range refs {
		targets[i] = ref.Address
		stage.MarkDrop(ref.Address, catalog.DropProvenance{Original: true})
	}
	drop := core.StageDropProvider(scope.Op.Context(), stage, scope, nil, nil)
	dependencies, err := drop.PrepareExpressionDependencies(targets, s.Mode, ids.ObjectAddress{})
	if err != nil {
		return core.Result{}, err
	}
	for _, ref := range refs {
		if err := stage.Remove(ref); err != nil {
			return core.Result{}, err
		}
	}
	if err = drop.ApplyExpressionDependencies(dependencies); err != nil {
		return core.Result{}, err
	}
	// Cascaded view identities receive the same AX admission as explicit targets.
	cascade := make([]ids.ObjectRef, 0, stage.RemovalCount())
	for address, removal := range stage.Removals() {
		if address.ClassID != ids.RelationClassID {
			continue
		}
		if !seen[address] {
			cascade = append(cascade, removal.Ref)
		}
	}
	sort.Slice(cascade, func(i, j int) bool { return cascade[i].Address.ObjectID < cascade[j].Address.ObjectID })
	for _, ref := range cascade {
		request, err := e.Locks.StartAcquire(scope.Op.Context(), scope.LockTicket, lock.Resource{ObjectRef: ref}, lock.AccessExclusive, policy)
		if request != nil {
			err = request.Wait()
		}
		if err != nil {
			return core.Result{}, err
		}
	}
	err = e.ValidateAndPublishCatalogStage(scope, stage, epoch)
	if err != nil {
		return core.Result{}, err
	}
	scope.CompleteUtility()
	view.EmitCascade(scope.Op, append(stage.Drop.SchemaCascadeNames, stage.Drop.CascadeNames...))
	for _, notice := range notices {
		scope.Op.EmitNotice(session.LevelNotice, notice)
	}
	return core.Result{}, nil
}

// resolveDropViewTargetsLocked authorizes DROP VIEW and resolves its targets
// and the notices for missing ones in the current catalog epoch.
// Engine.Mu is held on entry and on every return.
func resolveDropViewTargetsLocked(
	scope *core.StatementScope,
	s *parser.DropView,
) ([]ids.ObjectRef, []sqlstate.Error, ids.CatalogEpoch, error) {
	e := scope.Engine()
	auth, err := e.StatementAuthorizationLocked(scope.Op, s)
	if err != nil {
		return nil, nil, 0, err
	}
	refs, notices, err := view.DropTargets(newViewHost(e, scope.Op, nil), auth, s)
	if err != nil {
		return nil, nil, 0, err
	}
	return refs, notices, auth.Catalog.Epoch(), nil
}

// stageDropViewLocked reauthorizes DROP VIEW after its lock waits, rechecks
// the targets in the same catalog epoch and begins the drop stage. The stage
// is nil when a check fails before it begins.
// Engine.Mu is held on entry and on every return.
func stageDropViewLocked(
	scope *core.StatementScope,
	s *parser.DropView,
	refs []ids.ObjectRef,
	epoch ids.CatalogEpoch,
) (*core.CatalogStage, error) {
	e := scope.Engine()
	auth, err := e.StatementAuthorizationLocked(scope.Op, s)
	if err != nil {
		return nil, err
	}
	if epoch != auth.Catalog.Epoch() {
		return nil, ids.ErrCatalogReplaced
	}
	if err := view.RecheckDropTargets(auth.View, auth, refs); err != nil {
		return nil, err
	}
	stage := e.BeginAuthorizedCatalogStage(auth, scope.Op.Session)
	stage.Drop.DependencyPath, err = core.ReferencePath(auth)
	return stage, err
}
