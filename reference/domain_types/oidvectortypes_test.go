package reference_test

import (
	"bytes"
	"database/sql"
	"fmt"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceOIDVectorTypesBehavior(t *testing.T) {
	typeDescribeScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, run func(fixture.Step)) {
		run(fixture.Exec("CREATE SCHEMA td", 0))
		run(fixture.Exec(`CREATE DOMAIN td."Routine Domain" AS integer`, 0))
		run(fixture.Exec("SET search_path TO public", 0))

		for _, tc := range []struct {
			expr string
			want any
		}{
			{"oidvectortypes('23 25')", "integer, text"},
			{"oidvectortypes('')", ""},
			{"oidvectortypes(NULL)", nil},
			{"pg_catalog.oidvectortypes(NULL::oidvector)", nil},
		} {
			typeDescribeBoth(run, oidVectorTypesTextStep(b.PG, "SELECT "+tc.expr+" AS v", tc.want))
		}
		typeDescribeValue(run, "pg_typeof(oidvectortypes(NULL))::oid::bigint", "INT8", int64(25))
		checkOIDVectorTypesHeld(t, p, b, c, run)

		d := fixture.ControlsReferenceDiagnostic("42883", "function oidvectortypes(boolean) does not exist")
		d.Position = fixture.Position(8)
		d.Hint = "No function matches the given name and argument types. You might need to add explicit type casts."
		typeDescribeFailure(run, "SELECT oidvectortypes(true)", d, true)

		const builtin = `FROM pg_catalog.pg_proc WHERE pronamespace='pg_catalog'::regnamespace AND proname='oidvectortypes'`
		typeDescribeBoth(run, fixture.Select(`SELECT oid::bigint,pronamespace::bigint,proname,
       proargtypes::text,pronargs,prorettype::bigint,
       prokind::text,provolatile::text,proisstrict,proparallel::text,proretset,
       pronargdefaults,provariadic::bigint,prolang::bigint,procost::text,prorows::text,prosrc
`+builtin,
			[]string{"oid", "pronamespace", "proname", "proargtypes", "pronargs", "prorettype", "prokind", "provolatile", "proisstrict", "proparallel", "proretset", "pronargdefaults", "provariadic", "prolang", "procost", "prorows", "prosrc"},
			[]string{"INT8", "INT8", "NAME", "TEXT", "INT2", "INT8", "TEXT", "TEXT", "BOOL", "TEXT", "BOOL", "INT2", "INT8", "INT8", "TEXT", "TEXT", "TEXT"},
			[][]any{{int64(1349), int64(11), "oidvectortypes", "30", int64(1), int64(25), "f", "s", true, "s", false, int64(0), int64(0), int64(12), "1", "0", "oidvectortypes"}}))
		typeDescribeValue(run, "'pg_catalog.oidvectortypes(oidvector)'::regprocedure::oid::bigint", "INT8", int64(1349))
		typeDescribeBoth(run, oidVectorTypesTextStep(b.PG, "SELECT oidvectortypes(proargtypes) AS v "+builtin, "oidvector"))

		run(fixture.Exec("CREATE TABLE public.ovt_replay(v text DEFAULT pg_catalog.oidvectortypes('23 25'))", 0))
		insertDefault := fixture.Exec("INSERT INTO public.ovt_replay DEFAULT VALUES", 1)
		readDefault := fixture.Select("SELECT v FROM public.ovt_replay", []string{"v"}, []string{"TEXT"}, [][]any{{"integer, text"}})
		run(insertDefault)
		run(readDefault)
		if b.PG {
			return
		}
		var dump bytes.Buffer
		if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
			t.Fatal(err)
		}
		if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
			t.Fatal(err)
		}
		if err := stuntgres.Restore(p.Ctx, p.Native, &dump); err != nil {
			t.Fatal(err)
		}
		// Evaluate the restored default instead of reading the saved row again.
		run(fixture.Exec("DELETE FROM public.ovt_replay", 1))
		run(insertDefault)
		run(readDefault)
	})
}

