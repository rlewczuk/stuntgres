package ddl

import (
	"strconv"

	"stuntgres/internal/engine/catalog"
)

// GeneratedRelationName chooses the name PostgreSQL generates for an implicit
// relation: table and column truncated to fit 63 bytes on rune boundaries,
// then baseLabel with the first numeric suffix used does not report taken.
func GeneratedRelationName(table, column, baseLabel string, used func(string) bool) string {
	for suffix := 0; ; suffix++ {
		label := baseLabel
		if suffix != 0 {
			label += strconv.Itoa(suffix)
		}
		clippedTable, clippedColumn := catalog.ClipGeneratedNameParts(table, column, 63-len(label)-2)
		name := clippedTable + "_" + clippedColumn + "_" + label
		if !used(name) {
			return name
		}
	}
}
