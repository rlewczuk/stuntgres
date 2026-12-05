package tablecmds

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/table"
)

// RebindAlterTypeChecks rebinds the affected CHECKs under Engine.mu.
func RebindAlterTypeChecks(
	scope *core.StatementScope,
	auth core.AuthorizationView,
	ref ids.ObjectRef,
	next *catalog.Relation,
	queue []table.AlterTypeCheck,
) (*catalog.Relation, []catalog.CheckConstraint, error) {
	e := scope.Engine()
	op := scope.Op
	if len(queue) == 0 {
		return next, nil, nil
	}
	e.Mu.Lock()
	defer e.Mu.Unlock()
	return table.RebindAlterTypeChecks(NewAlterHost(e, op, nil, scope), auth, ref, next, queue)
}
