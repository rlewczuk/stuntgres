package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

// TestReferenceSystemCatalogIndexDiagnostics checks the protection of the
// declared system catalog indexes and the identity diagnostics of the
// catalogs they key, through direct and held prepared statements.
func TestReferenceSystemCatalogIndexDiagnostics(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"sir_dup_role", "sir_diag_actor"})
	fixture.SchemaReferenceCleanup(t, "sir_dup_schema")
	p := fixture.NewScenario(t)
	sysIndexCases(t, p, func(c *sysIndexCase) {
		c.exec("CREATE TABLE sir_dup(a int)", "CREATE SCHEMA sir_dup_schema",
			"CREATE FUNCTION sir_dup_fn(int) RETURNS int LANGUAGE SQL AS 'SELECT 1'",
			"CREATE ROLE sir_dup_role", "CREATE ROLE sir_diag_actor")
		c.run(c.conn, fixture.Exec("INSERT INTO sir_dup VALUES(7)", 1))
		table := c.number("SELECT oid::int8 FROM pg_class WHERE relname='sir_dup' AND relnamespace='public'::regnamespace")
		schema := c.number("SELECT oid::int8 FROM pg_namespace WHERE nspname='sir_dup_schema'")
		role := c.number("SELECT oid::int8 FROM pg_authid WHERE rolname='sir_dup_role'")
		fn := c.number("SELECT oid::int8 FROM pg_proc WHERE proname='sir_dup_fn'")
		// The unique catalog keys refuse duplicate identities.
		c.fail("CREATE TABLE sir_dup(a int)", "42P07", `relation "sir_dup" already exists`)
		c.fail("CREATE SCHEMA sir_dup_schema", "42P06", `schema "sir_dup_schema" already exists`)
		c.fail("CREATE FUNCTION sir_dup_fn(int) RETURNS int LANGUAGE SQL AS 'SELECT 2'", "42723", `function "sir_dup_fn" already exists with same argument types`)
		c.fail("CREATE ROLE sir_dup_role", "42710", `role "sir_dup_role" already exists`)
		c.both(fixture.Select("SELECT oid::int8 AS oid FROM pg_class WHERE relname='sir_dup' AND relnamespace='public'::regnamespace", []string{"oid"}, []string{"INT8"}, [][]any{{table}}))
		c.both(fixture.Select("SELECT oid::int8 AS oid FROM pg_namespace WHERE nspname='sir_dup_schema'", []string{"oid"}, []string{"INT8"}, [][]any{{schema}}))
		c.both(fixture.Select("SELECT oid::int8 AS oid FROM pg_authid WHERE rolname='sir_dup_role'", []string{"oid"}, []string{"INT8"}, [][]any{{role}}))
		c.both(fixture.Select("SELECT oid::int8 AS oid FROM pg_proc WHERE proname='sir_dup_fn'", []string{"oid"}, []string{"INT8"}, [][]any{{fn}}))
		c.both(fixture.Select("SELECT a,sir_dup_fn(a) AS result FROM sir_dup", []string{"a", "result"}, []string{"INT4", "INT4"}, [][]any{{int64(7), int64(1)}}))
		// A user relation may reuse a system index name in its own schema.
		c.exec("CREATE TABLE pg_class_oid_index(a int)", "DROP TABLE public.pg_class_oid_index")
		c.exec("CREATE TABLE sir_denied(a int)", "CREATE INDEX sir_denied_i ON sir_denied(a)")
		for _, d := range []struct{ q, name string }{
			{"DROP INDEX pg_class_oid_index", "pg_class_oid_index"},
			{"DROP INDEX pg_class_tblspc_relfilenode_index", "pg_class_tblspc_relfilenode_index"},
			{"DROP INDEX IF EXISTS pg_class_oid_index CASCADE", "pg_class_oid_index"},
			{"DROP INDEX pg_class_oid_index, pg_proc_oid_index", "pg_class_oid_index"},
			{"DROP INDEX sir_denied_i, pg_class_oid_index", "pg_class_oid_index"},
			{"DROP INDEX CONCURRENTLY pg_class_oid_index", "pg_class_oid_index"},
			{"ALTER INDEX pg_class_oid_index RENAME TO sir_x", "pg_class_oid_index"},
			{"ALTER TABLE pg_class_oid_index RENAME TO sir_x", "pg_class_oid_index"},
			{"ALTER TABLE pg_class_oid_index RENAME COLUMN oid TO sir_x", "pg_class_oid_index"},
			{"ALTER INDEX pg_class_oid_index SET (fillfactor=50)", "pg_class_oid_index"},
			{"ALTER INDEX pg_class_oid_index RESET (fillfactor)", "pg_class_oid_index"},
			{"ALTER INDEX pg_class_oid_index SET TABLESPACE pg_default", "pg_class_oid_index"},
			{"ALTER INDEX pg_class_oid_index ALTER COLUMN 1 SET STATISTICS 10", "pg_class_oid_index"},
			{"ALTER TABLE pg_class RENAME CONSTRAINT pg_class_oid_index TO sir_x", "pg_class"},
		} {
			c.fail(d.q, "42501", `permission denied: "`+d.name+`" is a system catalog`)
		}
		c.fail("REINDEX INDEX CONCURRENTLY pg_description_o_c_o_index", "0A000", "cannot reindex system catalogs concurrently")
		c.fail("REINDEX TABLE CONCURRENTLY pg_class", "0A000", "cannot reindex system catalogs concurrently")
		c.both(fixture.Select("SELECT c.relname,i.indisvalid,i.indisready,i.indislive FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid WHERE i.indexrelid IN ('pg_class_oid_index'::regclass,'pg_class_tblspc_relfilenode_index'::regclass,'pg_description_o_c_o_index'::regclass,'sir_denied_i'::regclass) ORDER BY 1",
			[]string{"relname", "indisvalid", "indisready", "indislive"}, []string{"NAME", "BOOL", "BOOL", "BOOL"},
			[][]any{{"pg_class_oid_index", true, true, true}, {"pg_class_tblspc_relfilenode_index", true, true, true}, {"pg_description_o_c_o_index", true, true, true}, {"sir_denied_i", true, true, true}}))
		c.count("SELECT count(*) AS n FROM pg_constraint WHERE conname='pg_class_oid_index' AND conrelid='pg_class'::regclass", 1)
		// A role that owns neither the index nor its table fails the owner and
		// MAINTAIN checks first.
		c.exec("SET ROLE sir_diag_actor")
		for _, d := range []struct{ q, message string }{
			{"DROP INDEX pg_class_oid_index", "must be owner of index pg_class_oid_index"},
			{"ALTER INDEX pg_class_oid_index RENAME TO sir_x", "must be owner of index pg_class_oid_index"},
			{"ALTER INDEX pg_class_oid_index SET (fillfactor=50)", "must be owner of index pg_class_oid_index"},
			{"ALTER TABLE pg_class RENAME CONSTRAINT pg_class_oid_index TO sir_x", "must be owner of table pg_class"},
			{"REINDEX INDEX pg_class_oid_index", "permission denied for index pg_class_oid_index"},
			{"REINDEX INDEX CONCURRENTLY pg_description_o_c_o_index", "permission denied for index pg_description_o_c_o_index"},
		} {
			c.fail(d.q, "42501", d.message)
		}
		c.exec("RESET ROLE", "DROP TABLE sir_denied", "DROP TABLE sir_dup", "DROP SCHEMA sir_dup_schema",
			"DROP FUNCTION sir_dup_fn(int)", "DROP ROLE sir_dup_role", "DROP ROLE sir_diag_actor")
	})
}
