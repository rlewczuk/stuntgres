package pgcatalog

import (
	"fmt"
	"maps"
	"slices"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

const AttributeOID ids.OID = 1249

var pgAttributeTypeIDs = [...]sqltype.ID{26, 19, 26, 21, 21, 23, 21, 16, 18, 18, 18, 16, 16, 16, 18, 18, 16, 16, 21, 26, 21, 1034, 1009, 1009, 2277}

func AttributeMetadata(relation *catalog.Relation, slot int) catalog.AttributeMetadata {
	column := relation.Columns[slot]
	attribute := relation.Attributes[slot]
	metadata := catalog.AttributeMetadata{
		Name:       column.Name,
		TypeID:     uint32(column.Usage.Type.ID()),
		Number:     attribute,
		Facts:      column.Usage.Type.AttributeFacts(),
		Typmod:     column.Usage.Typmod,
		Dimensions: column.DeclaredDimensions,
		Collation:  column.Usage.Collation.ID,
		NotNull:    !column.Nullable,
		Local:      true,
	}
	properties := relation.ColumnStorage(slot)
	metadata.Facts.Storage, metadata.Compression = properties.Storage, properties.Compression
	_, metadata.HasDefault = relation.ColumnMeta.Defaults[attribute]
	if definition, ok := relation.ColumnMeta.Generations[attribute]; ok {
		metadata.HasDefault = true
		metadata.Generated = "s"
		if definition.Kind == catalog.GenerationVirtual {
			metadata.Generated = "v"
		}
	}
	if definition, ok := relation.ColumnMeta.Identities[attribute]; ok {
		metadata.Identity = "d"
		if definition.Mode == parser.IdentityAlways {
			metadata.Identity = "a"
		}
	}
	if relation.Inheritance != nil {
		if provenance, ok := relation.Inheritance.Columns[attribute]; ok {
			metadata.Local, metadata.Inheritance = provenance.Local, int64(len(provenance.Origins))
		}
	}
	if relation.Membership != nil {
		metadata.Local, metadata.Inheritance = false, 1
	}
	if relation.RelationKind == catalog.ViewRelation || relation.RelationKind == catalog.IndexRelation {
		metadata.NotNull = false
	}
	if relation.SQLIndex != nil {
		metadata.HasDefault, metadata.Identity, metadata.Generated = false, "", ""
		if slot >= len(relation.SQLIndex.Keys) {
			metadata.Collation = 0
		}
	}
	if relation.RelationKind == catalog.CatalogRelation {
		fact := relation.ColumnMeta.CatalogAttributes[slot]
		metadata.NotNull, metadata.Dimensions, metadata.Collation = fact.NotNull, fact.Dimensions, fact.Collation
	}
	return metadata
}

func HasSystemAttributes(_ catalog.Read, relation *catalog.Relation) bool {
	return relation.HasSystemAttributes()
}

// Caller owns e.mu. Capture uses exactly the statement's selected relation and
// paired role roots, not the live catalog, source origins or stored row data.
func capturePGAttribute(in Input) ([][]sqltype.Value, error) {
	ctx := in.Context
	view := in.Catalog
	roles := in.Roles
	ref := in.Ref
	source := in.Source
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if view.CatalogOwner() != in.CatalogOwner ||
		view.State() == nil ||
		source == nil ||
		source.Address() != (ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: AttributeOID}) ||
		ref.Domain() != in.CatalogOwner.Domain ||
		ref.Epoch != view.State().Epoch() ||
		ref.Address != source.Address() ||
		view.Get(source.Address()) != source {
		return nil, fmt.Errorf("stuntgres: foreign attribute source authority")
	}
	if !roles.BelongsTo(in.CatalogOwner.Principals) {
		return nil, fmt.Errorf("stuntgres: foreign attribute ACL authority")
	}
	if err := checkSourceColumns(in, 1249, "attribute"); err != nil {
		return nil, err
	}
	if !source.Columns[24].Usage.CatalogNullUsage() {
		return nil, fmt.Errorf("stuntgres: invalid attribute NULL carrier")
	}
	// Every row of a relation shares its attrelid cell.
	rejected := func(relation *catalog.Relation) bool {
		return in.Keep.Rejects(attributeRelationColumn, func() (sqltype.Value, error) {
			return sqltype.OIDValue(source.Columns[attributeRelationColumn].Usage.Type, uint32(relation.Address().ObjectID))
		})
	}
	count := 0
	for _, relation := range view.Relations() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if rejected(relation) {
			continue
		}
		count += len(relation.Columns) + len(relation.ColumnMeta.Dropped)
		if HasSystemAttributes(view, relation) {
			count += 6
		}
	}
	const attributeColumns = 25
	rows := make([][]sqltype.Value, 0, count)
	values := make([]sqltype.Value, count*attributeColumns)
	at := 0
	for _, relation := range view.Relations() {
		if rejected(relation) {
			continue
		}
		appendRow := func(metadata catalog.AttributeMetadata) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			base := at * attributeColumns
			row := values[base : base+attributeColumns : base+attributeColumns]
			at++
			if err := fillAttributeRow(row, in.CatalogOwner, roles, source, relation, metadata); err != nil {
				return err
			}
			rows = append(rows, row)
			return nil
		}
		for slot := range relation.Columns {
			metadata := AttributeMetadata(relation, slot)
			if definition := relation.SQLIndex; definition != nil {
				if storage := definition.StorageType(slot); storage != 0 {
					typ, exists := view.LookupType(storage)
					if !exists {
						return nil, fmt.Errorf("stuntgres: missing index storage type")
					}
					metadata.TypeID, metadata.Facts, metadata.Typmod = uint32(storage), typ.AttributeFacts(), -1
					metadata.Dimensions = 0
					metadata.Facts.Storage = relation.ColumnStorage(slot).Storage
				}
			}
			if err := appendRow(metadata); err != nil {
				return nil, err
			}
		}
		for _, number := range slices.Sorted(maps.Keys(relation.ColumnMeta.Dropped)) {
			if err := appendRow(relation.ColumnMeta.Dropped[number]); err != nil {
				return nil, err
			}
		}
		if HasSystemAttributes(view, relation) {
			for i := range systemAttributeMetadata {
				if err := appendRow(systemAttributeMetadata[i]); err != nil {
					return nil, err
				}
			}
		}
	}
	return rows, nil
}

