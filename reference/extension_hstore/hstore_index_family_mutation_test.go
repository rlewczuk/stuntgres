package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceHstoreIndexFamilyMutation(t *testing.T) {
	fixture.SchemaReferenceCleanup(t, hstoreIndexSchema)
	hstoreScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		const table = "hs_idx_family"
		const prefix = "ALTER OPERATOR FAMILY " + hstoreIndexSchema + "."
		hstoreIndexInstall(t, p, b, c)
		run := func(q string, count int64) { hstoreRun(t, p, b, c, fixture.Exec(q, count)) }
		run("CREATE TABLE "+table+"(id integer NOT NULL,h hstore)", 0)
		run("INSERT INTO "+table+" VALUES (1,'a=>NULL'),(2,'b=>2'),(3,NULL)", 3)
		run("CREATE INDEX "+table+"_gin ON "+table+" USING gin(h)", 0)
		run("CREATE INDEX "+table+"_gist_old ON "+table+" USING gist(h)", 0)
		run("CREATE INDEX "+table+"_hash_old ON "+table+" USING hash(h)", 0)
		run(prefix+"gin_hstore_ops USING gin ADD OPERATOR 1 pg_catalog.=(integer,integer)", 0)
		run(prefix+"gist_hstore_ops USING gist DROP FUNCTION 10 (hstore)", 0)
		run(prefix+"hash_hstore_ops USING hash DROP FUNCTION 2 (hstore)", 0)
		run("CREATE INDEX "+table+"_gist_new ON "+table+" USING gist(h)", 0)
		run("CREATE INDEX "+table+"_hash_new ON "+table+" USING hash(h)", 0)
		run("UPDATE "+table+" SET h='a=>NULL,b=>2' WHERE id=2", 1)

		check := func(t *testing.T, b fixture.Backend, c *sql.Conn) {
			t.Helper()
			const schema = "'" + hstoreIndexSchema + "'::regnamespace::oid"
			hstoreIndexBoth(t, p, b, c, fixture.Select(`SELECT f.opfname,p.amprocnum FROM pg_opfamily f JOIN pg_amproc p ON p.amprocfamily=f.oid WHERE f.opfnamespace=`+schema+` AND p.amproclefttype='hstore'::regtype::oid AND p.amprocrighttype=p.amproclefttype AND (f.opfname='gist_hstore_ops' AND p.amprocnum IN (7,10) OR f.opfname='hash_hstore_ops' AND p.amprocnum IN (1,2)) ORDER BY f.opfname,p.amprocnum`,
				[]string{"opfname", "amprocnum"}, []string{"NAME", "INT2"}, [][]any{{"gist_hstore_ops", int64(7)}, {"hash_hstore_ops", int64(1)}}))
			hstoreIndexBoth(t, p, b, c, fixture.Select(`SELECT o.oprname,a.amopstrategy FROM pg_opfamily f JOIN pg_amop a ON a.amopfamily=f.oid JOIN pg_operator o ON o.oid=a.amopopr WHERE f.opfnamespace=`+schema+` AND f.opfname='gin_hstore_ops' AND a.amoplefttype='integer'::regtype::oid AND a.amoprighttype=a.amoplefttype`,
				[]string{"oprname", "amopstrategy"}, []string{"NAME", "INT2"}, [][]any{{"=", int64(1)}}))
			hstoreIndexBoth(t, p, b, c, hstoreIndexWhere(table, `h @> 'a=>NULL'`, 1, 2))
			hstoreIndexBoth(t, p, b, c, hstoreIndexWhere(table, `h = 'a=>NULL,b=>2'`, 2))
		}
		check(t, b, c)
		if !b.PG {
			// No installed callback can authorize new explicit options. The
			// same-session PostgreSQL oracle still accepted explicit options.
			hstoreRun(t, p, b, c, fixture.ImplicitError("CREATE INDEX "+table+"_gist_options ON "+table+" USING gist(h "+hstoreIndexSchema+`.gist_hstore_ops(siglen=32))`,
				fixture.Diagnostic{Code: "22023", Message: "operator class " + hstoreIndexSchema + ".gist_hstore_ops has no options"}))
			dump := hstoreDump(t, p, p.Native)
			hstoreIndexResetRestore(t, p, b, c, table, dump)
			hstoreIndexPath(t, p, b, c)
			check(t, b, c)
			hstoreIndexPostgresReplay(t, p, dump, check)
		}
		run("INSERT INTO "+table+" VALUES (4,'b=>2,a=>NULL')", 1)
		hstoreIndexBoth(t, p, b, c, hstoreIndexWhere(table, `h = 'a=>NULL,b=>2'`, 2, 4))
	})
}

