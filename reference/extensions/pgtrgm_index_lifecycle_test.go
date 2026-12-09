package reference_test

import (
	"database/sql"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferencePgTrgmIndexFamilyLifecycle(t *testing.T) {
	pgTrgmCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, _ *[]fixture.Diagnostic) {
		run := pgTrgmRun(t, p, b, c)
		run(fixture.Exec("CREATE EXTENSION pg_trgm", 0))
		run(fixture.Exec("CREATE TABLE docs(id integer,s text,k gtrgm)", 0))
		run(fixture.Exec("INSERT INTO docs(id,s) VALUES (1,'c_t'),(2,'cat')", 2))
		run(fixture.Exec("CREATE INDEX trgm_gist ON docs USING gist(s gist_trgm_ops(siglen='1.5'))", 0))
		options := fixture.Select(`SELECT attoptions::text AS options,pg_get_indexdef(attrelid) AS definition FROM pg_attribute WHERE attrelid='trgm_gist'::regclass AND attnum=1`,
			[]string{"options", "definition"}, []string{"TEXT", "TEXT"}, [][]any{{"{siglen=1.5}", "CREATE INDEX trgm_gist ON public.docs USING gist (s gist_trgm_ops (siglen='1.5'))"}})
		run(options)
		run(fixture.Exec("ALTER OPERATOR FAMILY gist_trgm_ops USING gist DROP OPERATOR 3 (text,text)", 0))
		run(fixture.Exec("ALTER OPERATOR FAMILY gist_trgm_ops USING gist DROP OPERATOR 4 (text,text)", 0))
		run(fixture.Exec("ALTER OPERATOR FAMILY gist_trgm_ops USING gist ADD OPERATOR 4 pg_catalog.~~*(text,text)", 0))
		run(fixture.Exec("ALTER OPERATOR FAMILY gist_trgm_ops USING gist ADD OPERATOR 12 pg_catalog.=(integer,integer)", 0))
		family := fixture.Select(`SELECT m.amopstrategy,o.oprname,m.amoplefttype::bigint AS input FROM pg_amop m JOIN pg_operator o ON o.oid=m.amopopr
			JOIN pg_opfamily f ON f.oid=m.amopfamily WHERE f.opfname='gist_trgm_ops' AND m.amopstrategy IN (3,4,12) ORDER BY m.amopstrategy`,
			[]string{"amopstrategy", "oprname", "input"}, []string{"INT2", "NAME", "INT8"}, [][]any{{int64(4), "~~*", int64(25)}, {int64(12), "=", int64(23)}})
		const query = `SELECT id FROM docs WHERE s LIKE 'c\_t' ORDER BY id`
		const ilike = `SELECT id FROM docs WHERE s ILIKE 'c\_t' ORDER BY id`
		run(fixture.Exec("SET enable_seqscan=off", 0))
		run(fixture.Exec("INSERT INTO docs(id,s) VALUES (3,'c_t')", 1))
		run(pgTrgmIndexIDs(query, []int64{1, 3}))
		run(fixture.Prepared(pgTrgmIndexIDs(query, []int64{1, 3})))
		run(pgTrgmIndexIDs(ilike, []int64{1, 3}))
		run(family)
		if !b.PG {
			dump := fixture.ExtensionDump(t, p.Ctx, p.Native)
			if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(dump)); err != nil {
				t.Fatal("restore altered trigram family:", err)
			}
			run(family)
			run(options)
			run(pgTrgmIndexIDs(query, []int64{1, 3}))
			run(pgTrgmIndexIDs(ilike, []int64{1, 3}))
		}
		run(fixture.Exec("INSERT INTO docs(id,s) VALUES(4,'other')", 1))
		run(fixture.ImplicitError("DROP EXTENSION pg_trgm", fixture.Diagnostic{
			Code: "2BP01", Message: "cannot drop extension pg_trgm because other objects depend on it",
			Detail: "column k of table docs depends on type gtrgm\nindex trgm_gist depends on operator class gist_trgm_ops for access method gist",
			Hint:   "Use DROP ... CASCADE to drop the dependent objects too.",
		}))
		run(fixture.Exec("DROP EXTENSION pg_trgm CASCADE", 0))
		run(fixture.Select("SELECT to_regclass('trgm_gist')::text AS idx,(SELECT count(*) FROM docs) AS remaining,(SELECT count(*) FROM pg_attribute WHERE attrelid='docs'::regclass AND attname='k' AND NOT attisdropped) AS col",
			[]string{"idx", "remaining", "col"}, []string{"TEXT", "INT8", "INT8"}, [][]any{{nil, int64(4), int64(0)}}))
	})
}

