package reference_test

import (
	"database/sql"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"stuntgres/reference/fixture"
)

func moneySelect(b fixture.Backend, query string, names, types []string, want [][]any, args ...any) fixture.Step {
	s := fixture.Select(query, names, types, want, args...)
	s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
		t.Helper()
		cols, err := rows.ColumnTypes()
		if err != nil {
			t.Fatal(err)
		}
		fixture.ScalarAssertDescription(t, cols, names, types)
		fixture.ScalarAssertMetadata(t, b.PG, cols)
		for i, c := range cols {
			if types[i] == "MONEY" {
				wantScan := reflect.TypeFor[string]()
				if b.PG {
					wantScan = reflect.TypeFor[any]()
				}
				if c.ScanType() != wantScan {
					t.Fatalf("%s ScanType=%v want %v", c.Name(), c.ScanType(), wantScan)
				}
			}
		}
	}
	return s
}

func TestReferenceBtreeGiSTCompoundDistance(t *testing.T) {
	fixture.SchemaReferenceCleanup(t, "cg_dist_moved")
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		run(fixture.Exec("SET lc_monetary='C'", 0))
		missingMoney := fixture.Diagnostic{
			Code: "42883", Message: "operator does not exist: money <-> money",
			Position: "19", Hint: compoundOperatorHint,
		}
		btreeGiSTDistanceUnavailable(t, p, b, conn, "SELECT '1'::money <-> '2'::money", missingMoney)

		run(fixture.Exec("CREATE EXTENSION btree_gist", 0))
		run(fixture.Exec("CREATE TYPE cg_dist_enum AS ENUM('z','a','m')", 0))

		const q = "SELECT $1::money <-> $2::money AS d, $2::money <-> $1::money AS rev, cash_dist($1::money,$2::money) AS named_d"
		held := classHeld(t, p, conn, q)
		check := func(left, right, want any) {
			t.Helper()
			step := moneySelect(b, q, []string{"d", "rev", "named_d"}, []string{"MONEY", "MONEY", "MONEY"}, [][]any{{want, want, want}}, left, right)
			classRoutes(t, p, b, conn, step)
			fixture.RunStep(t, p.Ctx, held, b.Recorder, step)
		}
		check("7.25", "2.00", "$5.25")
		check("-1.50", "2.25", "$3.75")
		check("0.00", "0.00", "$0.00")
		check(nil, "2.00", nil)
		check("7.25", nil, nil)
		check("92233720368547758.07", "0.00", "$92,233,720,368,547,758.07")
		check("-92233720368547758.07", "0.00", "$92,233,720,368,547,758.07")
		check("-92233720368547758.08", "-92233720368547758.08", "$0.00")

		// Overflow via parameterized query (avoids constant-fold ambiguity).
		for _, expr := range []string{"$1::money <-> $2::money", "cash_dist($1::money,$2::money)"} {
			oq := "SELECT " + expr
			oHeld := classHeld(t, p, conn, oq)
			for _, pair := range [][2]string{
				{"-92233720368547758.08", "0.00"},
				{"0.00", "-92233720368547758.08"},
				{"-92233720368547758.08", "92233720368547758.07"},
				{"92233720368547758.07", "-92233720368547758.08"},
			} {
				s := fixture.ImplicitError(oq, fixture.Diagnostic{Code: "22003", Message: "money out of range"}, pair[0], pair[1])
				s.ErrorStage = "execute"
				fixture.RunStep(t, p.Ctx, conn, b.Recorder, s)
				fixture.RunStep(t, p.Ctx, oHeld, b.Recorder, s)
			}
		}
		check("7.25", "2.00", "$5.25")

		// Nearest-neighbor ordering before and after index.
		run(fixture.Exec("CREATE TABLE cg_near_money(id int4 NOT NULL,m money)", 0))
		run(fixture.Exec("INSERT INTO cg_near_money VALUES (1,'-2.00'),(2,'0.00'),(3,'2.00'),(4,NULL),(5,'1.00')", 5))
		const nearSQL = "SELECT id,m <-> $1::money AS d FROM cg_near_money ORDER BY d,id LIMIT 4"
		nearHeld := classHeld(t, p, conn, nearSQL)
		nearWant := [][]any{{int64(2), "$0.00"}, {int64(5), "$1.00"}, {int64(1), "$2.00"}, {int64(3), "$2.00"}}
		checkNear := func() {
			t.Helper()
			s := moneySelect(b, nearSQL, []string{"id", "d"}, []string{"INT4", "MONEY"}, nearWant, "0.00")
			classRoutes(t, p, b, conn, s)
			fixture.RunStep(t, p.Ctx, nearHeld, b.Recorder, s)
		}
		checkNear()
		run(fixture.Exec("CREATE INDEX cg_near_money_g ON cg_near_money USING gist(m gist_cash_ops)", 0))
		checkNear()
		allNear := moneySelect(b, "SELECT id,m <-> $1::money AS d FROM cg_near_money ORDER BY d,id",
			[]string{"id", "d"}, []string{"INT4", "MONEY"},
			append(nearWant, []any{int64(4), nil}), "0.00")
		classRoutes(t, p, b, conn, allNear)

		// Absence of <-> on bit, varbit, and enum.
		for _, tc := range []struct{ query, sig string }{
			{"SELECT '100'::bit(3) <-> '000'::bit(3)", "bit <-> bit"},
			{"SELECT '01'::varbit <-> '1'::varbit", "bit varying <-> bit varying"},
			{"SELECT 'a'::cg_dist_enum <-> 'z'::cg_dist_enum", "cg_dist_enum <-> cg_dist_enum"},
		} {
			pos := utf8.RuneCountInString(tc.query[:strings.Index(tc.query, "<->")]) + 1
			d := fixture.Diagnostic{
				Code: "42883", Message: "operator does not exist: " + tc.sig,
				Position: fixture.Position(pos), Hint: compoundOperatorHint,
			}
			btreeGiSTDistanceUnavailable(t, p, b, conn, tc.query, d)
		}

		// Relocation and drop.
		run(fixture.Exec("CREATE SCHEMA cg_dist_moved", 0))
		run(fixture.Exec("ALTER EXTENSION btree_gist SET SCHEMA cg_dist_moved", 0))
		btreeGiSTDistanceUnavailable(t, p, b, conn, "SELECT '1'::money <-> '2'::money", missingMoney)
		classRoutes(t, p, b, conn, moneySelect(b,
			"SELECT '7.25'::money OPERATOR(cg_dist_moved.<->) '2.00'::money AS d,cg_dist_moved.cash_dist('7.25'::money,'2.00'::money) AS named_d",
			[]string{"d", "named_d"}, []string{"MONEY", "MONEY"}, [][]any{{"$5.25", "$5.25"}}))
		run(fixture.Exec("SET search_path TO cg_dist_moved, public", 0))
		classRoutes(t, p, b, conn, moneySelect(b, "SELECT '3.00'::money <-> '2.00'::money AS d",
			[]string{"d"}, []string{"MONEY"}, [][]any{{"$1.00"}}))
		run(fixture.Exec("DROP INDEX cg_near_money_g", 0))
		run(fixture.Exec("DROP EXTENSION btree_gist", 0))
		btreeGiSTDistanceUnavailable(t, p, b, conn, "SELECT '1'::money <-> '2'::money", missingMoney)
	})
}

