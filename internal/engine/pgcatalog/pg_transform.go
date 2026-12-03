package pgcatalog

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

const TransformOID ids.OID = 3576

func capturePGTransform(in Input) ([][]sqltype.Value, error) {
	if err := in.Context.Err(); err != nil {
		return nil, err
	}
	if err := checkSourceColumns(in, TransformOID, "transform"); err != nil {
		return nil, err
	}
	rows := make([][]sqltype.Value, 0)
	for _, pair := range catalog.OfKind[*catalog.Transform](in.Catalog.Descriptors()) {
		if err := (catalog.TransformProvider{}).Validate(in.Catalog, pair); err != nil {
			return nil, err
		}
		row := make([]sqltype.Value, 5)
		for i, id := range []ids.OID{pair.Address().ObjectID, pair.Type.ObjectID, pair.Language.ObjectID, pair.From.ObjectID, pair.To.ObjectID} {
			var value sqltype.Value
			var err error
			if i < 3 {
				value, err = sqltype.OIDValue(in.Source.Columns[i].Usage.Type, uint32(id))
			} else {
				value, err = sqltype.RegprocValue(in.Source.Columns[i].Usage.Type, uint32(id))
			}
			if err != nil {
				return nil, err
			}
			row[i] = value
		}
		rows = append(rows, row)
	}
	return rows, nil
}
