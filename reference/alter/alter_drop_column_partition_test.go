package reference_test

import (
	"fmt"
	"reflect"
	"testing"

	"stuntgres/reference/fixture"
)

func alterDropPartitionAttrs(table string, rows [][]any) fixture.Step {
	return fixture.Select(
		"SELECT attnum,attname,attisdropped FROM pg_attribute WHERE attrelid='"+table+"'::regclass AND attnum>0 ORDER BY attnum",
		[]string{"attnum", "attname", "attisdropped"},
		[]string{"INT2", "NAME", "BOOL"},
		rows,
	)
}

func alterDropPartitionLive(table string, rows [][]any) fixture.Step {
	return fixture.Select(
		"SELECT attname FROM pg_attribute WHERE attrelid='"+table+"'::regclass AND attnum>0 AND NOT attisdropped ORDER BY attnum",
		[]string{"attname"},
		[]string{"NAME"},
		rows,
	)
}

func TestReferenceAlterDropColumnPartition(t *testing.T) {
	for _, prepared := range []bool{false, true} {
		t.Run(map[bool]string{false: "direct", true: "prepared"}[prepared], func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					var notices []fixture.Diagnostic
					_, conn, record := fixture.NoticeReferencePool(t, p, b.PG, &notices)
					run := func(s fixture.Step) {
						t.Helper()
						s.Prepared = prepared
						fixture.RunStep(t, p.Ctx, conn, record, s)
					}

					// Spec reduced SQL e1-e4: ADD-only, ADD+DROP existing,
					// DROP existing, and ADD+DROP IF EXISTS absent. Existing
					// columns skip without a notice; the absent column emits
					// exactly one root NOTICE.
					run(fixture.Exec("CREATE TABLE e1 (id int, readable_summary text) PARTITION BY RANGE (id)", 0))
					run(fixture.Exec("CREATE TABLE e1_1 PARTITION OF e1 FOR VALUES FROM (1) TO (2)", 0))
					run(fixture.Exec("INSERT INTO e1 VALUES (1, 'keep')", 1))
					notices = nil
					run(fixture.Exec("ALTER TABLE e1 ADD COLUMN a text, ADD COLUMN b jsonb", 0))
					if len(notices) != 0 {
						t.Fatalf("e1 notices: %#v", notices)
					}
					for _, table := range []string{"e1", "e1_1"} {
						run(alterDropPartitionAttrs(table, [][]any{
							{int64(1), "id", false},
							{int64(2), "readable_summary", false},
							{int64(3), "a", false},
							{int64(4), "b", false},
						}))
					}
					fixture.TableDDLMetadata(t, p.Ctx, conn, b.PG, prepared, "SELECT id,readable_summary,a FROM e1_1",
						[]string{"id", "readable_summary", "a"},
						[]string{"INT4", "TEXT", "TEXT"},
						[]bool{true, true, true}, 1)
					run(fixture.Select("SELECT id, readable_summary, a IS NULL AS a_missing, b IS NULL AS b_missing FROM e1_1",
						[]string{"id", "readable_summary", "a_missing", "b_missing"},
						[]string{"INT4", "TEXT", "BOOL", "BOOL"},
						[][]any{{int64(1), "keep", true, true}}))

					run(fixture.Exec("CREATE TABLE e2 (id int, readable_summary text) PARTITION BY RANGE (id)", 0))
					run(fixture.Exec("CREATE TABLE e2_1 PARTITION OF e2 FOR VALUES FROM (1) TO (2)", 0))
					run(fixture.Exec("INSERT INTO e2 VALUES (1, 'drop')", 1))
					notices = nil
					run(fixture.Exec("ALTER TABLE e2 ADD COLUMN a text, ADD COLUMN b jsonb, DROP COLUMN IF EXISTS readable_summary", 0))
					if len(notices) != 0 {
						t.Fatalf("e2 notices: %#v", notices)
					}
					for _, table := range []string{"e2", "e2_1"} {
						run(alterDropPartitionAttrs(table, [][]any{
							{int64(1), "id", false},
							{int64(2), "........pg.dropped.2........", true},
							{int64(3), "a", false},
							{int64(4), "b", false},
						}))
					}
					run(fixture.Select("SELECT id, a, b IS NULL AS b_missing FROM e2_1",
						[]string{"id", "a", "b_missing"}, []string{"INT4", "TEXT", "BOOL"},
						[][]any{{int64(1), nil, true}}))

					run(fixture.Exec("CREATE TABLE e3 (id int, readable_summary text) PARTITION BY RANGE (id)", 0))
					run(fixture.Exec("CREATE TABLE e3_1 PARTITION OF e3 FOR VALUES FROM (1) TO (2)", 0))
					run(fixture.Exec("INSERT INTO e3 VALUES (1, 'gone')", 1))
					notices = nil
					run(fixture.Exec("ALTER TABLE e3 DROP COLUMN readable_summary", 0))
					if len(notices) != 0 {
						t.Fatalf("e3 notices: %#v", notices)
					}
					for _, table := range []string{"e3", "e3_1"} {
						run(alterDropPartitionAttrs(table, [][]any{
							{int64(1), "id", false},
							{int64(2), "........pg.dropped.2........", true},
						}))
					}
					run(fixture.Select("SELECT id FROM e3_1", []string{"id"}, []string{"INT4"}, [][]any{{int64(1)}}))

					run(fixture.Exec("CREATE TABLE e4 (id int) PARTITION BY RANGE (id)", 0))
					run(fixture.Exec("CREATE TABLE e4_1 PARTITION OF e4 FOR VALUES FROM (1) TO (2)", 0))
					run(fixture.Exec("INSERT INTO e4 VALUES (1)", 1))
					notices = nil
					run(fixture.Exec("ALTER TABLE e4 ADD COLUMN a text, DROP COLUMN IF EXISTS readable_summary", 0))
					want := []fixture.Diagnostic{{Severity: "NOTICE", SeverityUnlocalized: "NOTICE", Code: "00000", Message: `column "readable_summary" of relation "e4" does not exist, skipping`}}
					if !reflect.DeepEqual(notices, want) {
						t.Fatalf("e4 notices got %#v want %#v", notices, want)
					}
					for _, table := range []string{"e4", "e4_1"} {
						run(alterDropPartitionAttrs(table, [][]any{
							{int64(1), "id", false},
							{int64(2), "a", false},
						}))
					}
					run(fixture.Select("SELECT id, a FROM e4_1", []string{"id", "a"}, []string{"INT4", "TEXT"}, [][]any{{int64(1), nil}}))

					// RANGE, LIST and HASH parents with populated leaves run mixed
					// ADD/DROP, absent IF EXISTS and single DROP, dropping the
					// non-key column from every node and routing a new row.
					type hierarchy struct {
						name, createParent string
						createChildren     []string
						nodes              []string
						newKey             int64
					}
					cases := []hierarchy{
						{
							name:           "dp_range",
							createParent:   "CREATE TABLE dp_range (id int, k int, note text, legacy text) PARTITION BY RANGE (k)",
							createChildren: []string{"CREATE TABLE dp_range_leaf PARTITION OF dp_range FOR VALUES FROM (0) TO (10)"},
							nodes:          []string{"dp_range", "dp_range_leaf"},
							newKey:         6,
						},
						{
							name:           "dp_list",
							createParent:   "CREATE TABLE dp_list (id int, k int, note text, legacy text) PARTITION BY LIST (k)",
							createChildren: []string{"CREATE TABLE dp_list_leaf PARTITION OF dp_list FOR VALUES IN (5)"},
							nodes:          []string{"dp_list", "dp_list_leaf"},
							newKey:         5,
						},
						{
							name:           "dp_hash",
							createParent:   "CREATE TABLE dp_hash (id int, k int, note text, legacy text) PARTITION BY HASH (k)",
							createChildren: []string{"CREATE TABLE dp_hash_leaf PARTITION OF dp_hash FOR VALUES WITH (modulus 1, remainder 0)"},
							nodes:          []string{"dp_hash", "dp_hash_leaf"},
							newKey:         6,
						},
						{
							name:         "dp_layered",
							createParent: "CREATE TABLE dp_layered (id int, k int, note text, legacy text) PARTITION BY RANGE (k)",
							createChildren: []string{
								"CREATE TABLE dp_layered_mid PARTITION OF dp_layered FOR VALUES FROM (0) TO (20) PARTITION BY RANGE (k)",
								"CREATE TABLE dp_layered_leaf PARTITION OF dp_layered_mid FOR VALUES FROM (0) TO (10)",
							},
							nodes:  []string{"dp_layered", "dp_layered_mid", "dp_layered_leaf"},
							newKey: 6,
						},
					}
					for _, c := range cases {
						run(fixture.Exec(c.createParent, 0))
						for _, child := range c.createChildren {
							run(fixture.Exec(child, 0))
						}
						run(fixture.Exec("INSERT INTO "+c.name+" (id,k,note,legacy) VALUES (1,5,'keep','old')", 1))
						notices = nil
						run(fixture.Exec("ALTER TABLE "+c.name+" ADD COLUMN added text, DROP COLUMN legacy", 0))
						if len(notices) != 0 {
							t.Fatalf("%s mixed notices: %#v", c.name, notices)
						}
						for _, node := range c.nodes {
							run(alterDropPartitionLive(node, [][]any{{"id"}, {"k"}, {"note"}, {"added"}}))
							run(fixture.Select("SELECT id,k,note,added FROM "+node, []string{"id", "k", "note", "added"}, []string{"INT4", "INT4", "TEXT", "TEXT"},
								[][]any{{int64(1), int64(5), "keep", nil}}))
						}
						notices = nil
						run(fixture.Exec("ALTER TABLE "+c.name+" ADD COLUMN extra text, DROP COLUMN IF EXISTS missing", 0))
						expect := []fixture.Diagnostic{{Severity: "NOTICE", SeverityUnlocalized: "NOTICE", Code: "00000", Message: `column "missing" of relation "` + c.name + `" does not exist, skipping`}}
						if !reflect.DeepEqual(notices, expect) {
							t.Fatalf("%s absent notices got %#v want %#v", c.name, notices, expect)
						}
						notices = nil
						for _, node := range c.nodes {
							run(alterDropPartitionLive(node, [][]any{{"id"}, {"k"}, {"note"}, {"added"}, {"extra"}}))
						}
						run(fixture.Exec("ALTER TABLE "+c.name+" DROP COLUMN note", 0))
						for _, node := range c.nodes {
							run(alterDropPartitionLive(node, [][]any{{"id"}, {"k"}, {"added"}, {"extra"}}))
							run(fixture.Select("SELECT id,k,added,extra FROM "+node, []string{"id", "k", "added", "extra"}, []string{"INT4", "INT4", "TEXT", "TEXT"},
								[][]any{{int64(1), int64(5), nil, nil}}))
						}
						run(fixture.Exec(fmt.Sprintf("INSERT INTO %s (id,k) VALUES (2,%d)", c.name, c.newKey), 1))
						for _, node := range c.nodes {
							run(fixture.Select("SELECT id,k FROM "+node+" ORDER BY id", []string{"id", "k"}, []string{"INT4", "INT4"},
								[][]any{{int64(1), int64(5)}, {int64(2), c.newKey}}))
						}
					}

					// An attached leaf keeps a different physical attribute number
					// for the dropped column; propagation still removes it by name.
					run(fixture.Exec("CREATE TABLE dp_attach_root (id int, k int, note text) PARTITION BY RANGE (k)", 0))
					run(fixture.Exec("CREATE TABLE dp_attach_leaf (id int, k int, retired text, note text)", 0))
					run(fixture.Exec("ALTER TABLE dp_attach_leaf DROP COLUMN retired", 0))
					run(fixture.Exec("ALTER TABLE dp_attach_root ATTACH PARTITION dp_attach_leaf FOR VALUES FROM (0) TO (10)", 0))
					run(fixture.Exec("INSERT INTO dp_attach_root (id,k,note) VALUES (1,5,'keep')", 1))
					run(fixture.Exec("ALTER TABLE dp_attach_root DROP COLUMN note", 0))
					run(alterDropPartitionAttrs("dp_attach_root", [][]any{
						{int64(1), "id", false},
						{int64(2), "k", false},
						{int64(3), "........pg.dropped.3........", true},
					}))
					run(alterDropPartitionAttrs("dp_attach_leaf", [][]any{
						{int64(1), "id", false},
						{int64(2), "k", false},
						{int64(3), "........pg.dropped.3........", true},
						{int64(4), "........pg.dropped.4........", true},
					}))
					for _, node := range []string{"dp_attach_root", "dp_attach_leaf"} {
						run(fixture.Select("SELECT id,k FROM "+node, []string{"id", "k"}, []string{"INT4", "INT4"},
							[][]any{{int64(1), int64(5)}}))
					}
					run(fixture.Exec("INSERT INTO dp_attach_root (id,k) VALUES (2,6)", 1))
					for _, node := range []string{"dp_attach_root", "dp_attach_leaf"} {
						run(fixture.Select("SELECT id,k FROM "+node+" ORDER BY id", []string{"id", "k"}, []string{"INT4", "INT4"},
							[][]any{{int64(1), int64(5)}, {int64(2), int64(6)}}))
					}

					// The Hatchet migration statement and the single-DROP migration
					// shape both succeed on fresh hierarchy tables.
					run(fixture.Exec("CREATE TABLE v1_durable_event_log_entry (id int, k int, readable_summary text) PARTITION BY RANGE (k)", 0))
					run(fixture.Exec("CREATE TABLE v1_durable_event_log_entry_leaf PARTITION OF v1_durable_event_log_entry FOR VALUES FROM (0) TO (100)", 0))
					run(fixture.Exec("INSERT INTO v1_durable_event_log_entry (id,k,readable_summary) VALUES (1,1,'old')", 1))
					notices = nil
					run(fixture.Exec("ALTER TABLE v1_durable_event_log_entry ADD COLUMN user_message TEXT, ADD COLUMN wait_data JSONB, ADD COLUMN satisfied_at TIMESTAMPTZ, DROP COLUMN IF EXISTS readable_summary", 0))
					if len(notices) != 0 {
						t.Fatalf("hatchet notices: %#v", notices)
					}
					for _, table := range []string{"v1_durable_event_log_entry", "v1_durable_event_log_entry_leaf"} {
						run(alterDropPartitionLive(table, [][]any{{"id"}, {"k"}, {"user_message"}, {"wait_data"}, {"satisfied_at"}}))
					}
					run(fixture.Select("SELECT id,k,user_message FROM v1_durable_event_log_entry_leaf",
						[]string{"id", "k", "user_message"}, []string{"INT4", "INT4", "TEXT"},
						[][]any{{int64(1), int64(1), nil}}))

					run(fixture.Exec("CREATE TABLE v1_durable_event_log_entry_single (id int, k int, readable_summary text) PARTITION BY RANGE (k)", 0))
					run(fixture.Exec("CREATE TABLE v1_durable_event_log_entry_single_leaf PARTITION OF v1_durable_event_log_entry_single FOR VALUES FROM (0) TO (100)", 0))
					run(fixture.Exec("ALTER TABLE v1_durable_event_log_entry_single DROP COLUMN IF EXISTS readable_summary", 0))
					for _, table := range []string{"v1_durable_event_log_entry_single", "v1_durable_event_log_entry_single_leaf"} {
						run(alterDropPartitionLive(table, [][]any{{"id"}, {"k"}}))
					}
				})
			}
		})
	}
}
