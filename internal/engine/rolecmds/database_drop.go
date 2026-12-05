package rolecmds

import (
	"fmt"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/parser"
)

func ExecuteDropDatabase(scope *core.StatementScope, statement *parser.DropDatabaseStmt, count int) (core.Result, error) {
	e := scope.Engine()
	if count != 0 {
		return core.Result{}, fmt.Errorf("stuntgres: got %d arguments, want 0", count)
	}
	return e.DropDatabase(scope, statement)
}
