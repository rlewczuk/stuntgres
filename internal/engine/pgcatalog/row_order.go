package pgcatalog

import (
	"cmp"
	"slices"

	"stuntgres/internal/sqltype"
)

// sortRows orders rows that were collected in no fixed order by the given key
// columns, which hold oids, integers, booleans or "char".
func sortRows(rows [][]sqltype.Value, columns ...int) {
	slices.SortFunc(rows, func(a, b []sqltype.Value) int {
		for _, i := range columns {
			if order := compareKeys(a[i], b[i]); order != 0 {
				return order
			}
		}
		return 0
	})
}

// compareKeys compares two non-NULL values of one key column.
func compareKeys(a, b sqltype.Value) int {
	switch a.Type().ID() {
	case sqltype.Oid:
		x, _ := a.OID()
		y, _ := b.OID()
		return cmp.Compare(x, y)
	case sqltype.Int2, sqltype.Int4:
		x, _ := a.Integer()
		y, _ := b.Integer()
		return cmp.Compare(x, y)
	case sqltype.Bool:
		x, _ := a.Boolean()
		y, _ := b.Boolean()
		switch {
		case x == y:
			return 0
		case y:
			return -1
		}
		return 1
	}
	x, _ := a.Text()
	y, _ := b.Text()
	return cmp.Compare(x, y)
}
