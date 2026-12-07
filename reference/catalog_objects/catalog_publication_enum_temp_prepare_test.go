package reference_test

import (
	"database/sql/driver"
	"errors"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceCatalogPublicationEnumTempPrepare(t *testing.T) {
	fixture.PreparedReferenceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		owner, peer := fixture.LockConnections(t, p.Ctx, b.DB)
		fixture.LockExec(t, p.Ctx, owner, "CREATE TYPE public.publication_temp_state AS ENUM ('ready')", 0)
		fixture.LockExec(t, p.Ctx, owner, "BEGIN", 0)
		fixture.LockExec(t, p.Ctx, owner, "CREATE TEMP TABLE publication_temp_jobs (id integer PRIMARY KEY, state public.publication_temp_state)", 0)
		fixture.LockExec(t, p.Ctx, owner, "INSERT INTO pg_temp.publication_temp_jobs VALUES (1, 'ready')", 1)
		fixture.LockExec(t, p.Ctx, owner, "COMMIT", 0)

		// The same session still owns the TEMP table, but this new transaction only alters the enum.
		fixture.LockExec(t, p.Ctx, owner, "BEGIN", 0)
		fixture.LockExec(t, p.Ctx, owner, "ALTER TYPE public.publication_temp_state ADD VALUE 'queued'", 0)
		fixture.PreparedReferencePrepare(t, p, b, owner, "publication_enum_temp")
		// A detached enum change does not prevent the owner using the old type.
		fixture.LockExec(t, p.Ctx, owner, "INSERT INTO pg_temp.publication_temp_jobs VALUES (2, 'ready')", 1)
		fixture.LockExec(t, p.Ctx, peer, "COMMIT PREPARED 'publication_enum_temp'", 0)
		fixture.RunStep(t, p.Ctx, peer, b.Recorder, fixture.Select(
			"SELECT 'queued'::public.publication_temp_state::text AS label",
			[]string{"label"}, []string{"TEXT"}, [][]any{{"queued"}},
		))
		fixture.LockExec(t, p.Ctx, owner, "INSERT INTO pg_temp.publication_temp_jobs VALUES (3, 'queued')", 1)

		// Explicitly writing the same TEMP table still prevents preparation and rolls back that write.
		fixture.LockExec(t, p.Ctx, owner, "BEGIN", 0)
		fixture.LockExec(t, p.Ctx, owner, "INSERT INTO pg_temp.publication_temp_jobs VALUES (4, 'ready')", 1)
		fixture.PreparedReferenceCleanup(t, b, "publication_enum_temp_write")
		fixture.PreparedReferenceError(t, p.Ctx, owner, "PREPARE TRANSACTION 'publication_enum_temp_write'",
			"0A000", "cannot PREPARE a transaction that has operated on temporary objects")
		fixture.RunStep(t, p.Ctx, owner, b.Recorder, fixture.Select(
			"SELECT id, state::text AS label FROM pg_temp.publication_temp_jobs ORDER BY id",
			[]string{"id", "label"}, []string{"INT4", "TEXT"}, [][]any{{int64(1), "ready"}, {int64(2), "ready"}, {int64(3), "queued"}},
		))
	})
}

func TestReferenceCatalogPublicationEnumTempRetirement(t *testing.T) {
	fixture.PreparedReferenceScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		owner, peer := fixture.LockConnections(t, p.Ctx, b.DB)
		fixture.LockExec(t, p.Ctx, owner, "CREATE TYPE public.publication_temp_retire AS ENUM ('ready')", 0)
		fixture.LockExec(t, p.Ctx, owner, "SET lock_timeout = '500ms'", 0)

		fixture.LockExec(t, p.Ctx, owner, "CREATE TEMP TABLE publication_temp_drop (state public.publication_temp_retire)", 0)
		fixture.LockExec(t, p.Ctx, owner, "BEGIN", 0)
		fixture.LockExec(t, p.Ctx, owner, "ALTER TYPE public.publication_temp_retire ADD VALUE 'dropped'", 0)
		fixture.PreparedReferencePrepare(t, p, b, owner, "publication_enum_temp_drop")
		var oid int64
		publicationOK(t, owner.QueryRowContext(p.Ctx, "SELECT 'pg_temp.publication_temp_drop'::regclass::oid::bigint").Scan(&oid), "resolve TEMP relation")
		drop := publicationBegin(t, p.Ctx, owner, nil)
		defer drop.Rollback()
		fixture.LockExec(t, p.Ctx, drop, "DROP TABLE pg_temp.publication_temp_drop", 0)
		observer := publicationConn(t, p.Ctx, b.DB)
		finish := publicationLaunch(p.Ctx, publicationOperation(t, p.Ctx, peer, "COMMIT PREPARED 'publication_enum_temp_drop'", false))
		defer finish.stop()
		finish.start(t)
		// The DROP is still private. PostgreSQL may finish the enum first;
		// a transport that needs the relation must wait for the real grant.
		publicationWaitOrDone(t, finish, "finish enum during TEMP drop", publicationProbe{observer, `
			SELECT EXISTS (SELECT 1 FROM pg_locks WHERE locktype='relation' AND relation=$1::oid
			AND database=(SELECT oid FROM pg_database WHERE datname=current_database()) AND NOT granted)`, []any{oid}})
		publicationOK(t, drop.Commit(), "commit the TEMP drop")
		publicationOK(t, finish.join(t, 0), "commit the prepared enum")
		publicationCheck(t, p.Ctx, owner, "SELECT to_regclass('pg_temp.publication_temp_drop') IS NULL")

		fixture.LockExec(t, p.Ctx, owner, "CREATE TEMP TABLE publication_temp_disconnect (state public.publication_temp_retire)", 0)
		fixture.LockExec(t, p.Ctx, owner, "BEGIN", 0)
		fixture.LockExec(t, p.Ctx, owner, "ALTER TYPE public.publication_temp_retire ADD VALUE 'disconnected'", 0)
		fixture.PreparedReferencePrepare(t, p, b, owner, "publication_enum_temp_disconnect")
		// Discard the physical session rather than returning a borrower to the pool.
		if err := owner.Raw(func(any) error { return driver.ErrBadConn }); !errors.Is(err, driver.ErrBadConn) {
			t.Fatalf("retire physical TEMP owner: %v", err)
		}
		fixture.LockExec(t, p.Ctx, peer, "COMMIT PREPARED 'publication_enum_temp_disconnect'", 0)
		publicationRows(t, p.Ctx, peer, `SELECT enumlabel::text FROM pg_enum
			WHERE enumtypid='public.publication_temp_retire'::regtype::oid ORDER BY enumsortorder`,
			[]string{"ready", "dropped", "disconnected"})
	})
}
