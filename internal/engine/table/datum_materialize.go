package table

import (
	"context"
	"fmt"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/sqltype"
)

// MaterializeDatums applies captured column policies to an owned final row,
// after defaults, generated expressions and BEFORE transformations. It runs
// outside publication locks and never changes already published row versions.
func MaterializeDatums(ctx context.Context, relation *catalog.Relation, row []sqltype.Value) error {
	if relation == nil || len(row) != len(relation.Columns) {
		return fmt.Errorf("stuntgres: invalid materialized row shape")
	}
	for i, value := range row {
		packed, err := sqltype.PackDatum(ctx, value, relation.ColumnStorage(i).Storage)
		if err != nil {
			return err
		}
		row[i] = packed
	}
	return ctx.Err()
}

// MaterializeInsertDatums matches PostgreSQL INSERT tuple formation, whose
// plan-node TupleDescInitEntry inherits type-level typstorage rather than the
// target column's attstorage override (heaptuple.c).
func MaterializeInsertDatums(ctx context.Context, relation *catalog.Relation, row []sqltype.Value) error {
	if relation == nil || len(row) != len(relation.Columns) {
		return fmt.Errorf("stuntgres: invalid materialized row shape")
	}
	for i, value := range row {
		packed, err := sqltype.PackDatum(ctx, value, relation.Columns[i].Usage.Type.AttributeFacts().Storage)
		if err != nil {
			return err
		}
		row[i] = packed
	}
	return ctx.Err()
}
