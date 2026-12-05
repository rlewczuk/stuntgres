package tablecmds

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/parser"
)

// prepareAlterTableActions prepares root actions in their original order; the
// caller holds Engine.mu.
func prepareAlterTableActions(
	scope *core.StatementScope,
	auth core.AuthorizationView,
	original *catalog.Relation,
	ref ids.ObjectRef,
	actions []parser.AlterTableAction,
) (table.AlterTablePreparation, error) {
	e := scope.Engine()
	op := scope.Op
	return table.PrepareAlterTableActions(NewAlterHost(e, op, nil, scope), auth, original, ref, actions)
}
