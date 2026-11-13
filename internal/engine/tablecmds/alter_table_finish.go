package tablecmds

import (
	"slices"

	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/parser"
)

func (r *alterTableRun) stageSerialsAndDefaults(actions []parser.AlterTableAction) error {
	var err error
	// ADD COLUMN serials stage their owned sequences after the ADD pass so the
	// SET DEFAULT pass below still observes the completed ADD definitions.
	if slices.ContainsFunc(r.additions, func(added table.AddedColumn) bool { return added.Declaration.Serial }) {
		r.stage = authorizedStage(r.e, r.stage, r.auth, r.op.Session)
		if err := stageAddedSerials(r.e, r.scope, r.op, r.auth, r.stage, r.old, r.next, r.additions); err != nil {
			return index.DefaultClassDiagnostic(core.DDLHost{E: r.e, Op: r.op, CatalogStage: r.stage}, r.auth, err)
		}
	}
	// SET DEFAULT is PostgreSQL's AT_PASS_ADD_OTHERCONSTR pass: it observes the
	// columns and final types earlier passes produced, in textual order, and its
	// change joins the same candidate, Finish and sole publication.
	for _, action := range actions {
		if action.Action != parser.SetColumnDefault {
			continue
		}
		if err := r.op.Context().Err(); err != nil {
			return err
		}
		before := r.next
		r.e.Mu.Lock()
		r.next, err = setColumnDefaultCandidate(r.e, r.scope, r.op, r.auth, r.next, action)
		r.e.Mu.Unlock()
		if err != nil {
			return index.DefaultClassDiagnostic(core.DDLHost{E: r.e, Op: r.op, CatalogStage: r.stage}, r.auth, err)
		}
		r.scope.RecordAlterDeletion(r.auth, before, r.next, action)
		inheritancePlan(r.scope).RecordAction(before, r.next, action)
	}
	return nil
}
