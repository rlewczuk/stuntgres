package reference_test

import (
	"database/sql"
	"stuntgres/reference/fixture"
	"testing"
)

func TestReferenceAvailableExtensionsFiltering(t *testing.T) {
	availableExtensionsCase(t, func(t *testing.T, p *fixture.Pair, c *sql.Conn, r *fixture.Recorder, pg bool) {
		a, err := c.PrepareContext(p.Ctx, "SELECT * FROM pg_available_extensions WHERE name=$1")
		if err != nil {
			t.Fatal(err)
		}
		defer a.Close()
		v, err := c.PrepareContext(p.Ctx, "SELECT * FROM pg_available_extension_versions WHERE name=$1 AND version=$2")
		if err != nil {
			t.Fatal(err)
		}
		defer v.Close()
		// Released file_fdw.control: version1.0, superuser-required/untrusted,
		// relocatable, no fixed schema or prerequisites; availability is not install.
		fileAvailable := [][]any{{"file_fdw", "1.0", nil, "foreign-data wrapper for flat file access"}}
		fileVersions := [][]any{{"file_fdw", "1.0", false, true, false, true, nil, nil, "foreign-data wrapper for flat file access"}}
		postgresAvailable := [][]any{{"postgres_fdw", "1.2", nil, "foreign-data wrapper for remote PostgreSQL servers"}}
		postgresVersions := [][]any{{"postgres_fdw", "1.2", false, true, false, true, nil, nil, "foreign-data wrapper for remote PostgreSQL servers"}}
		for _, installed := range []bool{false, true} {
			var installedVersion any
			if installed {
				fixture.RunStep(t, p.Ctx, c, r, fixture.Exec("CREATE EXTENSION unaccent", 0))
				installedVersion = "1.1"
			}
			for _, name := range []any{"unaccent", "available_absent", nil} {
				want := [][]any{}
				if name == "unaccent" {
					want = availableExtensionsRow(installedVersion)
				}
				availableExtensionsHeld(t, p, a, false, pg, want, name)
				availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extensions WHERE name=$1", false, want, pg, name))
			}
			for _, version := range []any{"1.1", "1.0", "available-unknown", nil} {
				want := [][]any{}
				if version == "1.1" {
					want = availableVersionsRow(installed)
				}
				availableExtensionsHeld(t, p, v, true, pg, want, "unaccent", version)
				availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extension_versions WHERE name=$1 AND version=$2", true, want, pg, "unaccent", version))
			}
			wantNull := availableExtensionsRow(nil)
			if installed {
				wantNull = [][]any{}
			}
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extensions WHERE name='unaccent' AND installed_version IS NULL", false, wantNull, pg))
			for _, state := range []bool{false, true} {
				want := [][]any{}
				if state == installed {
					want = availableVersionsRow(installed)
				}
				availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extension_versions WHERE name='unaccent' AND installed=$1", true, want, pg, state))
			}
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extension_versions WHERE name='unaccent' AND installed=$1", true, [][]any{}, pg, nil))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extensions WHERE name='lo'", false, [][]any{{"lo", "1.2", nil, "Large Object maintenance"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extension_versions WHERE name='lo' AND version='1.2'", true, [][]any{{"lo", "1.2", false, true, true, true, nil, nil, "Large Object maintenance"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extensions WHERE name='hstore'", false, [][]any{{"hstore", "1.8", nil, "data type for storing sets of (key, value) pairs"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extension_versions WHERE name='hstore' AND version='1.8'", true, [][]any{{"hstore", "1.8", false, true, true, true, nil, nil, "data type for storing sets of (key, value) pairs"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extensions WHERE name='seg'", false, [][]any{{"seg", "1.4", nil, "data type for representing line segments or floating-point intervals"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extension_versions WHERE name='seg' AND version='1.4'", true, [][]any{{"seg", "1.4", false, true, true, true, nil, nil, "data type for representing line segments or floating-point intervals"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extensions WHERE name='tablefunc'", false, [][]any{{"tablefunc", "1.0", nil, "functions that manipulate whole tables, including crosstab"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extension_versions WHERE name='tablefunc' AND version='1.0'", true, [][]any{{"tablefunc", "1.0", false, true, true, true, nil, nil, "functions that manipulate whole tables, including crosstab"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extensions WHERE name='tcn'", false, [][]any{{"tcn", "1.0", nil, "Triggered change notifications"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extension_versions WHERE name='tcn' AND version='1.0'", true, [][]any{{"tcn", "1.0", false, true, true, true, nil, nil, "Triggered change notifications"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extensions WHERE name='pg_stat_statements'", false, [][]any{{"pg_stat_statements", "1.12", nil, "track planning and execution statistics of all SQL statements executed"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extension_versions WHERE name='pg_stat_statements' AND version='1.12'", true, [][]any{{"pg_stat_statements", "1.12", false, true, false, true, nil, nil, "track planning and execution statistics of all SQL statements executed"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extensions WHERE name='plpgsql'", false, [][]any{{"plpgsql", "1.0", "1.0", "PL/pgSQL procedural language"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extension_versions WHERE name='plpgsql' AND version='1.0'", true, [][]any{{"plpgsql", "1.0", true, true, true, false, "pg_catalog", nil, "PL/pgSQL procedural language"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extensions WHERE name='moddatetime'", false, [][]any{{"moddatetime", "1.0", nil, "functions for tracking last modification time"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extension_versions WHERE name='moddatetime' AND version='1.0'", true, [][]any{{"moddatetime", "1.0", false, true, false, true, nil, nil, "functions for tracking last modification time"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extensions WHERE name='bloom'", false, [][]any{{"bloom", "1.0", nil, "bloom access method - signature file based index"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extension_versions WHERE name='bloom' AND version='1.0'", true, [][]any{{"bloom", "1.0", false, true, false, true, nil, nil, "bloom access method - signature file based index"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extensions WHERE name='btree_gin'", false, [][]any{{"btree_gin", "1.3", nil, "support for indexing common datatypes in GIN"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extension_versions WHERE name='btree_gin' AND version='1.3'", true, [][]any{{"btree_gin", "1.3", false, true, true, true, nil, nil, "support for indexing common datatypes in GIN"}}, pg))
			availableExtensionsHeld(t, p, a, false, pg, [][]any{{"btree_gin", "1.3", nil, "support for indexing common datatypes in GIN"}}, "btree_gin")
			availableExtensionsHeld(t, p, v, true, pg, [][]any{{"btree_gin", "1.3", false, true, true, true, nil, nil, "support for indexing common datatypes in GIN"}}, "btree_gin", "1.3")
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extensions WHERE name='btree_gist'", false, [][]any{{"btree_gist", "1.8", nil, "support for indexing common datatypes in GiST"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extension_versions WHERE name='btree_gist' AND version='1.8'", true, [][]any{{"btree_gist", "1.8", false, true, true, true, nil, nil, "support for indexing common datatypes in GiST"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extensions WHERE name='file_fdw'", false, fileAvailable, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extension_versions WHERE name='file_fdw' AND version='1.0'", true, fileVersions, pg))
			availableExtensionsHeld(t, p, a, false, pg, fileAvailable, "file_fdw")
			availableExtensionsHeld(t, p, v, true, pg, fileVersions, "file_fdw", "1.0")
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extensions WHERE name='postgres_fdw'", false, postgresAvailable, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extension_versions WHERE name='postgres_fdw' AND version='1.2'", true, postgresVersions, pg))
			availableExtensionsHeld(t, p, a, false, pg, postgresAvailable, "postgres_fdw")
			availableExtensionsHeld(t, p, v, true, pg, postgresVersions, "postgres_fdw", "1.2")
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extensions WHERE name='dblink'", false, [][]any{{"dblink", "1.2", nil, "connect to other PostgreSQL databases from within a database"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extension_versions WHERE name='dblink' AND version='1.2'", true, [][]any{{"dblink", "1.2", false, true, false, true, nil, nil, "connect to other PostgreSQL databases from within a database"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extensions WHERE name='pg_freespacemap'", false, [][]any{{"pg_freespacemap", "1.3", nil, "examine the free space map (FSM)"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extension_versions WHERE name='pg_freespacemap' AND version='1.3'", true, [][]any{{"pg_freespacemap", "1.3", false, true, false, true, nil, nil, "examine the free space map (FSM)"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extensions WHERE name='pg_prewarm'", false, [][]any{{"pg_prewarm", "1.2", nil, "prewarm relation data"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extension_versions WHERE name='pg_prewarm' AND version='1.2'", true, [][]any{{"pg_prewarm", "1.2", false, true, false, true, nil, nil, "prewarm relation data"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extensions WHERE name='tsm_system_rows'", false, [][]any{{"tsm_system_rows", "1.0", nil, "TABLESAMPLE method which accepts number of rows as a limit"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extension_versions WHERE name='tsm_system_rows' AND version='1.0'", true, [][]any{{"tsm_system_rows", "1.0", false, true, true, true, nil, nil, "TABLESAMPLE method which accepts number of rows as a limit"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extensions WHERE name='pg_surgery'", false, [][]any{{"pg_surgery", "1.0", nil, "extension to perform surgery on a damaged relation"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extension_versions WHERE name='pg_surgery' AND version='1.0'", true, [][]any{{"pg_surgery", "1.0", false, true, false, true, nil, nil, "extension to perform surgery on a damaged relation"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extensions WHERE name='pg_buffercache'", false, [][]any{{"pg_buffercache", "1.6", nil, "examine the shared buffer cache"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extension_versions WHERE name='pg_buffercache' AND version='1.6'", true, [][]any{{"pg_buffercache", "1.6", false, true, false, true, nil, nil, "examine the shared buffer cache"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extensions WHERE name='tsm_system_time'", false, [][]any{{"tsm_system_time", "1.0", nil, "TABLESAMPLE method which accepts time in milliseconds as a limit"}}, pg))
			availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extension_versions WHERE name='tsm_system_time' AND version='1.0'", true, [][]any{{"tsm_system_time", "1.0", false, true, true, true, nil, nil, "TABLESAMPLE method which accepts time in milliseconds as a limit"}}, pg))
			if !pg {
				// Native availability is its embedded registry, including the genuine
				// installed bootstrap plpgsql extension.
				wantAvailable := append([][]any{{"fuzzystrmatch", "1.2", nil, "determine similarities and distance between strings"}, {"intagg", "1.1", nil, "integer aggregator and enumerator (obsolete)"}, {"intarray", "1.5", nil, "functions, operators, and index support for 1-D arrays of integers"}, {"pgcrypto", "1.4", nil, "cryptographic functions"}, {"pgrowlocks", "1.2", nil, "show row-level locking information"}}, availableExtensionsRow(installedVersion)...)
				wantVersions := append([][]any{{"fuzzystrmatch", "1.2", false, true, true, true, nil, nil, "determine similarities and distance between strings"}, {"intagg", "1.1", false, true, false, true, nil, nil, "integer aggregator and enumerator (obsolete)"}, {"intarray", "1.5", false, true, true, true, nil, nil, "functions, operators, and index support for 1-D arrays of integers"}, {"pgcrypto", "1.4", false, true, true, true, nil, nil, "cryptographic functions"}, {"pgrowlocks", "1.2", false, true, false, true, nil, nil, "show row-level locking information"}}, availableVersionsRow(installed)...)
				wantAvailable = append(wantAvailable[:3:3], append([][]any{{"isn", "1.3", nil, "data types for international product numbering standards"}}, wantAvailable[3:]...)...)
				wantVersions = append(wantVersions[:3:3], append([][]any{{"isn", "1.3", false, true, true, true, nil, nil, "data types for international product numbering standards"}}, wantVersions[3:]...)...)
				wantAvailable = append(wantAvailable[:4:4], append([][]any{{"lo", "1.2", nil, "Large Object maintenance"}}, wantAvailable[4:]...)...)
				wantVersions = append(wantVersions[:4:4], append([][]any{{"lo", "1.2", false, true, true, true, nil, nil, "Large Object maintenance"}}, wantVersions[4:]...)...)
				wantVersions = append([][]any{{"fuzzystrmatch", "1.1", false, true, true, true, nil, nil, "determine similarities and distance between strings"}}, wantVersions...)
				wantAvailable = append([][]any{{"earthdistance", "1.2", nil, "calculate great-circle distances on the surface of the Earth"}}, wantAvailable...)
				wantVersions = append([][]any{{"earthdistance", "1.2", false, true, false, true, nil, "{cube}", "calculate great-circle distances on the surface of the Earth"}}, wantVersions...)
				wantAvailable = append([][]any{{"cube", "1.5", nil, "data type for multidimensional cubes"}}, wantAvailable...)
				wantVersions = append([][]any{{"cube", "1.5", false, true, true, true, nil, nil, "data type for multidimensional cubes"}}, wantVersions...)
				wantAvailable = append([][]any{{"citext", "1.8", nil, "data type for case-insensitive character strings"}}, wantAvailable...)
				wantVersions = append([][]any{{"citext", "1.8", false, true, true, true, nil, nil, "data type for case-insensitive character strings"}}, wantVersions...)
				wantAvailable = append(wantAvailable, []any{"uuid-ossp", "1.1", nil, "generate universally unique identifiers (UUIDs)"})
				wantVersions = append(wantVersions, []any{"uuid-ossp", "1.1", false, true, true, true, nil, nil, "generate universally unique identifiers (UUIDs)"})
				wantAvailable = append([][]any{{"amcheck", "1.5", nil, "functions for verifying relation integrity"}}, wantAvailable...)
				wantVersions = append([][]any{{"amcheck", "1.5", false, true, false, true, nil, nil, "functions for verifying relation integrity"}}, wantVersions...)
				wantAvailable = append(wantAvailable[:5:5], append([][]any{{"hstore", "1.8", nil, "data type for storing sets of (key, value) pairs"}}, wantAvailable[5:]...)...)
				wantVersions = append(wantVersions[:6:6], append([][]any{{"hstore", "1.8", false, true, true, true, nil, nil, "data type for storing sets of (key, value) pairs"}}, wantVersions[6:]...)...)
				wantAvailable = append(wantAvailable[:10:10], append([][]any{{"ltree", "1.3", nil, "data type for hierarchical tree-like structures"}}, wantAvailable[10:]...)...)
				wantVersions = append(wantVersions[:11:11], append([][]any{{"ltree", "1.3", false, true, true, true, nil, nil, "data type for hierarchical tree-like structures"}}, wantVersions[11:]...)...)
				wantAvailable = append(wantAvailable[:13:13], append([][]any{{"seg", "1.4", nil, "data type for representing line segments or floating-point intervals"}}, wantAvailable[13:]...)...)
				wantVersions = append(wantVersions[:14:14], append([][]any{{"seg", "1.4", false, true, true, true, nil, nil, "data type for representing line segments or floating-point intervals"}}, wantVersions[14:]...)...)
				wantAvailable = append(wantAvailable[:14:14], append([][]any{{"tablefunc", "1.0", nil, "functions that manipulate whole tables, including crosstab"}}, wantAvailable[14:]...)...)
				wantVersions = append(wantVersions[:15:15], append([][]any{{"tablefunc", "1.0", false, true, true, true, nil, nil, "functions that manipulate whole tables, including crosstab"}}, wantVersions[15:]...)...)
				wantAvailable = append(wantAvailable[:11:11], append([][]any{{"pageinspect", "1.13", nil, "inspect the contents of database pages at a low level"}}, wantAvailable[11:]...)...)
				wantVersions = append(wantVersions[:12:12], append([][]any{{"pageinspect", "1.13", false, true, false, true, nil, nil, "inspect the contents of database pages at a low level"}}, wantVersions[12:]...)...)
				wantAvailable = append(wantAvailable, []any{"plpgsql", "1.0", "1.0", "PL/pgSQL procedural language"})
				wantVersions = append(wantVersions, []any{"plpgsql", "1.0", true, true, true, false, "pg_catalog", nil, "PL/pgSQL procedural language"})
				wantAvailable = append(wantAvailable, []any{"tcn", "1.0", nil, "Triggered change notifications"})
				wantVersions = append(wantVersions, []any{"tcn", "1.0", false, true, true, true, nil, nil, "Triggered change notifications"})
				wantAvailable = append(wantAvailable, []any{"refint", "1.0", nil, "functions for implementing referential integrity (obsolete)"})
				wantVersions = append(wantVersions, []any{"refint", "1.0", false, true, false, true, nil, nil, "functions for implementing referential integrity (obsolete)"})
				wantAvailable = append(wantAvailable, []any{"autoinc", "1.0", nil, "functions for autoincrementing fields"})
				wantVersions = append(wantVersions, []any{"autoinc", "1.0", false, true, false, true, nil, nil, "functions for autoincrementing fields"})
				wantAvailable = append(wantAvailable, []any{"insert_username", "1.0", nil, "functions for tracking who changed a table"})
				wantVersions = append(wantVersions, []any{"insert_username", "1.0", false, true, false, true, nil, nil, "functions for tracking who changed a table"})
				wantAvailable = append(wantAvailable[:11:11], append([][]any{{"moddatetime", "1.0", nil, "functions for tracking last modification time"}}, wantAvailable[11:]...)...)
				wantVersions = append(wantVersions[:12:12], append([][]any{{"moddatetime", "1.0", false, true, false, true, nil, nil, "functions for tracking last modification time"}}, wantVersions[12:]...)...)
				wantAvailable = append(wantAvailable, []any{"pgstattuple", "1.5", nil, "show tuple-level statistics"})
				wantVersions = append(wantVersions, []any{"pgstattuple", "1.5", false, true, false, true, nil, nil, "show tuple-level statistics"})
				wantAvailable = append(wantAvailable, []any{"pg_visibility", "1.2", nil, "examine the visibility map (VM) and page-level visibility info"})
				wantVersions = append(wantVersions, []any{"pg_visibility", "1.2", false, true, false, true, nil, nil, "examine the visibility map (VM) and page-level visibility info"})
				wantAvailable = append(wantAvailable, []any{"sslinfo", "1.2", nil, "information about SSL certificates"})
				wantVersions = append(wantVersions, []any{"sslinfo", "1.2", false, true, false, true, nil, nil, "information about SSL certificates"})
				wantAvailable = append(wantAvailable, []any{"bloom", "1.0", nil, "bloom access method - signature file based index"})
				wantVersions = append(wantVersions, []any{"bloom", "1.0", false, true, false, true, nil, nil, "bloom access method - signature file based index"})
				wantAvailable = append(wantAvailable, []any{"btree_gin", "1.3", nil, "support for indexing common datatypes in GIN"})
				wantVersions = append(wantVersions, []any{"btree_gin", "1.3", false, true, true, true, nil, nil, "support for indexing common datatypes in GIN"})
				wantAvailable = append(wantAvailable, []any{"btree_gist", "1.8", nil, "support for indexing common datatypes in GiST"})
				wantVersions = append(wantVersions, []any{"btree_gist", "1.8", false, true, true, true, nil, nil, "support for indexing common datatypes in GiST"})
				wantAvailable = append(wantAvailable, []any{"pg_trgm", "1.6", nil, "text similarity measurement and index searching based on trigrams"})
				wantVersions = append(wantVersions, []any{"pg_trgm", "1.6", false, true, true, true, nil, nil, "text similarity measurement and index searching based on trigrams"})
				wantAvailable = append(wantAvailable[:3:3], append([][]any{{"dict_int", "1.0", nil, "text search dictionary template for integers"}}, wantAvailable[3:]...)...)
				wantVersions = append(wantVersions[:3:3], append([][]any{{"dict_int", "1.0", false, true, true, true, nil, nil, "text search dictionary template for integers"}}, wantVersions[3:]...)...)
				wantAvailable = append(wantAvailable, []any{"dict_xsyn", "1.0", nil, "text search dictionary template for extended synonym processing"})
				wantVersions = append(wantVersions, []any{"dict_xsyn", "1.0", false, true, false, true, nil, nil, "text search dictionary template for extended synonym processing"})
				wantAvailable = append(wantAvailable, []any{"dblink", "1.2", nil, "connect to other PostgreSQL databases from within a database"})
				wantVersions = append(wantVersions, []any{"dblink", "1.2", false, true, false, true, nil, nil, "connect to other PostgreSQL databases from within a database"})
				wantAvailable = append(wantAvailable, []any{"pg_freespacemap", "1.3", nil, "examine the free space map (FSM)"})
				wantVersions = append(wantVersions, []any{"pg_freespacemap", "1.3", false, true, false, true, nil, nil, "examine the free space map (FSM)"})
				wantAvailable = append(wantAvailable, []any{"pg_prewarm", "1.2", nil, "prewarm relation data"})
				wantVersions = append(wantVersions, []any{"pg_prewarm", "1.2", false, true, false, true, nil, nil, "prewarm relation data"})
				wantAvailable = append(wantAvailable, []any{"pg_buffercache", "1.6", nil, "examine the shared buffer cache"})
				wantVersions = append(wantVersions, []any{"pg_buffercache", "1.6", false, true, false, true, nil, nil, "examine the shared buffer cache"})
				wantAvailable = append(wantAvailable, []any{"pg_stat_statements", "1.12", nil, "track planning and execution statistics of all SQL statements executed"})
				wantVersions = append(wantVersions, []any{"pg_stat_statements", "1.12", false, true, false, true, nil, nil, "track planning and execution statistics of all SQL statements executed"})
				wantAvailable = append(wantAvailable, []any{"xml2", "1.2", nil, "XPath querying and XSLT"})
				wantVersions = append(wantVersions, []any{"xml2", "1.2", false, true, false, false, nil, nil, "XPath querying and XSLT"})
				wantAvailable = append(wantAvailable, []any{"tsm_system_rows", "1.0", nil, "TABLESAMPLE method which accepts number of rows as a limit"})
				wantVersions = append(wantVersions, []any{"tsm_system_rows", "1.0", false, true, true, true, nil, nil, "TABLESAMPLE method which accepts number of rows as a limit"})
				wantAvailable = append(wantAvailable, []any{"pg_surgery", "1.0", nil, "extension to perform surgery on a damaged relation"})
				wantVersions = append(wantVersions, []any{"pg_surgery", "1.0", false, true, false, true, nil, nil, "extension to perform surgery on a damaged relation"})
				wantAvailable = append(wantAvailable, []any{"tsm_system_time", "1.0", nil, "TABLESAMPLE method which accepts time in milliseconds as a limit"})
				wantVersions = append(wantVersions, []any{"tsm_system_time", "1.0", false, true, true, true, nil, nil, "TABLESAMPLE method which accepts time in milliseconds as a limit"})
				wantAvailable = append(wantAvailable, fileAvailable[0])
				wantVersions = append(wantVersions, fileVersions[0])
				wantAvailable = append(wantAvailable, postgresAvailable[0])
				wantVersions = append(wantVersions, postgresVersions[0])
				wantAvailable = append(wantAvailable, []any{"vector", "0.8.7", nil, "vector data type and ivfflat and hnsw access methods"})
				wantVersions = append(wantVersions, []any{"vector", "0.8.7", false, true, false, true, nil, nil, "vector data type and ivfflat and hnsw access methods"})
				availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extensions ORDER BY name", false, wantAvailable, pg))
				availableExtensionsBoth(t, p, c, r, availableExtensionsStep("SELECT * FROM pg_available_extension_versions ORDER BY name,version", true, wantVersions, pg))
			} else {
				// Positive real-package control, explicitly not native inventory parity.
				fixture.RunStep(t, p.Ctx, c, r, fixture.Select("SELECT name FROM pg_available_extensions WHERE name='plpgsql'", []string{"name"}, []string{"NAME"}, [][]any{{"plpgsql"}}))
			}
		}
	})
}
