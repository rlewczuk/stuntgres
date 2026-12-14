package reference_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"stuntgres/reference/fixture"
)

const (
	migrationDeadlockLockTimeout = "1s"
	migrationDeadlockRead        = "SELECT id, revision FROM chats_expanded WHERE id = 1"
	migrationDeadlockDrop        = "DROP VIEW IF EXISTS chats_expanded"
	migrationDeadlockLock        = "LOCK TABLE chats IN ACCESS EXCLUSIVE MODE"
	migrationDeadlockView        = "CREATE VIEW chats_expanded AS SELECT id, revision FROM chats"
)

// Model Coder's 000609 transaction and lock order. The advisory lock replaces
// its sleep between attempts: the second DROP cannot race the reader's commit.
const migrationDeadlockRetry = `DO $$
DECLARE
    previous_lock_timeout text := current_setting('lock_timeout');
    caught_state text;
    caught_message text;
BEGIN
    LOOP
        BEGIN
            PERFORM set_config('lock_timeout', '` + migrationDeadlockLockTimeout + `', true);
            ` + migrationDeadlockDrop + `;
            ` + migrationDeadlockLock + `;
            EXIT;
        EXCEPTION WHEN lock_not_available OR deadlock_detected THEN
            GET STACKED DIAGNOSTICS caught_state = RETURNED_SQLSTATE, caught_message = MESSAGE_TEXT;
        END;
        INSERT INTO migration_attempts VALUES (caught_state, caught_message);
        PERFORM pg_advisory_xact_lock(609::bigint);
    END LOOP;
    PERFORM set_config('lock_timeout', previous_lock_timeout, true);
END;
$$`

type migrationDeadlockCase int

const (
	migrationTimesOut migrationDeadlockCase = iota
	migrationRetries
	migrationDeadlocks
)

func TestReferenceRelationDeadlockMigrationTimeout(t *testing.T) {
	referenceMigrationDeadlock(t, migrationTimesOut)
}

func TestReferenceRelationDeadlockMigrationRetry(t *testing.T) {
	referenceMigrationDeadlock(t, migrationRetries)
}

func TestReferenceRelationDeadlockMigrationCycle(t *testing.T) {
	referenceMigrationDeadlock(t, migrationDeadlocks)
}

func referenceMigrationDeadlock(t *testing.T, scenario migrationDeadlockCase) {
	t.Helper()
	for _, route := range []string{"direct", "prepared"} {
		t.Run(route, func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, backend := range p.Backends() {
				t.Run(backend.Name, func(t *testing.T) {
					migrationDeadlockScenario(t, p.Ctx, backend, route == "prepared", scenario)
				})
			}
		})
	}
}

