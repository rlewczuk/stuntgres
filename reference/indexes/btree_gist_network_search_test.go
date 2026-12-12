package reference_test

import (
	"fmt"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceBtreeGiSTNetworkSearch(t *testing.T) {
	for _, tc := range []struct {
		name, sqlType, class, boundary, lower, upper, away string
		input, values                                      []any
		initial, updated, deleted                          [6][]int64
		updateID, deleteID                                 int64
		commuted                                           []btreeGiSTSearchProbe
	}{
		{
			name: "oid", sqlType: "oid", class: "gist_oid_ops",
			boundary: "2147483648", lower: "0", upper: "4294967295", away: "0",
			input:    []any{"0", "1", "2147483647", "2147483648", "2147483648", "4294967295", nil},
			values:   []any{int64(0), int64(1), int64(2147483647), int64(2147483648), int64(2147483648), int64(4294967295), nil},
			initial:  [6][]int64{{1, 2, 3}, {1, 2, 3, 4, 5}, {4, 5}, {4, 5, 6}, {6}, {1, 2, 3, 6}},
			updated:  [6][]int64{{1, 2, 3, 4}, {1, 2, 3, 4, 5}, {5}, {5, 6}, {6}, {1, 2, 3, 4, 6}},
			deleted:  [6][]int64{{1, 2, 3, 4}, {1, 2, 3, 4}, nil, {6}, {6}, {1, 2, 3, 4, 6}},
			updateID: 4, deleteID: 5,
			commuted: []btreeGiSTSearchProbe{
				{"'2147483648'::oid > v", []int64{1, 2, 3}},
				{"'2147483648'::oid <= v", []int64{4, 5, 6}},
				{"v = '2147483649'::oid", nil},
			},
		},
		{
			name: "inet", sqlType: "inet", class: "gist_inet_ops",
			boundary: "10.0.0.2/24", lower: "0.0.0.0/0", upper: "ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff/128", away: "0.0.0.0/0",
			input:    []any{"0.0.0.0/0", "10.0.0.1/24", "10.0.0.2/24", "10.0.0.2/24", "255.255.255.255/32", "::/0", "2001:db8::1/64", "ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff/128", nil},
			values:   []any{"0.0.0.0/0", "10.0.0.1/24", "10.0.0.2/24", "10.0.0.2/24", "255.255.255.255", "::/0", "2001:db8::1/64", "ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff", nil},
			initial:  [6][]int64{{1, 2}, {1, 2, 3, 4}, {3, 4}, {3, 4, 5, 6, 7, 8}, {5, 6, 7, 8}, {1, 2, 5, 6, 7, 8}},
			updated:  [6][]int64{{1, 2, 3}, {1, 2, 3, 4}, {4}, {4, 5, 6, 7, 8}, {5, 6, 7, 8}, {1, 2, 3, 5, 6, 7, 8}},
			deleted:  [6][]int64{{1, 2, 3}, {1, 2, 3}, nil, {5, 6, 7, 8}, {5, 6, 7, 8}, {1, 2, 3, 5, 6, 7, 8}},
			updateID: 3, deleteID: 4,
			commuted: []btreeGiSTSearchProbe{
				{"'10.0.0.2/24'::inet > v", []int64{1, 2}},
				{"'255.255.255.255/32'::inet <= v", []int64{5, 6, 7, 8}},
				{"v = '10.0.0.3/24'::inet", nil},
			},
		},
		{
			name: "cidr", sqlType: "cidr", class: "gist_cidr_ops",
			boundary: "10.1.0.0/24", lower: "0.0.0.0/0", upper: "2001:db8::/32", away: "0.0.0.0/0",
			input:    []any{"0.0.0.0/0", "10.0.0.0/8", "10.1.0.0/24", "10.1.0.0/24", "192.168.1.0/24", "::/0", "2001:db8::/32", nil},
			values:   []any{"0.0.0.0/0", "10.0.0.0/8", "10.1.0.0/24", "10.1.0.0/24", "192.168.1.0/24", "::/0", "2001:db8::/32", nil},
			initial:  [6][]int64{{1, 2}, {1, 2, 3, 4}, {3, 4}, {3, 4, 5, 6, 7}, {5, 6, 7}, {1, 2, 5, 6, 7}},
			updated:  [6][]int64{{1, 2, 3}, {1, 2, 3, 4}, {4}, {4, 5, 6, 7}, {5, 6, 7}, {1, 2, 3, 5, 6, 7}},
			deleted:  [6][]int64{{1, 2, 3}, {1, 2, 3}, nil, {5, 6, 7}, {5, 6, 7}, {1, 2, 3, 5, 6, 7}},
			updateID: 3, deleteID: 4,
			commuted: []btreeGiSTSearchProbe{
				{"'10.1.0.0/24'::cidr > v", []int64{1, 2}},
				{"'192.168.1.0/24'::cidr <= v", []int64{5, 6, 7}},
				{"v = '10.2.0.0/24'::cidr", nil},
			},
		},
		{
			name: "cidr_inet_ops", sqlType: "cidr", class: "gist_inet_ops",
			boundary: "10.1.0.0/24", lower: "0.0.0.0/0", upper: "2001:db8::/32", away: "0.0.0.0/0",
			input:    []any{"0.0.0.0/0", "10.0.0.0/8", "10.1.0.0/24", "10.1.0.0/24", "192.168.1.0/24", "::/0", "2001:db8::/32", nil},
			values:   []any{"0.0.0.0/0", "10.0.0.0/8", "10.1.0.0/24", "10.1.0.0/24", "192.168.1.0/24", "::/0", "2001:db8::/32", nil},
			initial:  [6][]int64{{1, 2}, {1, 2, 3, 4}, {3, 4}, {3, 4, 5, 6, 7}, {5, 6, 7}, {1, 2, 5, 6, 7}},
			updated:  [6][]int64{{1, 2, 3}, {1, 2, 3, 4}, {4}, {4, 5, 6, 7}, {5, 6, 7}, {1, 2, 3, 5, 6, 7}},
			deleted:  [6][]int64{{1, 2, 3}, {1, 2, 3}, nil, {5, 6, 7}, {5, 6, 7}, {1, 2, 3, 5, 6, 7}},
			updateID: 3, deleteID: 4,
			commuted: []btreeGiSTSearchProbe{
				{"'10.1.0.0/24'::cidr > v", []int64{1, 2}},
				{"'10.1.0.0/24'::inet = v", []int64{3, 4}},
				{"v = '10.2.0.0/24'::cidr", nil},
			},
		},
		{
			name: "macaddr", sqlType: "macaddr", class: "gist_macaddr_ops",
			boundary: "08:00:2b:01:02:03", lower: "00:00:00:00:00:00", upper: "ff:ff:ff:ff:ff:ff", away: "00:00:00:00:00:00",
			input:    []any{"00:00:00:00:00:00", "08:00:2b:01:02:03", "08:00:2b:01:02:03", "ff:ff:ff:ff:ff:ff", nil},
			values:   []any{"00:00:00:00:00:00", "08:00:2b:01:02:03", "08:00:2b:01:02:03", "ff:ff:ff:ff:ff:ff", nil},
			initial:  [6][]int64{{1}, {1, 2, 3}, {2, 3}, {2, 3, 4}, {4}, {1, 4}},
			updated:  [6][]int64{{1, 2}, {1, 2, 3}, {3}, {3, 4}, {4}, {1, 2, 4}},
			deleted:  [6][]int64{{1, 2}, {1, 2}, nil, {4}, {4}, {1, 2, 4}},
			updateID: 2, deleteID: 3,
			commuted: []btreeGiSTSearchProbe{
				{"'08:00:2b:01:02:03'::macaddr > v", []int64{1}},
				{"'08:00:2b:01:02:03'::macaddr <= v", []int64{2, 3, 4}},
				{"v = '08:00:2b:01:02:04'::macaddr", nil},
			},
		},
		{
			name: "macaddr8", sqlType: "macaddr8", class: "gist_macaddr8_ops",
			boundary: "08:00:2b:ff:fe:01:02:03", lower: "00:00:00:00:00:00:00:00", upper: "ff:ff:ff:ff:ff:ff:ff:ff", away: "00:00:00:00:00:00:00:00",
			input:    []any{"00:00:00:00:00:00:00:00", "08:00:2b:ff:fe:01:02:03", "08:00:2b:ff:fe:01:02:03", "ff:ff:ff:ff:ff:ff:ff:ff", nil},
			values:   []any{"00:00:00:00:00:00:00:00", "08:00:2b:ff:fe:01:02:03", "08:00:2b:ff:fe:01:02:03", "ff:ff:ff:ff:ff:ff:ff:ff", nil},
			initial:  [6][]int64{{1}, {1, 2, 3}, {2, 3}, {2, 3, 4}, {4}, {1, 4}},
			updated:  [6][]int64{{1, 2}, {1, 2, 3}, {3}, {3, 4}, {4}, {1, 2, 4}},
			deleted:  [6][]int64{{1, 2}, {1, 2}, nil, {4}, {4}, {1, 2, 4}},
			updateID: 2, deleteID: 3,
			commuted: []btreeGiSTSearchProbe{
				{"'08:00:2b:ff:fe:01:02:03'::macaddr8 > v", []int64{1}},
				{"'08:00:2b:ff:fe:01:02:03'::macaddr8 <= v", []int64{2, 3, 4}},
				{"v = '08:00:2b:ff:fe:01:02:04'::macaddr8", nil},
			},
		},
		{
			name: "uuid", sqlType: "uuid", class: "gist_uuid_ops",
			boundary: "11111111-2222-3333-4444-555555555555", lower: "00000000-0000-0000-0000-000000000000", upper: "ffffffff-ffff-ffff-ffff-ffffffffffff", away: "00000000-0000-0000-0000-000000000000",
			input:    []any{"00000000-0000-0000-0000-000000000000", "11111111-2222-3333-4444-555555555555", "11111111-2222-3333-4444-555555555555", "ffffffff-ffff-ffff-ffff-ffffffffffff", nil},
			values:   []any{"00000000-0000-0000-0000-000000000000", "11111111-2222-3333-4444-555555555555", "11111111-2222-3333-4444-555555555555", "ffffffff-ffff-ffff-ffff-ffffffffffff", nil},
			initial:  [6][]int64{{1}, {1, 2, 3}, {2, 3}, {2, 3, 4}, {4}, {1, 4}},
			updated:  [6][]int64{{1, 2}, {1, 2, 3}, {3}, {3, 4}, {4}, {1, 2, 4}},
			deleted:  [6][]int64{{1, 2}, {1, 2}, nil, {4}, {4}, {1, 2, 4}},
			updateID: 2, deleteID: 3,
			commuted: []btreeGiSTSearchProbe{
				{"'11111111-2222-3333-4444-555555555555'::uuid > v", []int64{1}},
				{"'11111111-2222-3333-4444-555555555555'::uuid <= v", []int64{2, 3, 4}},
				{"v = '11111111-2222-3333-4444-555555555556'::uuid", nil},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
				conn, run := classConn(t, p, b)
				run(fixture.Exec("CREATE EXTENSION btree_gist", 0))
				table := "ng_search_" + tc.name
				run(fixture.Exec("CREATE TABLE "+table+"(id integer NOT NULL,v "+tc.sqlType+")", 0))
				// Empty table before and after index.
				run(fixture.Exec("CREATE TABLE "+table+"_empty(id integer NOT NULL,v "+tc.sqlType+")", 0))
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
					classRoutes(t, p, b, conn, networkGiSTValueStep(b, "SELECT id,v FROM "+table+" ORDER BY id", tc.sqlType, rows))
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
