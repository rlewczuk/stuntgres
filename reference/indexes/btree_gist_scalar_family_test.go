package reference_test

import (
	"bytes"
	"fmt"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceBtreeGiSTScalarFamilyChanges(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"sg_family_owner"})
	var emitted []byte
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		for _, q := range []string{
			"CREATE ROLE sg_family_owner",
			"GRANT USAGE,CREATE ON SCHEMA public TO sg_family_owner",
			"CREATE OPERATOR FAMILY public.gist_int4_ops USING gist",
			"ALTER OPERATOR FAMILY public.gist_int4_ops USING gist ADD OPERATOR 16 pg_catalog.=(bigint,bigint)",
			"ALTER OPERATOR FAMILY public.gist_int4_ops USING gist OWNER TO sg_family_owner",
		} {
			run(fixture.Exec(q, 0))
		}
		familyOID := func(name string) int64 {
			t.Helper()
			var oid int64
			err := conn.QueryRowContext(p.Ctx, `SELECT oid::bigint FROM pg_opfamily WHERE opfnamespace='public'::regnamespace AND opfmethod=783 AND opfname::text=$1`, name).Scan(&oid)
			if err != nil {
				t.Fatal(err)
			}
			return oid
		}
		original := familyOID("gist_int4_ops")
		run(fixture.Exec("CREATE EXTENSION btree_gist VERSION '1.8'", 0))
		const support = `SELECT a.amprocnum FROM pg_amproc a JOIN pg_opclass c ON c.opcfamily=a.amprocfamily WHERE c.opcnamespace='public'::regnamespace AND c.opcmethod=783 AND c.opcname=$1 ORDER BY a.amprocnum`
		checkSupports := func(class string, numbers ...int64) {
			t.Helper()
			var rows [][]any
			for _, number := range numbers {
				rows = append(rows, []any{number})
			}
			classRoutes(t, p, b, conn, fixture.Select(support, []string{"amprocnum"}, []string{"INT2"}, rows, class))
		}
		for _, name := range []string{"gist_int2_ops", "gist_int4_ops"} {
			checkSupports(name, 1, 2, 3, 4, 5, 6, 7, 8, 9, 11, 12)
		}
		for _, q := range []string{
			"ALTER OPERATOR FAMILY public.gist_int2_ops USING gist DROP FUNCTION 11 (smallint, smallint)",
			"ALTER OPERATOR FAMILY public.gist_int4_ops USING gist DROP FUNCTION 11 (integer, integer)",
			"ALTER OPERATOR FAMILY public.gist_int4_ops USING gist RENAME TO sg_family_reused",
			"CREATE TABLE public.sg_family_rows(id integer, i integer, s smallint)",
		} {
			run(fixture.Exec(q, 0))
		}
		if current := familyOID("sg_family_reused"); current != original {
			t.Fatalf("renamed family OID = %d, want pre-installation OID %d", current, original)
		}
		run(fixture.Exec("INSERT INTO public.sg_family_rows VALUES (1,-2,-2),(2,2,2),(3,NULL,NULL)", 3))
		run(fixture.Prepared(fixture.Exec("CREATE INDEX sg_family_i ON public.sg_family_rows USING gist(i,s)", 0)))

		check := func() {
			t.Helper()
			classRoutes(t, p, b, conn, fixture.Select(`SELECT c.opcfamily=f.oid AS original_family, r.rolname, d.deptype
 FROM pg_opclass c JOIN pg_opfamily f ON f.opfnamespace='public'::regnamespace AND f.opfmethod=783 AND f.opfname='sg_family_reused'
 JOIN pg_roles r ON r.oid=f.opfowner
 LEFT JOIN pg_depend d ON d.classid='pg_opfamily'::regclass AND d.objid=f.oid AND d.refclassid='pg_extension'::regclass AND d.deptype='e'
 WHERE c.opcnamespace='public'::regnamespace AND c.opcmethod=783 AND c.opcname='gist_int4_ops'`,
				[]string{"original_family", "rolname", "deptype"}, []string{"BOOL", "NAME", "CHAR"}, [][]any{{true, "sg_family_owner", nil}}))
			classRoutes(t, p, b, conn, fixture.Select(`SELECT a.amopstrategy FROM pg_amop a JOIN pg_opfamily f ON f.oid=a.amopfamily WHERE f.opfnamespace='public'::regnamespace AND f.opfmethod=783 AND f.opfname='sg_family_reused' AND a.amoplefttype=20 AND a.amoprighttype=20`, []string{"amopstrategy"}, []string{"INT2"}, [][]any{{int64(16)}}))
			for _, name := range []string{"gist_int2_ops", "gist_int4_ops"} {
				checkSupports(name, 1, 2, 3, 4, 5, 6, 7, 8, 9, 12)
			}
			classRoutes(t, p, b, conn, ginIDs("SELECT id FROM public.sg_family_rows WHERE s >= $1::smallint AND i <> $2::integer ORDER BY id", []int64{2}, -2, -2))
		}
		check()
		if !b.PG {
			for range 2 { // Replay an image, then its successor's, over the live installation.
				var dump bytes.Buffer
				if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
					t.Fatal(err)
				}
				emitted = dump.Bytes()
				if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(emitted)); err != nil {
					t.Fatal(err)
				}
				check()
			}
			if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
				t.Fatal(err)
			}
			run(amCount("SELECT count(*) FROM pg_extension WHERE extname='btree_gist'", 0))
			if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(emitted)); err != nil {
				t.Fatal(err)
			}
		} else if len(emitted) != 0 {
			run(fixture.Exec("DROP TABLE public.sg_family_rows", 0))
			run(fixture.Exec("DROP EXTENSION btree_gist", 0))
			run(fixture.Exec("DROP OPERATOR FAMILY public.sg_family_reused USING gist", 0))
			if _, err := conn.ExecContext(p.Ctx, string(emitted)); err != nil {
				t.Fatalf("PostgreSQL rejected actual native Dump: %v\n%s", err, emitted)
			}
		}
		check()
		run(fixture.Exec("CREATE INDEX sg_family_s ON public.sg_family_rows USING gist(s public.gist_int2_ops)", 0))
		run(fixture.Exec("DROP EXTENSION btree_gist CASCADE", 0))
		run(amCount(`SELECT count(*) FROM pg_opfamily WHERE opfname='sg_family_reused' AND opfnamespace='public'::regnamespace AND opfmethod=783`, 1))
		run(amCount(`SELECT count(*) FROM pg_amop a JOIN pg_opfamily f ON f.oid=a.amopfamily WHERE f.opfnamespace='public'::regnamespace AND f.opfmethod=783 AND f.opfname='sg_family_reused'`, 7))
	})
}

