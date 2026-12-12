package reference_test

import (
	"fmt"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceBtreeGiSTTemporalSearch(t *testing.T) {
	for _, tc := range []struct {
		name, sqlType, class, boundary, lower, upper, away string
		input                                              []any
		initial, updated, deleted                          [6][]int64
		updateID, deleteID                                 int64
		commuted                                           []btreeGiSTSearchProbe
	}{
		{
			name: "date", sqlType: "date", class: "gist_date_ops",
			boundary: "2000-01-01", lower: "-infinity", upper: "infinity", away: "-infinity",
			input:    []any{"-infinity", "4713-01-01 BC", "1999-12-31", "2000-01-01", "2000-01-01", "2026-06-15", "infinity", nil},
			initial:  [6][]int64{{1, 2, 3}, {1, 2, 3, 4, 5}, {4, 5}, {4, 5, 6, 7}, {6, 7}, {1, 2, 3, 6, 7}},
			updated:  [6][]int64{{1, 2, 3, 4}, {1, 2, 3, 4, 5}, {5}, {5, 6, 7}, {6, 7}, {1, 2, 3, 4, 6, 7}},
			deleted:  [6][]int64{{1, 2, 3, 4}, {1, 2, 3, 4}, nil, {6, 7}, {6, 7}, {1, 2, 3, 4, 6, 7}},
			updateID: 4, deleteID: 5,
			commuted: []btreeGiSTSearchProbe{
				{"'2000-01-01'::date > v", []int64{1, 2, 3}},
				{"'2000-01-01'::date <= v", []int64{4, 5, 6, 7}},
				{"v = '2001-01-01'::date", nil},
			},
		},
		{
			name: "time", sqlType: "time", class: "gist_time_ops",
			boundary: "12:30:45.5", lower: "00:00:00", upper: "24:00:00", away: "00:00:00",
			input:    []any{"00:00:00", "00:00:00.000001", "12:30:45.5", "12:30:45.5", "23:59:59.999999", "24:00:00", nil},
			initial:  [6][]int64{{1, 2}, {1, 2, 3, 4}, {3, 4}, {3, 4, 5, 6}, {5, 6}, {1, 2, 5, 6}},
			updated:  [6][]int64{{1, 2, 3}, {1, 2, 3, 4}, {4}, {4, 5, 6}, {5, 6}, {1, 2, 3, 5, 6}},
			deleted:  [6][]int64{{1, 2, 3}, {1, 2, 3}, nil, {5, 6}, {5, 6}, {1, 2, 3, 5, 6}},
			updateID: 3, deleteID: 4,
			commuted: []btreeGiSTSearchProbe{
				{"'12:30:45.5'::time > v", []int64{1, 2}},
				{"'12:30:45.5'::time <= v", []int64{3, 4, 5, 6}},
				{"v = '06:00:00'::time", nil},
			},
		},
		{
			// 11:00:00+01 has the same UTC instant as 10:00:00+00 with a smaller zone (-3600 < 0),
			// so timetz_cmp orders 11:00:00+01 < 10:00:00+00 and '=' is false.
			// Use a distinct UTC boundary (12:00:00+00) for the 6-op loop because PG 18.6's lossy
			// gbt_timetz_compress drops zone; probe '=' on the same-UTC pair in commuted.
			name: "timetz", sqlType: "timetz", class: "gist_timetz_ops",
			boundary: "12:00:00+00", lower: "00:00:00+00", upper: "23:59:59-05", away: "00:00:00+00",
			input:    []any{"00:00:00+00", "11:00:00+01", "10:00:00+00", "12:00:00+00", "12:00:00+00", "23:59:59-05", nil},
			initial:  [6][]int64{{1, 2, 3}, {1, 2, 3, 4, 5}, {4, 5}, {4, 5, 6}, {6}, {1, 2, 3, 6}},
			updated:  [6][]int64{{1, 2, 3, 4}, {1, 2, 3, 4, 5}, {5}, {5, 6}, {6}, {1, 2, 3, 4, 6}},
			deleted:  [6][]int64{{1, 2, 3, 4}, {1, 2, 3, 4}, nil, {6}, {6}, {1, 2, 3, 4, 6}},
			updateID: 4, deleteID: 5,
			commuted: []btreeGiSTSearchProbe{
				{"'12:00:00+00'::timetz > v", []int64{1, 2, 3}},
				{"'12:00:00+00'::timetz <> v", []int64{1, 2, 3, 6}},
				{"'11:00:00+01'::timetz = v", []int64{2}},
				{"'10:00:00+00'::timetz = v", []int64{3}},
			},
		},
		{
			name: "timestamp", sqlType: "timestamp", class: "gist_timestamp_ops",
			boundary: "2026-01-01 00:00:00.123456", lower: "-infinity", upper: "infinity", away: "-infinity",
			input:    []any{"-infinity", "1970-01-01 00:00:00", "2026-01-01 00:00:00.123456", "2026-01-01 00:00:00.123456", "infinity", nil},
			initial:  [6][]int64{{1, 2}, {1, 2, 3, 4}, {3, 4}, {3, 4, 5}, {5}, {1, 2, 5}},
			updated:  [6][]int64{{1, 2, 3}, {1, 2, 3, 4}, {4}, {4, 5}, {5}, {1, 2, 3, 5}},
			deleted:  [6][]int64{{1, 2, 3}, {1, 2, 3}, nil, {5}, {5}, {1, 2, 3, 5}},
			updateID: 3, deleteID: 4,
			commuted: []btreeGiSTSearchProbe{
				{"'2026-01-01 00:00:00.123456'::timestamp > v", []int64{1, 2}},
				{"'2026-01-01 00:00:00.123456'::timestamp <= v", []int64{3, 4, 5}},
				{"v = '2025-01-01 00:00:00'::timestamp", nil},
			},
		},
		{
			// 2026-01-01 02:00:00+02 is the exact same UTC instant as 2026-01-01 00:00:00+00.
			name: "timestamptz", sqlType: "timestamptz", class: "gist_timestamptz_ops",
			boundary: "2026-01-01 00:00:00+00", lower: "-infinity", upper: "infinity", away: "-infinity",
			input:    []any{"-infinity", "2026-01-01 00:00:00+00", "2026-01-01 02:00:00+02", "2026-06-15 12:00:00+00", "infinity", nil},
			initial:  [6][]int64{{1}, {1, 2, 3}, {2, 3}, {2, 3, 4, 5}, {4, 5}, {1, 4, 5}},
			updated:  [6][]int64{{1, 2}, {1, 2, 3}, {3}, {3, 4, 5}, {4, 5}, {1, 2, 4, 5}},
			deleted:  [6][]int64{{1, 2}, {1, 2}, nil, {4, 5}, {4, 5}, {1, 2, 4, 5}},
			updateID: 2, deleteID: 3,
			commuted: []btreeGiSTSearchProbe{
				{"'2026-01-01 02:00:00+02'::timestamptz = v", []int64{2, 3}},
				{"'2026-01-01 00:00:00+00'::timestamptz < v", []int64{4, 5}},
				{"v = '2025-01-01 00:00:00+00'::timestamptz", nil},
			},
		},
		{
			// '1 month -40 days' is -10 days total (< 0); '24 hours' equals '1 day'.
			name: "interval", sqlType: "interval", class: "gist_interval_ops",
			boundary: "1 day", lower: "-infinity", upper: "infinity", away: "-infinity",
			input:    []any{"-infinity", "-1 year", "1 month -40 days", "0", "1 day", "24 hours", "infinity", nil},
			initial:  [6][]int64{{1, 2, 3, 4}, {1, 2, 3, 4, 5, 6}, {5, 6}, {5, 6, 7}, {7}, {1, 2, 3, 4, 7}},
			updated:  [6][]int64{{1, 2, 3, 4, 5}, {1, 2, 3, 4, 5, 6}, {6}, {6, 7}, {7}, {1, 2, 3, 4, 5, 7}},
			deleted:  [6][]int64{{1, 2, 3, 4, 5}, {1, 2, 3, 4, 5}, nil, {7}, {7}, {1, 2, 3, 4, 5, 7}},
			updateID: 5, deleteID: 6,
			commuted: []btreeGiSTSearchProbe{
				{"'24 hours'::interval = v", []int64{5, 6}},
				{"'0'::interval > v", []int64{1, 2, 3}},
				{"'1 day'::interval <= v", []int64{5, 6, 7}},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
				conn, run := classConn(t, p, b)
				run(fixture.Exec("SET TimeZone='UTC'", 0))
				run(fixture.Exec("CREATE EXTENSION btree_gist", 0))
				table := "tg_search_" + tc.name
				run(fixture.Exec("CREATE TABLE "+table+"(id integer,v "+tc.sqlType+")", 0))
				run(fixture.Exec("CREATE TABLE "+table+"_empty(id integer,v "+tc.sqlType+")", 0))
				run(fixture.Exec("CREATE INDEX "+table+"_empty_g ON "+table+"_empty USING gist(v "+tc.class+")", 0))
				classRoutes(t, p, b, conn, ginIDs("SELECT id FROM "+table+"_empty WHERE v = $1::"+tc.sqlType+" ORDER BY id", nil, tc.boundary))

				var all []int64
				var tuples []string
				for i, value := range tc.input {
					id := int64(i + 1)
					if value == nil {
						tuples = append(tuples, fmt.Sprintf("(%d,NULL)", id))
					} else {
						tuples = append(tuples, fmt.Sprintf("(%d,'%v')", id, value))
						all = append(all, id)
					}
				}
				run(fixture.Exec("INSERT INTO "+table+" VALUES "+strings.Join(tuples, ","), int64(len(tc.input))))

				held := make([]fixture.HeldStatement, len(btreeGiSTSearchOperators))
				queries := make([]string, len(btreeGiSTSearchOperators))
				for i, op := range btreeGiSTSearchOperators {
					queries[i] = "SELECT id FROM " + table + " WHERE v " + op + " $1::" + tc.sqlType + " ORDER BY id"
					held[i] = classHeld(t, p, conn, queries[i])
				}
				check := func(want [6][]int64) {
					t.Helper()
					for i, op := range btreeGiSTSearchOperators {
						step := ginIDs(queries[i], want[i], tc.boundary)
						classRoutes(t, p, b, conn, step)
						fixture.RunStep(t, p.Ctx, held[i], b.Recorder, step)
						fixture.RunStep(t, p.Ctx, held[i], b.Recorder, ginIDs(queries[i], nil, nil))
						classRoutes(t, p, b, conn, ginIDs("SELECT id FROM "+table+" WHERE v "+op+" '"+tc.boundary+"'::"+tc.sqlType+" ORDER BY id", want[i]))
					}
				}
				checkExtras := func() {
					t.Helper()
					for _, pr := range tc.commuted {
						classRoutes(t, p, b, conn, ginIDs("SELECT id FROM "+table+" WHERE "+pr.predicate+" ORDER BY id", pr.ids))
					}
					classRoutes(t, p, b, conn, ginIDs("SELECT id FROM "+table+" WHERE v IS NULL ORDER BY id", []int64{int64(len(tc.input))}))
					classRoutes(t, p, b, conn, ginIDs("SELECT id FROM "+table+" WHERE v IS NOT NULL ORDER BY id", all))
					classRoutes(t, p, b, conn, ginIDs("SELECT id FROM "+table+" WHERE v < '"+tc.lower+"'::"+tc.sqlType+" ORDER BY id", nil))
					classRoutes(t, p, b, conn, ginIDs("SELECT id FROM "+table+" WHERE v > '"+tc.upper+"'::"+tc.sqlType+" ORDER BY id", nil))
					classRoutes(t, p, b, conn, ginIDs("SELECT id FROM "+table+" WHERE v >= '"+tc.lower+"'::"+tc.sqlType+" ORDER BY id", all))
					classRoutes(t, p, b, conn, ginIDs("SELECT id FROM "+table+" WHERE v <= '"+tc.upper+"'::"+tc.sqlType+" ORDER BY id", all))
				}

				check(tc.initial)
				checkExtras()
				run(fixture.Exec("CREATE INDEX "+table+"_g ON "+table+" USING gist(v "+tc.class+")", 0))
				for _, setting := range []string{"SET enable_seqscan=off", "RESET enable_seqscan"} {
					run(fixture.Exec(setting, 0))
					check(tc.initial)
					checkExtras()
				}

				run(fixture.Exec("SET enable_seqscan=off", 0))
				run(fixture.Prepared(fixture.Exec("UPDATE "+table+" SET v=$1::"+tc.sqlType+" WHERE id=$2", 1, tc.away, tc.updateID)))
				check(tc.updated)
				run(fixture.Prepared(fixture.Exec("DELETE FROM "+table+" WHERE id=$1", 1, tc.deleteID)))
				check(tc.deleted)

				run(fixture.Exec("BEGIN", 0))
				run(fixture.Exec("INSERT INTO "+table+" VALUES(99,'"+tc.boundary+"')", 1))
				fixture.RunStep(t, p.Ctx, held[2], b.Recorder, ginIDs(queries[2], []int64{99}, tc.boundary))
				run(fixture.Exec("ROLLBACK", 0))
				check(tc.deleted)
				run(fixture.Exec("RESET enable_seqscan", 0))
			})
		})
	}
}