func migrationDeadlockScenario(t *testing.T, ctx context.Context, b fixture.Backend, prepared bool, scenario migrationDeadlockCase) {
	t.Helper()
	reader, migration := fixture.LockConnections(t, ctx, b.DB)
	observer := deadlockPublicConn(t, ctx, b.DB)
	fixture.LockExec(t, ctx, observer, "CREATE TABLE chats(id int PRIMARY KEY, revision int NOT NULL)", 0)
	fixture.LockExec(t, ctx, observer, "INSERT INTO chats VALUES (1, 7)", 1)
	fixture.LockExec(t, ctx, observer, migrationDeadlockView, 0)
	if scenario == migrationRetries {
		fixture.LockExec(t, ctx, observer, "CREATE TABLE migration_attempts(state text NOT NULL, message text NOT NULL)", 0)
	}
	if scenario == migrationDeadlocks {
		fixture.LockExec(t, ctx, observer, "CREATE TABLE migration_markers(marker int NOT NULL)", 0)
	}

	viewOID := migrationDeadlockViewOID(t, ctx, observer)
	var chatsOID int64
	if err := observer.QueryRowContext(ctx, "SELECT 'public.chats'::regclass::oid::bigint").Scan(&chatsOID); err != nil {
		t.Fatal(err)
	}

	readView := func(ctx context.Context) *sql.Row { return reader.QueryRowContext(ctx, migrationDeadlockRead) }
	if prepared {
		held, err := reader.PrepareContext(ctx, migrationDeadlockRead)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { held.Close() })
		readView = func(ctx context.Context) *sql.Row { return held.QueryRowContext(ctx) }
	}

	fixture.LockExec(t, ctx, reader, "BEGIN", 0)
	deadlockPublicRows(t, ctx, reader, b.PG, "SELECT id, revision FROM chats WHERE id = 1 FOR UPDATE", [][]int64{{1, 7}})
	if scenario == migrationRetries {
		fixture.LockExec(t, ctx, reader, "SELECT pg_advisory_xact_lock(609::bigint)", 1)
	}
	fixture.LockExec(t, ctx, migration, "BEGIN", 0)
	if scenario == migrationDeadlocks {
		migrationDeadlockPersistent(t, ctx, b, reader, migration, observer, viewOID, chatsOID, prepared, readView)
		return
	}
	fixture.LockExec(t, ctx, reader, "SET LOCAL deadlock_timeout = '"+relationDeadlockLong+"'", 0)
	fixture.LockExec(t, ctx, migration, "SET LOCAL deadlock_timeout = '"+relationDeadlockLong+"'", 0)

	readerPID := fixture.LockPID(t, ctx, reader)
	migrationPID := fixture.LockPID(t, ctx, migration)
	// Use a single lock snapshot for both edges. A view wait observed only
	// after B has left the chats queue would not prove a cycle.
	waitProbe, err := observer.PrepareContext(ctx, `SELECT
        count(*) FILTER (WHERE pid=$1 AND relation::bigint=$3::bigint AND mode='AccessExclusiveLock' AND NOT granted) > 0
        AND count(*) FILTER (WHERE pid=$1 AND relation::bigint=$4::bigint AND mode='AccessExclusiveLock' AND granted) > 0
        AND $2 = ANY(pg_blocking_pids($1))
        AND (NOT $5::boolean OR (
            count(*) FILTER (WHERE pid=$2 AND relation::bigint=$4::bigint AND mode='AccessShareLock' AND NOT granted) > 0
            AND $1 = ANY(pg_blocking_pids($2))))
        FROM pg_locks WHERE locktype='relation' AND pid IN ($1, $2)`)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { waitProbe.Close() })

	// Park the joined reader before starting the migration's short lock
	// budget, but do not issue its SELECT until B is observed waiting.
	probeCtx, cancel := context.WithTimeout(ctx, relationDeadlockGuard)
	defer cancel()
	readerReady, startReader, readerDone := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var id, revision int64
	awaitReader := fixture.LockOperation(t, ctx, func(ctx context.Context) fixture.RelationOutcome {
		defer close(readerDone)
		close(readerReady)
		select {
		case <-startReader:
			return fixture.RelationOutcome{Err: readView(ctx).Scan(&id, &revision)}
		case <-ctx.Done():
			return fixture.RelationOutcome{Err: ctx.Err()}
		}
	}, relationDeadlockGuard)
	select {
	case <-readerReady:
	case <-probeCtx.Done():
		t.Fatalf("reader worker did not become ready: %v", probeCtx.Err())
	}

	command := migrationDeadlockRetry
	if scenario == migrationTimesOut {
		fixture.LockExec(t, ctx, migration, "SET LOCAL lock_timeout = '"+migrationDeadlockLockTimeout+"'", 0)
		fixture.LockExec(t, ctx, migration, migrationDeadlockDrop, 0)
		command = migrationDeadlockLock
	}

	awaitMigration, migrationDone := relationDeadlockExec(t, ctx, migration, command)
	wait := func(closing bool, edge string) {
		poll := time.NewTicker(time.Millisecond)
		defer poll.Stop()
		for {
			var pending bool
			if err := waitProbe.QueryRowContext(probeCtx, migrationPID, readerPID, chatsOID, viewOID, closing).Scan(&pending); err != nil {
				t.Fatalf("observe %s: %v", edge, err)
			}
			if pending {
				return
			}
			select {
			case <-migrationDone:
				t.Fatalf("migration ended before observing %s: %v", edge, awaitMigration().Err)
			case <-readerDone:
				t.Fatalf("reader ended before observing %s: %v", edge, awaitReader().Err)
			case <-probeCtx.Done():
				t.Fatalf("timed out observing %s: %v", edge, probeCtx.Err())
			case <-poll.C:
			}
		}
	}
	wait(false, "B's AccessExclusiveLock wait on chats behind A while B holds chats_expanded")
	close(startReader)
	wait(true, "A's AccessShareLock wait on chats_expanded behind B while B still waits on chats")

	// The reader must stay usable; in the DO case its commit also opens the
	// retry gate.
	if err := awaitReader().Err; err != nil || id != 1 || revision != 7 {
		t.Fatalf("reader of chats_expanded = (%d, %d), %v; want (1, 7)", id, revision, err)
	}
	fixture.LockExec(t, ctx, reader, "UPDATE chats SET revision = 8 WHERE id = 1", 1)
	fixture.LockExec(t, ctx, reader, "COMMIT", 0)

	out := awaitMigration()
	const timeoutMessage = "canceling statement due to lock timeout"
	if scenario == migrationTimesOut {
		if out.Result != nil {
			t.Fatal("timed-out LOCK TABLE returned a result")
		}
		fixture.WaitsDiagnostic(t, out.Err, "55P03", timeoutMessage)
		deadlockPublicAborted(t, ctx, migration, "SELECT 1")
		fixture.LockExec(t, ctx, migration, "ROLLBACK", 0)
		if got := migrationDeadlockViewOID(t, ctx, observer); got != viewOID {
			t.Fatalf("ROLLBACK changed original view OID from %d to %d", viewOID, got)
		}
		deadlockPublicRows(t, ctx, observer, b.PG, "SELECT * FROM chats_expanded", [][]int64{{1, 8}})
		deadlockPublicRows(t, ctx, observer, b.PG, "SELECT * FROM chats", [][]int64{{1, 8}})
		return
	}

	if out.Err != nil {
		t.Fatalf("migration DO did not retry successfully: %v", out.Err)
	}
	deadlockPublicCount(t, out.Result, 0)
	fixture.LockExec(t, ctx, migration, "ALTER TABLE chats ADD COLUMN automation_id int", 0)
	fixture.LockExec(t, ctx, migration, "CREATE VIEW chats_expanded AS SELECT id, revision, automation_id FROM chats", 0)
	fixture.LockExec(t, ctx, migration, "UPDATE chats SET automation_id = 609 WHERE id = 1", 1)
	fixture.LockExec(t, ctx, migration, "COMMIT", 0)
	fixture.RunStep(t, ctx, observer, b.Recorder, fixture.Select("SELECT state, message FROM migration_attempts", []string{"state", "message"}, []string{"TEXT", "TEXT"}, [][]any{{"55P03", timeoutMessage}}))
	if got := migrationDeadlockViewOID(t, ctx, observer); got == viewOID {
		t.Fatalf("committed migration kept original view OID %d", got)
	}
	deadlockPublicRows(t, ctx, observer, b.PG, "SELECT * FROM chats_expanded", [][]int64{{1, 8, 609}})
	deadlockPublicRows(t, ctx, observer, b.PG, "SELECT * FROM chats", [][]int64{{1, 8, 609}})
}

