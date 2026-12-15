package reference_test

import (
	"reflect"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceAlterDropColumnPartitionControls(t *testing.T) {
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
					expectNotices := func(want []fixture.Diagnostic) {
						t.Helper()
						if len(want) == 0 {
							if len(notices) != 0 {
								t.Fatalf("unexpected notices: %#v", notices)
							}
						} else if !reflect.DeepEqual(notices, want) {
							t.Fatalf("notices got %#v want %#v", notices, want)
						}
						notices = nil
					}

					// Dependent indexes, constraints and CHECK/NOT NULL/unique
					// facts on the parent and leaves disappear with the column.
					run(fixture.Exec("CREATE TABLE dpctl_dep (id int, k int, dropme text CONSTRAINT dpctl_drop_nn NOT NULL CONSTRAINT dpctl_drop_ck CHECK (dropme <> ''), keep text, CONSTRAINT dpctl_drop_unique UNIQUE (dropme, k)) PARTITION BY RANGE (k)", 0))
					run(fixture.Exec("CREATE TABLE dpctl_dep_a PARTITION OF dpctl_dep FOR VALUES FROM (0) TO (10)", 0))
					run(fixture.Exec("CREATE TABLE dpctl_dep_b PARTITION OF dpctl_dep FOR VALUES FROM (10) TO (20)", 0))
					run(fixture.Exec("INSERT INTO dpctl_dep VALUES (1,1,'gone','stay'),(2,11,'gone','stay')", 2))
					run(fixture.Exec("CREATE INDEX dpctl_drop_idx ON dpctl_dep (dropme)", 0))
					run(fixture.Exec("CREATE INDEX dpctl_keep_idx ON dpctl_dep (keep)", 0))
					run(fixture.Exec("CREATE INDEX dpctl_dep_a_local_idx ON dpctl_dep_a (dropme)", 0))
					run(fixture.Exec("ALTER TABLE dpctl_dep DROP COLUMN dropme", 0))
					run(fixture.Select("SELECT relname FROM pg_class WHERE relname IN ('dpctl_drop_idx','dpctl_dep_a_dropme_idx','dpctl_dep_b_dropme_idx','dpctl_dep_a_local_idx') ORDER BY relname",
						[]string{"relname"}, []string{"NAME"}, nil))
					run(fixture.Select("SELECT relname FROM pg_class WHERE relname IN ('dpctl_keep_idx','dpctl_dep_a_keep_idx','dpctl_dep_b_keep_idx') ORDER BY relname",
						[]string{"relname"}, []string{"NAME"},
						[][]any{{"dpctl_dep_a_keep_idx"}, {"dpctl_dep_b_keep_idx"}, {"dpctl_keep_idx"}}))
					run(fixture.Select("SELECT count(*) AS n FROM pg_index WHERE indrelid IN ('dpctl_dep'::regclass,'dpctl_dep_a'::regclass,'dpctl_dep_b'::regclass)",
						[]string{"n"}, []string{"INT8"}, [][]any{{int64(3)}}))
					run(fixture.Select("SELECT count(*) AS n FROM pg_constraint WHERE conrelid IN ('dpctl_dep'::regclass,'dpctl_dep_a'::regclass,'dpctl_dep_b'::regclass) AND contype IN ('c','n','u')",
						[]string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))
					run(fixture.Select("SELECT id,k,keep FROM dpctl_dep ORDER BY id",
						[]string{"id", "k", "keep"}, []string{"INT4", "INT4", "TEXT"},
						[][]any{{int64(1), int64(1), "stay"}, {int64(2), int64(11), "stay"}}))

					// Absent IF EXISTS emits exactly one root NOTICE; mixed ADD/DROP
					// keeps the same root warning and session notice suppression.
					run(fixture.Exec("CREATE TABLE dpctl_note (id int, k int, note text) PARTITION BY RANGE (k)", 0))
					run(fixture.Exec("CREATE TABLE dpctl_note_leaf PARTITION OF dpctl_note FOR VALUES FROM (0) TO (10)", 0))
					notices = nil
					run(fixture.Exec("ALTER TABLE dpctl_note DROP COLUMN IF EXISTS missing", 0))
					expectNotices([]fixture.Diagnostic{{Severity: "NOTICE", SeverityUnlocalized: "NOTICE", Code: "00000", Message: `column "missing" of relation "dpctl_note" does not exist, skipping`}})
					notices = nil
					run(fixture.Exec("ALTER TABLE dpctl_note ADD COLUMN extra text, DROP COLUMN IF EXISTS missing", 0))
					expectNotices([]fixture.Diagnostic{{Severity: "NOTICE", SeverityUnlocalized: "NOTICE", Code: "00000", Message: `column "missing" of relation "dpctl_note" does not exist, skipping`}})
					for _, node := range []string{"dpctl_note", "dpctl_note_leaf"} {
						run(alterDropPartitionLive(node, [][]any{{"id"}, {"k"}, {"note"}, {"extra"}}))
					}
					run(fixture.Exec("SET client_min_messages TO warning", 0))
					notices = nil
					run(fixture.Exec("ALTER TABLE dpctl_note DROP COLUMN IF EXISTS missing", 0))
					expectNotices(nil)
					run(fixture.Exec("RESET client_min_messages", 0))

					// ADD-then-DROP names the new column in the DROP phase first.
					run(fixture.Exec("CREATE TABLE dpctl_order (id int, k int) PARTITION BY RANGE (k)", 0))
					run(fixture.Exec("CREATE TABLE dpctl_order_leaf PARTITION OF dpctl_order FOR VALUES FROM (0) TO (10)", 0))
					run(fixture.Exec("INSERT INTO dpctl_order VALUES (1,5)", 1))
					run(fixture.ImplicitError("ALTER TABLE dpctl_order ADD COLUMN fresh text, DROP COLUMN fresh",
						fixture.Diagnostic{Code: "42703", Message: `column "fresh" of relation "dpctl_order" does not exist`}))
					for _, node := range []string{"dpctl_order", "dpctl_order_leaf"} {
						run(alterDropPartitionAttrs(node, [][]any{
							{int64(1), "id", false},
							{int64(2), "k", false},
						}))
						run(fixture.Select("SELECT id,k FROM "+node, []string{"id", "k"}, []string{"INT4", "INT4"}, [][]any{{int64(1), int64(5)}}))
					}

					// DROP existing then ADD the same name replaces it with a new
					// stable attribute on every member.
					run(fixture.Exec("CREATE TABLE dpctl_replace (id int, k int, note text) PARTITION BY RANGE (k)", 0))
					run(fixture.Exec("CREATE TABLE dpctl_replace_leaf PARTITION OF dpctl_replace FOR VALUES FROM (0) TO (10)", 0))
					run(fixture.Exec("INSERT INTO dpctl_replace VALUES (1,5,'old')", 1))
					run(fixture.Exec("ALTER TABLE dpctl_replace DROP COLUMN note, ADD COLUMN note int", 0))
					for _, node := range []string{"dpctl_replace", "dpctl_replace_leaf"} {
						run(fixture.Select("SELECT attname,attnum FROM pg_attribute WHERE attrelid='"+node+"'::regclass AND attnum>0 AND NOT attisdropped ORDER BY attnum",
							[]string{"attname", "attnum"}, []string{"NAME", "INT2"},
							[][]any{{"id", int64(1)}, {"k", int64(2)}, {"note", int64(4)}}))
					}
					run(fixture.Select("SELECT id,k,note FROM dpctl_replace_leaf", []string{"id", "k", "note"}, []string{"INT4", "INT4", "INT4"},
						[][]any{{int64(1), int64(5), nil}}))
					run(fixture.Exec("INSERT INTO dpctl_replace VALUES (2,5,7)", 1))
					run(fixture.Select("SELECT id,k,note FROM dpctl_replace_leaf ORDER BY id", []string{"id", "k", "note"}, []string{"INT4", "INT4", "INT4"},
						[][]any{{int64(1), int64(5), nil}, {int64(2), int64(5), int64(7)}}))

					// A later failing action after a drop leaves every member unchanged.
					run(fixture.Exec("CREATE TABLE dpctl_fail (id int, k int, note text) PARTITION BY RANGE (k)", 0))
					run(fixture.Exec("CREATE TABLE dpctl_fail_leaf PARTITION OF dpctl_fail FOR VALUES FROM (0) TO (10)", 0))
					run(fixture.Exec("INSERT INTO dpctl_fail VALUES (1,5,'keep')", 1))
					run(fixture.ImplicitError("ALTER TABLE dpctl_fail DROP COLUMN note, ADD COLUMN bad INT NOT NULL DEFAULT NULL",
						fixture.Diagnostic{Code: "23502", Message: `column "bad" of relation "dpctl_fail_leaf" contains null values`, Schema: "public", Table: "dpctl_fail_leaf", Column: "bad"}))
					for _, node := range []string{"dpctl_fail", "dpctl_fail_leaf"} {
						run(alterDropPartitionAttrs(node, [][]any{
							{int64(1), "id", false},
							{int64(2), "k", false},
							{int64(3), "note", false},
						}))
						run(fixture.Select("SELECT id,k,note FROM "+node, []string{"id", "k", "note"}, []string{"INT4", "INT4", "TEXT"},
							[][]any{{int64(1), int64(5), "keep"}}))
					}

					// Transaction rollback and prepared retry leave no partial shape.
					run(fixture.Exec("CREATE TABLE dpctl_tx (id int, k int, note text) PARTITION BY RANGE (k)", 0))
					run(fixture.Exec("CREATE TABLE dpctl_tx_leaf PARTITION OF dpctl_tx FOR VALUES FROM (0) TO (10)", 0))
					run(fixture.Exec("INSERT INTO dpctl_tx VALUES (1,5,'keep'),(2,6,'keep2')", 2))
					const txAlter = "ALTER TABLE dpctl_tx DROP COLUMN note"
					tx, err := conn.BeginTx(p.Ctx, nil)
					if err != nil {
						t.Fatal(err)
					}
					defer tx.Rollback()
					txRun := func(s fixture.Step) {
						s.Prepared = true
						fixture.RunStep(t, p.Ctx, tx, record, s)
					}
					txRun(fixture.Exec(txAlter, 0))
					txRun(alterDropPartitionLive("dpctl_tx_leaf", [][]any{{"id"}, {"k"}}))
					if err := tx.Rollback(); err != nil {
						t.Fatal(err)
					}
					for _, node := range []string{"dpctl_tx", "dpctl_tx_leaf"} {
						run(alterDropPartitionAttrs(node, [][]any{
							{int64(1), "id", false},
							{int64(2), "k", false},
							{int64(3), "note", false},
						}))
						run(fixture.Select("SELECT id,k,note FROM "+node+" ORDER BY id", []string{"id", "k", "note"}, []string{"INT4", "INT4", "TEXT"},
							[][]any{{int64(1), int64(5), "keep"}, {int64(2), int64(6), "keep2"}}))
					}
					run(fixture.Prepared(fixture.Exec(txAlter, 0)))
					for _, node := range []string{"dpctl_tx", "dpctl_tx_leaf"} {
						run(alterDropPartitionLive(node, [][]any{{"id"}, {"k"}}))
						run(fixture.Select("SELECT id,k FROM "+node+" ORDER BY id", []string{"id", "k"}, []string{"INT4", "INT4"},
							[][]any{{int64(1), int64(5)}, {int64(2), int64(6)}}))
					}

					// Partition-specific diagnostics keep exact PostgreSQL fields.
					run(fixture.Exec("CREATE TABLE dpctl_diag (id int, k int, note text) PARTITION BY RANGE (k)", 0))
					run(fixture.Exec("CREATE TABLE dpctl_diag_leaf PARTITION OF dpctl_diag FOR VALUES FROM (0) TO (20)", 0))
					run(fixture.Exec("INSERT INTO dpctl_diag VALUES (1,5,'keep')", 1))
					run(fixture.ImplicitError("ALTER TABLE ONLY dpctl_diag DROP COLUMN note",
						fixture.Diagnostic{Code: "42P16", Message: "cannot drop column from only the partitioned table when partitions exist", Hint: "Do not specify the ONLY keyword."}))
					run(fixture.ImplicitError("ALTER TABLE dpctl_diag DROP COLUMN k",
						fixture.Diagnostic{Code: "42P16", Message: `cannot drop column "k" because it is part of the partition key of relation "dpctl_diag"`}))
					run(fixture.Exec("CREATE TABLE dpctl_expr (k int, note text) PARTITION BY RANGE ((k+1))", 0))
					run(fixture.ImplicitError("ALTER TABLE dpctl_expr DROP COLUMN k",
						fixture.Diagnostic{Code: "42P16", Message: `cannot drop column "k" because it is part of the partition key of relation "dpctl_expr"`}))
					run(fixture.ImplicitError("ALTER TABLE dpctl_diag_leaf DROP COLUMN note",
						fixture.Diagnostic{Code: "42P16", Message: `cannot drop inherited column "note"`}))
					run(fixture.ImplicitError("ALTER TABLE dpctl_diag_leaf DROP COLUMN IF EXISTS note",
						fixture.Diagnostic{Code: "42P16", Message: `cannot drop inherited column "note"`}))
					notices = nil
					run(fixture.Exec("ALTER TABLE dpctl_diag_leaf DROP COLUMN IF EXISTS missing", 0))
					expectNotices([]fixture.Diagnostic{{Severity: "NOTICE", SeverityUnlocalized: "NOTICE", Code: "00000", Message: `column "missing" of relation "dpctl_diag_leaf" does not exist, skipping`}})
					run(fixture.ImplicitError("ALTER TABLE dpctl_diag DROP COLUMN missing",
						fixture.Diagnostic{Code: "42703", Message: `column "missing" of relation "dpctl_diag" does not exist`}))
					run(fixture.ImplicitError("ALTER TABLE dpctl_diag_leaf DROP COLUMN absent",
						fixture.Diagnostic{Code: "42703", Message: `column "absent" of relation "dpctl_diag_leaf" does not exist`}))
					for _, node := range []string{"dpctl_diag", "dpctl_diag_leaf"} {
						run(alterDropPartitionLive(node, [][]any{{"id"}, {"k"}, {"note"}}))
						run(fixture.Select("SELECT id,k,note FROM "+node, []string{"id", "k", "note"}, []string{"INT4", "INT4", "TEXT"},
							[][]any{{int64(1), int64(5), "keep"}}))
					}

					// ONLY resolves the column first: absent names follow the
					// ordinary notice/42703 path, while existing inherited or
					// partition-key columns reject before the ONLY-with-children
					// diagnostic on both a root and an intermediate partition.
					notices = nil
					run(fixture.Exec("ALTER TABLE ONLY dpctl_diag DROP COLUMN IF EXISTS zz", 0))
					expectNotices([]fixture.Diagnostic{{Severity: "NOTICE", SeverityUnlocalized: "NOTICE", Code: "00000", Message: `column "zz" of relation "dpctl_diag" does not exist, skipping`}})
					run(fixture.ImplicitError("ALTER TABLE ONLY dpctl_diag DROP COLUMN zz",
						fixture.Diagnostic{Code: "42703", Message: `column "zz" of relation "dpctl_diag" does not exist`}))
					run(fixture.ImplicitError("ALTER TABLE ONLY dpctl_diag DROP COLUMN k",
						fixture.Diagnostic{Code: "42P16", Message: `cannot drop column "k" because it is part of the partition key of relation "dpctl_diag"`}))
					run(fixture.Exec("CREATE TABLE dpctl_mid (id int, k int, note text) PARTITION BY RANGE (id)", 0))
					run(fixture.Exec("CREATE TABLE dpctl_mid_part PARTITION OF dpctl_mid FOR VALUES FROM (0) TO (20) PARTITION BY LIST (k)", 0))
					run(fixture.Exec("CREATE TABLE dpctl_mid_leaf PARTITION OF dpctl_mid_part FOR VALUES IN (5)", 0))
					notices = nil
					run(fixture.Exec("ALTER TABLE ONLY dpctl_mid_part DROP COLUMN IF EXISTS zz", 0))
					expectNotices([]fixture.Diagnostic{{Severity: "NOTICE", SeverityUnlocalized: "NOTICE", Code: "00000", Message: `column "zz" of relation "dpctl_mid_part" does not exist, skipping`}})
					run(fixture.ImplicitError("ALTER TABLE ONLY dpctl_mid_part DROP COLUMN zz",
						fixture.Diagnostic{Code: "42703", Message: `column "zz" of relation "dpctl_mid_part" does not exist`}))
					run(fixture.ImplicitError("ALTER TABLE ONLY dpctl_mid_part DROP COLUMN k",
						fixture.Diagnostic{Code: "42P16", Message: `cannot drop inherited column "k"`}))
					run(fixture.ImplicitError("ALTER TABLE ONLY dpctl_mid_part DROP COLUMN note",
						fixture.Diagnostic{Code: "42P16", Message: `cannot drop inherited column "note"`}))

					// A nested partition key rejects the propagated drop with the
					// receiving node's identity and preserves every row.
					run(fixture.Exec("CREATE TABLE dpctl_nested (a int, b int, c text) PARTITION BY RANGE (a)", 0))
					run(fixture.Exec("CREATE TABLE dpctl_nested_mid PARTITION OF dpctl_nested FOR VALUES FROM (0) TO (10) PARTITION BY LIST (b)", 0))
					run(fixture.Exec("CREATE TABLE dpctl_nested_leaf PARTITION OF dpctl_nested_mid FOR VALUES IN (1)", 0))
					run(fixture.Exec("INSERT INTO dpctl_nested VALUES (1,1,'keep')", 1))
					nestedKeyError := fixture.Diagnostic{Code: "42P16", Message: `cannot drop column "b" because it is part of the partition key of relation "dpctl_nested_mid"`}
					run(fixture.ImplicitError("ALTER TABLE dpctl_nested DROP COLUMN b", nestedKeyError))
					run(fixture.ImplicitError("ALTER TABLE dpctl_nested DROP COLUMN b CASCADE", nestedKeyError))
					run(fixture.ImplicitError("ALTER TABLE dpctl_nested DROP COLUMN IF EXISTS b", nestedKeyError))
					for _, node := range []string{"dpctl_nested", "dpctl_nested_mid", "dpctl_nested_leaf"} {
						run(alterDropPartitionLive(node, [][]any{{"a"}, {"b"}, {"c"}}))
						run(fixture.Select("SELECT a,b,c FROM "+node, []string{"a", "b", "c"}, []string{"INT4", "INT4", "TEXT"},
							[][]any{{int64(1), int64(1), "keep"}}))
					}

					// A view on a descendant column blocks recursive drop with the
					// multiple-deletion message and cascades cleanly.
					run(fixture.Exec("CREATE TABLE dpctl_view_root (id int, k int, note text) PARTITION BY RANGE (k)", 0))
					run(fixture.Exec("CREATE TABLE dpctl_view_leaf PARTITION OF dpctl_view_root FOR VALUES FROM (0) TO (10)", 0))
					run(fixture.Exec("INSERT INTO dpctl_view_root VALUES (1,5,'keep')", 1))
					run(fixture.Exec("CREATE VIEW dpctl_view AS SELECT note FROM dpctl_view_leaf", 0))
					run(fixture.ImplicitError("ALTER TABLE dpctl_view_root DROP COLUMN note RESTRICT",
						fixture.Diagnostic{Code: "2BP01", Message: "cannot drop desired object(s) because other objects depend on them", Detail: "view dpctl_view depends on column note of table dpctl_view_leaf", Hint: "Use DROP ... CASCADE to drop the dependent objects too."}))
					run(fixture.Select("SELECT note FROM dpctl_view", []string{"note"}, []string{"TEXT"}, [][]any{{"keep"}}))
					for _, node := range []string{"dpctl_view_root", "dpctl_view_leaf"} {
						run(alterDropPartitionLive(node, [][]any{{"id"}, {"k"}, {"note"}}))
					}
					notices = nil
					run(fixture.Exec("ALTER TABLE dpctl_view_root DROP COLUMN note CASCADE", 0))
					expectNotices([]fixture.Diagnostic{{Severity: "NOTICE", SeverityUnlocalized: "NOTICE", Code: "00000", Message: "drop cascades to view dpctl_view"}})
					run(fixture.Select("SELECT count(*) AS n FROM pg_class WHERE relname='dpctl_view'", []string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))
					for _, node := range []string{"dpctl_view_root", "dpctl_view_leaf"} {
						run(alterDropPartitionLive(node, [][]any{{"id"}, {"k"}}))
					}
					run(fixture.Exec("INSERT INTO dpctl_view_root VALUES (2,6)", 1))
					for _, node := range []string{"dpctl_view_root", "dpctl_view_leaf"} {
						run(fixture.Select("SELECT id,k FROM "+node+" ORDER BY id", []string{"id", "k"}, []string{"INT4", "INT4"},
							[][]any{{int64(1), int64(5)}, {int64(2), int64(6)}}))
					}
				})
			}
		})
	}
}
