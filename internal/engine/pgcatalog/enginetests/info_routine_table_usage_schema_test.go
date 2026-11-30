package enginetests_test

import (
	"testing"

	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

func TestInfoRoutineTableUsageSchema(t *testing.T) {
	u := newRTUUnitFixture(t)
	in := u.input(t, u.state)
	source := in.Source
	if source.Address() != (ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: 16263}) || source.Name() != "routine_table_usage" || !source.VirtualView || source.RelationKind != catalog.CatalogRelation || source.RowType != 13395 || source.Namespace().ObjectID != 13229 {
		t.Fatal("installed view identity", source)
	}
	acl := source.Security.ACL
	if !acl.Explicit || len(acl.Entries) != 1 || !acl.Entries[0].Grantee.Public || acl.Entries[0].Privileges != authorization.SelectPrivilege {
		t.Fatal("PUBLIC SELECT", acl)
	}
	row, ok := in.Catalog.Type(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: 13395})
	if !ok || row.OwningRelation != source.Address() || row.Array != 13394 {
		t.Fatal("owned row type", row)
	}
	array, ok := in.Catalog.Type(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: 13394})
	if !ok || array.OwningRelation != source.Address() || array.SQLType.Element() != row.SQLType {
		t.Fatal("owned array type", array)
	}
	names := []string{"specific_catalog", "specific_schema", "specific_name", "routine_catalog", "routine_schema", "routine_name", "table_catalog", "table_schema", "table_name"}
	if len(source.Columns) != len(names) || len(source.Attributes) != len(names) {
		t.Fatal("installed projection width", source)
	}
	domain, ok := in.Catalog.LookupType(13248)
	base, baseOK := in.Catalog.LookupType(sqltype.Name)
	if !ok || !baseOK || !domain.IsDomain() || domain.DomainBase().Type != base {
		t.Fatal("owned identifier domain", domain, base)
	}
	for i, name := range names {
		column := source.Columns[i]
		if column.Name != name || column.Usage != domain.Usage() || !column.Nullable || !column.NullabilityKnown || column.Usage.Typmod != -1 || column.Usage.Collation.ID != 950 || column.DeclaredDimensions != 0 || column.OriginTable != 16263 || column.OriginAttribute != int16(i+1) || source.Attributes[i] != int32(i+1) {
			t.Fatal("installed identifier column", i, column)
		}
	}
}
