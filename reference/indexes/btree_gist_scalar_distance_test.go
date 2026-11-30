package reference_test

import (
	"database/sql"
	"math"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

type btreeGiSTDistanceCase struct {
	typ, a, b, overflow string
	baseline            any
	min, max            int64 // Integer endpoints; zero for floating-point signatures.
	floatMax            string
}

func TestReferenceBtreeGiSTScalarDistance(t *testing.T) {
	fixture.SchemaReferenceCleanup(t, "bg_dist_moved")
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		missingInt := fixture.Diagnostic{Code: "42883", Message: "operator does not exist: integer <-> integer", Position: "10", Hint: "No operator matches the given name and argument types. You might need to add explicit type casts."}
		btreeGiSTDistanceUnavailable(t, p, b, conn, "SELECT 3 <-> 2", missingInt)
		run(fixture.Exec("CREATE EXTENSION btree_gist", 0))
		for _, tc := range []btreeGiSTDistanceCase{
			{typ: "int2", a: "7", b: "2", baseline: int64(5), min: -32768, max: 32767, overflow: "smallint out of range"},
			{typ: "int4", a: "7", b: "2", baseline: int64(5), min: -2147483648, max: 2147483647, overflow: "integer out of range"},
			{typ: "int8", a: "7", b: "2", baseline: int64(5), min: -9223372036854775808, max: 9223372036854775807, overflow: "bigint out of range"},
			{typ: "float4", a: "1.5", b: "0.25", baseline: 1.25, floatMax: "3.4028234663852886e38", overflow: "value out of range: overflow"},
			{typ: "float8", a: "-0.0", b: "0.0", baseline: float64(0), floatMax: "1.7976931348623157e308", overflow: "value out of range: overflow"},
		} {
			btreeGiSTDistanceArithmetic(t, p, b, conn, tc)
			btreeGiSTDistanceNearest(t, p, b, conn, run, tc.typ)
		}
		btreeGiSTDistanceResolution(t, p, b, conn)
		missingBool := missingInt
		missingBool.Message, missingBool.Position = "operator does not exist: boolean <-> boolean", "13"
		btreeGiSTDistanceUnavailable(t, p, b, conn, "SELECT true <-> false", missingBool)

		run(fixture.Exec("CREATE SCHEMA bg_dist_moved", 0))
		run(fixture.Exec("ALTER EXTENSION btree_gist SET SCHEMA bg_dist_moved", 0))
		btreeGiSTDistanceUnavailable(t, p, b, conn, "SELECT 3 <-> 2", missingInt)
		classRoutes(t, p, b, conn, btreeGiSTScalarSelect(b,
			"SELECT 7 OPERATOR(bg_dist_moved.<->) 2 AS d,bg_dist_moved.int4_dist(7,2) AS named_d",
			[]string{"d", "named_d"}, []string{"INT4", "INT4"}, [][]any{{int64(5), int64(5)}}))
		run(fixture.Exec("SET search_path TO bg_dist_moved, public", 0))
		classRoutes(t, p, b, conn, btreeGiSTScalarSelect(b, "SELECT 3 <-> 2 AS d", []string{"d"}, []string{"INT4"}, [][]any{{int64(1)}}))
		run(fixture.Exec("DROP EXTENSION btree_gist", 0))
		btreeGiSTDistanceUnavailable(t, p, b, conn, "SELECT 3 <-> 2", missingInt)
	})
}