func TestReferenceHstoreIndexTypeLifecycle(t *testing.T) {
	fixture.SchemaReferenceCleanup(t, hstoreIndexSchema)
	hstoreScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		const table = "hs_idx_lifecycle"
		hstoreInstall(t, p, b, c)
		run := func(q string, count int64) { hstoreRun(t, p, b, c, fixture.Exec(q, count)) }
		run("CREATE TABLE "+table+"(id integer NOT NULL,h hstore)", 0)
		run("INSERT INTO "+table+" VALUES (1,'a=>NULL,b=>2'),(2,'a=>2,b=>NULL'),(3,NULL)", 3)
		run("CREATE INDEX "+table+"_gin ON "+table+" USING gin(h)", 0)
		run("CREATE INDEX "+table+"_gist ON "+table+" USING gist(h)", 0)

		run("ALTER TYPE public.hstore RENAME TO hs_renamed", 0)
		run("INSERT INTO "+table+" VALUES (4,'a=>NULL,b=>2')", 1)
		hstoreIndexBoth(t, p, b, c, hstoreIndexWhere(table, `h @> 'a=>NULL,b=>2'`, 1, 4))
		hstoreIndexBoth(t, p, b, c, hstoreIndexWhere(table, `h ? 'a'`, 1, 2, 4))

		run("CREATE SCHEMA "+hstoreIndexSchema, 0)
		run("ALTER EXTENSION hstore SET SCHEMA "+hstoreIndexSchema, 0)
		hstoreIndexPath(t, p, b, c)
		run("INSERT INTO "+table+" VALUES (5,'a=>NULL,b=>2')", 1)

		check := func(t *testing.T, b fixture.Backend, c *sql.Conn) {
			t.Helper()
			hstoreIndexBoth(t, p, b, c, fixture.Select("SELECT n.nspname,t.typname FROM pg_type t JOIN pg_namespace n ON n.oid=t.typnamespace WHERE t.oid='"+hstoreIndexSchema+".hs_renamed'::regtype::oid",
				[]string{"nspname", "typname"}, []string{"NAME", "NAME"}, [][]any{{hstoreIndexSchema, "hs_renamed"}}))
			hstoreIndexBoth(t, p, b, c, hstoreIndexWhere(table, `h @> 'a=>NULL,b=>2'`, 1, 4, 5))
			hstoreIndexBoth(t, p, b, c, hstoreIndexWhere(table, `h ? 'a'`, 1, 2, 4, 5))
		}
		check(t, b, c)
		if !b.PG {
			dump := hstoreDump(t, p, p.Native)
			hstoreIndexResetRestore(t, p, b, c, table, dump)
			hstoreIndexPath(t, p, b, c)
			check(t, b, c)
			hstoreIndexPostgresReplay(t, p, dump, check)
		}
		run("INSERT INTO "+table+" VALUES (6,'a=>NULL,b=>2')", 1)
		hstoreIndexBoth(t, p, b, c, hstoreIndexWhere(table, `h @> 'a=>NULL,b=>2'`, 1, 4, 5, 6))
	})
}
