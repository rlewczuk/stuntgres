//go:build !noservertests

package reference_test

import (
	"context"
	"runtime"
	"syscall"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferencePostgresCommandFastActive(t *testing.T) {
	fixture.RunServerPostgresCommand(t, fixture.PostgresCommandOptions{
		User: fixture.ServerUser, Password: fixture.ServerPassword, Database: fixture.ServerDatabase,
	}, func(t *testing.T, f *fixture.PostgresCommandFixture) {
		ctx, cancel := context.WithCancel(f.Ctx)
		defer cancel()
		dsn := f.DSN(f.User, f.Password, f.Database)
		holder := clusterAuthConnect(t, ctx, dsn, "scram-sha-256")
		waiter := clusterAuthConnect(t, ctx, dsn, "scram-sha-256")
		observer := clusterPQ(t, ctx, dsn)
		clusterExec(t, ctx, observer, `CREATE TABLE fast_rows (v integer)`, `INSERT INTO fast_rows VALUES (7)`)
		clusterAuthExec(t, ctx, holder, `BEGIN; LOCK fast_rows IN ACCESS EXCLUSIVE MODE; INSERT INTO fast_rows VALUES (8)`)

		const sleep = "SELECT pg_sleep(60)"
		holderDone, waiterDone := make(chan struct{}), make(chan struct{})
		var holderErr, waiterErr error
		go func() {
			defer close(holderDone)
			_, holderErr = holder.Exec(ctx, sleep).ReadAll()
		}()
		go func() {
			defer close(waiterDone)
			_, waiterErr = waiter.Exec(ctx, `INSERT INTO fast_rows VALUES (9)`).ReadAll()
		}()
		defer func() {
			cancel()
			<-holderDone
			<-waiterDone
		}()

		// Observe both commands before signaling. The holder is executing inside
		// its transaction and the waiting insert cannot acquire the table lock.
		for {
			var ready bool
			err := observer.QueryRowContext(ctx, `SELECT EXISTS (
SELECT 1 FROM pg_stat_activity WHERE state = 'active' AND query = $1
) AND EXISTS (
SELECT 1 FROM pg_locks WHERE locktype = 'relation'
AND relation = 'fast_rows'::regclass::oid AND mode = 'RowExclusiveLock' AND NOT granted
)`, sleep).Scan(&ready)
			if err != nil {
				t.Fatal(err)
			}
			if ready {
				break
			}
			runtime.Gosched()
		}

		f.Signal(t, syscall.SIGINT)
		f.WaitStopped(t)
		<-holderDone
		<-waiterDone
		want := fixture.Diagnostic{
			Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: "57P01",
			Message: "terminating connection due to administrator command",
		}
		fixture.AssertDiagnostic(t, holderErr, &want)
		if f.PG {
			// PostgreSQL retains the target relation's parse location while waiting.
			want.Position = fixture.Position(13)
		}
		fixture.AssertDiagnostic(t, waiterErr, &want)

		f.Restart(t, f.User, f.Password, f.Database)
		restored := clusterAuthConnect(t, ctx, dsn, "scram-sha-256")
		clusterAuthScalar(t, ctx, restored, `SELECT v FROM fast_rows ORDER BY v`, "7")
		f.Stop(t)
	})
}