func oidVectorTypesTextStep(pg bool, query string, want any, args ...any) fixture.Step {
	s := fixture.Select(query, []string{"v"}, []string{"TEXT"}, [][]any{{want}}, args...)
	s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
		typeDescribeMetadata(t, rows, pg, s.Columns, s.Types)
	}
	return s
}

func checkOIDVectorTypesHeld(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, run func(fixture.Step)) {
	t.Helper()
	id := typeDescribeOID(t, p.Ctx, c, `td."Routine Domain"`)
	mixed := fmt.Sprintf("1007 %d 1043 4294967295 0 1042 23 23", id)
	literal := "SELECT pg_catalog.oidvectortypes('" + mixed + "') AS v"
	const query = "SELECT pg_catalog.oidvectortypes($1) AS v"
	stmt, err := c.PrepareContext(p.Ctx, query)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close()
	held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: query}
	check := func(arg, want any) {
		fixture.RunStep(t, p.Ctx, held, b.Recorder, oidVectorTypesTextStep(b.PG, query, want, arg))
	}
	check("23 25", "integer, text")
	check("", "")
	check(nil, nil)

	const qualified = `integer[], td."Routine Domain", character varying, ???, -, character, integer, integer`
	run(oidVectorTypesTextStep(b.PG, literal, qualified))
	check(mixed, qualified)

	run(fixture.Exec("SET quote_all_identifiers = true", 0))
	run(oidVectorTypesTextStep(b.PG, "SELECT oidvectortypes('23 25') AS v", `integer, "text"`))
	check("23 25", `integer, "text"`)
	const quoted = `integer[], "td"."Routine Domain", character varying, ???, -, character, integer, integer`
	run(oidVectorTypesTextStep(b.PG, literal, quoted))
	check(mixed, quoted)
	run(fixture.Exec("RESET quote_all_identifiers", 0))
	check("23 25", "integer, text")

	run(fixture.Exec("SET search_path TO td,public", 0))
	const visible = `integer[], "Routine Domain", character varying, ???, -, character, integer, integer`
	run(oidVectorTypesTextStep(b.PG, literal, visible))
	check(mixed, visible)
}

func TestReferenceOIDVectorTypesFlywaySmoke(t *testing.T) {
	typeDescribeScenario(t, func(t *testing.T, _ *fixture.Pair, _ fixture.Backend, _ *sql.Conn, run func(fixture.Step)) {
		run(fixture.Exec("CREATE SCHEMA td", 0))
		run(fixture.Exec("CREATE FUNCTION td.ovt_sig(integer,text) RETURNS integer LANGUAGE SQL AS 'SELECT 1'", 0))
		run(fixture.Exec("CREATE FUNCTION td.ovt_zero() RETURNS integer LANGUAGE SQL AS 'SELECT 1'", 0))
		run(fixture.Exec("SET search_path TO public", 0))

		typeDescribeBoth(run, fixture.Select(`SELECT proname,proargtypes::text,oidvectortypes(proargtypes) AS args
FROM pg_catalog.pg_proc WHERE pronamespace='td'::regnamespace AND proname IN ('ovt_sig','ovt_zero')
ORDER BY proname`,
			[]string{"proname", "proargtypes", "args"}, []string{"NAME", "TEXT", "TEXT"},
			[][]any{{"ovt_sig", "23 25", "integer, text"}, {"ovt_zero", "", ""}}))

		// Flyway's PostgreSQL 11+ routine listing, with its JDBC parameter translated to $1.
		const listing = `SELECT proname, oidvectortypes(proargtypes) AS args,
       pg_proc.prokind = 'a' AS agg, pg_proc.prokind = 'p' AS proc
FROM pg_proc INNER JOIN pg_namespace ns ON (pg_proc.pronamespace = ns.oid)
LEFT JOIN pg_depend dep ON dep.objid = pg_proc.oid AND dep.deptype = 'e'
WHERE ns.nspname = $1 AND dep.objid IS NULL`
		s := fixture.Select(listing, []string{"proname", "args", "agg", "proc"}, []string{"NAME", "TEXT", "BOOL", "BOOL"},
			[][]any{{"ovt_sig", "integer, text", false, false}, {"ovt_zero", "", false, false}}, "td")
		s.Bag = true
		typeDescribeBoth(run, s)
	})
}
