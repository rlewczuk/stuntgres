package restore

import (
	"context"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/control"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
)

type Run = restoreRun

func NewRun(stage *core.Engine) *Run {
	return &restoreRun{stage: stage}
}

func StartRun(ctx context.Context, target, stage *core.Engine) (*Run, *session.Operation, func(), error) {
	r := &restoreRun{stage: stage}
	op, done, err := (&restoreHost{target: target, run: r}).Start(ctx)
	return r, op, done, err
}

func (r *restoreRun) Stage() *core.Engine { return r.stage }

func (r *restoreRun) SetExtensionOwners(owners []extension.OwnerRecord) {
	r.extensions.owners = owners
}

func (r *restoreRun) SetSepgsqlRequirement(requirement *control.SepgsqlRequirement) {
	r.sepgsql.requirement = requirement
}

func (r *restoreRun) SetGinRowPairs(pairs map[*parser.Insert]index.GinDumpRow) {
	r.gin.rowPairs = pairs
}

func (r *restoreRun) GinRowPairs() map[*parser.Insert]index.GinDumpRow {
	return r.gin.rowPairs
}

func (r *restoreRun) GinIdentities() map[[2]string]map[int]index.RowIdentity {
	return r.gin.identities
}

func (r *restoreRun) GinInsert() *core.RestoreInsertCapture { return &r.cur.ginInsert }

func (r *restoreRun) ResetStatement() { r.cur = restoreStatement{} }

func (r *restoreRun) Execute(op *session.Operation, stmt parser.Statement) (control.Outcome, error) {
	return r.execute(op, stmt)
}

func (r *restoreRun) AdmitAlterOwner(op *session.Operation, s *parser.AlterOwner) error {
	return r.admitRestoreAlterOwner(op, s)
}

func (r *restoreRun) PrepareGinRow(op *session.Operation, stmt parser.Statement) error {
	return r.prepareRestoreGinRow(op, stmt)
}

func (r *restoreRun) AfterGinRow(op *session.Operation, stmt parser.Statement, outcome control.Outcome) error {
	return r.afterRestoreGinRow(op, stmt, outcome)
}

func (r *restoreRun) FinishSepgsql(ctx context.Context, op *session.Operation) error {
	return r.finishRestoreSepgsql(ctx, op)
}

func GinRestoreRelation(view catalog.Read, schema, name string) *catalog.Relation {
	return ginRestoreRelation(view, schema, name)
}
