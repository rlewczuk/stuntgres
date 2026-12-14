package schemacmds_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/core/catalogrt"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/pgcatalog"
	"stuntgres/internal/sqltype"
)

func availableUnitSource(e *core.Engine, oid ids.OID) (*catalog.Relation, ids.ObjectRef) {
	a := ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: oid}
	return e.Catalog.State.MustRelation(a), e.Catalog.Domain.Ref(e.Catalog.State.Epoch(), a)
}

func TestAvailableExtensionsShapeAndOwnership(t *testing.T) {
	e, foreign := engine.New(), engine.New()
	for _, spec := range []struct {
		oid, row, array ids.OID
		names           []string
		ids             []sqltype.ID
		collations      []uint32
	}{
		{12081, 12083, 12082, []string{"name", "default_version", "installed_version", "comment"}, []sqltype.ID{19, 25, 25, 25}, []uint32{950, 100, 950, 100}},
		{12085, 12087, 12086, []string{"name", "version", "installed", "superuser", "trusted", "relocatable", "schema", "requires", "comment"}, []sqltype.ID{19, 25, 16, 16, 16, 16, 19, 1003, 25}, []uint32{950, 100, 0, 0, 0, 0, 950, 950, 100}},
	} {
		d, ref := availableUnitSource(e, spec.oid)
		owner := e.RoleStore.Published.Root.Read(authorization.PrincipalRef{}).LookupRef("postgres")
		if !d.VirtualView || d.RelationKind != catalog.CatalogRelation || d.Namespace().ObjectID != 11 || d.Owner != owner || d.RowType != sqltype.ID(spec.row) || len(d.Columns) != len(spec.names) || d.ColumnMeta.HighWater != int32(len(spec.names)) {
			t.Fatal("view identity", d)
		}
		if len(d.Security.ACL.Entries) != 1 || !d.Security.ACL.Explicit || !d.Security.ACL.Entries[0].Grantee.Public || d.Security.ACL.Entries[0].Grantor != owner || d.Security.ACL.Entries[0].Privileges != authorization.SelectPrivilege {
			t.Fatal("PUBLIC SELECT", d.Security.ACL)
		}
		for i, c := range d.Columns {
			owned, _ := e.CatalogRead().LookupType(spec.ids[i])
			if c.Name != spec.names[i] || c.Usage.Type != owned || c.Usage.Typmod != -1 || uint32(c.Usage.Collation.ID) != spec.collations[i] || !c.Nullable || !c.NullabilityKnown || c.OriginTable != uint32(spec.oid) || c.OriginAttribute != int16(i+1) || d.Attributes[i] != int32(i+1) || d.Index[c.Name] != i {
				t.Fatal("column", i, c)
			}
			invalid := *d
			invalid.Columns = append([]catalog.Column(nil), d.Columns...)
			invalid.Columns[i].Usage.Type, _ = foreign.CatalogRead().LookupType(spec.ids[i])
			if source, err := catalogrt.CaptureRows(pgcatalog.Input{Context: context.Background(), Catalog: e.CatalogRead(), Ref: ref, Source: &invalid, CatalogOwner: &e.Catalog.Owner, Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{})}, captureAvailableExtensions); err == nil || source != nil {
				t.Fatal("foreign generation accepted", i, source, err)
			}
		}
		if err := (core.RelationProvider).Validate(e.CatalogRead(), d); err != nil {
			t.Fatal(err)
		}
		row := e.Catalog.State.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: spec.row})
		array := e.Catalog.State.MustType(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: spec.array})
		ownedArray, ok := e.CatalogRead().LookupArray(row.SQLType)
		if !ok || ownedArray != array.SQLType || row.Array != sqltype.ID(spec.array) || array.SQLType.Element() != row.SQLType || row.OwningRelation != d.Address() || array.OwningRelation != d.Address() || row.Owner != owner || array.Owner != owner {
			t.Fatal("reciprocal ownership", row, array)
		}
		for _, width := range []int{0, len(d.Columns) - 1, len(d.Columns) + 1} {
			invalid := *d
			invalid.Columns = make([]catalog.Column, width)
			if source, err := catalogrt.CaptureRows(pgcatalog.Input{Context: context.Background(), Catalog: e.CatalogRead(), Ref: ref, Source: &invalid, CatalogOwner: &e.Catalog.Owner, Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{})}, captureAvailableExtensions); err == nil || source != nil {
				t.Fatal("malformed width accepted", width, source, err)
			}
		}
	}
}

