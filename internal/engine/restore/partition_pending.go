package restore

import (
	"context"
	"stuntgres/internal/engine/partition"
	"stuntgres/internal/engine/partitioncmds"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
)

func (r *restoreRun) decodeRestorePendingDetach(comment string, _ parser.Position) (bool, error) {
	record, recognized, err := partition.DecodePendingDetach(comment)
	if err != nil || !recognized {
		return recognized, err
	}
	r.partitions.pendingDetaches = append(r.partitions.pendingDetaches, record)
	return true, nil
}

func (r *restoreRun) finishRestorePendingDetaches(ctx context.Context, op *session.Operation) error {
	return partitioncmds.ImportPendingDetaches(r.stage, ctx, op, r.partitions.pendingDetaches)
}
