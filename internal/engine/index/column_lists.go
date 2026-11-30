package index

import (
	"context"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/stored"
)

// ColumnListsSQL is the column-name-only variant of index presentation used by
// pageinspect. It shares the existing expression/attribute deparser, without
// opclass, collation, ordering, or CREATE INDEX decoration.
func ColumnListsSQL(ctx context.Context, view catalog.Read, index *catalog.Relation, presentation Presentation) (string, string, error) {
	parent, err := validateIndexStructure(view, index)
	if err != nil {
		return "", "", err
	}
	var keys, includes strings.Builder
	for i, key := range index.SQLIndex.Keys {
		if err := ctx.Err(); err != nil {
			return "", "", err
		}
		text, wrapped, _, err := compactIndexKeySQL(ctx, view, parent, key, presentation, true)
		if err != nil {
			return "", "", err
		}
		if i > 0 {
			keys.WriteString(", ")
		}
		if wrapped {
			keys.WriteByte('(')
		}
		keys.WriteString(text)
		if wrapped {
			keys.WriteByte(')')
		}
	}
	deparser := stored.Deparser{Output: presentation.Output}
	for i, attribute := range index.SQLIndex.Include {
		if err := ctx.Err(); err != nil {
			return "", "", err
		}
		text, err := deparser.Attribute(parent, attribute)
		if err != nil {
			return "", "", err
		}
		if i > 0 {
			includes.WriteString(", ")
		}
		includes.WriteString(text)
	}
	return keys.String(), includes.String(), nil
}
