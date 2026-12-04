package reference_test

import (
	"context"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceListPartitionForeignKeyCloneOrder(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }
			for _, q := range []string{
				"CREATE TABLE fk_order_p(bucket int, id int, PRIMARY KEY(bucket,id)) PARTITION BY LIST(bucket)",
				"CREATE TABLE fk_order_default PARTITION OF fk_order_p DEFAULT",
				"CREATE TABLE fk_order_ten PARTITION OF fk_order_p FOR VALUES IN (10)",
				"CREATE TABLE fk_order_null PARTITION OF fk_order_p FOR VALUES IN (NULL)",
				"CREATE TABLE fk_order_pair PARTITION OF fk_order_p FOR VALUES IN (20,2)",
				"CREATE TABLE fk_order_c(bucket int, pid int, CONSTRAINT fk_named FOREIGN KEY(bucket,pid) REFERENCES fk_order_p(bucket,id) ON DELETE CASCADE) PARTITION BY LIST(bucket)",
				"CREATE TABLE fk_order_c_default PARTITION OF fk_order_c DEFAULT",
			} {
				run(fixture.Exec(q, 0))
			}
			clones := func(rows ...[]any) fixture.Step {
				return fixture.Select(`SELECT f.conname,r.relname FROM pg_constraint f JOIN pg_class r ON r.oid=f.confrelid
WHERE f.conrelid='fk_order_c'::regclass AND f.conparentid<>0 ORDER BY f.conname`,
					[]string{"conname", "relname"}, []string{"NAME", "NAME"}, rows)
			}
			initial := [][]any{{"fk_named_1", "fk_order_pair"}, {"fk_named_2", "fk_order_ten"}, {"fk_named_3", "fk_order_null"}, {"fk_named_4", "fk_order_default"}}
			run(clones(initial...))
			run(fixture.Exec("CREATE TABLE fk_order_one PARTITION OF fk_order_p FOR VALUES IN (1)", 0))
			run(clones(append(initial, []any{"fk_named_5", "fk_order_one"})...))
			run(fixture.Exec("INSERT INTO fk_order_p VALUES (2,1)", 1))
			run(fixture.Exec("INSERT INTO fk_order_c VALUES (2,1)", 1))
			run(fixture.ImplicitError("UPDATE fk_order_p SET id=2 WHERE bucket=2 AND id=1",
				fixture.ForeignKeyParent("fk_order_pair", "fk_order_c", "fk_named_1", `Key (bucket, id)=(2, 1) is still referenced from table "fk_order_c".`)))
		})
	}
}