func availableUnitExpected(t *testing.T, e *core.Engine, catalog catalog.Read, version any, installed bool) {
	t.Helper()
	comment := "text search dictionary that removes accents"
	for _, oid := range []ids.OID{12081, 12085} {
		d, ref := availableUnitSource(e, oid)
		source, err := catalogrt.CaptureRows(pgcatalog.Input{Context: context.Background(), Catalog: catalog, Ref: ref, Source: d, CatalogOwner: &e.Catalog.Owner, Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{})}, captureAvailableExtensions)
		if err != nil || source == nil || source.Ref != ref {
			t.Fatal("capture", source, err)
		}
		expected := map[string][]any{
			"autoinc":            {"autoinc", "1.0", nil, "functions for autoincrementing fields"},
			"amcheck":            {"amcheck", "1.5", nil, "functions for verifying relation integrity"},
			"bloom":              {"bloom", "1.0", nil, "bloom access method - signature file based index"},
			"btree_gin":          {"btree_gin", "1.3", nil, "support for indexing common datatypes in GIN"},
			"btree_gist":         {"btree_gist", "1.8", nil, "support for indexing common datatypes in GiST"},
			"citext":             {"citext", "1.8", nil, "data type for case-insensitive character strings"},
			"cube":               {"cube", "1.5", nil, "data type for multidimensional cubes"},
			"dblink":             {"dblink", "1.2", nil, "connect to other PostgreSQL databases from within a database"},
			"dict_int":           {"dict_int", "1.0", nil, "text search dictionary template for integers"},
			"dict_xsyn":          {"dict_xsyn", "1.0", nil, "text search dictionary template for extended synonym processing"},
			"earthdistance":      {"earthdistance", "1.2", nil, "calculate great-circle distances on the surface of the Earth"},
			"file_fdw":           {"file_fdw", "1.0", nil, "foreign-data wrapper for flat file access"},
			"postgres_fdw":       {"postgres_fdw", "1.2", nil, "foreign-data wrapper for remote PostgreSQL servers"},
			"hstore":             {"hstore", "1.8", nil, "data type for storing sets of (key, value) pairs"},
			"unaccent":           {"unaccent", "1.1", version, comment},
			"intarray":           {"intarray", "1.5", nil, "functions, operators, and index support for 1-D arrays of integers"},
			"intagg":             {"intagg", "1.1", nil, "integer aggregator and enumerator (obsolete)"},
			"insert_username":    {"insert_username", "1.0", nil, "functions for tracking who changed a table"},
			"isn":                {"isn", "1.3", nil, "data types for international product numbering standards"},
			"lo":                 {"lo", "1.2", nil, "Large Object maintenance"},
			"ltree":              {"ltree", "1.3", nil, "data type for hierarchical tree-like structures"},
			"moddatetime":        {"moddatetime", "1.0", nil, "functions for tracking last modification time"},
			"pageinspect":        {"pageinspect", "1.13", nil, "inspect the contents of database pages at a low level"},
			"pg_buffercache":     {"pg_buffercache", "1.6", nil, "examine the shared buffer cache"},
			"pg_freespacemap":    {"pg_freespacemap", "1.3", nil, "examine the free space map (FSM)"},
			"pg_prewarm":         {"pg_prewarm", "1.2", nil, "prewarm relation data"},
			"pg_stat_statements": {"pg_stat_statements", "1.12", nil, "track planning and execution statistics of all SQL statements executed"},
			"pg_surgery":         {"pg_surgery", "1.0", nil, "extension to perform surgery on a damaged relation"},
			"pg_visibility":      {"pg_visibility", "1.2", nil, "examine the visibility map (VM) and page-level visibility info"},
			"pg_trgm":            {"pg_trgm", "1.6", nil, "text similarity measurement and index searching based on trigrams"},
			"pgstattuple":        {"pgstattuple", "1.5", nil, "show tuple-level statistics"},
			"seg":                {"seg", "1.4", nil, "data type for representing line segments or floating-point intervals"},
			"tablefunc":          {"tablefunc", "1.0", nil, "functions that manipulate whole tables, including crosstab"},
			"tcn":                {"tcn", "1.0", nil, "Triggered change notifications"},
			"pgrowlocks":         {"pgrowlocks", "1.2", nil, "show row-level locking information"},
			"refint":             {"refint", "1.0", nil, "functions for implementing referential integrity (obsolete)"},
			"fuzzystrmatch":      {"fuzzystrmatch", "1.2", nil, "determine similarities and distance between strings"},
			"pgcrypto":           {"pgcrypto", "1.4", nil, "cryptographic functions"},
			"plpgsql":            {"plpgsql", "1.0", "1.0", "PL/pgSQL procedural language"},
			"uuid-ossp":          {"uuid-ossp", "1.1", nil, "generate universally unique identifiers (UUIDs)"},
			"sslinfo":            {"sslinfo", "1.2", nil, "information about SSL certificates"},
			"xml2":               {"xml2", "1.2", nil, "XPath querying and XSLT"},
			"tsm_system_rows":    {"tsm_system_rows", "1.0", nil, "TABLESAMPLE method which accepts number of rows as a limit"},
			"tsm_system_time":    {"tsm_system_time", "1.0", nil, "TABLESAMPLE method which accepts time in milliseconds as a limit"},
			"vector":             {"vector", "0.8.7", nil, "vector data type and ivfflat and hnsw access methods"},
		}
		if oid == 12085 {
			expected["autoinc"] = []any{"autoinc", "1.0", false, true, false, true, nil, nil, "functions for autoincrementing fields"}
			expected["amcheck"] = []any{"amcheck", "1.5", false, true, false, true, nil, nil, "functions for verifying relation integrity"}
			expected["bloom"] = []any{"bloom", "1.0", false, true, false, true, nil, nil, "bloom access method - signature file based index"}
			expected["btree_gin"] = []any{"btree_gin", "1.3", false, true, true, true, nil, nil, "support for indexing common datatypes in GIN"}
			expected["btree_gist"] = []any{"btree_gist", "1.8", false, true, true, true, nil, nil, "support for indexing common datatypes in GiST"}
			expected["citext"] = []any{"citext", "1.8", false, true, true, true, nil, nil, "data type for case-insensitive character strings"}
			expected["cube"] = []any{"cube", "1.5", false, true, true, true, nil, nil, "data type for multidimensional cubes"}
			expected["dblink"] = []any{"dblink", "1.2", false, true, false, true, nil, nil, "connect to other PostgreSQL databases from within a database"}
			expected["dict_int"] = []any{"dict_int", "1.0", false, true, true, true, nil, nil, "text search dictionary template for integers"}
			expected["dict_xsyn"] = []any{"dict_xsyn", "1.0", false, true, false, true, nil, nil, "text search dictionary template for extended synonym processing"}
			expected["earthdistance"] = []any{"earthdistance", "1.2", false, true, false, true, nil, "{cube}", "calculate great-circle distances on the surface of the Earth"}
			expected["file_fdw"] = []any{"file_fdw", "1.0", false, true, false, true, nil, nil, "foreign-data wrapper for flat file access"}
			expected["postgres_fdw"] = []any{"postgres_fdw", "1.2", false, true, false, true, nil, nil, "foreign-data wrapper for remote PostgreSQL servers"}
			expected["hstore"] = []any{"hstore", "1.8", false, true, true, true, nil, nil, "data type for storing sets of (key, value) pairs"}
			expected["unaccent"] = []any{"unaccent", "1.1", installed, true, true, true, nil, nil, comment}
			expected["intarray"] = []any{"intarray", "1.5", false, true, true, true, nil, nil, "functions, operators, and index support for 1-D arrays of integers"}
			expected["intagg"] = []any{"intagg", "1.1", false, true, false, true, nil, nil, "integer aggregator and enumerator (obsolete)"}
			expected["insert_username"] = []any{"insert_username", "1.0", false, true, false, true, nil, nil, "functions for tracking who changed a table"}
			expected["isn"] = []any{"isn", "1.3", false, true, true, true, nil, nil, "data types for international product numbering standards"}
			expected["lo"] = []any{"lo", "1.2", false, true, true, true, nil, nil, "Large Object maintenance"}
			expected["ltree"] = []any{"ltree", "1.3", false, true, true, true, nil, nil, "data type for hierarchical tree-like structures"}
			expected["moddatetime"] = []any{"moddatetime", "1.0", false, true, false, true, nil, nil, "functions for tracking last modification time"}
			expected["pageinspect"] = []any{"pageinspect", "1.13", false, true, false, true, nil, nil, "inspect the contents of database pages at a low level"}
			expected["pg_buffercache"] = []any{"pg_buffercache", "1.6", false, true, false, true, nil, nil, "examine the shared buffer cache"}
			expected["pg_freespacemap"] = []any{"pg_freespacemap", "1.3", false, true, false, true, nil, nil, "examine the free space map (FSM)"}
			expected["pg_prewarm"] = []any{"pg_prewarm", "1.2", false, true, false, true, nil, nil, "prewarm relation data"}
			expected["pg_stat_statements"] = []any{"pg_stat_statements", "1.12", false, true, false, true, nil, nil, "track planning and execution statistics of all SQL statements executed"}
			expected["pg_visibility"] = []any{"pg_visibility", "1.2", false, true, false, true, nil, nil, "examine the visibility map (VM) and page-level visibility info"}
			expected["pg_surgery"] = []any{"pg_surgery", "1.0", false, true, false, true, nil, nil, "extension to perform surgery on a damaged relation"}
			expected["pg_trgm"] = []any{"pg_trgm", "1.6", false, true, true, true, nil, nil, "text similarity measurement and index searching based on trigrams"}
			expected["pgstattuple"] = []any{"pgstattuple", "1.5", false, true, false, true, nil, nil, "show tuple-level statistics"}
			expected["seg"] = []any{"seg", "1.4", false, true, true, true, nil, nil, "data type for representing line segments or floating-point intervals"}
			expected["tablefunc"] = []any{"tablefunc", "1.0", false, true, true, true, nil, nil, "functions that manipulate whole tables, including crosstab"}
			expected["tcn"] = []any{"tcn", "1.0", false, true, true, true, nil, nil, "Triggered change notifications"}
			expected["pgrowlocks"] = []any{"pgrowlocks", "1.2", false, true, false, true, nil, nil, "show row-level locking information"}
			expected["refint"] = []any{"refint", "1.0", false, true, false, true, nil, nil, "functions for implementing referential integrity (obsolete)"}
			expected["fuzzystrmatch"] = []any{"fuzzystrmatch", "1.2", false, true, true, true, nil, nil, "determine similarities and distance between strings"}
			expected["pgcrypto"] = []any{"pgcrypto", "1.4", false, true, true, true, nil, nil, "cryptographic functions"}
			expected["plpgsql"] = []any{"plpgsql", "1.0", true, true, true, false, "pg_catalog", nil, "PL/pgSQL procedural language"}
			expected["uuid-ossp"] = []any{"uuid-ossp", "1.1", false, true, true, true, nil, nil, "generate universally unique identifiers (UUIDs)"}
			expected["sslinfo"] = []any{"sslinfo", "1.2", false, true, false, true, nil, nil, "information about SSL certificates"}
			expected["xml2"] = []any{"xml2", "1.2", false, true, false, false, nil, nil, "XPath querying and XSLT"}
			expected["tsm_system_rows"] = []any{"tsm_system_rows", "1.0", false, true, true, true, nil, nil, "TABLESAMPLE method which accepts number of rows as a limit"}
			expected["tsm_system_time"] = []any{"tsm_system_time", "1.0", false, true, true, true, nil, nil, "TABLESAMPLE method which accepts time in milliseconds as a limit"}
			expected["vector"] = []any{"vector", "0.8.7", false, true, false, true, nil, nil, "vector data type and ivfflat and hnsw access methods"}
			versions := make(map[string][]any, len(expected)+1)
			for name, row := range expected {
				versions[name+"\x00"+row[1].(string)] = row
			}
			expected = versions
			expected["fuzzystrmatch\x001.1"] = []any{"fuzzystrmatch", "1.1", false, true, true, true, nil, nil, "determine similarities and distance between strings"}
		}
		for _, row := range source.Anonymous {
			name, err := row[0].Text()
			if err != nil {
				t.Fatal(err)
			}
			if oid == 12085 {
				version, versionErr := row[1].Text()
				if versionErr != nil {
					t.Fatal(versionErr)
				}
				name += "\x00" + version
			}
			want, ok := expected[name]
			if !ok {
				t.Fatal("unexpected registry row", name)
			}
			delete(expected, name)
			for i, v := range row {
				if v.IsNull() {
					if want[i] != nil {
						t.Fatal("unexpected NULL", name, i)
					}
					continue
				}
				var got any
				if d.Columns[i].Usage.Type.ID() == sqltype.Bool {
					got, err = v.Boolean()
				} else if d.Columns[i].Usage.Type.ID() == sqltype.NameArray {
					got, err = v.NamesOutput()
				} else {
					got, err = v.Text()
				}
				if err != nil || got != want[i] {
					t.Fatal("value", name, i, got, want[i], err)
				}
			}
		}
		if len(expected) != 0 {
			t.Fatal("missing registry rows", expected)
		}
	}
}

