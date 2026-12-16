package restore

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/control"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/partitioncmds"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/schemacmds"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/typecmds"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/engine/viewcmds"
	"stuntgres/internal/parser"

	"stuntgres/internal/sqlstate"
)

type restoreMatviews struct {
	snapshots []view.MaterializedSnapshot
}

type restoreDomains struct {
	// Records decoded from the script's line comments.
	replays      []typedef.PositionedDomainReplay
	replayPairs  map[*parser.Insert]typedef.DomainReplayRecord
	defaults     []typedef.PositionedDomainDefault
	defaultPairs map[*parser.CreateDomain]typedef.DomainDefaultSnapshot
}

// Restore hook entries owned by the type, extension, view, partition and
// routine features. Each calls the feature's existing method.

// decodeRestoreDomainReplay collects a domain replay record and the script
// offset where its comment ends, for pairing with the following INSERT.
func (r *restoreRun) decodeRestoreDomainReplay(comment string, position parser.Position) (bool, error) {
	record, recognized, err := typedef.DecodeDomainReplay(comment)
	if err != nil || !recognized {
		return false, err
	}
	r.domains.replays = append(r.domains.replays, typedef.PositionedDomainReplay{Record: record, End: position.Offset + len(comment)})
	return true, nil
}

func (r *restoreRun) decodeRestoreDomainDefault(comment string, position parser.Position) (bool, error) {
	record, recognized, err := typedef.DecodeDomainDefault(comment)
	if err != nil || !recognized {
		return false, err
	}
	r.domains.defaults = append(r.domains.defaults, typedef.PositionedDomainDefault{Record: record, End: position.Offset + len(comment)})
	return true, nil
}

// decodeRestoreExtensionOwners collects an extension owner record.
func (r *restoreRun) decodeRestoreExtensionOwners(comment string, _ parser.Position) (bool, error) {
	record, recognized, err := extension.DecodeOwners(comment)
	if err != nil || !recognized {
		return false, err
	}
	r.extensions.owners = append(r.extensions.owners, record)
	return true, nil
}

// decodeRestoreMaterializedSnapshot collects a materialized view snapshot.
func (r *restoreRun) decodeRestoreMaterializedSnapshot(comment string, _ parser.Position) (bool, error) {
	record, recognized, err := view.DecodeMaterializedSnapshot(comment)
	if err != nil || !recognized {
		return false, err
	}
	r.matviews.snapshots = append(r.matviews.snapshots, record)
	return true, nil
}

// prepareRestorePartitionCheck leases the private-import physical CHECK
// target an ALTER TABLE replays into.
func (r *restoreRun) prepareRestorePartitionCheck(op *session.Operation, stmt parser.Statement) error {
	if alteration, ok := stmt.(*parser.AlterTable); ok {
		return partitioncmds.BeginPartitionCheckReplay(r.stage, op, alteration)
	}
	return nil
}

// prepareRestorePartitionUsingIndex leases the physical target and index of
// an ALTER TABLE ... USING INDEX replay.
func (r *restoreRun) prepareRestorePartitionUsingIndex(op *session.Operation, stmt parser.Statement) error {
	if alteration, ok := stmt.(*parser.AlterTable); ok {
		return partitioncmds.BeginPartitionUsingIndexReplay(r.stage, op, alteration)
	}
	return nil
}

// prepareRestorePartitionUnique leases the private virtual unique
// definition an ADD UNIQUE replays; one without a captured definition or a
// physical constructor is rejected.
func (r *restoreRun) prepareRestorePartitionUnique(op *session.Operation, stmt parser.Statement) error {
	alteration, ok := stmt.(*parser.AlterTable)
	if !ok {
		return nil
	}
	if err := partitioncmds.BeginPartitionUniqueReplay(r.stage, op, alteration); err != nil {
		return err
	}
	if len(alteration.Actions) == 1 &&
		alteration.Actions[0].Action == parser.AddUnique &&
		core.OperationReplayOrZero(op).Execution.PartitionUnique == nil &&
		r.cur.physicalConstructor == nil {
		return sqlstate.New("0A000", "restore accepts only captured private virtual unique definitions")
	}
	return nil
}

