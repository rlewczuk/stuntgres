package pgcatalog

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// Condensed projections keep their established result order. Their attribute
// numbers follow PostgreSQL catalog headers; complete projections use ordinals.
func AttributeNumber(oid ids.OID, name string, ordinal int32) int32 {
	switch oid {
	case 2606:
		switch name {
		case "contype":
			return 4
		case "conrelid":
			return 9
		case "conbin":
			return 28
		case "conindid":
			return 11
		case "conparentid":
			return 12
		case "conislocal":
			return 17
		case "coninhcount":
			return 18
		}
	}
	return ordinal
}

// viewCollation is the collation of a textual view column whose released
// expression does not derive the collation its native carrier has by default.
func viewCollation(relation ids.OID, name string, collation uint32) uint32 {
	switch relation {
	case PoliciesOID:
		if name == "qual" || name == "with_check" {
			return 950 // pg_get_expr over a C-collated pg_node_tree column
		}
	case PublicationTablesOID:
		if name == "rowfilter" {
			return 100
		}
	case StatActivityOID, ProgressClusterOID, ProgressCopyOID, ProgressCreateIndexOID, ProgressVacuumOID:
		if collation == 950 && name != "datname" && name != "usename" {
			return 100
		}
	}
	return collation
}

func InitializeAttributes(d *catalog.Relation) {
	d.ColumnMeta.CatalogAttributes = make([]catalog.CatalogAttribute, len(d.Columns))
	view := d.VirtualView || SummaryViewDefinition(d.Address().ObjectID) != ""
	d.CatalogView = view
	d.CatalogReturnRule = builtinViews[d.Address().ObjectID].returnRule
	for i, column := range d.Columns {
		attribute := AttributeNumber(d.Address().ObjectID, column.Name, int32(i+1))
		d.Attributes[i], d.Columns[i].OriginAttribute = attribute, int16(attribute)
		if attribute > d.ColumnMeta.HighWater {
			d.ColumnMeta.HighWater = attribute
		}
		fact := catalog.CatalogAttribute{NotNull: !view, Collation: column.Usage.Collation.ID}
		if !view {
			if column.Usage.Type.IsArray() {
				fact.Dimensions = 1
			}
			// Bootstrap textual catalog fields use C, not the database default.
			if fact.Collation != 0 || column.Usage.Type.ID() == sqltype.PgNodeTree {
				fact.Collation = 950
			}
			switch d.Address().ObjectID {
			case InfoSQLFeaturesOID, InfoSQLSizingOID, InfoSQLImplementationInfoOID, InfoSQLPartsOID:
				fact.NotNull = !column.Nullable
			case 2610:
				fact.NotNull = !column.Nullable
			case ids.ForeignWrapperClassID,
				ids.ForeignServerClassID,
				ids.ForeignTableClassID,
				PartitionedTableOID,
				ids.TriggerClassID,
				ids.EventTriggerClassID,
				StatisticOID,
				StatisticExtOID,
				StatisticExtDataOID,
				SubscriptionOID,
				SubscriptionRelOID,
				PublicationRelationOID,
				ids.PolicyClassID:
				fact.NotNull = !column.Nullable
			case ids.ProcedureClassID:
				fact.NotNull = !column.Nullable
			case TypeOID:
				fact.NotNull = i < 29
			case 1213:
				fact.NotNull = i < 3
			case ids.RoleClassID:
				fact.NotNull = i < 10
			case 1262:
				fact.NotNull = i < 14
			case 2964:
				fact.NotNull = i < 2
			case ids.ParameterClassID:
				fact.NotNull = i < 2
			case ids.ForeignMappingClassID:
				fact.NotNull = i < 3
			case 3456:
				fact.NotNull = i < 7
			case LanguageOID:
				fact.NotNull = i < 8
			case AggregateOID:
				fact.NotNull = i < 20
			case 3079:
				fact.NotNull = i < 6
			case 3600:
				fact.NotNull = i < 5
			case 1259:
				fact.NotNull = i < 31
			case 2606:
				fact.NotNull = i < 20
			case 1249:
				fact.NotNull = i < 20
			}
		}
		fact.Collation = viewCollation(d.Address().ObjectID, column.Name, fact.Collation)
		d.ColumnMeta.CatalogAttributes[i] = fact
	}
}
