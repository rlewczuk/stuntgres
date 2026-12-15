package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func alterAddPartitionAttrs(table string, rows [][]any) fixture.Step {
	return fixture.Select(
		"SELECT attname,attnotnull,atthasdef,attislocal,attinhcount FROM pg_attribute WHERE attrelid='"+table+"'::regclass AND attnum>0 ORDER BY attnum",
		[]string{"attname", "attnotnull", "atthasdef", "attislocal", "attinhcount"},
		[]string{"NAME", "BOOL", "BOOL", "BOOL", "INT2"},
		rows,
	)
}

func TestReferenceAlterAddColumnPartitionDefault(t *testing.T) {
	for _, prepared := range []bool{false, true} {
		t.Run(map[bool]string{false: "direct", true: "prepared"}[prepared], func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					run := func(s fixture.Step) {
						s.Prepared = prepared
						fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s)
					}

					// Spec reduced SQL: CURRENT_TIMESTAMP, nullable constant
					// default, and a no-default control, each with existing rows.
					run(fixture.Exec("CREATE TABLE a1 (id int, k int) PARTITION BY RANGE (k)", 0))
					run(fixture.Exec("CREATE TABLE a1_1 PARTITION OF a1 FOR VALUES FROM (1) TO (10)", 0))
					run(fixture.Exec("INSERT INTO a1 VALUES (1, 5)", 1))
					run(fixture.Exec("ALTER TABLE a1 ADD COLUMN c timestamptz DEFAULT CURRENT_TIMESTAMP", 0))
					for _, table := range []string{"a1", "a1_1"} {
						local, inherited := true, int64(0)
						if table == "a1_1" {
							local, inherited = false, int64(1)
						}
						run(alterAddPartitionAttrs(table, [][]any{
							{"id", false, false, local, inherited},
							{"k", false, false, local, inherited},
							{"c", false, true, local, inherited},
						}))
						run(alterDefaultListExpressions(table, [][]any{{"CURRENT_TIMESTAMP"}}))
					}
					alterDefaultPartitionIdentity(run, []string{"a1", "a1_1"}, 2)
					run(fixture.Select(
						"SELECT id,c IS NOT NULL AS present,c <= CURRENT_TIMESTAMP AS current_or_earlier,c = TIMESTAMPTZ '2000-01-01 00:00:00+00' AS explicit FROM a1_1 ORDER BY id",
						[]string{"id", "present", "current_or_earlier", "explicit"}, []string{"INT4", "BOOL", "BOOL", "BOOL"},
						[][]any{{int64(1), true, true, false}},
					))
					run(fixture.Exec("INSERT INTO a1 (id,k) VALUES (2,5)", 1))
					run(fixture.Exec("INSERT INTO a1 (id,k,c) VALUES (3,5,TIMESTAMPTZ '2000-01-01 00:00:00+00')", 1))
					run(fixture.Select(
						"SELECT id,c IS NOT NULL AS present,c <= CURRENT_TIMESTAMP AS current_or_earlier,c = TIMESTAMPTZ '2000-01-01 00:00:00+00' AS explicit FROM a1_1 ORDER BY id",
						[]string{"id", "present", "current_or_earlier", "explicit"}, []string{"INT4", "BOOL", "BOOL", "BOOL"},
						[][]any{{int64(1), true, true, false}, {int64(2), true, true, false}, {int64(3), true, true, true}},
					))

					run(fixture.Exec("CREATE TABLE a2 (id int, k int) PARTITION BY RANGE (k)", 0))
					run(fixture.Exec("CREATE TABLE a2_1 PARTITION OF a2 FOR VALUES FROM (1) TO (10)", 0))
					run(fixture.Exec("INSERT INTO a2 VALUES (1, 5)", 1))
					run(fixture.Exec("ALTER TABLE a2 ADD COLUMN c text DEFAULT 'x'", 0))
					for _, table := range []string{"a2", "a2_1"} {
						local, inherited := true, int64(0)
						if table == "a2_1" {
							local, inherited = false, int64(1)
						}
						run(alterAddPartitionAttrs(table, [][]any{
							{"id", false, false, local, inherited},
							{"k", false, false, local, inherited},
							{"c", false, true, local, inherited},
						}))
						run(alterDefaultListExpressions(table, [][]any{{"'x'::text"}}))
					}
					alterDefaultPartitionIdentity(run, []string{"a2", "a2_1"}, 2)
					run(fixture.Exec("INSERT INTO a2 (id,k) VALUES (2,5)", 1))
					run(fixture.Exec("INSERT INTO a2 (id,k,c) VALUES (3,5,'z')", 1))
					for _, table := range []string{"a2", "a2_1"} {
						run(fixture.Select("SELECT id,c FROM "+table+" ORDER BY id",
							[]string{"id", "c"}, []string{"INT4", "TEXT"},
							[][]any{{int64(1), "x"}, {int64(2), "x"}, {int64(3), "z"}}))
					}

					run(fixture.Exec("CREATE TABLE a3 (id int, k int) PARTITION BY RANGE (k)", 0))
					run(fixture.Exec("CREATE TABLE a3_1 PARTITION OF a3 FOR VALUES FROM (1) TO (10)", 0))
					run(fixture.Exec("INSERT INTO a3 VALUES (1, 5)", 1))
					run(fixture.Exec("ALTER TABLE a3 ADD COLUMN c timestamptz", 0))
					for _, table := range []string{"a3", "a3_1"} {
						local, inherited := true, int64(0)
						if table == "a3_1" {
							local, inherited = false, int64(1)
						}
						run(alterAddPartitionAttrs(table, [][]any{
							{"id", false, false, local, inherited},
							{"k", false, false, local, inherited},
							{"c", false, false, local, inherited},
						}))
						run(alterDefaultListExpressions(table, nil))
					}
					run(fixture.Exec("INSERT INTO a3 (id,k) VALUES (2,5)", 1))
					run(fixture.Exec("INSERT INTO a3 (id,k,c) VALUES (3,5,TIMESTAMPTZ '2000-01-01 00:00:00+00')", 1))
					run(fixture.Select(
						"SELECT id,c IS NULL AS missing FROM a3_1 ORDER BY id",
						[]string{"id", "missing"}, []string{"INT4", "BOOL"},
						[][]any{{int64(1), true}, {int64(2), true}, {int64(3), false}},
					))

					// RANGE, LIST, HASH and layered RANGE hierarchies propagate the
					// same defaults, per-node default definitions, and backfill.
					type hierarchy struct {
						name, parent, createParent string
						createChildren             []string
						nodes                      []string
					}
					cases := []hierarchy{
						{
							name: "range", parent: "ap_range",
							createParent:   "CREATE TABLE ap_range (id int, k int) PARTITION BY RANGE (k)",
							createChildren: []string{"CREATE TABLE ap_range_leaf PARTITION OF ap_range FOR VALUES FROM (0) TO (10)"},
							nodes:          []string{"ap_range", "ap_range_leaf"},
						},
						{
							name: "list", parent: "ap_list",
							createParent:   "CREATE TABLE ap_list (id int, k int) PARTITION BY LIST (k)",
							createChildren: []string{"CREATE TABLE ap_list_leaf PARTITION OF ap_list FOR VALUES IN (1)"},
							nodes:          []string{"ap_list", "ap_list_leaf"},
						},
						{
							name: "hash", parent: "ap_hash",
							createParent:   "CREATE TABLE ap_hash (id int, k int) PARTITION BY HASH (k)",
							createChildren: []string{"CREATE TABLE ap_hash_leaf PARTITION OF ap_hash FOR VALUES WITH (modulus 1, remainder 0)"},
							nodes:          []string{"ap_hash", "ap_hash_leaf"},
						},
						{
							name: "layered", parent: "ap_layered",
							createParent: "CREATE TABLE ap_layered (id int, k int) PARTITION BY RANGE (k)",
							createChildren: []string{
								"CREATE TABLE ap_layered_mid PARTITION OF ap_layered FOR VALUES FROM (0) TO (20) PARTITION BY RANGE (k)",
								"CREATE TABLE ap_layered_leaf PARTITION OF ap_layered_mid FOR VALUES FROM (0) TO (10)",
							},
							nodes: []string{"ap_layered", "ap_layered_mid", "ap_layered_leaf"},
						},
					}
					for _, c := range cases {
						run(fixture.Exec(c.createParent, 0))
						for _, child := range c.createChildren {
							run(fixture.Exec(child, 0))
						}
						run(fixture.Exec("INSERT INTO "+c.parent+" (id,k) VALUES (1,1)", 1))
						for _, alter := range []string{
							"ALTER TABLE " + c.parent + " ADD COLUMN created_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP",
							"ALTER TABLE " + c.parent + " ADD COLUMN label TEXT DEFAULT 'x'",
							"ALTER TABLE " + c.parent + " ADD COLUMN n INT NOT NULL DEFAULT 7",
						} {
							run(fixture.Exec(alter, 0))
						}
						rootAttrs := [][]any{
							{"id", false, false, true, int64(0)},
							{"k", false, false, true, int64(0)},
							{"created_at", false, true, true, int64(0)},
							{"label", false, true, true, int64(0)},
							{"n", true, true, true, int64(0)},
						}
						childAttrs := [][]any{
							{"id", false, false, false, int64(1)},
							{"k", false, false, false, int64(1)},
							{"created_at", false, true, false, int64(1)},
							{"label", false, true, false, int64(1)},
							{"n", true, true, false, int64(1)},
						}
						for _, node := range c.nodes {
							attrs := childAttrs
							if node == c.parent {
								attrs = rootAttrs
							}
							run(alterAddPartitionAttrs(node, attrs))
							run(alterDefaultListExpressions(node, [][]any{{"CURRENT_TIMESTAMP"}, {"'x'::text"}, {"7"}}))
						}
						alterDefaultPartitionIdentity(run, c.nodes, int64(3*len(c.nodes)))
						run(fixture.Exec("INSERT INTO "+c.parent+" (id,k) VALUES (2,1)", 1))
						run(fixture.Exec("INSERT INTO "+c.parent+" (id,k,created_at,label,n) VALUES (3,1,TIMESTAMPTZ '2000-01-01 00:00:00+00','z',99)", 1))
						rows := [][]any{
							{int64(1), true, true, false, "x", int64(7)},
							{int64(2), true, true, false, "x", int64(7)},
							{int64(3), true, true, true, "z", int64(99)},
						}
						for _, node := range c.nodes {
							run(fixture.Select(
								"SELECT id,created_at IS NOT NULL AS present,created_at <= CURRENT_TIMESTAMP AS current_or_earlier,created_at = TIMESTAMPTZ '2000-01-01 00:00:00+00' AS explicit,label,n FROM "+node+" ORDER BY id",
								[]string{"id", "present", "current_or_earlier", "explicit", "label", "n"},
								[]string{"INT4", "BOOL", "BOOL", "BOOL", "TEXT", "INT4"},
								rows,
							))
						}
					}
				})
			}
		})
	}
}
