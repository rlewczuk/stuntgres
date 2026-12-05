package tablecmds

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/parser"
)

// GenerationCandidate binds the replacement under Engine.mu.
func GenerationCandidate(
	scope *core.StatementScope,
	auth core.AuthorizationView,
	old *catalog.Relation,
	action parser.AlterTableAction,
) (*catalog.Relation, int32, error) {
	e := scope.Engine()
	op := scope.Op
	e.Mu.Lock()
	defer e.Mu.Unlock()
	return table.GenerationCandidate(NewAlterHost(e, op, nil, scope), auth, old, action)
}
