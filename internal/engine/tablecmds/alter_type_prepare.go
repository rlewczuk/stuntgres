package tablecmds

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// PrepareAlterTypeLocked admits and completes one TYPE action; the caller holds
// Engine.mu. suppliedUsage is used only by typed propagation of an already
// resolved type.
func PrepareAlterTypeLocked(
	scope *core.StatementScope,
	auth core.AuthorizationView,
	original *catalog.Relation,
	ref ids.ObjectRef,
	a parser.AlterTableAction,
	suppliedUsage *sqltype.Usage,
) (table.AlterTypePreparation, error) {
	e := scope.Engine()
	op := scope.Op
	return table.PrepareAlterType(NewAlterHost(e, op, nil, scope), auth, original, ref, a, suppliedUsage)
}
