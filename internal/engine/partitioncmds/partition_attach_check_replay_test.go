package partitioncmds_test

import (
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/engine/partitioncmds"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
)

func TestPartitionAttachCheckReplayAuthority(t *testing.T) {
	source := engine.New()
	e, stageErr := source.RestoreStage()
	if stageErr != nil {
		t.Fatal(stageErr)
	}
	parent := partitionAttachUnitRoot(t, e, "replay_parent", 34000)
	child := inheritanceUnitRelation(e, "replay_child", 34001, "k")
	child.RelationKind = catalog.TableRelation
	child.Membership = &catalog.PartitionMembership{Parent: parent.Address(), DefaultBound: true}
	parent.Partition.Children = []ids.ObjectAddress{child.Address()}
	parent.Partition.DefaultChild = child.Address()
	partitionAttachUnitInstall(t, e, parent, child)
	child = e.CatalogRead().MustRelation(child.Address())
	op, done := roleOperation(t, e, "postgres")
	defer done()
	raw := &parser.AlterTable{Name: parser.ObjectName{Parts: []parser.Identifier{{Text: child.Name()}}}, Actions: []parser.AlterTableAction{{Action: parser.AddCheck, Check: &parser.CheckConstraint{Name: parser.Identifier{Text: "local"}, NotValid: true, Expression: parser.LiteralExpr{Value: parser.Value{Kind: parser.BooleanValue, Boolean: true}}}}}}
	if err := partitioncmds.BeginPartitionCheckReplay(e, op, raw); err != nil {
		t.Fatal(err)
	}
	auth, err := core.OperationAuthorization(op)
	if err != nil {
		t.Fatal(err)
	}
	if core.OperationReplayOrZero(op).Execution.PartitionCheck != child || !core.PartitionCheckReplayAllowed(op, auth, raw, child) {
		t.Fatal("genuine leased physical replay rejected")
	}
	if err := partition.ConsumerBoundary(auth.Catalog, raw, child, core.PartitionReplayAllowed(op, auth)); err != nil {
		t.Fatal(err)
	}
	copyChild := *child
	if core.PartitionCheckReplayAllowed(op, auth, raw, &copyChild) {
		t.Fatal("lookalike descriptor granted")
	}
	copyOp := session.Operation{Self: op.Self, Session: op.Session, Ctx: op.Ctx, Lease: op.Lease, ReplaySlot: op.ReplaySlot}
	if core.PartitionCheckReplayAllowed(&copyOp, auth, raw, child) {
		t.Fatal("copied operation granted")
	}
	foreign := auth
	foreign.Catalog = source.CatalogRead()
	if core.PartitionCheckReplayAllowed(op, foreign, raw, child) {
		t.Fatal("foreign catalog granted")
	}
	valid := *raw
	action := raw.Actions[0]
	check := *action.Check
	check.NotValid = false
	action.Check = &check
	valid.Actions = []parser.AlterTableAction{action}
	if core.PartitionCheckReplayAllowed(op, auth, &valid, child) {
		t.Fatal("valid CHECK granted")
	}
	virtual := *child
	virtual.Partition = parent.Partition
	core.OperationReplay(op).Execution.PartitionCheck = &virtual
	if core.PartitionCheckReplayAllowed(op, auth, raw, &virtual) {
		t.Fatal("virtual CHECK granted")
	}
	core.OperationReplay(op).Execution.PartitionCheck = nil
	publicOp, publicDone := roleOperation(t, source, "postgres")
	defer publicDone()
	if err := partitioncmds.BeginPartitionCheckReplay(source, publicOp, raw); err == nil {
		t.Fatal("public bootstrap forged private import")
	}
	core.OperationReplay(op).Execution.PartitionCheck = child
	done()
	if core.PartitionCheckReplayAllowed(op, auth, raw, child) {
		t.Fatal("ended lease retained capability")
	}
}