func TestReferenceBtreeGiSTScalarAuthority(t *testing.T) {
	const role = "bg_scalar_authority_user"
	fixture.RoleReferenceCleanup(t, []string{role})
	fixture.SchemaReferenceCleanup(t, "distance_private")
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		run(fixture.Exec("CREATE EXTENSION btree_gist", 0))
		translate := btreeGiSTScalarSelect(b,
			"SELECT gist_translate_cmptype_btree(-1) AS invalid,gist_translate_cmptype_btree(3) AS equal,gist_translate_cmptype_btree(6) AS not_equal,gist_translate_cmptype_btree(NULL) AS missing",
			[]string{"invalid", "equal", "not_equal", "missing"}, []string{"INT2", "INT2", "INT2", "INT2"}, [][]any{{int64(0), int64(3), int64(0), nil}})
		classRoutes(t, p, b, conn, translate)
		run(fixture.Exec("CREATE ROLE "+role, 0))
		run(fixture.Exec("CREATE TABLE bg_scalar_authority(v int4)", 0))
		run(fixture.Exec("INSERT INTO bg_scalar_authority VALUES (NULL),(1)", 2))
		run(fixture.Exec("GRANT USAGE ON SCHEMA public TO "+role, 0))
		run(fixture.Exec("GRANT SELECT ON TABLE bg_scalar_authority TO "+role, 0))
		run(fixture.Exec("REVOKE EXECUTE ON FUNCTION int4_dist(int4,int4) FROM PUBLIC", 0))
		run(fixture.Exec("SET ROLE "+role, 0))
		want := fixture.ControlsReferenceDiagnostic("42501", "permission denied for function int4_dist")
		for _, q := range []string{
			"SELECT int4_dist(1,2)",
			"SELECT 1 <-> 2",
			"SELECT int4_dist(v,2) FROM bg_scalar_authority WHERE v IS NULL",
			"SELECT v <-> 2 FROM bg_scalar_authority WHERE v IS NULL",
		} {
			classRoutes(t, p, b, conn, fixture.ImplicitError(q, want))
		}
		nulls := btreeGiSTScalarSelect(b, "SELECT int4_dist(NULL::int4,2) AS f,NULL::int4 <-> 2 AS op",
			[]string{"f", "op"}, []string{"INT4", "INT4"}, [][]any{{nil, nil}})
		classRoutes(t, p, b, conn, nulls)
		run(fixture.Exec("RESET ROLE", 0))
		run(fixture.Exec("GRANT EXECUTE ON FUNCTION int4_dist(int4,int4) TO "+role, 0))
		run(fixture.Exec("ALTER FUNCTION int4_dist(int4,int4) SECURITY DEFINER SET search_path TO pg_catalog", 0))
		run(fixture.Exec("SET ROLE "+role, 0))
		positive := btreeGiSTScalarSelect(b, "SELECT int4_dist(v,$1::int4) AS f,v <-> $1::int4 AS op FROM bg_scalar_authority ORDER BY v",
			[]string{"f", "op"}, []string{"INT4", "INT4"}, [][]any{{int64(1), int64(1)}, {nil, nil}}, int64(2))
		classRoutes(t, p, b, conn, positive)
		run(fixture.Exec("RESET ROLE", 0))

		run(fixture.Exec("CREATE SCHEMA distance_private", 0))
		run(fixture.Exec("ALTER FUNCTION public.int4_dist(int4,int4) SET SCHEMA distance_private", 0))
		run(fixture.Exec("SET ROLE "+role, 0))
		classRoutes(t, p, b, conn, btreeGiSTScalarSelect(b, "SELECT 7 OPERATOR(public.<->) 2 AS d",
			[]string{"d"}, []string{"INT4"}, [][]any{{int64(5)}}))
		btreeGiSTDistanceUnavailable(t, p, b, conn, "SELECT distance_private.int4_dist(7,2)",
			fixture.Diagnostic{Code: "42501", Message: "permission denied for schema distance_private", Position: "8"})
		run(fixture.Exec("RESET ROLE", 0))
		run(fixture.Exec("REVOKE EXECUTE ON FUNCTION distance_private.int4_dist(int4,int4) FROM "+role, 0))
		run(fixture.Exec("SET ROLE "+role, 0))
		classRoutes(t, p, b, conn, fixture.ImplicitError("SELECT 7 OPERATOR(public.<->) 2", want))
		run(fixture.Exec("RESET ROLE", 0))
	})
}

func btreeGiSTDistanceUnavailable(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn, q string, want fixture.Diagnostic) {
	t.Helper()
	s := fixture.ImplicitError(q, want)
	s.SelectRows, s.ErrorStage = true, "execute"
	fixture.RunStep(t, p.Ctx, conn, b.Recorder, s)
	s.Prepared, s.ErrorStage = true, "prepare"
	fixture.RunStep(t, p.Ctx, conn, b.Recorder, s)
}

