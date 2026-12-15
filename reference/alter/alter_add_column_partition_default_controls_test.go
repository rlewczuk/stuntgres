package reference_test

import (
	"testing"
	"time"

	"stuntgres/reference/fixture"
)

func TestReferenceAlterAddColumnPartitionDefaultControls(t *testing.T) {
	for _, prepared := range []bool{false, true} {
		t.Run(map[bool]string{false: "direct", true: "prepared"}[prepared], func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					conn, err := b.DB.Conn(p.Ctx)
					if err != nil {
						t.Fatal(err)
					}
					defer conn.Close()
					run := func(s fixture.Step) {
						if !s.Prepared {
							s.Prepared = prepared
						}
						fixture.RunStep(t, p.Ctx, conn, b.Recorder, s)
					}

					// A stable default sensitive to the session time zone captures
					// the ALTER-time value in old rows while later inserts use the
					// new zone on every leaf.
					run(fixture.Exec("SET TIME ZONE 'UTC'", 0))
					run(fixture.Exec("CREATE TABLE ac_stable (id int, k int) PARTITION BY RANGE (k)", 0))
					run(fixture.Exec("CREATE TABLE ac_stable_a PARTITION OF ac_stable FOR VALUES FROM (0) TO (10)", 0))
					run(fixture.Exec("CREATE TABLE ac_stable_b PARTITION OF ac_stable FOR VALUES FROM (10) TO (20)", 0))
					run(fixture.Exec("INSERT INTO ac_stable (id,k) VALUES (1,1),(2,11)", 2))
					run(fixture.Exec("ALTER TABLE ac_stable ADD COLUMN z TIMESTAMPTZ DEFAULT (TIMESTAMP '2004-07-01 12:00' AT LOCAL)", 0))
					alterDefaultPartitionIdentity(run, []string{"ac_stable", "ac_stable_a", "ac_stable_b"}, 3)
					run(fixture.Exec("SET TIME ZONE 'America/New_York'", 0))
					run(fixture.Exec("INSERT INTO ac_stable (id,k) VALUES (3,5),(4,15)", 2))
					noon := time.Date(2004, 7, 1, 12, 0, 0, 0, time.UTC)
					nyNoon := time.Date(2004, 7, 1, 16, 0, 0, 0, time.UTC)
					run(fixture.Select("SELECT id,z AT TIME ZONE 'UTC' AS z FROM ac_stable_a ORDER BY id",
						[]string{"id", "z"}, []string{"INT4", "TIMESTAMP"},
						[][]any{{int64(1), noon}, {int64(3), nyNoon}}))
					run(fixture.Select("SELECT id,z AT TIME ZONE 'UTC' AS z FROM ac_stable_b ORDER BY id",
						[]string{"id", "z"}, []string{"INT4", "TIMESTAMP"},
						[][]any{{int64(2), noon}, {int64(4), nyNoon}}))
					run(fixture.Select("SELECT id,z AT TIME ZONE 'UTC' AS z FROM ac_stable ORDER BY id",
						[]string{"id", "z"}, []string{"INT4", "TIMESTAMP"},
						[][]any{{int64(1), noon}, {int64(2), noon}, {int64(3), nyNoon}, {int64(4), nyNoon}}))
					run(fixture.Exec("SET TIME ZONE 'UTC'", 0))

					// A volatile default rewrites old rows per row on each leaf with
					// no extra parent evaluation, and later defaults continue the
					// sequence.
					run(fixture.Exec("CREATE SEQUENCE ac_seq START 1 CACHE 1", 0))
					run(fixture.Exec("CREATE TABLE ac_vol (id int, k int) PARTITION BY RANGE (k)", 0))
					run(fixture.Exec("CREATE TABLE ac_vol_a PARTITION OF ac_vol FOR VALUES FROM (0) TO (10)", 0))
					run(fixture.Exec("CREATE TABLE ac_vol_b PARTITION OF ac_vol FOR VALUES FROM (10) TO (20)", 0))
					run(fixture.Exec("INSERT INTO ac_vol (id,k) VALUES (1,1),(2,2),(3,11),(4,12)", 4))
					run(fixture.Exec("ALTER TABLE ac_vol ADD COLUMN s BIGINT DEFAULT nextval('ac_seq')", 0))
					bag := fixture.Select("SELECT s FROM ac_vol", []string{"s"}, []string{"INT8"}, [][]any{{int64(1)}, {int64(2)}, {int64(3)}, {int64(4)}})
					bag.Bag = true
					run(bag)
					for _, node := range []string{"ac_vol", "ac_vol_a", "ac_vol_b"} {
						run(alterDefaultListExpressions(node, [][]any{{"nextval('ac_seq'::regclass)"}}))
					}
					alterDefaultPartitionIdentity(run, []string{"ac_vol", "ac_vol_a", "ac_vol_b"}, 3)
					for _, leaf := range []string{"ac_vol_a", "ac_vol_b"} {
						run(fixture.Select("SELECT count(*) AS n,count(DISTINCT s) AS distinct_s FROM "+leaf,
							[]string{"n", "distinct_s"}, []string{"INT8", "INT8"}, [][]any{{int64(2), int64(2)}}))
					}
					run(fixture.Select("SELECT nextval('ac_seq')", []string{"nextval"}, []string{"INT8"}, [][]any{{int64(5)}}))
					run(fixture.Exec("INSERT INTO ac_vol (id,k) VALUES (5,1)", 1))
					run(fixture.Exec("INSERT INTO ac_vol (id,k,s) VALUES (6,11,99)", 1))
					run(fixture.Select("SELECT id,s FROM ac_vol WHERE id>4 ORDER BY id",
						[]string{"id", "s"}, []string{"INT4", "INT8"},
						[][]any{{int64(5), int64(6)}, {int64(6), int64(99)}}))
					run(fixture.Select("SELECT nextval('ac_seq')", []string{"nextval"}, []string{"INT8"}, [][]any{{int64(7)}}))

					// Prepared transaction rollback leaves every node unchanged;
					// retrying the prepared statement applies it normally.
					run(fixture.Exec("CREATE TABLE ac_roll (id int, k int) PARTITION BY RANGE (k)", 0))
					run(fixture.Exec("CREATE TABLE ac_roll_leaf PARTITION OF ac_roll FOR VALUES FROM (0) TO (10)", 0))
					run(fixture.Exec("INSERT INTO ac_roll (id,k) VALUES (1,1)", 1))
					const rollAlter = "ALTER TABLE ac_roll ADD COLUMN c INT DEFAULT 8"
					tx, err := conn.BeginTx(p.Ctx, nil)
					if err != nil {
						t.Fatal(err)
					}
					defer tx.Rollback()
					txRun := func(s fixture.Step) {
						s.Prepared = true
						fixture.RunStep(t, p.Ctx, tx, b.Recorder, s)
					}
					txRun(fixture.Exec(rollAlter, 0))
					txRun(fixture.Select("SELECT id,k,c FROM ac_roll_leaf", []string{"id", "k", "c"}, []string{"INT4", "INT4", "INT4"},
						[][]any{{int64(1), int64(1), int64(8)}}))
					if err := tx.Rollback(); err != nil {
						t.Fatal(err)
					}
					for _, node := range []string{"ac_roll", "ac_roll_leaf"} {
						local, inherited := true, int64(0)
						if node == "ac_roll_leaf" {
							local, inherited = false, int64(1)
						}
						run(alterAddPartitionAttrs(node, [][]any{
							{"id", false, false, local, inherited},
							{"k", false, false, local, inherited},
						}))
						run(alterDefaultListExpressions(node, nil))
						run(fixture.Select("SELECT id,k FROM "+node, []string{"id", "k"}, []string{"INT4", "INT4"}, [][]any{{int64(1), int64(1)}}))
					}
					run(fixture.Prepared(fixture.Exec(rollAlter, 0)))
					for _, node := range []string{"ac_roll", "ac_roll_leaf"} {
						local, inherited := true, int64(0)
						if node == "ac_roll_leaf" {
							local, inherited = false, int64(1)
						}
						run(alterAddPartitionAttrs(node, [][]any{
							{"id", false, false, local, inherited},
							{"k", false, false, local, inherited},
							{"c", false, true, local, inherited},
						}))
						run(alterDefaultListExpressions(node, [][]any{{"8"}}))
					}
					run(fixture.Exec("INSERT INTO ac_roll (id,k) VALUES (2,1)", 1))
					run(fixture.Exec("INSERT INTO ac_roll (id,k,c) VALUES (3,1,99)", 1))
					run(fixture.Select("SELECT id,k,c FROM ac_roll_leaf ORDER BY id",
						[]string{"id", "k", "c"}, []string{"INT4", "INT4", "INT4"},
						[][]any{{int64(1), int64(1), int64(8)}, {int64(2), int64(1), int64(8)}, {int64(3), int64(1), int64(99)}}))

					// Failing defaults leave the parent and every descendant unchanged.
					run(fixture.Exec("CREATE TABLE ac_fail (id int, k int) PARTITION BY RANGE (k)", 0))
					run(fixture.Exec("CREATE TABLE ac_fail_mid PARTITION OF ac_fail FOR VALUES FROM (0) TO (20) PARTITION BY RANGE (k)", 0))
					run(fixture.Exec("CREATE TABLE ac_fail_leaf PARTITION OF ac_fail_mid FOR VALUES FROM (0) TO (10)", 0))
					run(fixture.Exec("INSERT INTO ac_fail (id,k) VALUES (1,1)", 1))
					failNodes := []string{"ac_fail", "ac_fail_mid", "ac_fail_leaf"}
					checkFailUnchanged := func() {
						t.Helper()
						for _, node := range failNodes {
							local, inherited := true, int64(0)
							if node != "ac_fail" {
								local, inherited = false, int64(1)
							}
							run(alterAddPartitionAttrs(node, [][]any{
								{"id", false, false, local, inherited},
								{"k", false, false, local, inherited},
							}))
							run(alterDefaultListExpressions(node, nil))
							run(fixture.Select("SELECT id,k FROM "+node, []string{"id", "k"}, []string{"INT4", "INT4"}, [][]any{{int64(1), int64(1)}}))
						}
					}
					run(fixture.ImplicitError("ALTER TABLE ac_fail ADD COLUMN bad INT DEFAULT 'oops'",
						fixture.Diagnostic{Code: "22P02", Message: `invalid input syntax for type integer: "oops"`}))
					checkFailUnchanged()
					run(fixture.ImplicitError("ALTER TABLE ac_fail ADD COLUMN bad2 INT NOT NULL DEFAULT NULL",
						fixture.Diagnostic{Code: "23502", Message: `column "bad2" of relation "ac_fail_leaf" contains null values`, Schema: "public", Table: "ac_fail_leaf", Column: "bad2"}))
					checkFailUnchanged()

					// The Hatchet migration statement succeeds on a fresh hierarchy
					// with existing rows and gives old and new rows the default.
					run(fixture.Exec("CREATE TABLE v1_durable_event_log_entry (id int, k int) PARTITION BY RANGE (k)", 0))
					run(fixture.Exec("CREATE TABLE v1_durable_event_log_entry_leaf PARTITION OF v1_durable_event_log_entry FOR VALUES FROM (0) TO (100)", 0))
					run(fixture.Exec("INSERT INTO v1_durable_event_log_entry (id,k) VALUES (1,1),(2,2)", 2))
					run(fixture.Exec("ALTER TABLE v1_durable_event_log_entry ADD COLUMN triggered_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP", 0))
					for _, table := range []string{"v1_durable_event_log_entry", "v1_durable_event_log_entry_leaf"} {
						local, inherited := true, int64(0)
						if table != "v1_durable_event_log_entry" {
							local, inherited = false, int64(1)
						}
						run(alterAddPartitionAttrs(table, [][]any{
							{"id", false, false, local, inherited},
							{"k", false, false, local, inherited},
							{"triggered_at", false, true, local, inherited},
						}))
						run(alterDefaultListExpressions(table, [][]any{{"CURRENT_TIMESTAMP"}}))
					}
					alterDefaultPartitionIdentity(run, []string{"v1_durable_event_log_entry", "v1_durable_event_log_entry_leaf"}, 2)
					run(fixture.Exec("INSERT INTO v1_durable_event_log_entry (id,k) VALUES (3,3)", 1))
					run(fixture.Exec("INSERT INTO v1_durable_event_log_entry (id,k,triggered_at) VALUES (4,4,TIMESTAMPTZ '2000-01-01 00:00:00+00')", 1))
					run(fixture.Select(
						"SELECT id,triggered_at IS NOT NULL AS present,triggered_at <= CURRENT_TIMESTAMP AS current_or_earlier,triggered_at = TIMESTAMPTZ '2000-01-01 00:00:00+00' AS explicit FROM v1_durable_event_log_entry ORDER BY id",
						[]string{"id", "present", "current_or_earlier", "explicit"}, []string{"INT4", "BOOL", "BOOL", "BOOL"},
						[][]any{{int64(1), true, true, false}, {int64(2), true, true, false}, {int64(3), true, true, false}, {int64(4), true, true, true}},
					))

					// Standalone SET DEFAULT coexists with ADD COLUMN defaults on
					// RANGE, LIST and HASH parents.
					setDefaultCases := []struct{ name, createParent, createLeaf string }{
						{"ac_sd_range", "CREATE TABLE ac_sd_range (id int, k int, label text) PARTITION BY RANGE (k)", "CREATE TABLE ac_sd_range_leaf PARTITION OF ac_sd_range FOR VALUES FROM (0) TO (10)"},
						{"ac_sd_list", "CREATE TABLE ac_sd_list (id int, k int, label text) PARTITION BY LIST (k)", "CREATE TABLE ac_sd_list_leaf PARTITION OF ac_sd_list FOR VALUES IN (1)"},
						{"ac_sd_hash", "CREATE TABLE ac_sd_hash (id int, k int, label text) PARTITION BY HASH (k)", "CREATE TABLE ac_sd_hash_leaf PARTITION OF ac_sd_hash FOR VALUES WITH (modulus 1, remainder 0)"},
					}
					for _, c := range setDefaultCases {
						run(fixture.Exec(c.createParent, 0))
						run(fixture.Exec(c.createLeaf, 0))
						run(fixture.Exec("INSERT INTO "+c.name+" (id,k) VALUES (1,1)", 1))
						run(fixture.Exec("ALTER TABLE "+c.name+" ALTER COLUMN label SET DEFAULT 's'", 0))
						run(fixture.Exec("ALTER TABLE "+c.name+" ADD COLUMN n INT DEFAULT 5", 0))
						nodes := []string{c.name, c.name + "_leaf"}
						for _, node := range nodes {
							run(alterDefaultListExpressions(node, [][]any{{"'s'::text"}, {"5"}}))
						}
						alterDefaultPartitionIdentity(run, nodes, 4)
						run(fixture.Exec("INSERT INTO "+c.name+" (id,k) VALUES (2,1)", 1))
						run(fixture.Exec("INSERT INTO "+c.name+" (id,k,label,n) VALUES (3,1,'z',9)", 1))
						for _, node := range nodes {
							run(fixture.Select("SELECT id,label,n FROM "+node+" ORDER BY id",
								[]string{"id", "label", "n"}, []string{"INT4", "TEXT", "INT4"},
								[][]any{{int64(1), nil, int64(5)}, {int64(2), "s", int64(5)}, {int64(3), "z", int64(9)}}))
						}
					}

					// Unchanged admission boundaries: ONLY, direct leaf, mixed
					// action lists and generated/identity declarations.
					run(fixture.Exec("CREATE TABLE ac_bound (id int, k int) PARTITION BY RANGE (k)", 0))
					run(fixture.Exec("CREATE TABLE ac_bound_leaf PARTITION OF ac_bound FOR VALUES FROM (0) TO (10)", 0))
					run(fixture.Exec("INSERT INTO ac_bound (id,k) VALUES (1,1)", 1))
					checkBoundUnchanged := func() {
						t.Helper()
						for _, node := range []string{"ac_bound", "ac_bound_leaf"} {
							local, inherited := true, int64(0)
							if node == "ac_bound_leaf" {
								local, inherited = false, int64(1)
							}
							run(alterAddPartitionAttrs(node, [][]any{
								{"id", false, false, local, inherited},
								{"k", false, false, local, inherited},
							}))
							run(fixture.Select("SELECT id,k FROM "+node, []string{"id", "k"}, []string{"INT4", "INT4"}, [][]any{{int64(1), int64(1)}}))
						}
					}
					run(fixture.ImplicitError("ALTER TABLE ONLY ac_bound ADD COLUMN only_col INT DEFAULT 5",
						fixture.Diagnostic{Code: "42P16", Message: "column must be added to child tables too"}))
					checkBoundUnchanged()
					run(fixture.ImplicitError("ALTER TABLE ac_bound_leaf ADD COLUMN leaf_col INT DEFAULT 5",
						fixture.Diagnostic{Code: "42809", Message: "cannot add column to a partition"}))
					checkBoundUnchanged()

					// A foreign partition leaf keeps its narrow NOT NULL literal
					// default admission and reaches the direct-leaf diagnostic.
					wrapper, server := "ac_wrapper_direct", "ac_server_direct"
					if prepared {
						wrapper, server = "ac_wrapper_prepared", "ac_server_prepared"
					}
					run(fixture.Exec("CREATE FOREIGN DATA WRAPPER "+wrapper, 0))
					run(fixture.Exec("CREATE SERVER "+server+" FOREIGN DATA WRAPPER "+wrapper, 0))
					run(fixture.Exec("CREATE TABLE ac_foreign (id int, k int) PARTITION BY RANGE (k)", 0))
					run(fixture.Exec("CREATE FOREIGN TABLE ac_foreign_leaf PARTITION OF ac_foreign FOR VALUES FROM (0) TO (10) SERVER "+server, 0))
					run(fixture.ImplicitError("ALTER FOREIGN TABLE ac_foreign_leaf ADD COLUMN c INT NOT NULL DEFAULT 7",
						fixture.Diagnostic{Code: "42809", Message: "cannot add column to a partition"}))
					run(alterAddPartitionAttrs("ac_foreign", [][]any{
						{"id", false, false, true, int64(0)},
						{"k", false, false, true, int64(0)},
					}))
					run(alterAddPartitionAttrs("ac_foreign_leaf", [][]any{
						{"id", false, false, false, int64(1)},
						{"k", false, false, false, int64(1)},
					}))
					run(alterDefaultListExpressions("ac_foreign_leaf", nil))

					mixedCases := []string{
						"ALTER TABLE ac_m1 ADD COLUMN c INT DEFAULT 7, ALTER COLUMN v SET DEFAULT 5",
						"ALTER TABLE ac_m2 ADD COLUMN c INT DEFAULT 7, ADD CHECK (c > 0)",
						"ALTER TABLE ac_m3 SET ACCESS METHOD heap, ADD COLUMN c INT DEFAULT 7",
					}
					for i, q := range mixedCases {
						name := "ac_m" + string(rune('1'+i))
						run(fixture.Exec("CREATE TABLE "+name+" (id int, k int, v int) PARTITION BY RANGE (k)", 0))
						run(fixture.Exec("CREATE TABLE "+name+"_leaf PARTITION OF "+name+" FOR VALUES FROM (0) TO (10)", 0))
						run(fixture.Exec("INSERT INTO "+name+" (id,k,v) VALUES (1,1,2)", 1))
						if b.PG {
							run(fixture.Exec(q, 0))
							run(fixture.Select("SELECT id,v,c FROM "+name+"_leaf", []string{"id", "v", "c"}, []string{"INT4", "INT4", "INT4"},
								[][]any{{int64(1), int64(2), int64(7)}}))
						} else {
							run(fixture.ImplicitError(q, fixture.Diagnostic{Code: "0A000", Message: "altering partition hierarchies is unsupported"}))
							run(fixture.Select("SELECT id,v FROM "+name+"_leaf", []string{"id", "v"}, []string{"INT4", "INT4"}, [][]any{{int64(1), int64(2)}}))
							run(fixture.Select("SELECT count(*) AS n FROM pg_attribute WHERE attrelid IN ('"+name+"'::regclass,'"+name+"_leaf'::regclass) AND attname='c'",
								[]string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))
						}
					}

					run(fixture.Exec("CREATE TABLE ac_gen (id int, k int) PARTITION BY RANGE (k)", 0))
					run(fixture.Exec("CREATE TABLE ac_gen_leaf PARTITION OF ac_gen FOR VALUES FROM (0) TO (10)", 0))
					run(fixture.Exec("INSERT INTO ac_gen (id,k) VALUES (1,1)", 1))
					genQuery := "ALTER TABLE ac_gen ADD COLUMN g INT GENERATED ALWAYS AS (id+1) STORED"
					if b.PG {
						run(fixture.Exec(genQuery, 0))
						run(fixture.Select("SELECT id,g FROM ac_gen_leaf", []string{"id", "g"}, []string{"INT4", "INT4"}, [][]any{{int64(1), int64(2)}}))
					} else {
						run(fixture.ImplicitError(genQuery, fixture.Diagnostic{Code: "0A000", Message: "altering partition hierarchies is unsupported"}))
						run(fixture.Select("SELECT id FROM ac_gen_leaf", []string{"id"}, []string{"INT4"}, [][]any{{int64(1)}}))
						run(fixture.Select("SELECT count(*) AS n FROM pg_attribute WHERE attrelid IN ('ac_gen'::regclass,'ac_gen_leaf'::regclass) AND attname='g'",
							[]string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))
					}

					run(fixture.Exec("CREATE TABLE ac_ident (id int, k int) PARTITION BY RANGE (k)", 0))
					run(fixture.Exec("CREATE TABLE ac_ident_leaf PARTITION OF ac_ident FOR VALUES FROM (0) TO (10)", 0))
					run(fixture.Exec("INSERT INTO ac_ident (id,k) VALUES (1,1)", 1))
					identityQuery := "ALTER TABLE ac_ident ADD COLUMN seq_id INT GENERATED ALWAYS AS IDENTITY"
					if b.PG {
						run(fixture.Exec(identityQuery, 0))
						run(fixture.Exec("INSERT INTO ac_ident (id,k) VALUES (2,2)", 1))
						run(fixture.Select("SELECT id,seq_id FROM ac_ident ORDER BY id",
							[]string{"id", "seq_id"}, []string{"INT4", "INT4"},
							[][]any{{int64(1), int64(1)}, {int64(2), int64(2)}}))
					} else {
						run(fixture.ImplicitError(identityQuery, fixture.Diagnostic{Code: "0A000", Message: "altering partition hierarchies is unsupported"}))
						run(fixture.Select("SELECT id FROM ac_ident ORDER BY id", []string{"id"}, []string{"INT4"}, [][]any{{int64(1)}}))
						run(fixture.Select("SELECT count(*) AS n FROM pg_attribute WHERE attrelid IN ('ac_ident'::regclass,'ac_ident_leaf'::regclass) AND attname='seq_id'",
							[]string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))
					}
				})
			}
		})
	}
}
