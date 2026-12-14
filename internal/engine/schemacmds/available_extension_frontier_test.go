package schemacmds_test

import (
	"errors"
	"fmt"
	"reflect"
	"testing"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// Exercise the real opener's lock-consumption boundary, not a copied projection:
// publication completes after the first source opens and before the next opens.
// All three choices of first occurrence must retain the statement's old frontier.
func TestAvailableExtensionsStatementFrontier(t *testing.T) {
	for _, first := range []ids.OID{12081, 12085, ids.ExtensionClassID} {
		t.Run(fmt.Sprint(first), func(t *testing.T) {
			e := engine.New()
			op, done := enginetest.RoleOperation(t, e, "postgres")
			defer done()
			publisher, release := enginetest.RoleOperation(t, e, "postgres")
			defer release()
			stage := extensionUnitStage(t, e, publisher)
			defer e.DiscardCatalogStage(stage)
			capture := func() *core.StatementScope {
				t.Helper()
				s := &core.StatementScope{Op: op, Owner: op.Session.Transactions}
				e.Mu.Lock()
				err := e.CaptureCommentSnapshotLocked(s)
				e.Mu.Unlock()
				if err != nil {
					t.Fatal(err)
				}
				return s
			}
			open := func(s *core.StatementScope, oid ids.OID) *exec.Source {
				t.Helper()
				d, ref := availableUnitSource(e, oid)
				e.Mu.Lock()
				source, err := core.EngineOpenRelationSourceAndUnlock(s, ref, e.RoleStore.Published.Root.Read(authorization.PrincipalRef{}).LookupRef("postgres"), plan.RowMark{}, nil, nil)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(source.Close)
				for _, row := range source.Anonymous {
					for i, value := range row {
						if value.Type() != d.Columns[i].Usage.Type {
							t.Fatal("source lost generation-owned type", oid, i)
						}
					}
				}
				return source
			}
			old := capture()
			before := old.Inquiry.CommentCatalog.State()
			sources := map[ids.OID]*exec.Source{first: open(old, first)}
			retained := make([][]sqltype.Value, len(sources[first].Anonymous))
			for i, row := range sources[first].Anonymous {
				retained[i] = append([]sqltype.Value(nil), row...)
			}
			// The opener returned with e.mu released, as in recursive input opening.
			// Complete an authentic peer publication in this exact gap, no sleeps.
			extensionUnitPublish(t, e, publisher, stage)
			fresh := capture()
			if fresh.Inquiry.CommentCatalog.State() == before || old.Inquiry.CommentCatalog.State() != before {
				t.Fatal("publication did not advance only the fresh statement frontier")
			}
			for _, oid := range []ids.OID{12081, 12085, ids.ExtensionClassID} {
				if oid != first {
					sources[oid] = open(old, oid)
				}
			}
			if !reflect.DeepEqual(retained, sources[first].Anonymous) {
				t.Fatal("publication mutated already-opened rows")
			}
			assertAvailable := func(source *exec.Source, oid ids.OID, installed bool) {
				t.Helper()
				var unaccentVersion any
				if installed {
					unaccentVersion = "1.1"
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
					"unaccent":           {"unaccent", "1.1", unaccentVersion, "text search dictionary that removes accents"},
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
					"plpgsql":            {"plpgsql", "1.0", "1.0", "PL/pgSQL procedural language"},
					"pgcrypto":           {"pgcrypto", "1.4", nil, "cryptographic functions"},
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
					expected["unaccent"] = []any{"unaccent", "1.1", installed, true, true, true, nil, nil, "text search dictionary that removes accents"}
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
						t.Fatal("inventory name", oid, err)
					}
					if oid == 12085 {
						version, versionErr := row[1].Text()
						if versionErr != nil {
							t.Fatal(versionErr)
						}
						name += "\x00" + version
					}
					want, ok := expected[name]
					if !ok || len(row) != len(want) {
						t.Fatal("unexpected or duplicate inventory row", oid, name, row)
					}
					delete(expected, name)
					for i, value := range row {
						if value.IsNull() {
							if want[i] != nil {
								t.Fatal("unexpected inventory NULL", oid, name, i, want[i])
							}
							continue
						}
						var got any
						if value.Type().ID() == sqltype.Bool {
							got, err = value.Boolean()
						} else if value.Type().ID() == sqltype.NameArray {
							got, err = value.NamesOutput()
						} else {
							got, err = value.Text()
						}
						if err != nil || got != want[i] {
							t.Fatal("inventory value", oid, name, i, got, want[i], err)
						}
					}
				}
				if len(expected) != 0 {
					t.Fatal("missing inventory rows", oid, expected)
				}
			}
			assertAvailable(sources[12081], 12081, false)
			assertAvailable(sources[12085], 12085, false)
			assertInstalledExtensionFrontier(t, sources[ids.ExtensionClassID], map[string]string{"plpgsql": "1.0"})
			for _, oid := range []ids.OID{12081, 12085, ids.ExtensionClassID} {
				source := open(fresh, oid)
				if oid != ids.ExtensionClassID {
					assertAvailable(source, oid, true)
					continue
				}
				assertInstalledExtensionFrontier(t, source, map[string]string{"plpgsql": "1.0", "unaccent": "1.1"})
			}
		})
	}
	t.Run("version_update", extensionVersionAvailableFrontier)
}