func TestAvailableExtensionsProjection(t *testing.T) {
	e := engine.New()
	availableUnitExpected(t, e, e.CatalogRead(), nil, false)
	op, done := enginetest.RoleOperation(t, e, "postgres")
	defer done()
	extensionUnitPublish(t, e, op, extensionUnitStage(t, e, op))
	availableUnitExpected(t, e, e.CatalogRead(), "1.1", true)
	// Authentic installed descriptor, privately copied with only its version
	// changed for projection. It is never validated/published as installation.
	state := *e.Catalog.State
	address := state.NameAddress(ids.NameKey{ClassID: ids.ExtensionClassID, Name: "unaccent"})
	ext := *state.MustExtension(address)
	ext.Version = "available-unknown"
	state.SetDescriptor(address, &ext)
	availableUnitExpected(t, e, e.Catalog.Read(&state), "available-unknown", false)
	// A private installed descriptor with no registered package is not a row.
	unavailable := ext
	unavailable.ObjectAddress.ObjectID++
	unavailable.ObjectName = "unavailable-component-fixture"
	state.SetDescriptor(unavailable.Address(), &unavailable)
	state.BindName(ids.NameKey{ClassID: ids.ExtensionClassID, Name: unavailable.Name()}, unavailable.Address())
	availableUnitExpected(t, e, e.Catalog.Read(&state), "available-unknown", false)
}

