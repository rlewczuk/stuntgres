package reference_test

import (
	"context"
	"database/sql"
	"runtime"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferencePartialIndexConcurrentBuilderSnapshots(t *testing.T) {
	fixture.ConcurrentIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		observer := fixture.ConcurrentIndexConn(t, p, b)
		blocker := fixture.ConcurrentIndexConn(t, p, b)
		older := fixture.ConcurrentIndexConn(t, p, b)
		peer := fixture.ConcurrentIndexConn(t, p, b)
		blockerPID, olderPID, peerPID := fixture.LockPID(t, p.Ctx, blocker), fixture.LockPID(t, p.Ctx, older), fixture.LockPID(t, p.Ctx, peer)
		exec := func(q string, count int64) { fixture.ConcurrentIndexExec(t, p, b, observer, q, count) }
		exec("CREATE TABLE cic_older (k INT)", 0)
		exec("CREATE TABLE cic_peer (k INT)", 0)
		exec("INSERT INTO cic_older VALUES (1), (-1)", 2)
		exec("INSERT INTO cic_peer VALUES (3), (-3)", 2)
		// Park real row-dependent predicate evaluation after the builder took a
		// snapshot, not in an earlier writer wait without an advertised cut.
		exec(`CREATE FUNCTION cic_gate(i INT) RETURNS BOOL LANGUAGE plpgsql IMMUTABLE AS $$
			BEGIN PERFORM pg_advisory_xact_lock(761028); RETURN i > 0; END $$`, 0)
		fixture.ConcurrentIndexExec(t, p, b, blocker, "BEGIN", 0)
		fixture.RunStep(t, p.Ctx, blocker, b.Recorder, fixture.Select("SELECT pg_advisory_xact_lock(761028)", []string{"pg_advisory_xact_lock"}, []string{"VOID"}, [][]any{{""}}))
		build := fixture.ConcurrentIndexStart(t, p, older, "CREATE INDEX CONCURRENTLY cic_older_ix ON cic_older(k) WHERE cic_gate(k)", true)
		awaitPartialConcurrentBlocker(t, p, observer, olderPID, blockerPID, "advisory", build.Done)
		fixture.ConcurrentIndexWait(t, p, b, "cic_older_ix", stuntgres.IndexState{Live: true}, 0, 0, "")

		validate := fixture.ConcurrentIndexStart(t, p, peer, "CREATE INDEX CONCURRENTLY cic_peer_ix ON cic_peer(k) WHERE k > 0", false)
		fixture.ConcurrentIndexWait(t, p, b, "cic_peer_ix", stuntgres.IndexState{Ready: true, Live: true}, peerPID, olderPID, "waiting for old snapshots")
		awaitPartialConcurrentBlocker(t, p, observer, peerPID, olderPID, "virtualxid", validate.Done)

		// The peer must drop its own validation snapshot before waiting. If
		// it retained one, the older builder could wait back on that peer.
		fixture.ConcurrentIndexExec(t, p, b, blocker, "COMMIT", 0)
		if err := build.Join(t, p); err != nil {
			t.Fatal("older builder:", err)
		}
		if err := validate.Join(t, p); err != nil {
			t.Fatal("validating peer:", err)
		}
		healthy := stuntgres.IndexState{Ready: true, Valid: true, Live: true}
		fixture.ConcurrentIndexWait(t, p, b, "cic_older_ix", healthy, 0, 0, "")
		fixture.ConcurrentIndexWait(t, p, b, "cic_peer_ix", healthy, 0, 0, "")
	})
}

func awaitPartialConcurrentBlocker(t *testing.T, p *fixture.Pair, observer *sql.Conn, waiter, blocker int, kind string, done <-chan error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(p.Ctx, fixture.Liveness)
	defer cancel()
	for {
		var waiting bool
		if err := observer.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pg_locks WHERE pid=$1 AND locktype=$2 AND NOT granted) AND $3=ANY(pg_blocking_pids($1))`, waiter, kind, blocker).Scan(&waiting); err != nil {
			t.Fatalf("waiting for %s on backend %d from %d: %v", kind, blocker, waiter, err)
		}
		if waiting {
			return
		}
		select {
		case err := <-done:
			t.Fatalf("builder ended before its %s wait: %v", kind, err)
		case <-ctx.Done():
			t.Fatalf("missing %s wait on backend %d from %d: %v", kind, blocker, waiter, ctx.Err())
		default:
			runtime.Gosched()
		}
	}
}