func (r *restoreRun) prepareRestorePartitionTeardown(op *session.Operation, stmt parser.Statement) error {
	if alteration, ok := stmt.(*parser.AlterTable); ok {
		return partitioncmds.PreparePartitionReplayExtension(r.stage, op, alteration, r.partitions.teardowns)
	}
	return nil
}

func (r *restoreRun) afterRestorePartitionTeardown(op *session.Operation, stmt parser.Statement, _ control.Outcome) error {
	return partitioncmds.CapturePartitionReplayAfter(r.stage, op, stmt, r.partitions.teardowns)
}

// afterRestoreTypeOwner pairs a domain or genuine range created under an owner
// directive with the exact ALTER OWNER that immediately follows it.
func (r *restoreRun) afterRestoreTypeOwner(op *session.Operation, stmt parser.Statement, outcome control.Outcome) error {
	if r.cur.ownerForCreate == (authorization.PrincipalRef{}) || outcome.Created == (ids.ObjectRef{}) {
		return nil
	}
	kind := ""
	switch stmt.(type) {
	case *parser.CreateDomain:
		kind = "domain"
	case *parser.CreateRange:
		kind = "type"
	default:
		return nil
	}
	var err error
	r.owners.pairedType, err = typecmds.CaptureRestoredTypeOwner(r.stage, op, outcome.Created, r.cur.ownerForCreate, kind)
	return err
}

// finishRestoreExtensionOwners imports the decoded extension owners.
func (r *restoreRun) finishRestoreExtensionOwners(ctx context.Context, op *session.Operation) error {
	return schemacmds.ImportExtensionOwners(r.stage, ctx, op, r.extensions.owners)
}

// finishRestoreMaterializedSnapshots populates materialized views from the
// decoded snapshots.
func (r *restoreRun) finishRestoreMaterializedSnapshots(ctx context.Context, op *session.Operation) error {
	produced, err := viewcmds.ImportMaterializedSnapshots(r.stage, ctx, op, r.matviews.snapshots)
	if err != nil {
		return err
	}
	if len(r.gin.indexes) == 0 {
		return nil
	}
	for _, record := range r.gin.indexes {
		parent := ginRestoreRelation(r.stage.Catalog.Current(), record.ParentSchema, record.Parent)
		if parent == nil || parent.RelationKind != catalog.MaterializedViewRelation {
			continue
		}
		key := [2]string{record.ParentSchema, record.Parent}
		if _, seen := r.gin.identities[key]; seen {
			continue
		}
		rows, ok := produced[parent.Address()]
		if !ok {
			return fmt.Errorf("stuntgres: missing native GIN materialized row transport")
		}
		if r.gin.identities == nil {
			r.gin.identities = make(map[[2]string]map[int]index.RowIdentity)
		}
		ordinals := make(map[int]index.RowIdentity, len(rows))
		for i, row := range rows {
			ordinals[i+1] = row
		}
		r.gin.identities[key] = ordinals
	}
	return nil
}

// beforeRestoreRoutineDirective consumes the private directive that defers
// catalog-dependent quoted SQL body analysis to genuine invocation.
func (r *restoreRun) beforeRestoreRoutineDirective(op *session.Operation, stmt parser.Statement) (bool, error) {
	if !routine.ReplayDirective(r.source, stmt) {
		return false, nil
	}
	core.OperationReplay(op).Run.SQLBodies = true
	return true, nil
}

// finishRestoreSQLRoutines validates restored routines while retaining private
// quoted SQL body deferral.
func (r *restoreRun) finishRestoreSQLRoutines(ctx context.Context, op *session.Operation) error {
	return validateRestoredSQLRoutines(r.stage, ctx, op)
}
