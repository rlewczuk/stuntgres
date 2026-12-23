package pgcatalog

import (
	"fmt"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

const StatisticOID ids.OID = 2619

func capturePGStatistic(in Input) ([][]sqltype.Value, error) {
	address := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: StatisticOID}
	if in.CatalogOwner == nil ||
		in.Catalog.CatalogOwner() != in.CatalogOwner ||
		!RegisteredSource(in.Catalog, in.Source) ||
		in.Source.Address() != address ||
		in.Ref.Domain() != in.CatalogOwner.Domain ||
		in.Ref.Epoch != in.Catalog.Epoch() ||
		in.Ref.Address != address ||
		!in.Roles.BelongsTo(in.CatalogOwner.Principals) ||
		in.Runtime == nil {
		return nil, fmt.Errorf("stuntgres: invalid pg_statistic source")
	}
	if err := in.Context.Err(); err != nil {
		return nil, err
	}
	if err := in.Runtime.ValidateCapture(in.Catalog, in.Roles, in.Ref, in.Source, StatisticOID); err != nil {
		return nil, err
	}
	if err := in.Runtime.SelectColumns(in.Ref, in.Source); err != nil {
		return nil, err
	}
	var rows [][]sqltype.Value
	err := in.Runtime.VisitStatistic(in.Context, in.Source, func(row []sqltype.Value) error {
		if len(row) != len(in.Source.Columns) {
			return fmt.Errorf("stuntgres: invalid pg_statistic row")
		}
		for i, v := range row {
			if !v.ValidResult(in.Source.Columns[i].Usage) {
				return fmt.Errorf("stuntgres: invalid pg_statistic column %d", i)
			}
		}
		rows = append(rows, row)
		return in.Context.Err()
	})
	if err != nil {
		return nil, err
	}
	sortRows(rows, 0, 1, 2)
	return rows, in.Context.Err()
}
