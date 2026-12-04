package reference_test

import (
	"bytes"
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/internal/engine/stored"
	"stuntgres/reference/fixture"
)

func TestReferenceListPartitionForeignKeyArchive(t *testing.T) {
	t.Run("late_index_attachment", partitionForeignKeyLateIndexArchive)
	t.Run("independent_roots", partitionForeignKeyIndependentArchive)
	t.Run("support_and_revoked_references", partitionForeignKeySupportArchive)
}

func partitionForeignKeyIndependentArchive(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }
			for _, q := range []string{
				"CREATE TABLE fk_order_p(b text,id int, PRIMARY KEY(b,id)) PARTITION BY LIST(b)",
				"CREATE TABLE fk_order_q(b text,id int, PRIMARY KEY(b,id)) PARTITION BY LIST(b)",
				"CREATE TABLE fk_order_c(b text,id int, FOREIGN KEY(b,id) REFERENCES fk_order_p(b,id) ON DELETE CASCADE) PARTITION BY LIST(b)",
				"CREATE TABLE fk_order_d(b text,id int, FOREIGN KEY(b,id) REFERENCES fk_order_q(b,id) ON DELETE CASCADE) PARTITION BY LIST(b)",
				"CREATE TABLE fk_order_q_leaf PARTITION OF fk_order_q DEFAULT",
				"CREATE TABLE fk_order_c_leaf PARTITION OF fk_order_c DEFAULT",
				"CREATE TABLE fk_order_d_leaf PARTITION OF fk_order_d DEFAULT",
				"CREATE TABLE fk_order_p_leaf PARTITION OF fk_order_p DEFAULT",
			} {
				run(fixture.Exec(q, 0))
			}
			run(fixture.Exec("INSERT INTO fk_order_q VALUES ('q',2)", 1))
			run(fixture.Exec("INSERT INTO fk_order_p VALUES ('p',1)", 1))
			run(fixture.Exec("INSERT INTO fk_order_c VALUES ('p',1)", 1))
			run(fixture.Exec("INSERT INTO fk_order_d VALUES ('q',2)", 1))
			rows := fixture.Select(`SELECT b,id FROM fk_order_c_leaf
UNION ALL SELECT b,id FROM fk_order_d_leaf ORDER BY b`,
				[]string{"b", "id"}, []string{"TEXT", "INT4"}, [][]any{{"p", int64(1)}, {"q", int64(2)}})
			run(rows)
			if b.PG {
				return
			}
			archive := fixture.CheckDump(t, p)
			if p.Postgres != nil {
				tx, err := p.Postgres.BeginTx(p.Ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback()
				if _, err := tx.ExecContext(p.Ctx, string(archive)); err != nil {
					t.Fatal("stock PostgreSQL partition FK replay:", err)
				}
				fixture.RunStep(t, p.Ctx, tx, p.PostgresRecord, rows)
			}
			if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(archive)); err != nil {
				t.Fatal(err)
			}
			run(rows)
			if redump := fixture.CheckDump(t, p); !bytes.Equal(archive, redump) {
				t.Fatal("replaying independent partition foreign keys changed the archive")
			}
		})
	}
}