func btreeGiSTDistanceArithmetic(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn, tc btreeGiSTDistanceCase) {
	t.Helper()
	pairSQL := func(a, z string) string {
		return "SELECT " + a + " <-> " + z + " AS d," + z + " <-> " + a + " AS reverse_d," + tc.typ + "_dist(" + a + "," + z + ") AS named_d"
	}
	meta := strings.ToUpper(tc.typ)
	result := func(q string, want any, args ...any) fixture.Step {
		return btreeGiSTScalarSelect(b, q, []string{"d", "reverse_d", "named_d"}, []string{meta, meta, meta}, [][]any{{want, want, want}}, args...)
	}
	classRoutes(t, p, b, conn, result(pairSQL("'"+tc.a+"'::"+tc.typ, "'"+tc.b+"'::"+tc.typ), tc.baseline))

	a, z := "$1::"+tc.typ, "$2::"+tc.typ
	query := pairSQL(a, z)
	held := classHeld(t, p, conn, query)
	check := func(left, right, want any) {
		s := result(query, want, left, right)
		fixture.RunStep(t, p.Ctx, conn, b.Recorder, s)
		fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
	}
	check(tc.a, tc.b, tc.baseline)
	check(nil, tc.b, nil)
	check(tc.a, nil, nil)

	var overflow [][2]any
	if tc.floatMax == "" {
		check(tc.max, int64(0), tc.max)
		check(tc.min+1, int64(0), tc.max)
		check(tc.min, tc.min, int64(0))
		check(tc.max, tc.max, int64(0))
		if tc.typ == "int8" {
			check(int64(9007199254740993), int64(9007199254740992), int64(1))
		}
		overflow = [][2]any{{tc.min, int64(0)}, {tc.max, tc.min}}
	} else {
		for _, pair := range [][2]string{{"NaN", "NaN"}, {"Infinity", "Infinity"}, {"-Infinity", "-Infinity"}, {"-0.0", "0.0"}} {
			check(pair[0], pair[1], float64(0))
		}
		for _, pair := range [][2]string{{"NaN", "Infinity"}, {"NaN", "-Infinity"}, {"NaN", "1"}, {"Infinity", "-Infinity"}, {"Infinity", "1"}, {"-Infinity", "1"}} {
			check(pair[0], pair[1], math.Inf(1))
		}
		if tc.typ == "float4" {
			// 1 + 2^-24 is exactly halfway to the next binary32 value.
			check("1", "-0.000000059604644775390625", float64(1))
		}
		overflow = [][2]any{{tc.floatMax, "-" + tc.floatMax}}
	}
	// Bind actual arguments: Prepare must succeed without evaluating the bad
	// subtraction. Exec drains the SELECT so streaming cannot hide the error.
	for _, expression := range []string{a + " <-> " + z, tc.typ + "_dist(" + a + "," + z + ")"} {
		q := "SELECT " + expression
		failed := classHeld(t, p, conn, q)
		for _, pair := range overflow {
			for _, operands := range [][2]any{pair, {pair[1], pair[0]}} {
				s := fixture.ImplicitError(q, fixture.Diagnostic{Code: "22003", Message: tc.overflow}, operands[:]...)
				s.ErrorStage = "execute"
				fixture.RunStep(t, p.Ctx, conn, b.Recorder, s)
				fixture.RunStep(t, p.Ctx, failed, b.Recorder, s)
			}
		}
	}
	check(tc.a, tc.b, tc.baseline)
}