func TestReferenceListPartitionForeignKeyTriggerModes(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"fk_mode_owner"})
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			conn, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, conn, b.Recorder, s) }
			for _, q := range []string{
				"CREATE TABLE fk_mode_p(bucket int, id int, PRIMARY KEY(bucket,id)) PARTITION BY LIST(bucket)",
				"CREATE TABLE fk_mode_p_default PARTITION OF fk_mode_p DEFAULT",
				"CREATE ROLE fk_mode_owner",
				"GRANT USAGE, CREATE ON SCHEMA public TO fk_mode_owner",
				"GRANT REFERENCES ON fk_mode_p TO fk_mode_owner",
				"SET ROLE fk_mode_owner",
				"CREATE TABLE fk_mode_c(bucket int, pid int, CONSTRAINT fk_mode FOREIGN KEY(bucket,pid) REFERENCES fk_mode_p(bucket,id) ON DELETE CASCADE) PARTITION BY LIST(bucket)",
				"CREATE TABLE fk_mode_c_default PARTITION OF fk_mode_c DEFAULT",
			} {
				run(fixture.Exec(q, 0))
			}
			var insertTrigger string
			if err := conn.QueryRowContext(p.Ctx, `SELECT tgname FROM pg_trigger WHERE tgrelid='fk_mode_c'::regclass AND tgisinternal AND tgtype=5`).Scan(&insertTrigger); err != nil {
				t.Fatal(err)
			}
			disableCheck := `ALTER TABLE fk_mode_c DISABLE TRIGGER "` + insertTrigger + `"`
			run(fixture.Exec("ALTER TABLE fk_mode_c DISABLE TRIGGER USER", 0))
			run(fixture.ImplicitError(disableCheck, fixture.Diagnostic{Code: "42501", Message: `permission denied: "` + insertTrigger + `" is a system trigger`}))
			run(fixture.Exec("RESET ROLE", 0))
			modes := func(leaf string, rows ...[]any) fixture.Step {
				return fixture.Select(`SELECT t.tgtype,t.tgenabled,p.tgenabled AS parent_mode
FROM pg_trigger t JOIN pg_trigger p ON t.tgparentid=p.oid WHERE t.tgrelid=$1::regclass ORDER BY t.tgtype`,
					[]string{"tgtype", "tgenabled", "parent_mode"}, []string{"INT2", "CHAR", "CHAR"}, rows, leaf)
			}
			const orphan = "INSERT INTO fk_mode_c VALUES (3,1)"
			missing := fixture.ImplicitError(orphan, fixture.ForeignKeyChild("fk_mode_c_default", "fk_mode", `Key (bucket, pid)=(3, 1) is not present in table "fk_mode_p".`))
			run(modes("fk_mode_c_default", []any{int64(5), "O", "O"}, []any{int64(17), "O", "O"}))
			run(fixture.Exec("ALTER TABLE ONLY fk_mode_c DISABLE TRIGGER ALL", 0))
			run(modes("fk_mode_c_default", []any{int64(5), "O", "D"}, []any{int64(17), "O", "D"}))
			run(missing)
			// The named parent is already disabled, but its differently named
			// INSERT check clone still needs the change. UPDATE is independent.
			run(fixture.Exec(disableCheck, 0))
			run(modes("fk_mode_c_default", []any{int64(5), "D", "D"}, []any{int64(17), "O", "D"}))
			run(fixture.Exec(orphan, 1))
			run(fixture.Exec("ALTER TABLE fk_mode_c ENABLE TRIGGER ALL", 0))
			run(modes("fk_mode_c_default", []any{int64(5), "O", "O"}, []any{int64(17), "O", "O"}))
			run(missing)

			run(fixture.Exec("INSERT INTO fk_mode_p VALUES (1,1),(2,1)", 2))
			run(fixture.Exec("INSERT INTO fk_mode_c VALUES (1,1),(2,1)", 2))
			run(fixture.Exec("ALTER TABLE ONLY fk_mode_p DISABLE TRIGGER ALL", 0))
			run(fixture.Exec("DELETE FROM fk_mode_p WHERE bucket=1", 1))
			run(fixture.Exec("ALTER TABLE fk_mode_p DISABLE TRIGGER ALL", 0))
			run(modes("fk_mode_p_default", []any{int64(9), "D", "D"}, []any{int64(17), "D", "D"}))
			run(fixture.Exec("DELETE FROM fk_mode_p WHERE bucket=2", 1))
			run(fixture.Select("SELECT bucket,pid FROM fk_mode_c ORDER BY bucket", []string{"bucket", "pid"}, []string{"INT4", "INT4"}, [][]any{{int64(2), int64(1)}, {int64(3), int64(1)}}))
		})
	}
}

