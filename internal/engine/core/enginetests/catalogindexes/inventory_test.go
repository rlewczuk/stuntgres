package catalogindexes_test

import (
	"context"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/sqltype"
)

// releaseCatalogIndexParents is the REL_18_6 set of catalogs that declare
// indexes (pinned PostgreSQL 18.6: 64 parents, including pg_statistic 2619).
var releaseCatalogIndexParents = []ids.OID{
	826, 1213, 1214, 1247, 1249, 1255, 1259, 1260, 1261, 1262, 1417, 1418, 2224, 2328, 2396, 2600,
	2601, 2602, 2603, 2604, 2605, 2606, 2607, 2608, 2609, 2610, 2611, 2612, 2613, 2615, 2616, 2617,
	2618, 2619, 2620, 2753, 2964, 2995, 3079, 3118, 3256, 3350, 3381, 3394, 3429, 3456, 3466, 3501,
	3541, 3576, 3592, 3596, 3600, 3601, 3602, 3603, 3764, 6000, 6100, 6102, 6104, 6106, 6237, 6243,
}

func relationAddress(oid ids.OID) ids.ObjectAddress {
	return ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: oid}
}

func TestCatalogIndexDefinitionsInventory(t *testing.T) {
	definitions, parents, shared := 0, map[ids.OID]bool{}, map[ids.OID]bool{}
	unique, primary, constraints := 0, 0, map[ids.OID]bool{}
	for d := range pgcatalog.CatalogIndexDefinitions() {
		definitions++
		parents[d.ParentOID] = true
		if d.Shared {
			shared[d.ParentOID] = true
		}
		if d.Primary && !d.Unique {
			t.Fatal("primary key without uniqueness", d.Name)
		}
		if d.Primary {
			primary++
		}
		oid := pgcatalog.CatalogIndexConstraintOID(d.IndexOID)
		if d.Unique {
			unique++
			if oid < 10116 || oid > 10306 || constraints[oid] {
				t.Fatal("constraint identity", d.Name, oid)
			}
			constraints[oid] = true
		} else if oid != 0 {
			t.Fatal("constraint for a nonunique index", d.Name, oid)
		}
		if got, ok := pgcatalog.CatalogIndexDefinitionFor(d.IndexOID); !ok || got.Name != d.Name {
			t.Fatal("lookup by index", d.Name)
		}
		if d.KeyCount() < 1 || d.KeyCount() > 4 {
			t.Fatal("key count", d.Name, d.KeyCount())
		}
	}
	if definitions != 123 || len(parents) != 63 || len(shared) != 11 || unique != 109 || primary != 61 || len(constraints) != 109 {
		t.Fatal("inventory", definitions, len(parents), len(shared), unique, primary, len(constraints))
	}
	// The release parents meet the registered producers: a registered parent
	// has declarations, an unregistered one (pg_statistic today) has none, so
	// a newly registered producer must be reconciled here.
	for _, oid := range releaseCatalogIndexParents {
		_, registered := pgcatalog.ProducerFor(oid)
		if registered != pgcatalog.HasCatalogIndexes(oid) {
			t.Fatal("release parent and producer registration disagree", oid, registered)
		}
		if !registered && oid != 2619 {
			t.Fatal("unregistered release parent", oid)
		}
	}
	for i := range pgcatalog.Specs {
		spec := &pgcatalog.Specs[i]
		has := pgcatalog.HasCatalogIndexes(spec.OID)
		if has && (spec.Virtual || spec.Namespace != ids.PGCatalogNamespaceOID) {
			t.Fatal("virtual or non-catalog parent", spec.Name)
		}
		if !spec.Virtual && spec.Namespace == ids.PGCatalogNamespaceOID && spec.Indexes != has {
			t.Fatal("relhasindex disagrees with the declarations", spec.Name, spec.Indexes, has)
		}
		if spec.Indexes != pgcatalog.CatalogHasIndexes(spec.OID) && !spec.Virtual {
			t.Fatal("spec flag disagrees with CatalogHasIndexes", spec.Name)
		}
	}
}

