//go:build !noservertests

package reference_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceConcurrentIndexWritersExtended(t *testing.T) {
	f := fixture.NewServerFixture(t)
	p := &fixture.Pair{Ctx: f.Ctx}
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			for _, commit := range []bool{false, true} {
				for _, lockOnly := range []bool{false, true} {
					t.Run(fmtConcurrentCase(false, commit, lockOnly), func(t *testing.T) {
						runConcurrentIndexWireWriters(t, p, b, commit, lockOnly)
					})
				}
			}
		})
	}
}

func runConcurrentIndexWireWriters(t *testing.T, p *fixture.Pair, b fixture.Backend, commit, lockOnly bool) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), fixture.Liveness)
		defer cancel()
		if _, err := b.DB.ExecContext(ctx, "DROP TABLE IF EXISTS t"); err != nil {
			t.Errorf("drop writer test table: %v", err)
		}
	})
	pin := func() *sql.Conn {
		conn, err := b.DB.Conn(p.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}
	a, c, builder := pin(), pin(), pin()
	b.Recorder.Mu.Lock()
	firstOp := len(b.Recorder.Operations)
	b.Recorder.Mu.Unlock()
	// A defer runs before the worker's cancel-and-join cleanup, even if the
	// cohort fails before starting the worker. Only roll back an open holder.
	defer func() {
		b.Recorder.Mu.Lock()
		var held bool
		for _, op := range b.Recorder.Operations[firstOp:] {
			if op.Err != nil {
				continue
			}
			switch op.SQL {
			case "BEGIN":
				held = true
			case "COMMIT", "ROLLBACK":
				held = false
			}
		}
		b.Recorder.Mu.Unlock()
		if !held {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), fixture.Liveness)
		defer cancel()
		if _, err := a.ExecContext(ctx, "ROLLBACK"); err != nil {
			t.Errorf("release writer test holder: %v", err)
		}
	}()
	ap, bp := fixture.LockPID(t, p.Ctx, a), fixture.LockPID(t, p.Ctx, builder)
	// Wire Prepare and execution of the named statement force an extended cycle.
	runConcurrentIndexWriterCohort(t, p, b, a, c, builder, true, commit, lockOnly,
		func(want stuntgres.IndexState, waiting <-chan error) {
			awaitConcurrentIndexWireWriter(t, p.Ctx, c, bp, ap, want, waiting)
		})
}

func awaitConcurrentIndexWireWriter(t *testing.T, ctx context.Context, c *sql.Conn, builderPID, writerPID int, want stuntgres.IndexState, waiting <-chan error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, fixture.Liveness)
	defer cancel()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()

	const catalog = `SELECT i.indexrelid, i.indisready, i.indisvalid, i.indislive
		FROM pg_catalog.pg_index i JOIN pg_catalog.pg_class c ON i.indexrelid=c.oid
		JOIN pg_catalog.pg_namespace n ON c.relnamespace=n.oid
		WHERE n.nspname='public' AND c.relname='ix'`
	const progress = `SELECT index_relid, phase, current_locker_pid FROM pg_catalog.pg_stat_progress_create_index WHERE pid=$1`
	var got stuntgres.IndexState
	var phase sql.NullString
	var locker sql.NullInt64
	var progressIndex sql.NullInt64
	for {
		var indexOID int64
		err := c.QueryRowContext(ctx, catalog).Scan(&indexOID, &got.Ready, &got.Valid, &got.Live)
		found := err == nil
		if !found && err != sql.ErrNoRows {
			t.Fatalf("read pg_index for ix: %v", err)
		}
		if found && got == want {
			err := c.QueryRowContext(ctx, progress, builderPID).Scan(&progressIndex, &phase, &locker)
			if err != nil && err != sql.ErrNoRows {
				t.Fatalf("read index progress for builder PID %d: %v", builderPID, err)
			}
			if waiting == nil {
				if err != sql.ErrNoRows {
					t.Fatalf("index builder PID %d still reported phase %q after completion", builderPID, phase.String)
				}
				return
			}
			if err == nil && indexOID > 0 && progressIndex.Int64 == indexOID &&
				phase.String == concurrentIndexWriterPhase && locker.Int64 == int64(writerPID) {
				return
			}
		}
		select {
		case err := <-waiting:
			t.Fatalf("CREATE INDEX CONCURRENTLY completed before waiting for writer PID %d: %v", writerPID, err)
		case <-tick.C:
		case <-ctx.Done():
			t.Fatalf("index ix: want flags %+v (waiting for writer PID %d: %t); last flags %+v (found=%t), phase %q, locker PID %d: %v",
				want, writerPID, waiting != nil, got, found, phase.String, locker.Int64, ctx.Err())
		}
	}
}
