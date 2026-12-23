package schemacmds

import (
	"errors"
	"fmt"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/schemadef"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
)

// ExecuteCreateTablespace runs CREATE TABLESPACE; schemadef.CreateTablespace
// decides under Engine.Mu.
func ExecuteCreateTablespace(scope *core.StatementScope, stmt *parser.CreateTablespace, count int) (core.Result, error) {
	e, op := scope.Engine(), scope.Op
	if count != 0 {
		return core.Result{}, fmt.Errorf("stuntgres: got %d arguments, want 0", count)
	}
	e.Mu.Lock()
	defer e.Mu.Unlock()
	auth, err := e.AuthorizationLocked(op)
	if err != nil {
		return core.Result{}, err
	}
	return core.Result{}, schemadef.CreateTablespace(op.Context(), auth.View, stmt)
}

// stageTablespaceRenameLocked resolves and validates ALTER TABLESPACE RENAME
// and stages the descriptor replacement. Engine.Mu is held on entry and on return.
func stageTablespaceRenameLocked(scope *core.StatementScope, stmt *parser.AlterTablespaceRename) (*core.CatalogStage, error) {
	e := scope.Engine()
	auth, old, err := checkTablespaceRenameLocked(scope, stmt)
	if err != nil {
		return nil, err
	}
	stage := core.OwnershipStage(e, auth, scope.Op)
	next := *old
	next.ObjectName = stmt.NewName.Text
	next.ObjectRevision, err = stage.CascadeRevision(old.Revision())
	if err == nil {
		err = stage.Replace(&next)
	}
	return stage, err
}

// ExecuteRenameTablespace publishes an immutable shared descriptor replacement.
func ExecuteRenameTablespace(scope *core.StatementScope, stmt *parser.AlterTablespaceRename, count int) (core.Result, error) {
	e := scope.Engine()
	if count != 0 {
		return core.Result{}, fmt.Errorf("stuntgres: got %d arguments, want 0", count)
	}
	e.Mu.Lock()
	stage, err := stageTablespaceRenameLocked(scope, stmt)
	e.Mu.Unlock()
	if stage == nil {
		return core.Result{}, err
	}
	scope.ReleaseReplacementRead()
	if err != nil {
		e.DiscardCatalogStage(stage)
		return core.Result{}, err
	}
	return core.PublishOwnership(scope, stage)
}

// checkTablespaceRenameLocked resolves the tablespace of ALTER TABLESPACE
// RENAME, checks that the current user owns it and that the new name is free,
// and returns its descriptor.
// Engine.Mu is held on entry and on every return.
func checkTablespaceRenameLocked(
	scope *core.StatementScope,
	stmt *parser.AlterTablespaceRename,
) (core.AuthorizationView, *catalog.Tablespace, error) {
	e := scope.Engine()
	auth, err := e.AuthorizationLocked(scope.Op)
	if err != nil {
		return core.AuthorizationView{}, nil, err
	}
	ref, err := schemadef.TablespaceRef(auth.View, stmt.Name.Text)
	if err != nil {
		return core.AuthorizationView{}, nil, err
	}
	if err := auth.View.Check(auth, access.Requirement{Object: ref, OwnerOnly: true}); err != nil {
		var diagnostic *sqlstate.Error
		if errors.As(err, &diagnostic) && diagnostic.Code == "42501" {
			err = sqlstate.New("42501", "permission denied for tablespace "+stmt.Name.Text)
		}
		return core.AuthorizationView{}, nil, err
	}
	if err := catalog.ValidateTablespaceName(
		stmt.NewName.Text,
		auth.Catalog.NameAddress(ids.NameKey{ClassID: ids.TablespaceClassID, Name: stmt.NewName.Text}) != (ids.ObjectAddress{}),
	); err != nil {
		return core.AuthorizationView{}, nil, err
	}
	return auth, auth.Catalog.Get(ref.Address).(*catalog.Tablespace), nil
}

// checkTablespaceDropLocked authorizes DROP TABLESPACE. It returns skip = true
// when IF EXISTS skips a missing tablespace with a live context.
// Engine.Mu is held on entry and on every return.
func checkTablespaceDropLocked(scope *core.StatementScope, stmt *parser.DropTablespace) (bool, error) {
	e := scope.Engine()
	auth, err := e.AuthorizationLocked(scope.Op)
	if err != nil {
		return false, err
	}
	ref, err := schemadef.TablespaceRef(auth.View, stmt.Name.Text)
	if err != nil {
		var diagnostic *sqlstate.Error
		if stmt.IfExists && errors.As(err, &diagnostic) && diagnostic.Code == "42704" {
			if err := scope.Op.Context().Err(); err != nil {
				return false, err
			}
			return true, nil
		}
		return false, err
	}
	if err := auth.View.Check(auth, access.Requirement{Object: ref, OwnerOnly: true}); err != nil {
		return false, err
	}
	return false, sqlstate.New("42501", "permission denied for tablespace "+stmt.Name.Text)
}

// ExecuteDropTablespace handles the reachable native identities. Both fixed
// builtin OIDs remain pinned even after rename or transfer; physical ordinary
// tablespaces cannot be registered in embedded mode.
func ExecuteDropTablespace(scope *core.StatementScope, stmt *parser.DropTablespace, count int) (core.Result, error) {
	if count != 0 {
		return core.Result{}, fmt.Errorf("stuntgres: got %d arguments, want 0", count)
	}
	e := scope.Engine()
	e.Mu.Lock()
	_, err := checkTablespaceDropLocked(scope, stmt)
	e.Mu.Unlock()
	if err != nil {
		return core.Result{}, err
	}
	scope.CompleteUtility()
	scope.CommitAfterExecute()
	scope.Op.EmitNotice(
		session.LevelNotice,
		sqlstate.Error{
			Severity:            "NOTICE",
			SeverityUnlocalized: "NOTICE",
			Code:                "00000",
			Message:             fmt.Sprintf(`tablespace "%s" does not exist, skipping`, stmt.Name.Text),
		},
	)
	return core.Result{}, scope.Op.Context().Err()
}
