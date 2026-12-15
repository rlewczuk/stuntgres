package reference_test

import (
	"context"
	"database/sql"
	"runtime"
	"testing"
	"time"

	"stuntgres/reference/fixture"
)

// testForeignKeyPartitionAttachLocks exercises the ShareRowExclusive graph
// holds ATTACH PARTITION acquires for partition foreign keys: referenced target
// roots and their descendants, and incoming mutating owner roots, in ObjectID
// order before restaging and validation.
func testForeignKeyPartitionAttachLocks(t *testing.T) {
	t.Run("target_leaf_write", func(t *testing.T) {
		foreignKeyScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
			for _, q := range []string{
				"CREATE TABLE fk_fl_target (id bigint PRIMARY KEY) PARTITION BY RANGE (id)",
				"CREATE TABLE fk_fl_target_0 PARTITION OF fk_fl_target FOR VALUES FROM (0) TO (100)",
				"CREATE TABLE fk_fl_parent (id bigint PRIMARY KEY, target_id bigint, CONSTRAINT fk_fl_parent_fk FOREIGN KEY (target_id) REFERENCES fk_fl_target (id) ON DELETE CASCADE) PARTITION BY RANGE (id)",
				"CREATE TABLE fk_fl_candidate (id bigint PRIMARY KEY, target_id bigint)",
			} {
				run(fixture.Exec(q, 0))
			}
			run(fixture.Exec("INSERT INTO fk_fl_candidate VALUES (1, 1)", 1))
			holder, worker := fixture.LockConnections(t, p.Ctx, b.DB)
			observer, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer observer.Close()
			targetRoot := fkAttachLockOID(t, p.Ctx, observer, "fk_fl_target")
			targetLeaf := fkAttachLockOID(t, p.Ctx, observer, "fk_fl_target_0")
			tx, err := holder.BeginTx(p.Ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			fixture.LockExec(t, p.Ctx, tx, "INSERT INTO fk_fl_target_0 VALUES (1)", 1)
			join, finished := fkAttachRunAsync(t, p, worker, "ALTER TABLE fk_fl_parent ATTACH PARTITION fk_fl_candidate FOR VALUES FROM (0) TO (100)")
			fkAttachWaitLock(t, p, observer, targetLeaf, "ShareRowExclusiveLock", false, finished)
			if !fkAttachLockObserved(t, p.Ctx, observer, targetRoot, "ShareRowExclusiveLock", true) {
				t.Fatal("referenced target root was not ShareRowExclusive while its leaf waited")
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			out := join()
			if out.Err != nil {
				t.Fatal(out.Err)
			}
			fixture.LockAffected(t, out.Result, 0)
			run(fixture.Select("SELECT relispartition FROM pg_class WHERE relname='fk_fl_candidate'",
				[]string{"relispartition"}, []string{"BOOL"}, [][]any{{true}}))
			run(fixture.Select("SELECT count(*)::int AS n FROM pg_constraint WHERE conrelid='fk_fl_candidate'::regclass AND contype='f'",
				[]string{"n"}, []string{"INT4"}, [][]any{{int64(1)}}))
			run(fixture.Select("SELECT id,target_id FROM fk_fl_candidate",
				[]string{"id", "target_id"}, []string{"INT8", "INT8"}, [][]any{{int64(1), int64(1)}}))
		})
	})

	t.Run("owner_root_and_order", func(t *testing.T) {
		foreignKeyScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, run func(fixture.Step)) {
			for _, q := range []string{
				"CREATE TABLE fk_ol_target (id bigint PRIMARY KEY) PARTITION BY RANGE (id)",
				"CREATE TABLE fk_ol_target_0 PARTITION OF fk_ol_target FOR VALUES FROM (0) TO (100)",
				"CREATE TABLE fk_ol_parent (id bigint PRIMARY KEY, target_id bigint, CONSTRAINT fk_ol_parent_fk FOREIGN KEY (target_id) REFERENCES fk_ol_target (id) ON DELETE CASCADE) PARTITION BY RANGE (id)",
				"CREATE TABLE fk_ol_owner (id bigint, parent_id bigint, CONSTRAINT fk_ol_owner_fk FOREIGN KEY (parent_id) REFERENCES fk_ol_parent (id) ON DELETE CASCADE) PARTITION BY RANGE (id)",
				"CREATE TABLE fk_ol_owner_0 PARTITION OF fk_ol_owner FOR VALUES FROM (0) TO (100)",
				"CREATE TABLE fk_ol_candidate (id bigint PRIMARY KEY, target_id bigint)",
			} {
				run(fixture.Exec(q, 0))
			}
			holder, worker := fixture.LockConnections(t, p.Ctx, b.DB)
			observer, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer observer.Close()
			targetRoot := fkAttachLockOID(t, p.Ctx, observer, "fk_ol_target")
			targetLeaf := fkAttachLockOID(t, p.Ctx, observer, "fk_ol_target_0")
			ownerRoot := fkAttachLockOID(t, p.Ctx, observer, "fk_ol_owner")
			tx, err := holder.BeginTx(p.Ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			fixture.LockExec(t, p.Ctx, tx, "LOCK TABLE fk_ol_owner IN ROW EXCLUSIVE MODE", 0)
			join, finished := fkAttachRunAsync(t, p, worker, "ALTER TABLE fk_ol_parent ATTACH PARTITION fk_ol_candidate FOR VALUES FROM (0) TO (100)")
			fkAttachWaitLock(t, p, observer, ownerRoot, "ShareRowExclusiveLock", false, finished)
			// All referenced target roots and their descendants precede the
			// later-ObjectID mutating owner root.
			if !fkAttachLockObserved(t, p.Ctx, observer, targetRoot, "ShareRowExclusiveLock", true) ||
				!fkAttachLockObserved(t, p.Ctx, observer, targetLeaf, "ShareRowExclusiveLock", true) {
				t.Fatal("target root and descendants were not granted before owner root waited")
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			out := join()
			if out.Err != nil {
				t.Fatal(out.Err)
			}
			fixture.LockAffected(t, out.Result, 0)
			run(fixture.Select("SELECT relispartition FROM pg_class WHERE relname='fk_ol_candidate'",
				[]string{"relispartition"}, []string{"BOOL"}, [][]any{{true}}))
			run(fixture.Select("SELECT count(*)::int AS n FROM pg_constraint WHERE conrelid='fk_ol_owner'::regclass AND contype='f' AND confrelid='fk_ol_candidate'::regclass",
				[]string{"n"}, []string{"INT4"}, [][]any{{int64(1)}}))
		})
	})
}