func migrationDeadlockPersistent(t *testing.T, ctx context.Context, b fixture.Backend, reader, migration, observer *sql.Conn, viewOID, chatsOID int64, prepared bool, readView func(context.Context) *sql.Row) {
	t.Helper()
	fixture.LockExec(t, ctx, reader, "SET LOCAL lock_timeout = 0", 0)
	fixture.LockExec(t, ctx, migration, "SET LOCAL lock_timeout = 0", 0)
	readerGrant := migrationDeadlockGrant(t, ctx, observer, chatsOID, "RowShareLock")
	fixture.LockExec(t, ctx, reader, "UPDATE chats SET revision = 8 WHERE id = 1", 1)
	fixture.LockExec(t, ctx, migration, "INSERT INTO migration_markers VALUES (609)", 1)
	fixture.LockExec(t, ctx, migration, migrationDeadlockDrop, 0)
	migrationGrant := migrationDeadlockGrant(t, ctx, observer, viewOID, "AccessExclusiveLock")
	if readerGrant.pid == migrationGrant.pid || readerGrant.database != migrationGrant.database {
		t.Fatalf("want distinct participants in one database, got reader %+v and migration %+v", readerGrant, migrationGrant)
	}

	awaitMigration, migrationDone := relationDeadlockLock(t, ctx, migration, "chats")
	waitRelationDeadlockEdge(t, ctx, b.DB, migrationGrant.pid, readerGrant, "AccessExclusiveLock", migrationDone)
	readerDone := make(chan struct{})
	var id, revision int64
	awaitReader := fixture.LockOperation(t, ctx, func(ctx context.Context) fixture.RelationOutcome {
		defer close(readerDone)
		err := readView(ctx).Scan(&id, &revision)
		return fixture.RelationOutcome{Err: err}
	}, relationDeadlockGuard)
	waitRelationDeadlockEdge(t, ctx, b.DB, readerGrant.pid, migrationGrant, "AccessShareLock", readerDone)

	// Both calls must finish while both transactions are still open. In
	// particular, the survivor cannot rely on an explicit victim ROLLBACK.
	migrationOut, readerOut := awaitMigration(), awaitReader()
	if (migrationOut.Err == nil) == (readerOut.Err == nil) {
		t.Fatalf("want exactly one deadlock victim, got migration %v and reader %v", migrationOut.Err, readerOut.Err)
	}
	victim, survivor, victimErr := migration, reader, migrationOut.Err
	position := ""
	wantRevision := int64(8)
	var wantMarkers [][]int64
	migrationSurvived := migrationOut.Err == nil
	if migrationSurvived {
		fixture.LockAffected(t, migrationOut.Result, 0)
		victim, survivor, victimErr = reader, migration, readerOut.Err
		if !prepared {
			position = "26" // chats_expanded in the directly parsed SELECT
		}
		wantRevision = 7
		wantMarkers = [][]int64{{609}}
	} else {
		if migrationOut.Result != nil {
			t.Fatal("deadlocked LOCK TABLE returned a result")
		}
		if id != 1 || revision != 8 {
			t.Fatalf("surviving reader saw (%d, %d), want its private revision (1, 8)", id, revision)
		}
	}
	relationDeadlockDiagnostic(t, b.PG, victimErr, position, migrationGrant, readerGrant, "AccessShareLock")
	deadlockPublicAborted(t, ctx, victim, "SELECT 1")
	if migrationSurvived {
		fixture.LockExec(t, ctx, migration, migrationDeadlockView, 0)
	}
	fixture.LockExec(t, ctx, survivor, "COMMIT", 0)
	fixture.LockExec(t, ctx, victim, "ROLLBACK", 0)

	fixture.LockExec(t, ctx, observer, "BEGIN", 0)
	fixture.LockExec(t, ctx, observer, "LOCK TABLE chats IN ACCESS EXCLUSIVE MODE NOWAIT", 0)
	fixture.LockExec(t, ctx, observer, "LOCK TABLE chats_expanded IN ACCESS EXCLUSIVE MODE NOWAIT", 0)
	if got := migrationDeadlockViewOID(t, ctx, observer); (got != viewOID) != migrationSurvived {
		t.Fatalf("view OID changed from %d to %d; want replacement: %t", viewOID, got, migrationSurvived)
	}
	wantRows := [][]int64{{1, wantRevision}}
	deadlockPublicRows(t, ctx, observer, b.PG, "SELECT * FROM chats", wantRows)
	deadlockPublicRows(t, ctx, observer, b.PG, "SELECT * FROM chats_expanded", wantRows)
	deadlockPublicRows(t, ctx, observer, b.PG, "SELECT marker FROM migration_markers", wantMarkers)
	fixture.LockExec(t, ctx, observer, "COMMIT", 0)
}