func TestReferenceListPartitionForeignKeyTriggerModeWait(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			holder, waiter := fixture.LockConnections(t, p.Ctx, b.DB)
			for _, q := range []string{
				"CREATE TABLE fk_mode_wait_p(bucket int, id int, PRIMARY KEY(bucket,id)) PARTITION BY LIST(bucket)",
				"CREATE TABLE fk_mode_wait_p_default PARTITION OF fk_mode_wait_p DEFAULT",
				"CREATE TABLE fk_mode_wait_c(bucket int, pid int, CONSTRAINT fk_mode_wait FOREIGN KEY(bucket,pid) REFERENCES fk_mode_wait_p(bucket,id) ON DELETE CASCADE) PARTITION BY LIST(bucket)",
				"CREATE TABLE fk_mode_wait_c_default PARTITION OF fk_mode_wait_c DEFAULT",
			} {
				fixture.LockExec(t, p.Ctx, holder, q, 0)
			}
			for _, tc := range []struct {
				parent, leaf     string
				firstTriggerType int64
			}{
				{"fk_mode_wait_c", "fk_mode_wait_c_default", 5},
				{"fk_mode_wait_p", "fk_mode_wait_p_default", 9},
			} {
				t.Run(tc.parent, func(t *testing.T) {
					modes := func(mode string) fixture.Step {
						return fixture.Select(`SELECT tgtype,tgenabled
FROM pg_trigger WHERE tgrelid=$1::regclass ORDER BY tgtype`,
							[]string{"tgtype", "tgenabled"}, []string{"INT2", "CHAR"},
							[][]any{{tc.firstTriggerType, mode}, {int64(17), mode}}, tc.leaf)
					}
					var holderPID, waiterPID int
					var oid int64
					if b.PG {
						holderPID = fixture.LockPID(t, p.Ctx, holder)
						waiterPID = fixture.LockPID(t, p.Ctx, waiter)
						oid = fixture.LockOID(t, p.Ctx, tc.leaf)
					}
					tx, err := holder.BeginTx(p.Ctx, nil)
					if err != nil {
						t.Fatal(err)
					}
					defer tx.Rollback()
					fixture.LockExec(t, p.Ctx, tx, "ALTER TABLE ONLY "+tc.leaf+" DISABLE TRIGGER ALL", 0)
					finished := make(chan struct{})
					join := fixture.LockOperation(t, p.Ctx, func(ctx context.Context) fixture.RelationOutcome {
						defer close(finished)
						return fixture.RowExecute(ctx, waiter, "ALTER TABLE "+tc.parent+" ENABLE TRIGGER ALL", false)
					})
					fixture.RunStep(t, p.Ctx, tx, b.Recorder, modes("D"))
					// The committed modes still read as origin-enabled. The ALTER must
					// nevertheless queue on the leaf and use the modes after the grant.
					fixture.RelationLockPending(t, p, b, waiterPID, holderPID, oid, "ShareRowExclusiveLock", finished)
					if err := tx.Commit(); err != nil {
						t.Fatal(err)
					}
					out := join()
					if out.Err != nil {
						t.Fatal(out.Err)
					}
					fixture.LockAffected(t, out.Result, 0)
					fixture.RunStep(t, p.Ctx, waiter, b.Recorder, modes("O"))
				})
			}
			fixture.RunStep(t, p.Ctx, waiter, b.Recorder, fixture.ImplicitError("INSERT INTO fk_mode_wait_c VALUES (3,1)",
				fixture.ForeignKeyChild("fk_mode_wait_c_default", "fk_mode_wait", `Key (bucket, pid)=(3, 1) is not present in table "fk_mode_wait_p".`)))
		})
	}
}

