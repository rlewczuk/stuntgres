package schemacmds

import (
	"fmt"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/schemadef"
	"stuntgres/internal/parser"
)

// AlterAllTablespaceAndUnlock runs either TABLE or MATERIALIZED VIEW ALL IN
// TABLESPACE with Engine.Mu held.
//
// The decision is schemadef.AlterAllTablespace; the engine keeps the argument count
// and releases the mutex the dispatcher took.
func AlterAllTablespaceAndUnlock(
	e *core.Engine,
	scope *core.StatementScope,
	auth core.AuthorizationView,
	s *parser.AlterTableAllInTablespace,
	count int,
) (core.Result, error) {
	defer e.Mu.Unlock()
	if count != 0 {
		return core.Result{}, fmt.Errorf("stuntgres: got %d arguments, want 0", count)
	}
	return core.Result{}, schemadef.AlterAllTablespace(auth.View, auth, s)
}
