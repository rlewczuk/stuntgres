package schemacmds

import (
	"fmt"

	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/schemadef"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
)

// ExecuteLoad authorizes before every activation, including repeated aliases.
func ExecuteLoad(scope *core.StatementScope, stmt *parser.Load, count int) (core.Result, error) {
	e, op := scope.Engine(), scope.Op
	if count != 0 {
		return core.Result{}, fmt.Errorf("stuntgres: got %d arguments, want 0", count)
	}
	op.Session.Transactions.Mu.Lock()
	defer op.Session.Transactions.Mu.Unlock()
	e.Mu.Lock()
	defer e.Mu.Unlock()
	auth, err := e.AuthorizationLocked(op)
	if err != nil {
		return core.Result{}, err
	}
	module, err := schemadef.Load(op.Context(), auth.View, stmt)
	if err != nil {
		return core.Result{}, err
	}
	switch module {
	case schemadef.LoadOverexplain:
		return core.Result{}, op.EffectiveSettings().LoadOverexplain(op.Context())
	case schemadef.LoadAutoExplain:
		warnings, err := e.ActivateAutoExplainLocked(op)
		for _, warning := range warnings {
			op.EmitNotice(session.LevelWarning, *warning)
		}
		return core.Result{}, err
	case schemadef.LoadSepgsql:
		// Registration already owns provider activation. Keep physical terminal
		// admission without activating another module or changing settings.
		physical := op.Session.Settings
		ctx := op.Context()
		physical.Mu.Lock()
		defer physical.Mu.Unlock()
		if err := ctx.Err(); err != nil {
			return core.Result{}, err
		}
		if physical.Ended {
			return core.Result{}, fmt.Errorf("stuntgres: session has ended")
		}
		return core.Result{}, nil
	default:
		return core.Result{}, fmt.Errorf("stuntgres: invalid LOAD module %d", module)
	}
}
