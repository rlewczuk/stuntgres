package reference_test

import (
	"database/sql"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"stuntgres/reference/fixture"
)

func oidSelect(b fixture.Backend, query string, names, types []string, want [][]any, args ...any) fixture.Step {
	expected := want
	if b.PG {
		expected = make([][]any, len(want))
		for r, row := range want {
			cp := make([]any, len(row))
			for c, v := range row {
				if types[c] == "OID" && v != nil {
					cp[c] = fmt.Sprint(v)
				} else {
					cp[c] = v
				}
			}
			expected[r] = cp
		}
	}
	s := fixture.Select(query, names, types, expected, args...)
	s.CheckRaw = func(t *testing.T, column, row int, value any) bool {
		if types[column] != "OID" {
			return false
		}
		w := want[row][column]
		if w == nil {
			if value != nil {
				t.Fatalf("OID NULL carrier %T", value)
			}
			return true
		}
		if b.PG {
			raw, ok := value.([]byte)
			if !ok || raw == nil || string(raw) != fmt.Sprint(w) {
				t.Fatalf("OID carrier %T %v want %q", value, value, fmt.Sprint(w))
			}
		} else if raw, ok := value.(int64); !ok || raw != w {
			t.Fatalf("OID carrier %T %v want %v", value, value, w)
		}
		return true
	}
	s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
		t.Helper()
		cols, err := rows.ColumnTypes()
		if err != nil {
			t.Fatal(err)
		}
		fixture.ScalarAssertDescription(t, cols, names, types)
		fixture.ScalarAssertMetadata(t, b.PG, cols)
		for i, c := range cols {
			if types[i] == "OID" {
				wantScan := reflect.TypeFor[int64]()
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

func TestReferenceBtreeGiSTNetworkDistance(t *testing.T) {
	fixture.SchemaReferenceCleanup(t, "ng_dist_moved")
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		missingOID := fixture.Diagnostic{
			Code: "42883", Message: "operator does not exist: oid <-> oid",
			Position: "15", Hint: compoundOperatorHint,
		}
		btreeGiSTDistanceUnavailable(t, p, b, conn, "SELECT 1::oid <-> 2::oid", missingOID)

		run(fixture.Exec("CREATE EXTENSION btree_gist", 0))

		const q = "SELECT $1::oid <-> $2::oid AS d, $2::oid <-> $1::oid AS rev, oid_dist($1::oid,$2::oid) AS named_d"
		held := classHeld(t, p, conn, q)
		check := func(left, right, want any) {
			t.Helper()
			step := oidSelect(b, q, []string{"d", "rev", "named_d"}, []string{"OID", "OID", "OID"}, [][]any{{want, want, want}}, left, right)
			classRoutes(t, p, b, conn, step)
			fixture.RunStep(t, p.Ctx, held, b.Recorder, step)
		}
		check("10", "3", int64(7))
		check("0", "0", int64(0))
		check("0", "4294967295", int64(4294967295))
		check("4294967295", "0", int64(4294967295))
		check("2147483648", "2147483647", int64(1))
		check("4294967295", "4294967295", int64(0))
		check(nil, "2", nil)
		check("7", nil, nil)
		check(nil, nil, nil)

		// Nearest-neighbor ordering before and after GiST index.
		run(fixture.Exec("CREATE TABLE ng_near_oid(id int4 NOT NULL,o oid)", 0))
		run(fixture.Exec("INSERT INTO ng_near_oid VALUES (1,0),(2,100),(3,105),(4,NULL),(5,95),(6,4294967295)", 6))
		const nearSQL = "SELECT id,o <-> $1::oid AS d FROM ng_near_oid ORDER BY d,id LIMIT 4"
		nearHeld := classHeld(t, p, conn, nearSQL)
		nearWant := [][]any{{int64(2), int64(0)}, {int64(3), int64(5)}, {int64(5), int64(5)}, {int64(1), int64(100)}}
		checkNear := func() {
			t.Helper()
			s := oidSelect(b, nearSQL, []string{"id", "d"}, []string{"INT4", "OID"}, nearWant, "100")
			classRoutes(t, p, b, conn, s)
			fixture.RunStep(t, p.Ctx, nearHeld, b.Recorder, s)
		}
		checkNear()
		run(fixture.Exec("CREATE INDEX ng_near_oid_g ON ng_near_oid USING gist(o gist_oid_ops)", 0))
		checkNear()
		allNear := oidSelect(b, "SELECT id,o <-> $1::oid AS d FROM ng_near_oid ORDER BY d,id",
			[]string{"id", "d"}, []string{"INT4", "OID"},
			append(nearWant, []any{int64(6), int64(4294967195)}, []any{int64(4), nil}), "100")
		classRoutes(t, p, b, conn, allNear)

		// Absence of <-> on inet, cidr, macaddr, macaddr8, and uuid.
		for _, tc := range []struct{ query, sig string }{
			{"SELECT '10.0.0.1/24'::inet <-> '10.0.0.2/24'::inet", "inet <-> inet"},
			{"SELECT '10.0.0.0/24'::cidr <-> '10.0.1.0/24'::cidr", "cidr <-> cidr"},
			{"SELECT '08:00:2b:01:02:03'::macaddr <-> '08:00:2b:01:02:04'::macaddr", "macaddr <-> macaddr"},
			{"SELECT '08:00:2b:ff:fe:01:02:03'::macaddr8 <-> '08:00:2b:ff:fe:01:02:04'::macaddr8", "macaddr8 <-> macaddr8"},
			{"SELECT '00000000-0000-0000-0000-000000000000'::uuid <-> 'ffffffff-ffff-ffff-ffff-ffffffffffff'::uuid", "uuid <-> uuid"},
		} {
			pos := utf8.RuneCountInString(tc.query[:strings.Index(tc.query, "<->")]) + 1
			d := fixture.Diagnostic{
				Code: "42883", Message: "operator does not exist: " + tc.sig,
				Position: fixture.Position(pos), Hint: compoundOperatorHint,
			}
			btreeGiSTDistanceUnavailable(t, p, b, conn, tc.query, d)
		}

		// Relocation and drop.
		run(fixture.Exec("CREATE SCHEMA ng_dist_moved", 0))
		run(fixture.Exec("ALTER EXTENSION btree_gist SET SCHEMA ng_dist_moved", 0))
		btreeGiSTDistanceUnavailable(t, p, b, conn, "SELECT 1::oid <-> 2::oid", missingOID)
		classRoutes(t, p, b, conn, oidSelect(b,
			"SELECT 10::oid OPERATOR(ng_dist_moved.<->) 3::oid AS d,ng_dist_moved.oid_dist(10::oid,3::oid) AS named_d",
			[]string{"d", "named_d"}, []string{"OID", "OID"}, [][]any{{int64(7), int64(7)}}))
		run(fixture.Exec("SET search_path TO ng_dist_moved, public", 0))
		classRoutes(t, p, b, conn, oidSelect(b, "SELECT 3::oid <-> 2::oid AS d",
			[]string{"d"}, []string{"OID"}, [][]any{{int64(1)}}))
		run(fixture.Exec("DROP INDEX ng_near_oid_g", 0))
		run(fixture.Exec("DROP EXTENSION btree_gist", 0))
		btreeGiSTDistanceUnavailable(t, p, b, conn, "SELECT 1::oid <-> 2::oid", missingOID)
	})
}

func TestReferenceBtreeGiSTNetworkAuthority(t *testing.T) {
	const role = "ng_network_authority_user"
	fixture.RoleReferenceCleanup(t, []string{role})
	fixture.SchemaReferenceCleanup(t, "ng_dist_private")
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		run(fixture.Exec("CREATE EXTENSION btree_gist", 0))
		run(fixture.Exec("CREATE ROLE "+role, 0))
		run(fixture.Exec("CREATE TABLE ng_auth(o oid)", 0))
		run(fixture.Exec("INSERT INTO ng_auth VALUES (NULL),(10)", 2))
		run(fixture.Exec("GRANT USAGE ON SCHEMA public TO "+role, 0))
		run(fixture.Exec("GRANT SELECT ON TABLE ng_auth TO "+role, 0))
		run(fixture.Exec("REVOKE EXECUTE ON FUNCTION oid_dist(oid,oid) FROM PUBLIC", 0))
		run(fixture.Exec("SET ROLE "+role, 0))
		want := fixture.ControlsReferenceDiagnostic("42501", "permission denied for function oid_dist")
		for _, q := range []string{
			"SELECT oid_dist(10::oid,3::oid)",
			"SELECT 10::oid <-> 3::oid",
			"SELECT oid_dist(o,3::oid) FROM ng_auth WHERE o IS NULL",
			"SELECT o <-> 3::oid FROM ng_auth WHERE o IS NULL",
		} {
			classRoutes(t, p, b, conn, fixture.ImplicitError(q, want))
		}
		classRoutes(t, p, b, conn, oidSelect(b,
			"SELECT oid_dist(NULL::oid,3::oid) AS f,NULL::oid <-> 3::oid AS op",
			[]string{"f", "op"}, []string{"OID", "OID"}, [][]any{{nil, nil}}))
		run(fixture.Exec("RESET ROLE", 0))

		run(fixture.Exec("GRANT EXECUTE ON FUNCTION oid_dist(oid,oid) TO "+role, 0))
		run(fixture.Exec("ALTER FUNCTION oid_dist(oid,oid) SECURITY DEFINER SET search_path TO pg_catalog", 0))
		run(fixture.Exec("SET ROLE "+role, 0))
		classRoutes(t, p, b, conn, oidSelect(b,
			"SELECT oid_dist(o,$1::oid) AS f,o <-> $1::oid AS op FROM ng_auth ORDER BY o",
			[]string{"f", "op"}, []string{"OID", "OID"}, [][]any{{int64(7), int64(7)}, {nil, nil}}, "3"))
		run(fixture.Exec("RESET ROLE", 0))

		run(fixture.Exec("CREATE SCHEMA ng_dist_private", 0))
		run(fixture.Exec("ALTER FUNCTION public.oid_dist(oid,oid) SET SCHEMA ng_dist_private", 0))
		run(fixture.Exec("SET ROLE "+role, 0))
		classRoutes(t, p, b, conn, oidSelect(b, "SELECT 10::oid OPERATOR(public.<->) 3::oid AS d",
			[]string{"d"}, []string{"OID"}, [][]any{{int64(7)}}))
		btreeGiSTDistanceUnavailable(t, p, b, conn, "SELECT ng_dist_private.oid_dist(10::oid,3::oid)",
			fixture.Diagnostic{Code: "42501", Message: "permission denied for schema ng_dist_private", Position: "8"})
		run(fixture.Exec("RESET ROLE", 0))
		run(fixture.Exec("REVOKE EXECUTE ON FUNCTION ng_dist_private.oid_dist(oid,oid) FROM "+role, 0))
		run(fixture.Exec("SET ROLE "+role, 0))
		classRoutes(t, p, b, conn, fixture.ImplicitError("SELECT 10::oid OPERATOR(public.<->) 3::oid", want))
		run(fixture.Exec("RESET ROLE", 0))
	})
}