func TestReferenceListPartitionForeignKeyTriggerModeNoOp(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			holder, waiter := fixture.LockConnections(t, p.Ctx, b.DB)
			for _, q := range []string{
				"CREATE TABLE fk_mode_noop_p(bucket int, id int, PRIMARY KEY(bucket,id)) PARTITION BY LIST(bucket)",
				"CREATE TABLE fk_mode_noop_p_default PARTITION OF fk_mode_noop_p DEFAULT",
				"CREATE TABLE fk_mode_noop_c(bucket int, pid int, FOREIGN KEY(bucket,pid) REFERENCES fk_mode_noop_p(bucket,id) ON DELETE CASCADE) PARTITION BY LIST(bucket)",
				"CREATE TABLE fk_mode_noop_c_default PARTITION OF fk_mode_noop_c DEFAULT",
				"INSERT INTO fk_mode_noop_p VALUES (2,1)",
				"INSERT INTO fk_mode_noop_c VALUES (2,1)",
			} {
				if _, err := holder.ExecContext(p.Ctx, q); err != nil {
					t.Fatal(err)
				}
			}
			tx, err := holder.BeginTx(p.Ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			fixture.LockExec(t, p.Ctx, tx, "ALTER TABLE ONLY fk_mode_noop_c DISABLE TRIGGER ALL", 0)
			fixture.LockExec(t, p.Ctx, waiter, "SET lock_timeout='50ms'", 0)
			// Action clones belong to the referenced hierarchy even when
			// their catalog records live on the locked referencing root.
			fixture.LockExec(t, p.Ctx, waiter, "ALTER TABLE fk_mode_noop_p ENABLE TRIGGER ALL", 0)
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, waiter, b.Recorder, s) }
			modes := func(relation string, firstType int64, mode string) fixture.Step {
				return fixture.Select(`SELECT tgtype,tgenabled FROM pg_trigger WHERE tgrelid=$1::regclass ORDER BY tgtype`,
					[]string{"tgtype", "tgenabled"}, []string{"INT2", "CHAR"},
					[][]any{{firstType, mode}, {int64(17), mode}}, relation)
			}
			run(modes("fk_mode_noop_p_default", 9, "O"))
			const disableLeaf = "ALTER TABLE ONLY fk_mode_noop_p_default DISABLE TRIGGER ALL"
			if b.PG {
				fixture.LockExec(t, p.Ctx, waiter, disableLeaf, 0)
				if err := tx.Commit(); err != nil {
					t.Fatal(err)
				}
			} else {
				// A real edit needs the native descriptor owner. Its
				// predecessor can change even after the leaf is locked.
				fixture.LockExec(t, p.Ctx, waiter, "RESET lock_timeout", 0)
				finished := make(chan struct{})
				join := fixture.LockOperation(t, p.Ctx, func(ctx context.Context) fixture.RelationOutcome {
					defer close(finished)
					return fixture.RowExecute(ctx, waiter, disableLeaf, false)
				})
				fixture.RelationLockPending(t, p, b, 0, 0, 0, "ShareRowExclusiveLock", finished)
				if err := tx.Commit(); err != nil {
					t.Fatal(err)
				}
				out := join()
				if out.Err != nil {
					t.Fatal(out.Err)
				}
				fixture.LockAffected(t, out.Result, 0)
			}
			run(modes("fk_mode_noop_c", 5, "D"))
			run(modes("fk_mode_noop_p_default", 9, "D"))
			fixture.LockExec(t, p.Ctx, waiter, "DELETE FROM fk_mode_noop_p WHERE bucket=2 AND id=1", 1)
			run(fixture.Select("SELECT bucket,pid FROM fk_mode_noop_c",
				[]string{"bucket", "pid"}, []string{"INT4", "INT4"}, [][]any{{int64(2), int64(1)}}))
		})
	}
}

func TestReferenceListPartitionForeignKeyCloneOwnerGrant(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			holder, creator := fixture.LockConnections(t, p.Ctx, b.DB)
			defer holder.ExecContext(p.Ctx, "ROLLBACK")
			fixture.LockExec(t, p.Ctx, holder, "CREATE TABLE fk_grant_p(bucket int, id int, PRIMARY KEY(bucket,id)) PARTITION BY LIST(bucket)", 0)
			fixture.LockExec(t, p.Ctx, holder, "CREATE TABLE fk_grant_c(bucket int, pid int, FOREIGN KEY(bucket,pid) REFERENCES fk_grant_p(bucket,id) ON DELETE CASCADE) PARTITION BY LIST(bucket)", 0)
			fixture.LockExec(t, p.Ctx, holder, "BEGIN", 0)
			fixture.LockExec(t, p.Ctx, holder, "ALTER TABLE ONLY fk_grant_c DISABLE TRIGGER ALL", 0)
			fixture.LockExec(t, p.Ctx, creator, "SET lock_timeout='50ms'", 0)
			const create = "CREATE TABLE fk_grant_p_default PARTITION OF fk_grant_p DEFAULT"
			_, err := creator.ExecContext(p.Ctx, create)
			fixture.State(t, err, "55P03")
			fixture.RunStep(t, p.Ctx, creator, b.Recorder, fixture.Select("SELECT relname FROM pg_class WHERE relname='fk_grant_p_default'", []string{"relname"}, []string{"NAME"}, nil))
			fixture.LockExec(t, p.Ctx, holder, "ROLLBACK", 0)
			fixture.LockExec(t, p.Ctx, creator, create, 0)
			fixture.RunStep(t, p.Ctx, creator, b.Recorder, fixture.Select(`SELECT count(*) AS n FROM pg_constraint
WHERE conrelid='fk_grant_c'::regclass AND confrelid='fk_grant_p_default'::regclass AND conparentid<>0`, []string{"n"}, []string{"INT8"}, [][]any{{int64(1)}}))
		})
	}
}
