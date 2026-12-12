package plannerstats

import (
	"context"
	"fmt"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

const float8LessOperatorOID ids.OID = 672

// VisitStatistic shares the catalog capture frontier with pg_class.
// Unlike pg_stats, pg_statistic applies no per-table privilege or RLS row
// filtering; access control is enforced at the catalog relation level.
func VisitStatistic[A CatalogAuthority](ctx context.Context, auth A, store *storage.Store, source *catalog.Relation, visit func([]sqltype.Value) error) error {
	view := auth.Access()
	for _, relation := range catalog.OfKind[*catalog.Relation](view.Catalog.Descriptors()) {
		metadata := session.ResolveRelationMetadata(auth.PendingCatalog(), store.RelationMetadata, relation.Address())
		facts := session.ResolveStatistics(auth.PendingCatalog(), relation.Address(), metadata, relation, view.Catalog)
		if facts == nil {
			continue
		}
		for key, fact := range facts.Columns {
			if err := ctx.Err(); err != nil {
				return err
			}
			slot := -1
			for i, attribute := range relation.Attributes {
				if attribute == key.Attribute {
					slot = i
					break
				}
			}
			if slot < 0 {
				continue
			}
			row, err := statisticCatalogRow(view.Catalog, source, relation.Address().ObjectID, key, relation.Columns[slot].Usage, fact)
			if err != nil {
				return err
			}
			if err := visit(row); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}

func statisticCatalogRow(
	read catalog.Read,
	source *catalog.Relation,
	relID ids.OID,
	key storage.StatisticsKey,
	usage sqltype.Usage,
	fact *storage.ColumnStatistics,
) ([]sqltype.Value, error) {
	if fact == nil || fact.Rows == 0 && fact.Imported == nil || fact.NullCount > fact.Rows {
		return nil, fmt.Errorf("stuntgres: invalid statistics summary")
	}
	if len(source.Columns) != 31 {
		return nil, fmt.Errorf("stuntgres: invalid pg_statistic source")
	}
	row := make([]sqltype.Value, 31)
	var err error
	row[0], err = sqltype.OIDValue(source.Columns[0].Usage.Type, uint32(relID))
	if err != nil {
		return nil, err
	}
	row[1], _ = sqltype.Integer(source.Columns[1].Usage.Type, int64(key.Attribute))
	row[2] = sqltype.Boolean(source.Columns[2].Usage.Type, key.Inherited)
	row[3], _ = sqltype.Float(source.Columns[3].Usage.Type, fact.NullFraction())
	row[4], _ = sqltype.Integer(source.Columns[4].Usage.Type, int64(fact.AverageWidth))
	distinct := 0.0
	if d, known := fact.EncodedDistinct(); known {
		distinct = d
	}
	row[5], _ = sqltype.Float(source.Columns[5].Usage.Type, distinct)
	for i := range 5 {
		row[6+i], _ = sqltype.Integer(source.Columns[6+i].Usage.Type, 0)
		row[11+i], err = sqltype.OIDValue(source.Columns[11+i].Usage.Type, 0)
		if err != nil {
			return nil, err
		}
		row[16+i], err = sqltype.OIDValue(source.Columns[16+i].Usage.Type, 0)
		if err != nil {
			return nil, err
		}
		row[21+i] = sqltype.ResultNull(source.Columns[21+i].Usage)
		row[26+i] = sqltype.ResultNull(source.Columns[26+i].Usage)
	}
	if fact.Imported != nil {
		for i, slot := range fact.Imported.Slots {
			if slot.Kind == 0 {
				continue
			}
			op, err := statisticSlotOperator(read, usage, slot.Kind)
			if err != nil {
				return nil, err
			}
			row[6+i], _ = sqltype.Integer(source.Columns[6+i].Usage.Type, int64(slot.Kind))
			row[11+i], err = sqltype.OIDValue(source.Columns[11+i].Usage.Type, uint32(op))
			if err != nil {
				return nil, err
			}
			row[16+i], err = sqltype.OIDValue(source.Columns[16+i].Usage.Type, statisticSlotCollation(read, usage, slot.Kind))
			if err != nil {
				return nil, err
			}
			if slot.Numbers.Type() != nil {
				row[21+i] = slot.Numbers
			}
			if slot.Values.Type() != nil {
				row[26+i] = slot.Values
			}
		}
		return row, nil
	}
	slot := 0
	if len(fact.MCV) > 0 {
		values := make([]sqltype.Value, len(fact.MCV))
		numbers := make([]sqltype.Value, len(fact.MCV))
		numberType := source.Columns[21+slot].Usage.Type.Element()
		for i, mcv := range fact.MCV {
			if mcv.Count == 0 || mcv.Count > fact.Rows || mcv.Value.IsNull() || !mcv.Value.ValidResult(fact.Usage) {
				return nil, fmt.Errorf("stuntgres: invalid statistics MCV")
			}
			values[i] = mcv.Value
			numbers[i], _ = sqltype.Float(numberType, float64(mcv.Count)/float64(fact.Rows))
		}
		dims := []sqltype.ArrayDimension{{Lower: 1, Length: int32(len(values))}}
		row[21+slot], err = sqltype.OwnedArrayValue(source.Columns[21+slot].Usage.Type, dims, numbers)
		if err != nil {
			return nil, err
		}
		row[26+slot], err = sqltype.OwnedStatisticArrayValue(source.Columns[26+slot].Usage.Type, fact.Usage, dims, values)
		if err != nil {
			return nil, err
		}
		op, err := statisticSlotOperator(read, usage, 1)
		if err != nil {
			return nil, err
		}
		row[6+slot], _ = sqltype.Integer(source.Columns[6+slot].Usage.Type, 1)
		row[11+slot], err = sqltype.OIDValue(source.Columns[11+slot].Usage.Type, uint32(op))
		if err != nil {
			return nil, err
		}
		row[16+slot], err = sqltype.OIDValue(source.Columns[16+slot].Usage.Type, statisticSlotCollation(read, usage, 1))
		if err != nil {
			return nil, err
		}
		slot++
	}
	if len(fact.Histogram) > 0 {
		for _, v := range fact.Histogram {
			if v.IsNull() || !v.ValidResult(fact.Usage) {
				return nil, fmt.Errorf("stuntgres: invalid statistics histogram")
			}
		}
		dims := []sqltype.ArrayDimension{{Lower: 1, Length: int32(len(fact.Histogram))}}
		row[26+slot], err = sqltype.StatisticArrayValue(source.Columns[26+slot].Usage.Type, fact.Usage, dims, fact.Histogram)
		if err != nil {
			return nil, err
		}
		op, err := statisticSlotOperator(read, usage, 2)
		if err != nil {
			return nil, err
		}
		row[6+slot], _ = sqltype.Integer(source.Columns[6+slot].Usage.Type, 2)
		row[11+slot], err = sqltype.OIDValue(source.Columns[11+slot].Usage.Type, uint32(op))
		if err != nil {
			return nil, err
		}
		row[16+slot], err = sqltype.OIDValue(source.Columns[16+slot].Usage.Type, statisticSlotCollation(read, usage, 2))
		if err != nil {
			return nil, err
		}
	}
	return row, nil
}

func statisticSlotCollation(read catalog.Read, usage sqltype.Usage, kind int16) uint32 {
	switch kind {
	case 4, 5:
		if usage.Collation.ID != 0 {
			return usage.Collation.ID
		}
		if elem, ok := storage.AttributeStatisticsElementType(read, usage.Type); ok {
			return elem.Usage().Collation.ID
		}
		return 0
	case 6, 7:
		return 0
	default:
		return usage.Collation.ID
	}
}

func statisticSlotOperator(read catalog.Read, usage sqltype.Usage, kind int16) (ids.OID, error) {
	switch kind {
	case 1:
		return statisticEqualityOperator(read, usage.Type)
	case 2, 3:
		return statisticLessOperator(read, usage.Type)
	case 4, 5:
		elem, ok := storage.AttributeStatisticsElementType(read, usage.Type)
		if !ok {
			return 0, nil
		}
		return statisticEqualityOperator(read, elem)
	case 6:
		return float8LessOperatorOID, nil
	case 7:
		return 0, nil
	default:
		return 0, nil
	}
}

func statisticEqualityOperator(read catalog.Read, typ *sqltype.Descriptor) (ids.OID, error) {
	if typ == nil {
		return 0, nil
	}
	class, found, err := read.DefaultIndexClass(403, typ)
	if err != nil {
		return 0, err
	}
	if found {
		if member, ok := read.FamilyOperator(ids.OID(class.FamilyOID()), ids.OID(class.InputOID()), ids.OID(class.InputOID()), 3, 's'); ok {
			return member.Operator, nil
		}
	}
	class, found, err = read.DefaultIndexClass(405, typ)
	if err != nil {
		return 0, err
	}
	if found {
		if member, ok := read.FamilyOperator(ids.OID(class.FamilyOID()), ids.OID(class.InputOID()), ids.OID(class.InputOID()), 1, 's'); ok {
			return member.Operator, nil
		}
	}
	return statisticPolymorphicOperator(read, typ, "="), nil
}

func statisticLessOperator(read catalog.Read, typ *sqltype.Descriptor) (ids.OID, error) {
	if typ == nil {
		return 0, nil
	}
	class, found, err := read.DefaultIndexClass(403, typ)
	if err != nil {
		return 0, err
	}
	if found {
		if member, ok := read.FamilyOperator(ids.OID(class.FamilyOID()), ids.OID(class.InputOID()), ids.OID(class.InputOID()), 1, 's'); ok {
			return member.Operator, nil
		}
	}
	return statisticPolymorphicOperator(read, typ, "<"), nil
}

func statisticPolymorphicOperator(read catalog.Read, typ *sqltype.Descriptor, name string) ids.OID {
	base := typ.BaseType()
	var signature string
	switch {
	case base.IsArray():
		signature = "2277,2277"
	case base.IsRange():
		signature = "3831,3831"
	case base.IsMultirange():
		signature = "4537,4537"
	case base.IsComposite():
		signature = "2249,2249"
	default:
		return 0
	}
	op, found := read.Operator(read.NameAddress(ids.NameKey{
		ClassID:   ids.OperatorClassID,
		Namespace: ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PGCatalogNamespaceOID},
		Name:      name,
		Signature: signature,
	}))
	if found && op.Result == ids.OID(sqltype.Bool) && op.Function != 0 {
		return op.Address().ObjectID
	}
	return 0
}