func btreeGiSTDistanceResolution(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn) {
	t.Helper()
	for _, tc := range []struct {
		a, z, typ string
		want      any
	}{
		{"3::int2", "2::int4", "INT4", int64(1)},
		{"3::int4", "2::int8", "INT8", int64(1)},
		{"3::float4", "2::float8", "FLOAT8", float64(1)},
		{"3::int4", "2::float4", "FLOAT4", float64(1)},
		{"3::int2", "'2'", "INT2", int64(1)},
		{"3::numeric", "2::numeric", "FLOAT8", float64(1)},
	} {
		q := "SELECT " + tc.a + " <-> " + tc.z + " AS d," + tc.z + " <-> " + tc.a + " AS reverse_d"
		classRoutes(t, p, b, conn, btreeGiSTScalarSelect(b, q, []string{"d", "reverse_d"}, []string{tc.typ, tc.typ}, [][]any{{tc.want, tc.want}}))
	}

	// The coerced numeric expression resolves to FLOAT8, not to a numeric
	// strategy. Among these classes, only the five exact signatures own 15.
	const strategies = `SELECT c.opcname::text AS class_name,a.amopstrategy FROM pg_opclass c
		JOIN pg_amop a ON a.amopfamily=c.opcfamily
		WHERE c.opcnamespace='public'::regnamespace AND c.opcmethod=783
		  AND c.opcname IN ('gist_int2_ops','gist_int4_ops','gist_int8_ops','gist_float4_ops','gist_float8_ops','gist_numeric_ops','gist_bool_ops')
		  AND a.amopstrategy=15 AND a.amoppurpose='o' ORDER BY class_name`
	classRoutes(t, p, b, conn, fixture.Select(strategies, []string{"class_name", "amopstrategy"}, []string{"TEXT", "INT2"}, [][]any{
		{"gist_float4_ops", int64(15)}, {"gist_float8_ops", int64(15)}, {"gist_int2_ops", int64(15)},
		{"gist_int4_ops", int64(15)}, {"gist_int8_ops", int64(15)},
	}))
}

func btreeGiSTDistanceNearest(t *testing.T, p *fixture.Pair, b fixture.Backend, conn *sql.Conn, run func(fixture.Step), typ string) {
	t.Helper()
	table := "bg_near_" + typ
	run(fixture.Exec("CREATE TABLE "+table+"(id int4 NOT NULL,v "+typ+")", 0))
	run(fixture.Exec("INSERT INTO "+table+" VALUES (1,-2),(2,0),(3,2),(4,NULL),(5,1)", 5))
	probe := "$1::" + typ
	project := "SELECT id,v <-> " + probe + " AS d FROM " + table
	all := project + " ORDER BY d,id"
	limited := all + " LIMIT 4"
	filtered := project + " WHERE v >= " + probe + " ORDER BY d,id LIMIT 2"
	allHeld := classHeld(t, p, conn, all)
	limitHeld := classHeld(t, p, conn, limited)
	filterHeld := classHeld(t, p, conn, filtered)
	zero, one, two := any(int64(0)), any(int64(1)), any(int64(2))
	if typ == "float4" || typ == "float8" {
		zero, one, two = float64(0), float64(1), float64(2)
	}
	want := [][]any{{int64(2), zero}, {int64(5), one}, {int64(1), two}, {int64(3), two}, {int64(4), nil}}
	check := func(h fixture.HeldStatement, rows [][]any, value any) {
		s := btreeGiSTScalarSelect(b, h.SQL, []string{"id", "d"}, []string{"INT4", strings.ToUpper(typ)}, rows, value)
		classRoutes(t, p, b, conn, s)
		fixture.RunStep(t, p.Ctx, h, b.Recorder, s)
	}
	checkNearest := func() {
		check(limitHeld, want[:4], zero)
		check(allHeld, want, zero)
		check(filterHeld, want[:2], zero)
	}
	checkNearest()
	run(fixture.Exec("CREATE INDEX "+table+"_g ON "+table+" USING gist(v gist_"+typ+"_ops)", 0))
	// An index does not confer a physical KNN plan; the total SQL order, ties
	// and NULL placement must be the same with or without it.
	checkNearest()
	check(limitHeld, [][]any{{int64(1), nil}, {int64(2), nil}, {int64(3), nil}, {int64(4), nil}}, nil)
	check(filterHeld, nil, nil)
	run(fixture.Exec("DROP TABLE "+table, 0))
}