// A real cancellation is triggered at the next capture context checkpoint,
// deterministically, without goroutine timing or an oversized registry fixture.
type availableCancelContext struct {
	context.Context
	cancel context.CancelFunc
	checks int
}

func (c *availableCancelContext) Err() error {
	c.checks++
	if c.checks == 2 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestAvailableExtensionsCapture(t *testing.T) {
	e := engine.New()
	d, ref := availableUnitSource(e, 12081)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if source, err := catalogrt.CaptureRows(pgcatalog.Input{Context: ctx, Catalog: e.CatalogRead(), Ref: ref, Source: d, CatalogOwner: &e.Catalog.Owner, Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{})}, captureAvailableExtensions); source != nil || !errors.Is(err, context.Canceled) {
		t.Fatal("pre-cancellation", source, err)
	}
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	during := &availableCancelContext{Context: ctx, cancel: cancel}
	if source, err := catalogrt.CaptureRows(pgcatalog.Input{Context: during, Catalog: e.CatalogRead(), Ref: ref, Source: d, CatalogOwner: &e.Catalog.Owner, Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{})}, captureAvailableExtensions); source != nil || !errors.Is(err, context.Canceled) || during.checks != 2 {
		t.Fatal("iteration cancellation", source, err)
	}
	op, done := enginetest.RoleOperation(t, e, "postgres")
	extensionUnitPublish(t, e, op, extensionUnitStage(t, e, op))
	done()
	old, err := catalogrt.CaptureRows(pgcatalog.Input{Context: context.Background(), Catalog: e.CatalogRead(), Ref: ref, Source: d, CatalogOwner: &e.Catalog.Owner, Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{})}, captureAvailableExtensions)
	if err != nil {
		t.Fatal(err)
	}
	var installedRow []sqltype.Value
	for _, row := range old.Anonymous {
		if name, err := row[0].Text(); err == nil && name == "unaccent" {
			installedRow = row
		}
	}
	if installedRow == nil {
		t.Fatal("missing installed unaccent registry row")
	}
	values := append([]sqltype.Value(nil), installedRow...)
	columns := append([]catalog.Column(nil), d.Columns...)
	if err := engine.Reset(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	availableUnitExpected(t, e, e.CatalogRead(), nil, false)
	fresh, _ := availableUnitSource(e, 12081)
	if fresh.Columns[0].Usage.Type == d.Columns[0].Usage.Type || !reflect.DeepEqual(values, installedRow) || !reflect.DeepEqual(columns, d.Columns) {
		t.Fatal("retained generation mutated")
	}
	if version, err := installedRow[2].Text(); err != nil || version != "1.1" {
		t.Fatal("retained installed state", version, err)
	}
	if source, err := catalogrt.CaptureRows(pgcatalog.Input{Context: context.Background(), Catalog: e.CatalogRead(), Ref: ref, Source: d, CatalogOwner: &e.Catalog.Owner, Runtime: core.NewCatalogRuntime(core.CatalogRuntimeFields{})}, captureAvailableExtensions); source != nil || err == nil {
		t.Fatal("old generation admitted", source, err)
	}
}
