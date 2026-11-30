package reference_test

import (
	"bytes"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceBtreeGiSTScalarStoredDistance(t *testing.T) {
	var emitted []byte
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		for _, q := range []string{
			"CREATE EXTENSION btree_gist",
			"CREATE TABLE bg_dist_src(a smallint)",
			"CREATE VIEW bg_dist_view AS SELECT a,a <-> '0' AS d,int2_dist(a,'0') AS named_d,a <-> 5 AS mixed FROM bg_dist_src",
			"CREATE VIEW bg_dist_named AS SELECT int2_dist(a,'0') AS d,int4_dist(a,5) AS mixed FROM bg_dist_src",
			"CREATE VIEW bg_translate AS SELECT gist_translate_cmptype_btree(a) AS strategy FROM bg_dist_src",
			`CREATE TABLE bg_dist_gen(a smallint,d integer GENERATED ALWAYS AS (a <-> '0'::smallint) STORED,named_d integer GENERATED ALWAYS AS (int2_dist(a,'0')) STORED,
 CONSTRAINT bg_dist_check CHECK (int2_dist(a,'0') >= 0 AND (a <-> '0') >= 0))`,
			"CREATE INDEX bg_dist_ix ON bg_dist_gen((a <-> '0'),(int2_dist(a,'0')))",
		} {
			run(fixture.Exec(q, 0))
		}
		classRoutes(t, p, b, conn, fixture.Select("SELECT pg_get_viewdef('bg_dist_named'::regclass) AS def", []string{"def"}, []string{"TEXT"}, [][]any{{
			" SELECT int2_dist(a, '0'::smallint) AS d,\n    int4_dist((a)::integer, 5) AS mixed\n   FROM bg_dist_src;"}}))
		// Selected operands print once, with the type that chose the overload.
		classRoutes(t, p, b, conn, fixture.Select(`SELECT def LIKE '%''0''::smallint) AS d%' AS d,def LIKE '% 5) AS mixed%' AS mixed
 FROM (SELECT pg_get_viewdef('bg_dist_view'::regclass) AS def) v`, []string{"d", "mixed"}, []string{"BOOL", "BOOL"}, [][]any{{true, true}}))
		classRoutes(t, p, b, conn, fixture.Select("SELECT pg_get_expr(adbin,adrelid) AS expr FROM pg_attrdef WHERE adrelid='bg_dist_gen'::regclass AND adnum=3",
			[]string{"expr"}, []string{"TEXT"}, [][]any{{"int2_dist(a, '0'::smallint)"}}))
		run(fixture.Exec("INSERT INTO bg_dist_src VALUES (7)", 1))
		run(fixture.Exec("INSERT INTO bg_dist_gen(a) VALUES (7)", 1))

		assertStored := func() {
			t.Helper()
			classRoutes(t, p, b, conn, fixture.Select("SELECT d,named_d,mixed FROM bg_dist_view WHERE a > 0",
				[]string{"d", "named_d", "mixed"}, []string{"INT2", "INT2", "INT4"}, [][]any{{int64(7), int64(7), int64(2)}}))
			// Comparison type 7 is overlap, which B-tree does not support.
			classRoutes(t, p, b, conn, fixture.Select("SELECT strategy FROM bg_translate", []string{"strategy"}, []string{"INT2"}, [][]any{{int64(0)}}))
			// The overflowing row exists only for the failing leg: which view
			// columns an outer filter skips is planner behavior, not distance.
			run(fixture.Exec("INSERT INTO bg_dist_src VALUES (-32768)", 1))
			overflow := fixture.Diagnostic{Code: "22003", Message: "smallint out of range"}
			classRoutes(t, p, b, conn, fixture.ImplicitError("SELECT d FROM bg_dist_view WHERE a < 0", overflow))
			run(fixture.Exec("DELETE FROM bg_dist_src WHERE a < 0", 1))
			classRoutes(t, p, b, conn, fixture.ImplicitError("INSERT INTO bg_dist_gen(a) VALUES ($1::smallint)", overflow, int64(-32768)))
			classRoutes(t, p, b, conn, fixture.Select("SELECT d,named_d FROM bg_dist_gen", []string{"d", "named_d"}, []string{"INT4", "INT4"}, [][]any{{int64(7), int64(7)}}))
		}
		assertStored()
		run(fixture.Exec("ALTER FUNCTION public.int2_dist(smallint,smallint) COST 2 PARALLEL RESTRICTED", 0))
		run(fixture.Exec("ALTER FUNCTION public.gist_translate_cmptype_btree(integer) COST 2 PARALLEL RESTRICTED", 0))
		assertStored()

		if !b.PG {
			var dump bytes.Buffer
			if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
				t.Fatal(err)
			}
			emitted = dump.Bytes()
			if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
				t.Fatal(err)
			}
			if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(emitted)); err != nil {
				t.Fatal(err)
			}
		} else if len(emitted) != 0 {
			run(fixture.Exec("DROP VIEW bg_dist_view,bg_dist_named,bg_translate", 0))
			run(fixture.Exec("DROP TABLE bg_dist_src,bg_dist_gen", 0))
			run(fixture.Exec("DROP EXTENSION btree_gist", 0))
			if _, err := conn.ExecContext(p.Ctx, string(emitted)); err != nil {
				t.Fatal("PostgreSQL rejected the actual stored distance dump:", err)
			}
		}
		assertStored()
	})
}