func migrationDeadlockGrant(t *testing.T, ctx context.Context, observer *sql.Conn, oid int64, mode string) relationDeadlockGrant {
	t.Helper()
	// The DROP is still private; observe the old view by OID without name lookup.
	var g relationDeadlockGrant
	err := observer.QueryRowContext(ctx, `SELECT pid, relation::bigint, database::bigint, virtualtransaction
		FROM pg_locks WHERE locktype='relation' AND relation=$1::oid AND mode=$2 AND granted`, oid, mode).
		Scan(&g.pid, &g.relation, &g.database, &g.virtual)
	if err != nil || g.pid <= 0 || g.relation != oid || g.database <= 0 || g.virtual == "" {
		t.Fatalf("granted %s on relation %d: %+v (%v)", mode, oid, g, err)
	}
	return g
}

func migrationDeadlockViewOID(t *testing.T, ctx context.Context, c *sql.Conn) int64 {
	t.Helper()
	var count, oid int64
	if err := c.QueryRowContext(ctx, `SELECT count(*), COALESCE(min(c.oid::bigint), 0)
        FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
        WHERE n.nspname='public' AND c.relname='chats_expanded' AND c.relkind='v'`).Scan(&count, &oid); err != nil {
		t.Fatal(err)
	}
	if count != 1 || oid <= 0 {
		t.Fatalf("expected one public.chats_expanded view, got %d with OID %d", count, oid)
	}
	return oid
}
