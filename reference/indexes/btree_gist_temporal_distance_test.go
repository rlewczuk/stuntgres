package reference_test

import (
	"database/sql"
	"reflect"
	"testing"

	"stuntgres/reference/fixture"
)

func temporalDistSelect(b fixture.Backend, query string, names, types []string, want [][]any, args ...any) fixture.Step {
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
			switch types[i] {
			case "INTERVAL":
				wantScan := reflect.TypeFor[string]()
				if b.PG {
					wantScan = reflect.TypeFor[any]()
				}
				if c.ScanType() != wantScan {
					t.Fatalf("%s ScanType=%v want %v", c.Name(), c.ScanType(), wantScan)
				}
			case "INT4":
				wantScan := reflect.TypeFor[int64]()
				if b.PG {
					wantScan = reflect.TypeFor[int32]()
				}
				if c.ScanType() != wantScan {
					t.Fatalf("%s ScanType=%v want %v", c.Name(), c.ScanType(), wantScan)
				}
			}
		}
	}
	return s
}

func TestReferenceBtreeGiSTTemporalDistance(t *testing.T) {
	const role = "tg_dist_authority_user"
	fixture.RoleReferenceCleanup(t, []string{role})
	fixture.SchemaReferenceCleanup(t, "tg_dist_moved")
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		run(fixture.Exec("SET TimeZone='UTC'", 0))

		missingDate := fixture.Diagnostic{
			Code: "42883", Message: "operator does not exist: date <-> date",
			Position: "27", Hint: compoundOperatorHint,
		}
		btreeGiSTDistanceUnavailable(t, p, b, conn, "SELECT '2026-01-01'::date <-> '2026-01-02'::date", missingDate)

		run(fixture.Exec("CREATE EXTENSION btree_gist", 0))

		// 1. Direct & prepared evaluation of <-> and named *_dist functions.
		checkPair := func(sqlType, fn, resType string, pairs [][3]any, errCode, errMsg string, errPairs [][2]string) {
			t.Helper()
			q := "SELECT $1::" + sqlType + " <-> $2::" + sqlType + " AS d, $2::" + sqlType + " <-> $1::" + sqlType + " AS rev, " + fn + "($1::" + sqlType + ",$2::" + sqlType + ") AS named_d"
			held := classHeld(t, p, conn, q)
			for _, tc := range pairs {
				step := temporalDistSelect(b, q, []string{"d", "rev", "named_d"}, []string{resType, resType, resType}, [][]any{{tc[2], tc[2], tc[2]}}, tc[0], tc[1])
				classRoutes(t, p, b, conn, step)
				fixture.RunStep(t, p.Ctx, held, b.Recorder, step)
			}
			for _, expr := range []string{"$1::" + sqlType + " <-> $2::" + sqlType, fn + "($1::" + sqlType + ",$2::" + sqlType + ")"} {
				eq := "SELECT " + expr
				eHeld := classHeld(t, p, conn, eq)
				for _, ep := range errPairs {
					s := fixture.ImplicitError(eq, fixture.Diagnostic{Code: errCode, Message: errMsg}, ep[0], ep[1])
					s.ErrorStage = "execute"
					fixture.RunStep(t, p.Ctx, conn, b.Recorder, s)
					fixture.RunStep(t, p.Ctx, eHeld, b.Recorder, s)
				}
			}
		}

		checkPair("date", "date_dist", "INT4", [][3]any{
			{"2026-01-10", "2026-01-01", int64(9)},
			{"2026-01-01", "2026-01-10", int64(9)},
			{"2026-01-01", "2026-01-01", int64(0)},
			{nil, "2026-01-01", nil},
			{"2026-01-01", nil, nil},
		}, "22008", "cannot subtract infinite dates", [][2]string{
			{"infinity", "2026-01-01"},
			{"2026-01-01", "-infinity"},
			{"infinity", "infinity"},
			{"-infinity", "infinity"},
		})

		checkPair("time", "time_dist", "INTERVAL", [][3]any{
			{"00:00:00", "24:00:00", "24:00:00"},
			{"12:00:00", "09:30:00", "02:30:00"},
			{"09:30:00", "12:00:00", "02:30:00"},
			{"12:00:00", "12:00:00", "00:00:00"},
			{nil, "12:00:00", nil},
			{"12:00:00", nil, nil},
		}, "", "", nil)

		checkPair("timestamp", "ts_dist", "INTERVAL", [][3]any{
			{"2026-01-03 12:30:00", "2026-01-01 10:00:00", "2 days 02:30:00"},
			{"2026-01-01 10:00:00", "2026-01-01 10:00:00", "00:00:00"},
			{nil, "2026-01-01 10:00:00", nil},
			{"2026-01-01 10:00:00", nil, nil},
			{"infinity", "2026-01-01 00:00:00", "infinity"},
			{"2026-01-01 00:00:00", "-infinity", "infinity"},
			{"infinity", "infinity", "infinity"},
			{"-infinity", "-infinity", "infinity"},
			{"infinity", "-infinity", "infinity"},
		}, "22008", "interval out of range", [][2]string{
			{"4713-01-01 00:00:00 BC", "294276-12-31 00:00:00"},
			{"294276-12-31 00:00:00", "4713-01-01 00:00:00 BC"},
		})

		checkPair("timestamptz", "tstz_dist", "INTERVAL", [][3]any{
			{"2026-01-01 00:00:00+00", "2026-01-01 02:00:00+02", "00:00:00"},
			{"2026-01-02 05:00:00+00", "2026-01-01 02:00:00+00", "1 day 03:00:00"},
			{nil, "2026-01-01 00:00:00+00", nil},
			{"infinity", "2026-01-01 00:00:00+00", "infinity"},
			{"infinity", "infinity", "infinity"},
			{"-infinity", "-infinity", "infinity"},
		}, "22008", "interval out of range", [][2]string{
			{"4713-01-01 00:00:00+00 BC", "294276-12-31 00:00:00+00"},
		})

		checkPair("interval", "interval_dist", "INTERVAL", [][3]any{
			{"5 days", "2 days", "3 days"},
			{"2 days", "5 days", "3 days"},
			{"0", "0", "00:00:00"},
			{"1 month -40 days", "0", "-1 mons +40 days"},
			{"infinity", "1 day", "infinity"},
			{"1 day", "infinity", "infinity"},
			{"infinity", "-infinity", "infinity"},
			{nil, "1 day", nil},
			{"1 day", nil, nil},
		}, "22008", "interval out of range", [][2]string{
			{"infinity", "infinity"},
			{"-infinity", "-infinity"},
			{"2147483647 months", "-2147483647 months"},
		})

		// 2. KNN ordering before and after GiST index creation for all 5 distance types.
		for _, tc := range []struct {
			name, sqlType, class, resType, literals, probe string
			want                                           [][]any
		}{
			{
				"date", "date", "gist_date_ops", "INT4",
				"(1,'2026-01-01'),(2,'2026-01-05'),(3,'2026-01-06'),(4,NULL),(5,'2026-01-04')",
				"2026-01-05",
				[][]any{{int64(2), int64(0)}, {int64(3), int64(1)}, {int64(5), int64(1)}, {int64(1), int64(4)}},
			},
			{
				"time", "time", "gist_time_ops", "INTERVAL",
				"(1,'08:00:00'),(2,'12:00:00'),(3,'13:00:00'),(4,NULL),(5,'11:30:00')",
				"12:00:00",
				[][]any{{int64(2), "00:00:00"}, {int64(5), "00:30:00"}, {int64(3), "01:00:00"}, {int64(1), "04:00:00"}},
			},
			{
				"timestamp", "timestamp", "gist_timestamp_ops", "INTERVAL",
				"(1,'2026-01-01 00:00:00'),(2,'2026-01-03 00:00:00'),(3,'2026-01-04 00:00:00'),(4,NULL),(5,'2026-01-02 12:00:00')",
				"2026-01-03 00:00:00",
				[][]any{{int64(2), "00:00:00"}, {int64(5), "12:00:00"}, {int64(3), "1 day"}, {int64(1), "2 days"}},
			},
			{
				"timestamptz", "timestamptz", "gist_timestamptz_ops", "INTERVAL",
				"(1,'2026-01-01 00:00:00+00'),(2,'2026-01-03 02:00:00+02'),(3,'2026-01-04 00:00:00+00'),(4,NULL),(5,'2026-01-02 12:00:00+00')",
				"2026-01-03 00:00:00+00",
				[][]any{{int64(2), "00:00:00"}, {int64(5), "12:00:00"}, {int64(3), "1 day"}, {int64(1), "2 days"}},
			},
			{
				"interval", "interval", "gist_interval_ops", "INTERVAL",
				"(1,'1 day'),(2,'5 days'),(3,'6 days'),(4,NULL),(5,'4 days')",
				"5 days",
				[][]any{{int64(2), "00:00:00"}, {int64(3), "1 day"}, {int64(5), "1 day"}, {int64(1), "4 days"}},
			},
		} {
			tbl := "tg_near_" + tc.name
			run(fixture.Exec("CREATE TABLE "+tbl+"(id int4 NOT NULL,v "+tc.sqlType+")", 0))
			run(fixture.Exec("INSERT INTO "+tbl+" VALUES "+tc.literals, 5))
			nearSQL := "SELECT id,v <-> $1::" + tc.sqlType + " AS d FROM " + tbl + " ORDER BY d,id LIMIT 4"
			nearHeld := classHeld(t, p, conn, nearSQL)
			checkNear := func() {
				t.Helper()
				s := temporalDistSelect(b, nearSQL, []string{"id", "d"}, []string{"INT4", tc.resType}, tc.want, tc.probe)
				classRoutes(t, p, b, conn, s)
				fixture.RunStep(t, p.Ctx, nearHeld, b.Recorder, s)
			}
			checkNear()
			run(fixture.Exec("CREATE INDEX "+tbl+"_g ON "+tbl+" USING gist(v "+tc.class+")", 0))
			checkNear()
			allNear := temporalDistSelect(b, "SELECT id,v <-> $1::"+tc.sqlType+" AS d FROM "+tbl+" ORDER BY d,id",
				[]string{"id", "d"}, []string{"INT4", tc.resType},
				append(append([][]any(nil), tc.want...), []any{int64(4), nil}), tc.probe)
			classRoutes(t, p, b, conn, allNear)
		}

		// 3. Privileges, SECURITY DEFINER, schema relocation, and DROP EXTENSION.
		run(fixture.Exec("CREATE ROLE "+role, 0))
		run(fixture.Exec("CREATE TABLE tg_auth(d date,ts timestamp)", 0))
		run(fixture.Exec("INSERT INTO tg_auth VALUES (NULL,NULL),('2026-01-05','2026-01-02 00:00:00')", 2))
		run(fixture.Exec("GRANT USAGE ON SCHEMA public TO "+role, 0))
		run(fixture.Exec("GRANT SELECT ON TABLE tg_auth TO "+role, 0))
		run(fixture.Exec("REVOKE EXECUTE ON FUNCTION date_dist(date,date), ts_dist(timestamp,timestamp) FROM PUBLIC", 0))
		run(fixture.Exec("SET ROLE "+role, 0))
		wantDateDenied := fixture.ControlsReferenceDiagnostic("42501", "permission denied for function date_dist")
		wantTsDenied := fixture.ControlsReferenceDiagnostic("42501", "permission denied for function ts_dist")
		for _, tc := range []struct {
			q    string
			want fixture.Diagnostic
		}{
			{"SELECT date_dist('2026-01-05'::date,'2026-01-01'::date)", wantDateDenied},
			{"SELECT '2026-01-05'::date <-> '2026-01-01'::date", wantDateDenied},
			{"SELECT d <-> '2026-01-01'::date FROM tg_auth WHERE d IS NULL", wantDateDenied},
			{"SELECT ts_dist('2026-01-02 00:00:00'::timestamp,'2026-01-01 00:00:00'::timestamp)", wantTsDenied},
			{"SELECT ts <-> '2026-01-01 00:00:00'::timestamp FROM tg_auth WHERE ts IS NULL", wantTsDenied},
		} {
			classRoutes(t, p, b, conn, fixture.ImplicitError(tc.q, tc.want))
		}
		classRoutes(t, p, b, conn, temporalDistSelect(b,
			"SELECT date_dist(NULL::date,'2026-01-01'::date) AS df,NULL::timestamp <-> '2026-01-01 00:00:00'::timestamp AS top",
			[]string{"df", "top"}, []string{"INT4", "INTERVAL"}, [][]any{{nil, nil}}))
		run(fixture.Exec("RESET ROLE", 0))

		run(fixture.Exec("GRANT EXECUTE ON FUNCTION date_dist(date,date), ts_dist(timestamp,timestamp) TO "+role, 0))
		run(fixture.Exec("ALTER FUNCTION ts_dist(timestamp,timestamp) SECURITY DEFINER SET search_path TO pg_catalog", 0))
		run(fixture.Exec("SET ROLE "+role, 0))
		classRoutes(t, p, b, conn, temporalDistSelect(b,
			"SELECT date_dist(d,$1::date) AS df,ts <-> $2::timestamp AS top FROM tg_auth ORDER BY d",
			[]string{"df", "top"}, []string{"INT4", "INTERVAL"},
			[][]any{{int64(4), "1 day"}, {nil, nil}}, "2026-01-01", "2026-01-01 00:00:00"))
		run(fixture.Exec("RESET ROLE", 0))

		run(fixture.Exec("CREATE SCHEMA tg_dist_moved", 0))
		run(fixture.Exec("ALTER EXTENSION btree_gist SET SCHEMA tg_dist_moved", 0))
		btreeGiSTDistanceUnavailable(t, p, b, conn, "SELECT '2026-01-01'::date <-> '2026-01-02'::date", missingDate)
		classRoutes(t, p, b, conn, temporalDistSelect(b,
			"SELECT '2026-01-10'::date OPERATOR(tg_dist_moved.<->) '2026-01-01'::date AS d,tg_dist_moved.ts_dist('2026-01-02 00:00:00'::timestamp,'2026-01-01 00:00:00'::timestamp) AS t",
			[]string{"d", "t"}, []string{"INT4", "INTERVAL"}, [][]any{{int64(9), "1 day"}}))
		run(fixture.Exec("DROP INDEX tg_near_date_g, tg_near_time_g, tg_near_timestamp_g, tg_near_timestamptz_g, tg_near_interval_g", 0))
		run(fixture.Exec("DROP EXTENSION btree_gist", 0))
		btreeGiSTDistanceUnavailable(t, p, b, conn, "SELECT '2026-01-01'::date <-> '2026-01-02'::date", missingDate)
	})
}