func TestReferenceBtreeGiSTScalarKeyIO(t *testing.T) {
	const role = "bg_key_io_user"
	fixture.RoleReferenceCleanup(t, []string{role})
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		run(fixture.Exec("CREATE EXTENSION btree_gist", 0))
		for _, key := range []string{"gbtreekey2", "gbtreekey4", "gbtreekey8", "gbtreekey16", "gbtreekey_var"} {
			typ := "public." + key
			input := typ + "_in(NULL::cstring)"
			output := typ + "_out(NULL::" + typ + ")"
			classRoutes(t, p, b, conn, fixture.Select("SELECT "+input+" IS NULL AS in_null,"+output+" IS NULL AS out_null,"+
				"pg_typeof("+input+")='"+typ+"'::regtype AS in_type,pg_typeof("+output+")='cstring'::regtype AS out_type",
				[]string{"in_null", "out_null", "in_type", "out_type"}, []string{"BOOL", "BOOL", "BOOL", "BOOL"}, [][]any{{true, true, true, true}}))
		}
		classRoutes(t, p, b, conn, fixture.ImplicitError("SELECT public.gbtreekey8_in('x'::cstring)",
			fixture.Diagnostic{Code: "0A000", Message: "cannot accept a value of type ???"}))
		btreeGiSTDistanceUnavailable(t, p, b, conn, "SELECT 'x'::public.gbtreekey8",
			fixture.Diagnostic{Code: "0A000", Message: "cannot accept a value of type gbtreekey8", Position: "8"})

		run(fixture.Exec("CREATE ROLE "+role, 0))
		run(fixture.Exec("CREATE TABLE bg_key_io(k public.gbtreekey8)", 0))
		run(fixture.Exec("INSERT INTO bg_key_io VALUES (NULL)", 1))
		run(fixture.Exec("GRANT USAGE ON SCHEMA public TO "+role, 0))
		run(fixture.Exec("GRANT SELECT ON bg_key_io TO "+role, 0))
		run(fixture.Exec("ALTER FUNCTION public.gbtreekey8_out(public.gbtreekey8) RENAME TO bg_key_output", 0))
		run(fixture.Exec("REVOKE EXECUTE ON FUNCTION public.bg_key_output(public.gbtreekey8) FROM PUBLIC", 0))
		run(fixture.Exec("SET ROLE "+role, 0))
		classRoutes(t, p, b, conn, fixture.Select("SELECT public.bg_key_output(NULL::public.gbtreekey8) IS NULL AS strict_null",
			[]string{"strict_null"}, []string{"BOOL"}, [][]any{{true}}))
		const output = "SELECT public.bg_key_output(k) IS NULL AS strict_null FROM bg_key_io"
		classRoutes(t, p, b, conn, fixture.ImplicitError(output,
			fixture.Diagnostic{Code: "42501", Message: "permission denied for function bg_key_output"}))
		run(fixture.Exec("RESET ROLE", 0))
		run(fixture.Exec("GRANT EXECUTE ON FUNCTION public.bg_key_output(public.gbtreekey8) TO "+role, 0))
		run(fixture.Exec("SET ROLE "+role, 0))
		classRoutes(t, p, b, conn, fixture.Select(output, []string{"strict_null"}, []string{"BOOL"}, [][]any{{true}}))
		run(fixture.Exec("RESET ROLE", 0))
	})
}
