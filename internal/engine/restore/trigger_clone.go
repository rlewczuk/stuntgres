package restore

import (
	"context"

	"stuntgres/internal/engine/control"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/viewcmds"
	"stuntgres/internal/parser"
)

func (r *restoreRun) decodeRestoreTriggerClone(comment string, position parser.Position) (bool, error) {
	record, recognized, err := stored.DecodeTriggerClone(comment)
	if err != nil || !recognized {
		return recognized, err
	}
	r.triggers.clones = append(r.triggers.clones, stored.PositionedTriggerClone{Record: record, End: position.Offset + len(comment)})
	return true, nil
}

func (r *restoreRun) afterRestoreTriggerClone(op *session.Operation, stmt parser.Statement, _ control.Outcome) error {
	trigger, ok := stmt.(*parser.CreateTrigger)
	if !ok {
		return nil
	}
	if err := viewcmds.CheckRestoredTriggerCloneCreate(r.stage, op, trigger, r.triggers.cloneCaptures); err != nil {
		return err
	}
	record, paired := r.triggers.clonePairs[trigger]
	if !paired {
		return nil
	}
	capture, err := viewcmds.CaptureRestoredTriggerClone(r.stage, op, record)
	if err != nil {
		return err
	}
	r.triggers.cloneCaptures = append(r.triggers.cloneCaptures, capture)
	return nil
}

func (r *restoreRun) finishRestoreTriggerClones(ctx context.Context, op *session.Operation) error {
	return viewcmds.ImportTriggerCloneLinks(r.stage, ctx, op, r.triggers.cloneCaptures)
}
