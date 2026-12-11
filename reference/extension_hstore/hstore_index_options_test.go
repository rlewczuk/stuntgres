package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

const hstoreIndexSiglenRange = `Valid values are between "1" and "2024".`

func hstoreIndexOptionError(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, q, code, primary, detail string) {
	t.Helper()
	want := fixture.ControlsReferenceDiagnostic(code, primary)
	want.Detail = detail
	for _, prepared := range []bool{false, true} {
		hstoreError(t, p, b, c, q, prepared, false, false, want)
		hstoreIndexBoth(t, p, b, c, fixture.Select("SELECT relname FROM pg_class WHERE relname='hs_idx_bad' AND relnamespace='public'::regnamespace::oid", []string{"relname"}, []string{"NAME"}, nil))
	}
}

func hstoreIndexBadSiglen(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, table, class string) {
	t.Helper()
	hstoreIndexOptionError(t, p, b, c, "CREATE INDEX hs_idx_bad ON "+table+" USING gist(h "+class+"(siglen=0))", "22023", `value 0 out of bounds for option "siglen"`, hstoreIndexSiglenRange)
}

func hstoreIndexDefinition(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, name, key, full string) {
	t.Helper()
	identity := hstoreLiteral("public."+name) + "::regclass"
	hstoreIndexBoth(t, p, b, c, fixture.Select("SELECT pg_get_indexdef("+identity+") AS definition,pg_get_indexdef("+identity+",1,true) AS key", []string{"definition", "key"}, []string{"TEXT", "TEXT"}, [][]any{{full, key}}))
}