func fkAttachLockOID(t *testing.T, ctx context.Context, conn *sql.Conn, name string) int64 {
	t.Helper()
	var oid int64
	if err := conn.QueryRowContext(ctx, "SELECT $1::regclass::oid::bigint", name).Scan(&oid); err != nil {
		t.Fatal(err)
	}
	return oid
}

func fkAttachLockObserved(t *testing.T, ctx context.Context, conn *sql.Conn, oid int64, mode string, granted bool) bool {
	t.Helper()
	var observed bool
	if err := conn.QueryRowContext(ctx,
		"SELECT EXISTS(SELECT 1 FROM pg_locks WHERE locktype='relation' AND relation=$1::oid AND mode=$2 AND granted=$3)",
		oid, mode, granted).Scan(&observed); err != nil {
		t.Fatal(err)
	}
	return observed
}

func fkAttachWaitLock(t *testing.T, p *fixture.Pair, conn *sql.Conn, oid int64, mode string, granted bool, finished <-chan struct{}) {
	t.Helper()
	ctx, cancel := context.WithTimeout(p.Ctx, fixture.Liveness)
	defer cancel()
	for {
		select {
		case <-finished:
			t.Fatal("ATTACH finished before expected lock wait")
		default:
		}
		if fkAttachLockObserved(t, ctx, conn, oid, mode, granted) {
			return
		}
		if ctx.Err() != nil {
			t.Fatalf("relation lock oid=%d mode=%s granted=%t never observed: %v", oid, mode, granted, ctx.Err())
		}
		runtime.Gosched()
	}
}

func fkAttachRunAsync(t *testing.T, p *fixture.Pair, conn *sql.Conn, q string) (func() fixture.RelationOutcome, <-chan struct{}) {
	t.Helper()
	ctx, cancel := context.WithCancel(p.Ctx)
	done := make(chan fixture.RelationOutcome, 1)
	finished := make(chan struct{})
	go func() {
		out := fixture.RowExecute(ctx, conn, q, false)
		done <- out
		close(finished)
	}()
	joined := false
	t.Cleanup(func() {
		cancel()
		if !joined {
			select {
			case <-done:
			case <-time.After(fixture.Liveness):
				t.Error("FK attach lock worker did not join")
			}
		}
	})
	return func() fixture.RelationOutcome {
		out := fixture.LockResult(t, done)
		joined = true
		cancel()
		return out
	}, finished
}