func extensionVersionAvailableFrontier(t *testing.T) {
	for _, first := range []ids.OID{12081, 12085, ids.ExtensionClassID} {
		t.Run(fmt.Sprint(first), func(t *testing.T) {
			e, publisher, ext := extensionVersionUnitInstalled(t, "1.1")
			op, done := enginetest.RoleOperation(t, e, "postgres")
			defer done()
			capture := func() *core.StatementScope {
				s := &core.StatementScope{Op: op, Owner: op.Session.Transactions}
				e.Mu.Lock()
				err := e.CaptureCommentSnapshotLocked(s)
				e.Mu.Unlock()
				if err != nil {
					t.Fatal(err)
				}
				return s
			}
			open := func(s *core.StatementScope, oid ids.OID) *exec.Source {
				_, ref := availableUnitSource(e, oid)
				e.Mu.Lock()
				source, err := core.EngineOpenRelationSourceAndUnlock(s, ref, e.RoleStore.Published.Root.Read(authorization.PrincipalRef{}).LookupRef("postgres"), plan.RowMark{}, nil, nil)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(source.Close)
				return source
			}
			old := capture()
			sources := map[ids.OID]*exec.Source{first: open(old, first)}
			retained := make([][]sqltype.Value, len(sources[first].Anonymous))
			for i, row := range sources[first].Anonymous {
				retained[i] = append([]sqltype.Value(nil), row...)
			}
			if err := extensionUnitExecute(t, e, publisher, extensionVersionUnitUpdate()); err != nil {
				t.Fatal(err)
			}
			fresh := capture()
			for _, oid := range []ids.OID{12081, 12085, ids.ExtensionClassID} {
				if oid != first {
					sources[oid] = open(old, oid)
				}
			}
			if !reflect.DeepEqual(retained, sources[first].Anonymous) || old.Inquiry.CommentCatalog.MustExtension(ext.Address()) != ext || fresh.Inquiry.CommentCatalog.MustExtension(ext.Address()).Version != "1.2" {
				t.Fatal("old frontier mutated during update")
			}
			assert := func(source *exec.Source, oid ids.OID, version string) {
				if oid == ids.ExtensionClassID {
					assertInstalledExtensionFrontier(t, source, map[string]string{"plpgsql": "1.0", "fuzzystrmatch": version})
					return
				}
				count := 0
				seen := map[string]bool{}
				for _, row := range source.Anonymous {
					name, err := row[0].Text()
					if err != nil {
						t.Fatal(err)
					}
					if name != "fuzzystrmatch" {
						continue
					}
					count++
					if oid == 12081 {
						def, _ := row[1].Text()
						installed, _ := row[2].Text()
						if def != "1.2" || installed != version {
							t.Fatal("default frontier", def, installed, version)
						}
					} else {
						v, _ := row[1].Text()
						installed, _ := row[2].Boolean()
						if (v != "1.1" && v != "1.2") || seen[v] || installed != (v == version) {
							t.Fatal("versions frontier", v, installed, version)
						}
						seen[v] = true
					}
				}
				want := 1
				if oid == 12085 {
					want = 2
				}
				if count != want {
					t.Fatal("frontier multiplicity", oid, count, want)
				}
			}
			for _, oid := range []ids.OID{12081, 12085, ids.ExtensionClassID} {
				assert(sources[oid], oid, "1.1")
				assert(open(fresh, oid), oid, "1.2")
			}
		})
	}
}

func assertInstalledExtensionFrontier(t *testing.T, source *exec.Source, expected map[string]string) {
	t.Helper()
	if source.Count() != len(expected) {
		t.Fatal("extension frontier count", source.Count(), len(expected))
	}
	for _, row := range source.Anonymous {
		name, nameErr := row[1].Text()
		version, versionErr := row[5].Text()
		want, ok := expected[name]
		if nameErr != nil || versionErr != nil || !ok || version != want {
			t.Fatal("installed extension frontier", name, version, want, nameErr, versionErr)
		}
		delete(expected, name)
	}
	if len(expected) != 0 {
		t.Fatal("missing installed extension frontier", expected)
	}
}

func extensionUnitExecute(t *testing.T, e *core.Engine, op *session.Operation, stmt parser.Statement) error {
	t.Helper()
	scope, err := e.StartStatement(op)
	if err != nil {
		return err
	}
	finished := false
	defer func() {
		// A malformed unit AST or an unexpected engine panic must not leave
		// statement admission held while roleOperation closes the session.
		// Preserve the panic; this defer only performs the normal scope unwind.
		if !finished {
			_ = scope.Finish(errors.New("stuntgres: extension unit statement unwound"))
		}
	}()
	_, err = scope.Execute(stmt, 0, nil)
	finished = true
	return scope.Finish(err)
}
