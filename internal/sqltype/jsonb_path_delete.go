package sqltype

import (
	"context"
	"fmt"

	"stuntgres/internal/util"
)

func (p BinaryPlan) jsonbPathDelete(ctx context.Context, document, path Value) (Value, error) {
	if document.jsonbPayload() == nil || path.arrayPayload() == nil {
		return Value{}, fmt.Errorf("missing JSONB deletion payload")
	}
	if err := util.ExecutionCheckpoint(ctx, "jsonb.path_delete"); err != nil {
		return Value{}, err
	}
	root, changed, err := jsonbSetPath(ctx, document.jsonbPayload().root, path, jsonbNode{}, false, jsonbDelete)
	if err != nil {
		return Value{}, err
	}
	if err := ctx.Err(); err != nil {
		return Value{}, err
	}
	if !changed {
		return document, nil
	}
	return jsonbTopLevelResult(ctx, p.result.Type, root)
}