var systemAttributeMetadata = [6]catalog.AttributeMetadata{
	{Name: "tableoid", TypeID: 26, Number: -6, Facts: sqltype.PostgreSQLAttributeFacts{Length: 4, ByValue: true, Alignment: "i", Storage: "p"}, Typmod: -1, NotNull: true, Local: true},
	{Name: "cmax", TypeID: 29, Number: -5, Facts: sqltype.PostgreSQLAttributeFacts{Length: 4, ByValue: true, Alignment: "i", Storage: "p"}, Typmod: -1, NotNull: true, Local: true},
	{Name: "xmax", TypeID: 28, Number: -4, Facts: sqltype.PostgreSQLAttributeFacts{Length: 4, ByValue: true, Alignment: "i", Storage: "p"}, Typmod: -1, NotNull: true, Local: true},
	{Name: "cmin", TypeID: 29, Number: -3, Facts: sqltype.PostgreSQLAttributeFacts{Length: 4, ByValue: true, Alignment: "i", Storage: "p"}, Typmod: -1, NotNull: true, Local: true},
	{Name: "xmin", TypeID: 28, Number: -2, Facts: sqltype.PostgreSQLAttributeFacts{Length: 4, ByValue: true, Alignment: "i", Storage: "p"}, Typmod: -1, NotNull: true, Local: true},
	{Name: "ctid", TypeID: 27, Number: -1, Facts: sqltype.PostgreSQLAttributeFacts{Length: 6, ByValue: false, Alignment: "s", Storage: "p"}, Typmod: -1, NotNull: true, Local: true},
}

