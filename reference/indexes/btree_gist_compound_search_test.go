package reference_test

import (
	"fmt"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceBtreeGiSTCompoundSearch(t *testing.T) {
	for _, tc := range []struct {
		name, sqlType, dbType, class, boundary, lower, upper, away string
		width                                                      int64
		input, values                                              []any
		initial, updated, deleted                                  [6][]int64
		updateID, deleteID                                         int64
		commuted                                                   []btreeGiSTSearchProbe
	}{
		{
			name: "bit", sqlType: "bit(3)", dbType: "BIT", class: "gist_bit_ops",
			boundary: "100", lower: "000", upper: "111", away: "000", width: 3,
			input:    []any{"000", "011", "100", "100", "111", nil},
			values:   []any{"000", "011", "100", "100", "111", nil},
			initial:  [6][]int64{{1, 2}, {1, 2, 3, 4}, {3, 4}, {3, 4, 5}, {5}, {1, 2, 5}},
			updated:  [6][]int64{{1, 2, 3}, {1, 2, 3, 4}, {4}, {4, 5}, {5}, {1, 2, 3, 5}},
			deleted:  [6][]int64{{1, 2, 3}, {1, 2, 3}, nil, {5}, {5}, {1, 2, 3, 5}},
			updateID: 3, deleteID: 4,
			commuted: []btreeGiSTSearchProbe{
				{"'100'::bit(3) > v", []int64{1, 2}},
				{"'100'::bit(3) <= v", []int64{3, 4, 5}},
				{"v = '001'::bit(3)", nil},
			},
		},
		{
			name: "varbit", sqlType: "varbit", dbType: "VARBIT", class: "gist_vbit_ops",
			boundary: "00", lower: "", upper: "10", away: "", width: -1,
			input:    []any{"", "0", "00", "01", "1", "10", nil},
			values:   []any{"", "0", "00", "01", "1", "10", nil},
			initial:  [6][]int64{{1, 2}, {1, 2, 3}, {3}, {3, 4, 5, 6}, {4, 5, 6}, {1, 2, 4, 5, 6}},
			updated:  [6][]int64{{1, 2, 3}, {1, 2, 3}, nil, {4, 5, 6}, {4, 5, 6}, {1, 2, 3, 4, 5, 6}},
			deleted:  [6][]int64{{1, 2, 3}, {1, 2, 3}, nil, {5, 6}, {5, 6}, {1, 2, 3, 5, 6}},
			updateID: 3, deleteID: 4,
			commuted: []btreeGiSTSearchProbe{
				{"'00'::varbit < v", []int64{4, 5, 6}},
				{"v = ''::varbit", []int64{1}},
				{"v = '000'::varbit", nil},
			},
		},
		{
			name: "enum", sqlType: "cg_search_enum_t", dbType: "", class: "gist_enum_ops",
			boundary: "a", lower: "z", upper: "m", away: "z", width: 0,
			input:    []any{"z", "q", "a", "a", "m", nil},
			values:   []any{"z", "q", "a", "a", "m", nil},
			initial:  [6][]int64{{1, 2}, {1, 2, 3, 4}, {3, 4}, {3, 4, 5}, {5}, {1, 2, 5}},
			updated:  [6][]int64{{1, 2, 3}, {1, 2, 3, 4}, {4}, {4, 5}, {5}, {1, 2, 3, 5}},
			deleted:  [6][]int64{{1, 2, 3}, {1, 2, 3}, nil, {5}, {5}, {1, 2, 3, 5}},
			updateID: 3, deleteID: 4,
			commuted: []btreeGiSTSearchProbe{
				{"'a'::cg_search_enum_t > v", []int64{1, 2}},
				{"'q'::cg_search_enum_t <= v", []int64{2, 3, 4, 5}},
			},
		},
		{
			name: "money", sqlType: "money", dbType: "MONEY", class: "gist_cash_ops",
			boundary: "0.01", lower: "-92233720368547758.08", upper: "92233720368547758.07", away: "-92233720368547758.08", width: 0,
			input:    []any{"-92233720368547758.08", "-0.01", "0.00", "0.01", "0.01", "92233720368547758.07", nil},
			values:   []any{"-$92,233,720,368,547,758.08", "-$0.01", "$0.00", "$0.01", "$0.01", "$92,233,720,368,547,758.07", nil},
			initial:  [6][]int64{{1, 2, 3}, {1, 2, 3, 4, 5}, {4, 5}, {4, 5, 6}, {6}, {1, 2, 3, 6}},
			updated:  [6][]int64{{1, 2, 3, 4}, {1, 2, 3, 4, 5}, {5}, {5, 6}, {6}, {1, 2, 3, 4, 6}},
			deleted:  [6][]int64{{1, 2, 3, 4}, {1, 2, 3, 4}, nil, {6}, {6}, {1, 2, 3, 4, 6}},
			updateID: 4, deleteID: 5,
			commuted: []btreeGiSTSearchProbe{
				{"'0.01'::money > v", []int64{1, 2, 3}},
				{"'0.00'::money <= v", []int64{3, 4, 5, 6}},
				{"v = '0.02'::money", nil},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
				conn, run := classConn(t, p, b)
				run(fixture.Exec("SET lc_monetary='C'", 0))
				run(fixture.Exec("CREATE EXTENSION btree_gist", 0))
				if tc.name == "enum" {
					run(fixture.Exec("CREATE TYPE cg_search_enum_t AS ENUM('z','a','m')", 0))
					run(fixture.Exec("ALTER TYPE cg_search_enum_t ADD VALUE 'q' BEFORE 'a'", 0))
				}
				table := "cg_search_" + tc.name
				run(fixture.Exec("CREATE TABLE "+table+"(id integer,v "+tc.sqlType+")", 0))
				// Empty table before and after index.
				run(fixture.Exec("CREATE TABLE "+table+"_empty(id integer,v "+tc.sqlType+")", 0))
				run(fixture.Exec("CREATE INDEX "+table+"_empty_g ON "+table+"_empty USING gist(v "+tc.class+")", 0))
				classRoutes(t, p, b, conn, ginIDs("SELECT id FROM "+table+"_empty WHERE v = $1::"+tc.sqlType+" ORDER BY id", nil, tc.boundary))

				var rows [][]any
				var all []int64
				var tuples []string
				for i, value := range tc.input {
					id := int64(i + 1)
					rows = append(rows, []any{id, tc.values[i]})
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
					classRoutes(t, p, b, conn, ginIDs("SELECT id FROM "+table+" WHERE v < '"+tc.lower+"'::"+tc.sqlType+" ORDER BY id", nil))
					classRoutes(t, p, b, conn, ginIDs("SELECT id FROM "+table+" WHERE v > '"+tc.upper+"'::"+tc.sqlType+" ORDER BY id", nil))
					classRoutes(t, p, b, conn, ginIDs("SELECT id FROM "+table+" WHERE v >= '"+tc.lower+"'::"+tc.sqlType+" ORDER BY id", all))
					classRoutes(t, p, b, conn, ginIDs("SELECT id FROM "+table+" WHERE v <= '"+tc.upper+"'::"+tc.sqlType+" ORDER BY id", all))
					classRoutes(t, p, b, conn, compoundValueStep(b, "SELECT id,v FROM "+table+" ORDER BY id", tc.dbType, tc.width, rows))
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

				// Rolled-back DML must not leak into indexed search.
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
