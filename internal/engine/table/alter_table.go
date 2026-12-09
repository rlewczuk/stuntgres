package table

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/sqlstate"
)

// Named ALTER lookup rejects protected relations before action preparation.
func AlterTableLookupKind(d *catalog.Relation) error {
	if catalog.IsCatalogIndex(d) {
		return sqlstate.New("42501", fmt.Sprintf(`permission denied: "%s" is a system catalog`, d.Name()))
	}
	switch d.RelationKind {
	case catalog.CatalogRelation:
		return sqlstate.New("42501", fmt.Sprintf(`permission denied: "%s" is a system catalog`, d.Name()))
	case catalog.CompositeRelation:
		diagnostic := sqlstate.New("42809", fmt.Sprintf(`"%s" is a composite type`, d.Name()))
		diagnostic.Hint = "Use ALTER TYPE instead."
		return diagnostic
	default:
		return nil
	}
}