func AttributeRow(
	owner *catalog.Owner,
	roles authorization.Read,
	source, relation *catalog.Relation,
	metadata catalog.AttributeMetadata,
) ([]sqltype.Value, error) {
	row := make([]sqltype.Value, 25)
	if err := fillAttributeRow(row, owner, roles, source, relation, metadata); err != nil {
		return nil, err
	}
	return row, nil
}

func fillAttributeRow(
	row []sqltype.Value,
	owner *catalog.Owner,
	roles authorization.Read,
	source, relation *catalog.Relation,
	metadata catalog.AttributeMetadata,
) error {
	var failure error
	checked := func(value sqltype.Value, err error) sqltype.Value {
		if failure == nil {
			failure = err
		}
		return value
	}
	oid := func(i int, n uint32) sqltype.Value { return checked(sqltype.OIDValue(source.Columns[i].Usage.Type, n)) }
	integer := func(i int, n int64) sqltype.Value { return checked(sqltype.Integer(source.Columns[i].Usage.Type, n)) }
	text := func(i int, s string) sqltype.Value { return sqltype.String(source.Columns[i].Usage.Type, s) }
	boolean := func(i int, b bool) sqltype.Value { return sqltype.Boolean(source.Columns[i].Usage.Type, b) }
	null := func(i int) sqltype.Value { return sqltype.Null(source.Columns[i].Usage.Type) }
	acl := null(21)
	if metadata.Number > 0 && !metadata.Dropped {
		if value, exists := relation.Security.ColumnACL[metadata.Number]; exists {
			acl = checked(ClassACL(owner, roles, source.Columns[21].Usage.Type, value))
		}
	}
	row[0] = oid(0, uint32(relation.Address().ObjectID))
	row[1] = text(1, metadata.Name)
	row[2] = oid(2, metadata.TypeID)
	row[3] = integer(3, int64(metadata.Facts.Length))
	row[4] = integer(4, int64(metadata.Number))
	row[5] = integer(5, int64(metadata.Typmod))
	row[6] = integer(6, int64(metadata.Dimensions))
	row[7] = boolean(7, metadata.Facts.ByValue)
	row[8] = text(8, metadata.Facts.Alignment)
	row[9] = text(9, metadata.Facts.Storage)
	row[10] = text(10, metadata.Compression)
	row[11] = boolean(11, metadata.NotNull)
	row[12] = boolean(12, metadata.HasDefault)
	row[13] = boolean(13, false)
	row[14] = text(14, metadata.Identity)
	row[15] = text(15, metadata.Generated)
	row[16] = boolean(16, metadata.Dropped)
	row[17] = boolean(17, metadata.Local)
	row[18] = integer(18, metadata.Inheritance)
	row[19] = oid(19, metadata.Collation)
	row[20] = null(20)
	row[21] = acl
	row[22] = null(22)
	row[23] = null(23)
	row[24] = sqltype.CatalogResultNull(source.Columns[24].Usage)
	if metadata.Number > 0 && !metadata.Dropped {
		configuration := relation.ColumnMeta.Statistics[metadata.Number]
		if configuration.TargetSet {
			row[20] = integer(20, int64(configuration.Target))
		}
		if len(configuration.Options) != 0 {
			row[22] = checked(foreignOptionsValue(source.Columns[22].Usage.Type, configuration.Options))
		}
	}
	if definition := relation.SQLIndex; definition != nil && metadata.Number > 0 && !metadata.Dropped && int(metadata.Number) <= len(definition.Keys) {
		if options := definition.Keys[metadata.Number-1].ClassOptions; options.OptionName() != "" {
			row[22] = checked(foreignOptionsValue(source.Columns[22].Usage.Type, []catalog.ForeignOption{{Name: options.OptionName(), Value: options.Text}}))
		}
	}
	if relation.Foreign != nil && metadata.Number > 0 && !metadata.Dropped {
		row[23] = checked(foreignOptionsValue(source.Columns[23].Usage.Type, relation.Foreign.Columns[metadata.Number]))
	}
	return failure
}
