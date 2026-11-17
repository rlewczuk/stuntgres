package exec

import (
	"context"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

// Peer keys borrow the finished ORDER authority; no expressions are evaluated
// by LIMIT. Datum values own their payload even when a source borrows row headers.
func queryTiesValue(child *Stage, occurrence int, key plan.SortKey) sqltype.Value {
	if key.Cache >= 0 {
		return child.OrderRow(occurrence)[key.Cache]
	}
	return child.Source.Row(child.Index(occurrence))[key.Slot]
}

func CaptureQueryTiesBoundary(child *Stage, occurrence int, keys []plan.SortKey, boundary []sqltype.Value) {
	for i, key := range keys {
		boundary[i] = queryTiesValue(child, occurrence, key)
	}
}

func QueryTiesPeer(
	ctx context.Context,
	child *Stage,
	occurrence int,
	keys []plan.SortKey,
	boundary []sqltype.Value,
	input sqltype.InputEnvironment,
) (bool, error) {
	for i, key := range keys {
		if err := sampleCheckpoint(ctx); err != nil {
			return false, err
		}
		value, last := queryTiesValue(child, occurrence, key), boundary[i]
		if value.IsNull() && last.IsNull() {
			continue
		}
		if value.IsNull() || last.IsNull() {
			return false, nil
		}
		sign, err := key.Comparison.Compare(ctx, value, last, input)
		if err != nil {
			return false, err
		}
		if err := sampleCheckpoint(ctx); err != nil {
			return false, err
		}
		if sign != 0 {
			return false, nil
		}
	}
	return true, sampleCheckpoint(ctx)
}