func partitionForeignKeyLateIndexArchive(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }
			for _, q := range []string{
				"CREATE TABLE fk_archive_late_q(b text,id int) PARTITION BY LIST(b)",
				"CREATE UNIQUE INDEX fk_archive_late_idx ON fk_archive_late_q(b,id)",
				"CREATE TABLE fk_archive_late_p(b text,id int, PRIMARY KEY(b,id), FOREIGN KEY(b,id) REFERENCES fk_archive_late_q(b,id) ON DELETE CASCADE) PARTITION BY LIST(b)",
				"CREATE TABLE fk_archive_late_c(b text,id int, CONSTRAINT fk_archive_late FOREIGN KEY(b,id) REFERENCES fk_archive_late_p(b,id) ON DELETE CASCADE) PARTITION BY LIST(b)",
				"CREATE TABLE fk_archive_late_c_leaf PARTITION OF fk_archive_late_c DEFAULT",
				"CREATE TABLE fk_archive_late_p_leaf PARTITION OF fk_archive_late_p DEFAULT",
				"CREATE TABLE fk_archive_late_q_leaf PARTITION OF fk_archive_late_q DEFAULT",
			} {
				run(fixture.Exec(q, 0))
			}
			run(fixture.Exec("INSERT INTO fk_archive_late_q VALUES ('a',1)", 1))
			run(fixture.Exec("INSERT INTO fk_archive_late_p VALUES ('a',1)", 1))
			run(fixture.Exec("INSERT INTO fk_archive_late_c VALUES ('a',1)", 1))
			rows := fixture.Select("SELECT b,id FROM public.fk_archive_late_c_leaf", []string{"b", "id"}, []string{"TEXT", "INT4"}, [][]any{{"a", int64(1)}})
			run(rows)
			if b.PG {
				return
			}
			archive := fixture.CheckDump(t, p)
			if p.Postgres != nil {
				// The standalone index on q must become valid before p is
				// declared. With both referencing leaves late, p's rows
				// must also precede c's despite c's earlier creation.
				if _, err := p.Postgres.ExecContext(p.Ctx, string(archive)); err != nil {
					t.Fatal("stock PostgreSQL partition FK replay:", err)
				}
				fixture.RunStep(t, p.Ctx, p.Postgres, p.PostgresRecord, rows)
				if _, err := p.Postgres.ExecContext(p.Ctx, "DROP TABLE public.fk_archive_late_c, public.fk_archive_late_p, public.fk_archive_late_q"); err != nil {
					t.Fatal(err)
				}
			}
			if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(archive)); err != nil {
				t.Fatal(err)
			}
			run(rows)
			if redump := fixture.CheckDump(t, p); !bytes.Equal(archive, redump) {
				t.Fatal("replaying the late partition FK chain changed the archive")
			}
			var incomplete strings.Builder
			for line := range strings.SplitAfterSeq(string(archive), "\n") {
				if comment, ok := strings.CutPrefix(line, "--"); ok {
					record, recognized, err := stored.DecodeForeignKeyMode(strings.TrimSuffix(comment, "\n"))
					if err != nil {
						t.Fatal(err)
					}
					if recognized && record.OwnerTable == "fk_archive_late_c_leaf" {
						continue // Omit both slots of the complete check-side group.
					}
				}
				incomplete.WriteString(line)
			}
			err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(incomplete.String()))
			if err == nil || !strings.Contains(err.Error(), "incomplete partition foreign-key mode snapshot") {
				t.Fatalf("archive missing the entire check clone group: %v", err)
			}
		})
	}
}

