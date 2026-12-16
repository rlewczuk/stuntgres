package restore

import (
	"context"
	"fmt"
	"sort"

	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/index"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
)

func (r *restoreRun) decodeRestoreBrinWidth(comment string, _ parser.Position) (bool, error) {
	record, recognized, err := index.DecodeBrinWidth(comment)
	if err != nil || !recognized {
		return recognized, err
	}
	key := record.Qualified()
	if _, exists := r.brinWidths[key]; exists {
		return true, fmt.Errorf("stuntgres: duplicate BRIN effective width record")
	}
	if r.brinWidths == nil {
		r.brinWidths = make(map[string]index.BrinWidthReplay)
	}
	r.brinWidths[key] = record
	return true, nil
}

func (r *restoreRun) prepareRestoreBrinWidth(op *session.Operation, stmt parser.Statement) error {
	s, ok := stmt.(*parser.Select)
	if !ok {
		return nil
	}
	name, ok := index.BrinRestoreCall(s)
	if !ok {
		return nil
	}
	if record, pending := r.brinWidths[name]; pending {
		if err := core.RestoreBrinWidth(r.stage, op, record); err != nil {
			return err
		}
		delete(r.brinWidths, name)
	}
	return nil
}

func (r *restoreRun) finishRestoreBrinWidths(ctx context.Context, op *session.Operation) error {
	names := make([]string, 0, len(r.brinWidths))
	for name := range r.brinWidths {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := core.RestoreBrinWidth(r.stage, op, r.brinWidths[name]); err != nil {
			return err
		}
		delete(r.brinWidths, name)
	}
	return nil
}
