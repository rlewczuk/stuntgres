package typecmds

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/engine/tablecmds"
	"stuntgres/internal/parser"
)

// AlterTableOfAndUnlock runs ALTER TABLE ... OF and NOT OF.
func AlterTableOfAndUnlock(
	e *core.Engine,
	scope *core.StatementScope,
	op *session.Operation,
	auth core.AuthorizationView,
	s *parser.AlterTableOf,
	count int,
) (core.Result, error) {
	next, stage, err := stageAlterTableOfLocked(e, scope, op, auth, s, count)
	e.Mu.Unlock()
	if err != nil {
		return core.Result{}, err
	}
	defer e.DiscardCatalogStage(stage)
	if err := stage.Replace(next); err != nil {
		return core.Result{}, err
	}
	if err := stage.SepgsqlPostAlter(next, next.Address(), false); err != nil {
		return core.Result{}, err
	}
	if s.Type != nil {
		// Execution can select a source created while target admission waited.
		// Grant the actual staged attachment, not just the pre-wait source.
		replacementRead := scope.ReplacementRead
		if err := tablecmds.AcquireTypedSources(scope, stage, false); err != nil {
			return core.Result{}, err
		}
		// Release only this helper's incidental reservation before provider
		// callbacks; preserve any replacement admission held on entry.
		if !replacementRead && scope.ReplacementRead {
			e.ReplacementMu.RUnlock()
			scope.ReplacementRead = false
		}
	}
	err = e.ValidateAndPublishCatalogStage(scope, stage, stage.Base.Epoch())
	if err == nil {
		scope.RecordDDLCommand("ALTER TABLE", next.Address())
		scope.CompleteUtility()
	}
	return core.Result{}, err
}

// stageAlterTableOfLocked is the lock window of AlterTableOfAndUnlock.
// Engine.Mu is held on entry and on every return.
func stageAlterTableOfLocked(
	e *core.Engine,
	scope *core.StatementScope,
	op *session.Operation,
	auth core.AuthorizationView,
	s *parser.AlterTableOf,
	count int,
) (*catalog.Relation, *core.CatalogStage, error) {
	if count != 0 {
		return nil, nil, fmt.Errorf("stuntgres: got %d arguments, want 0", count)
	}
	old, ok := scope.LockedDescriptor.(*catalog.Relation)
	if !ok {
		return nil, nil, ids.ErrCatalogReplaced
	}
	next, err := table.AlterTableOf(core.DDLHost{E: e, Op: op}, auth, old, s)
	if err != nil {
		return nil, nil, err
	}
	stage := e.BeginAuthorizedCatalogStage(auth, op.Session)
	if next.OfType != (ids.ObjectAddress{}) {
		stage.DomainBases = append(stage.DomainBases, auth.Catalog.Get(next.OfType))
	}
	return next, stage, nil
}