func TestReferencePgTrgmIndexDefaultACL(t *testing.T) {
	pgTrgmCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, _ *[]fixture.Diagnostic) {
		run := pgTrgmRun(t, p, b, c)
		run(fixture.Exec("CREATE ROLE trgm_reader", 0))
		run(fixture.Exec("GRANT USAGE ON SCHEMA public TO trgm_reader", 0))
		run(fixture.Exec("BEGIN", 0))
		run(fixture.Exec("ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON FUNCTIONS FROM PUBLIC", 0))
		run(fixture.Exec("CREATE EXTENSION pg_trgm", 0))
		run(fixture.Exec("ALTER DEFAULT PRIVILEGES GRANT EXECUTE ON FUNCTIONS TO PUBLIC", 0))
		run(fixture.Exec("COMMIT", 0))
		run(fixture.Select(`SELECT has_function_privilege('trgm_reader','public.gtrgm_in(cstring)','EXECUTE') AS io,
			has_function_privilege('trgm_reader','public.gtrgm_options(internal)','EXECUTE') AS options`,
			[]string{"io", "options"}, []string{"BOOL", "BOOL"}, [][]any{{false, false}}))
		run(fixture.Exec("SET ROLE trgm_reader", 0))
		denied := pgTrgmFailure("SELECT public.gtrgm_in('x')", fixture.Diagnostic{
			Code: "42501", Message: "permission denied for function gtrgm_in",
		})
		run(denied)
		run(fixture.Prepared(denied))
		run(fixture.Exec("RESET ROLE", 0))
	})
}

func TestReferencePgTrgmIndexInstallCollision(t *testing.T) {
	pgTrgmCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, _ *[]fixture.Diagnostic) {
		run := pgTrgmRun(t, p, b, c)
		run(fixture.Exec("CREATE OPERATOR CLASS gin_trgm_ops FOR TYPE integer USING gin AS FUNCTION 1 pg_catalog.btint4cmp(integer,integer), STORAGE integer", 0))
		failure := fixture.ImplicitError("CREATE EXTENSION pg_trgm", fixture.Diagnostic{
			Code:    "42710",
			Message: `operator class "gin_trgm_ops" for access method "gin" already exists`,
			Context: `SQL statement "CREATE OPERATOR CLASS gin_trgm_ops
FOR TYPE text USING gin
AS
        OPERATOR        1       % (text, text),
        FUNCTION        1       btint4cmp (int4, int4),
        FUNCTION        2       gin_extract_value_trgm (text, internal),
        FUNCTION        3       gin_extract_query_trgm (text, internal, int2, internal, internal, internal, internal),
        FUNCTION        4       gin_trgm_consistent (internal, int2, text, int4, internal, internal, internal, internal),
        STORAGE         int4"
extension script file "pg_trgm--1.3.sql", near line 223`,
		})
		failure.ErrorStage = "execute"
		run(failure)
		run(fixture.Prepared(failure))
		run(fixture.Select(`SELECT to_regtype('gtrgm')::text AS key,
			(SELECT count(*) FROM pg_opclass WHERE opcname='gist_trgm_ops') AS gist,
			(SELECT count(*) FROM pg_proc WHERE proname IN (`+pgTrgmIndexSupportNames()+`)) AS routines`,
			[]string{"key", "gist", "routines"}, []string{"TEXT", "INT8", "INT8"}, [][]any{{nil, int64(0), int64(0)}}))
		run(fixture.Exec("DROP OPERATOR CLASS gin_trgm_ops USING gin", 0))
		run(fixture.Exec("DROP OPERATOR FAMILY gin_trgm_ops USING gin", 0))
		pgTrgmIndexNoInstall(run, "public")
		run(fixture.Exec("CREATE EXTENSION pg_trgm", 0))
		run(fixture.Exec("CREATE TABLE docs(s text)", 0))
		run(fixture.Exec("CREATE INDEX trgm_gin ON docs USING gin(s gin_trgm_ops)", 0))
	})
}