func TestReferenceHstoreIndexOptions(t *testing.T) {
	t.Run("qualified", func(t *testing.T) {
		fixture.SchemaReferenceCleanup(t, hstoreIndexSchema)
		hstoreScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			hstoreIndexInstall(t, p, b, c)
			run := func(s fixture.Step) { hstoreRun(t, p, b, c, s) }
			run(fixture.Exec("CREATE TABLE hs_idx_options(id integer NOT NULL,h hstore,other hstore)", 0))
			run(fixture.Exec("INSERT INTO hs_idx_options VALUES (1,'a=>NULL,b=>2','b=>2'),(2,'a=>2,b=>NULL',NULL)", 2))
			q := "SELECT id FROM hs_idx_options WHERE h @> $1::text::hstore ORDER BY id"
			held := hstoreIndexHeld(t, p, c, q)
			matched := hstoreIndexIDs(q, []int64{1}, hstoreIndexMatch)
			checkHeld := func() { hstoreRun(t, p, b, held, matched) }
			checkHeld()

			const class = hstoreIndexSchema + ".gist_hstore_ops"
			const prefix = "CREATE INDEX hs_idx_bad ON hs_idx_options USING "
			for _, tc := range []struct{ suffix, code, message, detail string }{
				{"gist(h " + class + "(siglen=0))", "22023", `value 0 out of bounds for option "siglen"`, hstoreIndexSiglenRange},
				{"gist(h " + class + "(siglen=2025))", "22023", `value 2025 out of bounds for option "siglen"`, hstoreIndexSiglenRange},
				{"gist(h " + class + "(siglen=02025))", "22023", `value 2025 out of bounds for option "siglen"`, hstoreIndexSiglenRange},
				{"gist(h " + class + "(siglen=foo))", "22023", `invalid value for integer option "siglen": foo`, ""},
				{"gist(h " + class + "(siglen=true))", "22023", `invalid value for integer option "siglen": true`, ""},
				{"gist(h " + class + "(siglen=1,siglen=2))", "22023", `parameter "siglen" specified more than once`, ""},
				{"gist(h " + class + "(foo=1))", "22023", `unrecognized parameter "foo"`, ""},
				{"gist(h) WITH(siglen=1)", "22023", `unrecognized parameter "siglen"`, ""},
				{"gin(h gist_hstore_ops)", "42704", `operator class "gist_hstore_ops" does not exist for access method "gin"`, ""},
				{"gist(id gist_hstore_ops)", "42804", `operator class "gist_hstore_ops" does not accept data type integer`, ""},
			} {
				hstoreIndexOptionError(t, p, b, c, prefix+tc.suffix, tc.code, tc.message, tc.detail)
				checkHeld()
				run(fixture.Exec(prefix+"gist(h "+class+"(siglen=16))", 0))
				run(fixture.Exec("DROP INDEX hs_idx_bad", 0))
			}
			// With the provider hidden, the default still binds; the explicit
			// class and its key option must be schema-qualified in deparse.
			run(fixture.Exec("SET search_path=public", 0))
			for _, tc := range []struct{ name, body, deparse string }{
				{"hs_opts_absent", "h", "h"},
				{"hs_opts_16", "h " + class + "(siglen=00016)", "h " + class + " (siglen='16')"},
				{"hs_opts_32", "h " + class + "(siglen=32)", "h " + class + " (siglen='32')"},
				{"hs_opts_zeros", "h " + class + "(siglen='0016')", "h " + class + " (siglen='0016')"},
				{"hs_opts_minmax", "h " + class + "(siglen=1),other " + class + "(siglen=2024)", "h " + class + " (siglen='1'), other " + class + " (siglen='2024')"},
			} {
				run(fixture.Prepared(fixture.Exec("CREATE INDEX "+tc.name+" ON hs_idx_options USING gist("+tc.body+")", 0)))
				hstoreIndexDefinition(t, p, b, c, tc.name, "h", "CREATE INDEX "+tc.name+" ON public.hs_idx_options USING gist ("+tc.deparse+")")
			}
			options := fixture.Select("SELECT c.relname,a.attnum,a.attoptions::text AS options,c.reloptions::text AS relation_options FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid JOIN pg_attribute a ON a.attrelid=c.oid WHERE i.indrelid='public.hs_idx_options'::regclass AND a.attnum>0 ORDER BY c.relname,a.attnum",
				[]string{"relname", "attnum", "options", "relation_options"}, []string{"NAME", "INT2", "TEXT", "TEXT"}, [][]any{
					{"hs_opts_16", int64(1), "{siglen=16}", nil}, {"hs_opts_32", int64(1), "{siglen=32}", nil}, {"hs_opts_absent", int64(1), nil, nil},
					{"hs_opts_minmax", int64(1), "{siglen=1}", nil}, {"hs_opts_minmax", int64(2), "{siglen=2024}", nil}, {"hs_opts_zeros", int64(1), "{siglen=0016}", nil},
				})
			hstoreIndexBoth(t, p, b, c, options)
			run(fixture.Exec("REINDEX INDEX hs_opts_zeros", 0))
			hstoreIndexDefinition(t, p, b, c, "hs_opts_zeros", "h", "CREATE INDEX hs_opts_zeros ON public.hs_idx_options USING gist (h "+class+" (siglen='0016'))")
			hstoreIndexBoth(t, p, b, c, options)
			run(fixture.Exec("CREATE TABLE hs_opts_copy (LIKE hs_idx_options INCLUDING INDEXES)", 0))
			copied := fixture.Select("SELECT a.attnum,a.attoptions::text AS options FROM pg_index i JOIN pg_attribute a ON a.attrelid=i.indexrelid WHERE i.indrelid='public.hs_opts_copy'::regclass AND a.attnum>0",
				[]string{"attnum", "options"}, []string{"INT2", "TEXT"}, [][]any{{int64(1), nil}, {int64(1), "{siglen=16}"}, {int64(1), "{siglen=32}"}, {int64(1), "{siglen=0016}"}, {int64(1), "{siglen=1}"}, {int64(2), "{siglen=2024}"}})
			copied.Bag = true
			hstoreIndexBoth(t, p, b, c, copied)
			hstoreIndexPath(t, p, b, c)
			hstoreIndexBoth(t, p, b, c, matched)
			checkHeld()
			hstoreIndexBoth(t, p, b, c, hstoreIndexWhere("hs_idx_options", "id>0", 1, 2))

			hstoreIndexTypeIO(t, p, b, c)
		})
	})
	// PostgreSQL renders the actual GIN class with public qualification in
	// this diagnostic. Exercise that released spelling without relocations.
	t.Run("public_gin", func(t *testing.T) {
		hstoreScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			hstoreInstall(t, p, b, c)
			hstoreRun(t, p, b, c, fixture.Exec("CREATE TABLE hs_idx_gin_options(h hstore)", 0))
			hstoreIndexOptionError(t, p, b, c, "CREATE INDEX hs_idx_bad ON hs_idx_gin_options USING gin(h public.gin_hstore_ops(siglen=1))", "22023", "operator class public.gin_hstore_ops has no options", "")
			hstoreRun(t, p, b, c, fixture.Exec("CREATE INDEX hs_idx_bad ON hs_idx_gin_options USING gin(h public.gin_hstore_ops)", 0))
		})
	})
}

func hstoreIndexTypeIO(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	t.Helper()
	q := "SELECT $1::ghstore AS sig"
	held := hstoreIndexHeld(t, p, c, q)
	typ := "GHSTORE"
	if b.PG {
		typ = ""
	}
	nullKey := fixture.Select(q, []string{"sig"}, []string{typ}, [][]any{{nil}}, nil)
	hstoreIndexBoth(t, p, b, c, nullKey)
	for _, prepared := range []bool{false, true} {
		literal := fixture.ControlsReferenceDiagnostic("0A000", "cannot accept a value of type ghstore")
		literal.Position = "8"
		hstoreError(t, p, b, c, "SELECT 'a'::ghstore", prepared, true, true, literal)
		hstoreError(t, p, b, c, q, prepared, true, false, hstoreParameterDiagnostic("0A000", "cannot accept a value of type ghstore", 1), "a")
	}
	hstoreError(t, p, b, held, q, false, true, false, hstoreParameterDiagnostic("0A000", "cannot accept a value of type ghstore", 1), "a")
	hstoreRun(t, p, b, held, nullKey)
	hstoreIndexBoth(t, p, b, c, fixture.Select("SELECT ARRAY[NULL::ghstore]::text AS elements", []string{"elements"}, []string{"TEXT"}, [][]any{{"{NULL}"}}))
}