func TestReferenceBtreeGiSTTemporalExclusion(t *testing.T) {
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		both := func(s fixture.Step) { classRoutes(t, p, b, conn, s) }
		run(fixture.Exec("SET TimeZone='UTC'", 0))
		run(fixture.Exec("CREATE EXTENSION btree_gist", 0))

		// Multi-column exclusion: date WITH =, timestamp WITH <>.
		run(fixture.Prepared(fixture.Exec(`CREATE TABLE tg_excl_multi(id integer NOT NULL,d date,ts timestamp,
 CONSTRAINT tg_excl_dt EXCLUDE USING gist(d WITH =,ts WITH <>))`, 0)))
		const ins = "INSERT INTO tg_excl_multi VALUES($1,$2::date,$3::timestamp)"
		held := classHeld(t, p, conn, ins)
		put := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, held, b.Recorder, s) }
		run(fixture.Exec(ins, 1, 1, "2026-01-01", "2026-01-01 10:00:00"))
		put(fixture.Exec(ins, 1, 2, "2026-01-01", "2026-01-01 10:00:00"))
		d := fixture.ExclusionReferenceConflict("tg_excl_multi", "tg_excl_dt", "d, ts", "2026-01-01, 2026-01-01 11:00:00", "2026-01-01, 2026-01-01 10:00:00")
		conflict := fixture.ErrorDiagnostic(ins, d, 3, "2026-01-01", "2026-01-01 11:00:00")
		conflict.ErrorStage = "execute"
		both(conflict)
		put(conflict)
		run(fixture.Prepared(fixture.Exec("INSERT INTO tg_excl_multi VALUES(3,'2026-01-02','2026-01-01 11:00:00'),(4,'2026-01-01',NULL),(5,NULL,'2026-01-01 11:00:00')", 3)))
		both(fixture.ErrorDiagnostic("UPDATE tg_excl_multi SET ts='2026-01-01 11:00:00' WHERE id=2", d))
		both(ginIDs("SELECT id FROM tg_excl_multi ORDER BY id", []int64{1, 2, 3, 4, 5}))

		// Single-column exclusions with NULL non-conflict for all 6 temporal types.
		for _, tc := range []struct {
			name, sqlType, v1, v2, conflictInsert, conflictKey, existingKey string
		}{
			{"date", "date", "2026-01-01", "2026-01-02", "2026-01-01", "2026-01-01", "2026-01-01"},
			{"time", "time", "12:30:00", "13:00:00", "12:30:00", "12:30:00", "12:30:00"},
			{"timetz", "timetz", "10:00:00+00", "11:00:00+01", "10:00:00+00", "10:00:00+00", "10:00:00+00"},
			{"timestamp", "timestamp", "2026-01-01 00:00:00", "2026-01-02 00:00:00", "2026-01-01 00:00:00", "2026-01-01 00:00:00", "2026-01-01 00:00:00"},
			{"timestamptz", "timestamptz", "2026-01-01 00:00:00+00", "2026-01-02 00:00:00+00", "2026-01-01 02:00:00+02", "2026-01-01 00:00:00+00", "2026-01-01 00:00:00+00"},
			{"interval", "interval", "1 day", "2 days", "24 hours", "24:00:00", "1 day"},
		} {
			tbl := "tg_excl_" + tc.name
			con := tbl + "_c"
			run(fixture.Exec("CREATE TABLE "+tbl+"(id integer,v "+tc.sqlType+",CONSTRAINT "+con+" EXCLUDE USING gist(v WITH =))", 0))
			run(fixture.Prepared(fixture.Exec("INSERT INTO "+tbl+" VALUES(1,'"+tc.v1+"'),(2,NULL),(3,NULL)", 3)))
			// Non-conflicting second value (notably 11:00:00+01 != 10:00:00+00 for timetz).
			run(fixture.Exec("INSERT INTO "+tbl+" VALUES(4,'"+tc.v2+"')", 1))
			both(fixture.ErrorDiagnostic("INSERT INTO "+tbl+" VALUES(5,'"+tc.conflictInsert+"')",
				fixture.ExclusionReferenceConflict(tbl, con, "v", tc.conflictKey, tc.existingKey)))
			both(amCount("SELECT count(*) FROM "+tbl, 4))
		}
	})
}