func partitionForeignKeySupportArchive(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"fk_archive_owner"})
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }
			for _, q := range []string{
				"CREATE TABLE fk_archive_p(b text,id int) PARTITION BY LIST(b)",
				"CREATE TABLE fk_archive_p_leaf PARTITION OF fk_archive_p DEFAULT",
				"CREATE UNIQUE INDEX fk_archive_old ON ONLY fk_archive_p(b,id)",
				"CREATE UNIQUE INDEX fk_archive_actual ON fk_archive_p(b,id)",
				"CREATE ROLE fk_archive_owner",
				"GRANT USAGE, CREATE ON SCHEMA public TO fk_archive_owner",
				"GRANT SELECT, REFERENCES ON fk_archive_p TO fk_archive_owner",
			} {
				run(fixture.Exec(q, 0))
			}
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			as := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
			as(fixture.Exec("SET ROLE fk_archive_owner", 0))
			as(fixture.Exec("CREATE TABLE fk_archive_c(b text,id int, CONSTRAINT fk_archive_exact FOREIGN KEY(b,id) REFERENCES fk_archive_p(b,id) ON DELETE CASCADE) PARTITION BY LIST(b)", 0))
			as(fixture.Exec("CREATE TABLE fk_archive_c_leaf PARTITION OF fk_archive_c DEFAULT", 0))
			as(fixture.Exec("GRANT SELECT ON fk_archive_c, fk_archive_c_leaf TO pg_monitor", 0))
			as(fixture.Exec("RESET ROLE", 0))
			for _, q := range []string{
				"CREATE UNIQUE INDEX fk_archive_old_leaf ON fk_archive_p_leaf(b,id)",
				"ALTER INDEX fk_archive_old ATTACH PARTITION fk_archive_old_leaf",
				"REVOKE REFERENCES ON fk_archive_p FROM fk_archive_owner",
			} {
				run(fixture.Exec(q, 0))
			}
			run(fixture.Exec("INSERT INTO fk_archive_p VALUES ('a',1)", 1))
			run(fixture.Exec("INSERT INTO fk_archive_c VALUES ('a',1)", 1))
			checks := []fixture.Step{
				fixture.Select(`SELECT i.relname FROM pg_constraint k JOIN pg_class i ON i.oid=k.conindid
WHERE k.conname='fk_archive_exact' AND k.conparentid=0`, []string{"relname"}, []string{"NAME"}, [][]any{{"fk_archive_actual"}}),
				fixture.Select(`SELECT o.indexrelid<a.indexrelid AS older FROM pg_index o CROSS JOIN pg_index a
WHERE o.indexrelid='fk_archive_old'::regclass AND a.indexrelid='fk_archive_actual'::regclass
  AND o.indisvalid AND a.indisvalid`, []string{"older"}, []string{"BOOL"}, [][]any{{true}}),
				fixture.Select(`SELECT i.relname FROM pg_constraint k JOIN pg_class i ON i.oid=k.conindid
WHERE k.conname='fk_archive_exact' AND k.conrelid='fk_archive_c_leaf'::regclass`, []string{"relname"}, []string{"NAME"}, [][]any{{"fk_archive_actual"}}),
				fixture.Select(`SELECT i.relname FROM pg_constraint k JOIN pg_inherits h ON h.inhrelid=k.conindid JOIN pg_class i ON i.oid=h.inhparent
WHERE k.contype='f' AND k.confrelid='fk_archive_p_leaf'::regclass`, []string{"relname"}, []string{"NAME"}, [][]any{{"fk_archive_actual"}}),
			}
			aclChecks := []fixture.Step{
				fixture.Select(`SELECT has_table_privilege('fk_archive_owner','fk_archive_p','REFERENCES') AS refs,
  has_table_privilege('fk_archive_owner','fk_archive_p','SELECT') AS readable`, []string{"refs", "readable"}, []string{"BOOL", "BOOL"}, [][]any{{false, true}}),
				fixture.Select(`SELECT relname, pg_get_userbyid(relowner) AS owner,
  has_table_privilege('pg_monitor',oid,'SELECT') AS readable,
  has_table_privilege('pg_monitor',oid,'INSERT') AS writable
FROM pg_class WHERE oid IN ('fk_archive_c'::regclass,'fk_archive_c_leaf'::regclass) ORDER BY relname`,
					[]string{"relname", "owner", "readable", "writable"}, []string{"NAME", "NAME", "BOOL", "BOOL"},
					[][]any{{"fk_archive_c", "fk_archive_owner", true, false}, {"fk_archive_c_leaf", "fk_archive_owner", true, false}}),
			}
			checkNativeIdentityAndACL := func() {
				for _, group := range [][]fixture.Step{checks, aclChecks} {
					for _, check := range group {
						run(check)
					}
				}
			}
			checkNativeIdentityAndACL()
			rows := fixture.Select("SELECT b,id FROM fk_archive_c_leaf", []string{"b", "id"}, []string{"TEXT", "INT4"}, [][]any{{"a", int64(1)}})
			cascade := fixture.Exec("DELETE FROM fk_archive_p WHERE b='a' AND id=1", 1)
			empty := fixture.Select("SELECT b,id FROM fk_archive_c_leaf", []string{"b", "id"}, []string{"TEXT", "INT4"}, nil)
			if !b.PG {
				archive := fixture.CheckDump(t, p)
				if p.Postgres != nil {
					// Provision the external role without a table grant. Roll
					// back the stock replay before running the live PG case.
					tx, err := p.Postgres.BeginTx(p.Ctx, nil)
					if err != nil {
						t.Fatal(err)
					}
					defer tx.Rollback()
					if _, err := tx.ExecContext(p.Ctx, "CREATE ROLE fk_archive_owner"); err != nil {
						t.Fatal(err)
					}
					if _, err := tx.ExecContext(p.Ctx, string(archive)); err != nil {
						t.Fatal("stock PostgreSQL replay after REFERENCES revocation:", err)
					}
					for _, check := range aclChecks {
						fixture.RunStep(t, p.Ctx, tx, p.PostgresRecord, check)
					}
					fixture.RunStep(t, p.Ctx, tx, p.PostgresRecord, rows)
					fixture.RunStep(t, p.Ctx, tx, p.PostgresRecord, cascade)
					fixture.RunStep(t, p.Ctx, tx, p.PostgresRecord, empty)
					if err := tx.Rollback(); err != nil {
						t.Fatal(err)
					}
				}
				if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(archive)); err != nil {
					t.Fatal("restore after REFERENCES revocation:", err)
				}
				checkNativeIdentityAndACL()
				plainSQL, _, found := strings.Cut(string(archive), "-- stuntgres-fk-trigger-mode-v2 ")
				if !found {
					t.Fatal("missing partition FK archive footer")
				}
				fixture.State(t, stuntgres.Restore(p.Ctx, p.Native, strings.NewReader(plainSQL)), "42501")
			}
			run(cascade)
			run(empty)
		})
	}
}