func TestCatalogIndexBootstrapDescriptors(t *testing.T) {
	e := engine.New()
	view := e.CatalogRead()
	indexes := 0
	for _, r := range view.Relations() {
		if catalog.IsCatalogIndex(r) {
			indexes++
		}
	}
	for range view.Indexes() {
		t.Fatal("a fresh engine walks no stored index")
	}
	if indexes != 123 {
		t.Fatal("declared index descriptors", indexes)
	}
	for d := range pgcatalog.CatalogIndexDefinitions() {
		index, ok := view.Relation(relationAddress(d.IndexOID))
		if !ok || !catalog.IsCatalogIndex(index) || index.Name() != d.Name || catalog.SharedRelation(index) != d.Shared {
			t.Fatal("index descriptor", d.Name)
		}
		parent, ok := view.Relation(relationAddress(d.ParentOID))
		if !ok || !catalog.IsCatalogIndexParent(parent) || !parent.History.HasIndexes || parent.Owner != index.Owner || catalog.SharedRelation(parent) != d.Shared {
			t.Fatal("parent descriptor", d.Name)
		}
		if address, ok := view.LookupName(ids.NameKey{ClassID: ids.RelationClassID, Namespace: index.Namespace(), Name: d.Name}); !ok || address != index.Address() {
			t.Fatal("index name binding", d.Name)
		}
		if index.EffectiveStorageLocator(view) != 0 {
			t.Fatal("declared index owns storage", d.Name)
		}
		found := false
		for _, c := range parent.Constraints.Unique {
			if c.Index == index.Address() {
				found = c.OID == pgcatalog.CatalogIndexConstraintOID(d.IndexOID) && c.Primary == d.Primary && c.Name == d.Name
			}
		}
		if found != d.Unique || d.Unique != (index.SQLIndex.Constraint != nil) {
			t.Fatal("backing constraint", d.Name)
		}
		for i := range d.KeyCount() {
			attribute, class := d.Key(i)
			slot := parent.IndexForAttribute(attribute)
			if slot < 0 || index.SQLIndex.Keys[i].Attribute != attribute || index.SQLIndex.Keys[i].Class.OID() != class.OID() ||
				index.Columns[i].Name != parent.Columns[slot].Name || index.Columns[i].Usage.Type != parent.Columns[slot].Usage.Type {
				t.Fatal("key column", d.Name, i)
			}
		}
	}
	// Engines share the immutable definition and own their key columns.
	other := engine.New().CatalogRead()
	mine, _ := view.Relation(relationAddress(2691))
	theirs, _ := other.Relation(relationAddress(2691))
	if mine == theirs || mine.SQLIndex != theirs.SQLIndex || &mine.Columns[0] == &theirs.Columns[0] ||
		mine.Columns[1].Usage.Type.ID() != sqltype.OidVector || mine.SQLIndex.Keys[1].Class.OID() != 10032 {
		t.Fatal("engine-owned key columns")
	}
	// The self-hosting catalogs list their own declared indexes.
	for _, q := range []struct {
		sql  string
		want int64
	}{
		{"SELECT count(*) FROM pg_class WHERE oid IN (2662,2663,3455) AND relkind='i'", 3},
		{"SELECT count(*) FROM pg_index WHERE indexrelid IN (2678,2679) AND indrelid=2610", 2},
		{"SELECT count(*) FROM pg_attribute WHERE attrelid=2662 AND attnum=1 AND attname='oid'", 1},
		{"SELECT count(*) FROM pg_depend WHERE classid=1259 AND objid IN (SELECT indexrelid FROM pg_index WHERE indexrelid<16384)", 0},
	} {
		r := enginetest.Run(t, e, q.sql)
		values := make([]sqltype.Value, 1)
		if present, err := r.Rows.Next(context.Background(), values); !present || err != nil {
			t.Fatal(q.sql, present, err)
		}
		if n, err := values[0].Integer(); err != nil || n != q.want {
			t.Fatal(q.sql, n, err)
		}
	}
}
