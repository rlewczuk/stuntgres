package pgcatalog

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// Relation identity comes from docs/design/regtype-pg18-inventory.tsv.
const StatDatabaseConflictsOID ids.OID = 12275

var databaseConflictsColumns = []ColumnSpec{
	{"datid", sqltype.Oid, true, 0, 0, -1},
	{"datname", sqltype.Name, true, 0, 0, -1},
	{"confl_tablespace", sqltype.Int8, true, 0, 0, -1},
	{"confl_lock", sqltype.Int8, true, 0, 0, -1},
	{"confl_snapshot", sqltype.Int8, true, 0, 0, -1},
	{"confl_bufferpin", sqltype.Int8, true, 0, 0, -1},
	{"confl_deadlock", sqltype.Int8, true, 0, 0, -1},
	{"confl_active_logicalslot", sqltype.Int8, true, 0, 0, -1},
}

func capturePGStatDatabaseConflicts(in Input) ([][]sqltype.Value, error) {
	if err := in.Context.Err(); err != nil {
		return nil, err
	}
	if in.CatalogOwner == nil || in.Catalog.CatalogOwner() != in.CatalogOwner || in.Catalog.State() == nil ||
		!RegisteredSource(in.Catalog, in.Source) ||
		in.Source.Address().ObjectID != StatDatabaseConflictsOID ||
		in.Ref.Domain() != in.CatalogOwner.Domain ||
		in.Ref.Epoch != in.Catalog.Epoch() ||
		in.Ref.Address != in.Source.Address() ||
		!in.Roles.BelongsTo(in.CatalogOwner.Principals) {
		return nil, fmt.Errorf("stuntgres: invalid database conflicts source authority")
	}
	if err := checkSourceColumns(in, StatDatabaseConflictsOID, "database conflicts"); err != nil {
		return nil, err
	}
	for i, column := range in.Source.Columns {
		wantCollation := uint32(0)
		if i == 1 {
			wantCollation = 950
		}
		if column.Usage.Typmod != -1 || column.Usage.Collation.ID != wantCollation ||
			column.DeclaredDimensions != 0 || !column.Nullable || !column.NullabilityKnown {
			return nil, fmt.Errorf("stuntgres: invalid database conflicts source attribute")
		}
	}
	rows := make([][]sqltype.Value, 0)
	for address, descriptor := range in.Catalog.State().Descriptors() {
		if address.ClassID != ids.DatabaseClassID {
			continue
		}
		database, ok := descriptor.(*catalog.Database)
		if !ok {
			return nil, fmt.Errorf("stuntgres: invalid database descriptor")
		}
		if err := (catalog.DatabaseProvider{}).Validate(in.Catalog, database); err != nil {
			return nil, err
		}
		if _, err := in.Roles.Descriptor(database.Owner); err != nil {
			return nil, err
		}
		datid, err := sqltype.OIDValue(in.Source.Columns[0].Usage.Type, uint32(database.Address().ObjectID))
		if err != nil {
			return nil, err
		}
		datname := sqltype.String(in.Source.Columns[1].Usage.Type, database.Name())
		if in.Keep.Rejects(0, func() (sqltype.Value, error) { return datid, nil }) ||
			in.Keep.Rejects(1, func() (sqltype.Value, error) { return datname, nil }) {
			if err := in.Context.Err(); err != nil {
				return nil, err
			}
			continue
		}
		v := in.DatabaseConflicts[database.Address().ObjectID]
		counts := [...]int64{
			v.Tablespace,
			v.Lock,
			v.Snapshot,
			v.BufferPin,
			v.Deadlock,
			v.ActiveLogicalSlot,
		}
		row := make([]sqltype.Value, len(databaseConflictsColumns))
		row[0] = datid
		row[1] = datname
		for i, n := range counts {
			row[i+2], err = sqltype.Integer(in.Source.Columns[i+2].Usage.Type, n)
			if err != nil {
				return nil, err
			}
		}
		if err := in.Context.Err(); err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	return rows, in.Context.Err()
}

// REL_18_6 pg_get_viewdef presentation of system_views.sql: single FROM item
// pg_database d omits d. qualification; default and pretty output are identical.
var databaseConflictsViewParts = func() []builtinViewPart {
	parts := []builtinViewPart{
		viewText(" SELECT "), viewIdentifier("oid"), viewText(" AS "), viewIdentifier("datid"),
		viewText(",\n    "), viewIdentifier("datname"),
	}
	for _, column := range [...]struct{ name, routine string }{
		{"confl_tablespace", "pg_stat_get_db_conflict_tablespace"},
		{"confl_lock", "pg_stat_get_db_conflict_lock"},
		{"confl_snapshot", "pg_stat_get_db_conflict_snapshot"},
		{"confl_bufferpin", "pg_stat_get_db_conflict_bufferpin"},
		{"confl_deadlock", "pg_stat_get_db_conflict_startup_deadlock"},
		{"confl_active_logicalslot", "pg_stat_get_db_conflict_logicalslot"},
	} {
		parts = append(parts,
			viewText(",\n    "),
			viewRoutine(column.routine, "26"),
			viewText("("), viewIdentifier("oid"), viewText(") AS "),
			viewIdentifier(column.name),
		)
	}
	return append(parts, viewText("\n   FROM "), viewClass("pg_database"), viewText(" "), viewIdentifier("d"), viewText(";"))
}()