func TestReferenceBtreeGiSTCompoundAuthority(t *testing.T) {
	const role = "cg_compound_authority_user"
	fixture.RoleReferenceCleanup(t, []string{role})
	fixture.SchemaReferenceCleanup(t, "cg_dist_private")
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		run(fixture.Exec("SET lc_monetary='C'", 0))
		run(fixture.Exec("CREATE EXTENSION btree_gist", 0))
		run(fixture.Exec("CREATE ROLE "+role, 0))
		run(fixture.Exec("CREATE TABLE cg_auth(m money)", 0))
		run(fixture.Exec("INSERT INTO cg_auth VALUES (NULL),('1.00')", 2))
		run(fixture.Exec("GRANT USAGE ON SCHEMA public TO "+role, 0))
		run(fixture.Exec("GRANT SELECT ON TABLE cg_auth TO "+role, 0))
		run(fixture.Exec("REVOKE EXECUTE ON FUNCTION cash_dist(money,money) FROM PUBLIC", 0))
		run(fixture.Exec("SET ROLE "+role, 0))
		want := fixture.ControlsReferenceDiagnostic("42501", "permission denied for function cash_dist")
		for _, q := range []string{
			"SELECT cash_dist('1.00'::money,'2.00'::money)",
			"SELECT '1.00'::money <-> '2.00'::money",
			"SELECT cash_dist(m,'2.00'::money) FROM cg_auth WHERE m IS NULL",
			"SELECT m <-> '2.00'::money FROM cg_auth WHERE m IS NULL",
		} {
			classRoutes(t, p, b, conn, fixture.ImplicitError(q, want))
		}
		classRoutes(t, p, b, conn, moneySelect(b,
			"SELECT cash_dist(NULL::money,'2.00'::money) AS f,NULL::money <-> '2.00'::money AS op",
			[]string{"f", "op"}, []string{"MONEY", "MONEY"}, [][]any{{nil, nil}}))
		run(fixture.Exec("RESET ROLE", 0))

		run(fixture.Exec("GRANT EXECUTE ON FUNCTION cash_dist(money,money) TO "+role, 0))
		run(fixture.Exec("ALTER FUNCTION cash_dist(money,money) SECURITY DEFINER SET search_path TO pg_catalog", 0))
		run(fixture.Exec("SET ROLE "+role, 0))
		classRoutes(t, p, b, conn, moneySelect(b,
			"SELECT cash_dist(m,$1::money) AS f,m <-> $1::money AS op FROM cg_auth ORDER BY m",
			[]string{"f", "op"}, []string{"MONEY", "MONEY"}, [][]any{{"$1.00", "$1.00"}, {nil, nil}}, "2.00"))
		run(fixture.Exec("RESET ROLE", 0))

		run(fixture.Exec("CREATE SCHEMA cg_dist_private", 0))
		run(fixture.Exec("ALTER FUNCTION public.cash_dist(money,money) SET SCHEMA cg_dist_private", 0))
		run(fixture.Exec("SET ROLE "+role, 0))
		classRoutes(t, p, b, conn, moneySelect(b, "SELECT '7.25'::money OPERATOR(public.<->) '2.00'::money AS d",
			[]string{"d"}, []string{"MONEY"}, [][]any{{"$5.25"}}))
		btreeGiSTDistanceUnavailable(t, p, b, conn, "SELECT cg_dist_private.cash_dist('7.25'::money,'2.00'::money)",
			fixture.Diagnostic{Code: "42501", Message: "permission denied for schema cg_dist_private", Position: "8"})
		run(fixture.Exec("RESET ROLE", 0))
		run(fixture.Exec("REVOKE EXECUTE ON FUNCTION cg_dist_private.cash_dist(money,money) FROM "+role, 0))
		run(fixture.Exec("SET ROLE "+role, 0))
		classRoutes(t, p, b, conn, fixture.ImplicitError("SELECT '7.25'::money OPERATOR(public.<->) '2.00'::money", want))
		run(fixture.Exec("RESET ROLE", 0))
	})
}