func TestReferenceBtreeGiSTScalarInstallCollisions(t *testing.T) {
	const classStatement = `SQL statement "CREATE OPERATOR CLASS gist_%[1]s_ops
DEFAULT FOR TYPE %[1]s USING gist
AS
	OPERATOR	1	<  ,
	OPERATOR	2	<= ,
	OPERATOR	3	=  ,
	OPERATOR	4	>= ,
	OPERATOR	5	>  ,
`
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		_, run := classConn(t, p, b)
		for _, q := range []string{
			"CREATE FUNCTION public.sg_distance(int2,int2) RETURNS int2 LANGUAGE sql IMMUTABLE AS 'SELECT $1'",
			"CREATE FUNCTION public.sg_distance(float8,float8) RETURNS float8 LANGUAGE sql IMMUTABLE AS 'SELECT $1'",
		} {
			run(fixture.Exec(q, 0))
		}
		for _, tc := range []struct{ create, drop, code, message, detail, context string }{
			{"CREATE OPERATOR public.<-> (LEFTARG=int2,RIGHTARG=int2,FUNCTION=public.sg_distance)", "DROP OPERATOR public.<-> (int2,int2)", "42723", "operator <-> already exists", "",
				"SQL statement \"CREATE OPERATOR <-> (\n\tLEFTARG = int2,\n\tRIGHTARG = int2,\n\tPROCEDURE = int2_dist,\n\tCOMMUTATOR = '<->'\n)\"\nextension script file \"btree_gist--1.2.sql\", near line 142"},
			{"CREATE OPERATOR public.<-> (LEFTARG=float8,RIGHTARG=float8,FUNCTION=public.sg_distance)", "DROP OPERATOR public.<-> (float8,float8)", "42723", "operator <-> already exists", "",
				"SQL statement \"CREATE OPERATOR <-> (\n\tLEFTARG = float8,\n\tRIGHTARG = float8,\n\tPROCEDURE = float8_dist,\n\tCOMMUTATOR = '<->'\n)\"\nextension script file \"btree_gist--1.2.sql\", near line 130"},
			{"CREATE OPERATOR CLASS public.sg_default DEFAULT FOR TYPE int4 USING gist AS OPERATOR 1 pg_catalog.<", "DROP OPERATOR FAMILY public.sg_default USING gist CASCADE", "42710",
				`could not make operator class "gist_int4_ops" be default for type int4`, `Operator class "sg_default" already is the default.`,
				fmt.Sprintf(classStatement, "int4") + `	FUNCTION	1	gbt_int4_consistent (internal, int4, int2, oid, internal),
	FUNCTION	2	gbt_int4_union (internal, internal),
	FUNCTION	3	gbt_int4_compress (internal),
	FUNCTION	4	gbt_decompress (internal),
	FUNCTION	5	gbt_int4_penalty (internal, internal, internal),
	FUNCTION	6	gbt_int4_picksplit (internal, internal),
	FUNCTION	7	gbt_int4_same (gbtreekey8, gbtreekey8, internal),
	STORAGE		gbtreekey8"
extension script file "btree_gist--1.2.sql", near line 447`},
			{"CREATE OPERATOR CLASS public.sg_default DEFAULT FOR TYPE numeric USING gist AS OPERATOR 1 pg_catalog.<", "DROP OPERATOR FAMILY public.sg_default USING gist CASCADE", "42710",
				`could not make operator class "gist_numeric_ops" be default for type pg_catalog.numeric`, `Operator class "sg_default" already is the default.`,
				fmt.Sprintf(classStatement, "numeric") + `	FUNCTION	1	gbt_numeric_consistent (internal, numeric, int2, oid, internal),
	FUNCTION	2	gbt_numeric_union (internal, internal),
	FUNCTION	3	gbt_numeric_compress (internal),
	FUNCTION	4	gbt_var_decompress (internal),
	FUNCTION	5	gbt_numeric_penalty (internal, internal, internal),
	FUNCTION	6	gbt_numeric_picksplit (internal, internal),
	FUNCTION	7	gbt_numeric_same (gbtreekey_var, gbtreekey_var, internal),
	STORAGE			gbtreekey_var"
extension script file "btree_gist--1.2.sql", near line 1385`},
			{"CREATE OPERATOR CLASS public.sg_default DEFAULT FOR TYPE bool USING gist AS OPERATOR 1 pg_catalog.<", "DROP OPERATOR FAMILY public.sg_default USING gist CASCADE", "42710",
				`could not make operator class "gist_bool_ops" be default for type bool`, `Operator class "sg_default" already is the default.`,
				fmt.Sprintf(classStatement, "bool") + `	OPERATOR	6	<> ,
	FUNCTION	1	gbt_bool_consistent (internal, bool, int2, oid, internal),
	FUNCTION	2	gbt_bool_union (internal, internal),
	FUNCTION	3	gbt_bool_compress (internal),
	FUNCTION	4	gbt_decompress (internal),
	FUNCTION	5	gbt_bool_penalty (internal, internal, internal),
	FUNCTION	6	gbt_bool_picksplit (internal, internal),
	FUNCTION	7	gbt_bool_same (gbtreekey2, gbtreekey2, internal),
	FUNCTION	9   gbt_bool_fetch (internal),
	STORAGE		gbtreekey2"
extension script file "btree_gist--1.6--1.7.sql", near line 60`},
		} {
			run(fixture.Exec(tc.create, 0))
			d := fixture.ControlsReferenceDiagnostic(tc.code, tc.message)
			d.Detail, d.Context = tc.detail, tc.context
			s := fixture.ErrorDiagnostic("CREATE EXTENSION btree_gist", d)
			s.ErrorStage = "execute"
			for _, attempt := range []fixture.Step{s, fixture.Prepared(s)} {
				run(attempt)
				run(amCount("SELECT count(*) FROM pg_extension WHERE extname='btree_gist'", 0))
				run(amCount("SELECT count(*) FROM pg_type WHERE typname LIKE '%gbtreekey%'", 0))
				run(amCount("SELECT count(*) FROM pg_opclass WHERE opcname LIKE 'gist\\_int_\\_ops'", 0))
			}
			run(fixture.Exec(tc.drop, 0))
		}
		run(fixture.Exec("CREATE EXTENSION btree_gist", 0))
	})
}
