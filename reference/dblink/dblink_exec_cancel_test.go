package reference_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"stuntgres/reference/fixture"
)

func TestReferenceDblinkExecCancelAndTerminate(t *testing.T) {
	t.Run("caller-cancel-one-shot", func(t *testing.T) {
		connectionCase(t, true, func(s *connectionScenario) {
			if s.b.PG {
				s.t.Skip("provider cancellation hook is a native host control")
			}
			execBlockedCancelOrTerminate(s, false, false)
		})
	})
	t.Run("caller-cancel-established", func(t *testing.T) {
		connectionCase(t, true, func(s *connectionScenario) {
			if s.b.PG {
				s.t.Skip("provider cancellation hook is a native host control")
			}
			execBlockedCancelOrTerminate(s, true, false)
		})
	})
	t.Run("terminate-one-shot", func(t *testing.T) {
		connectionCase(t, true, func(s *connectionScenario) {
			if s.b.PG {
				s.t.Skip("provider cancellation hook is a native host control")
			}
			execBlockedCancelOrTerminate(s, false, true)
		})
	})
	t.Run("terminate-established", func(t *testing.T) {
		connectionCase(t, true, func(s *connectionScenario) {
			if s.b.PG {
				s.t.Skip("provider cancellation hook is a native host control")
			}
			execBlockedCancelOrTerminate(s, true, true)
		})
	})
}

func execBlockedCancelOrTerminate(s *connectionScenario, established, terminate bool) {
	s.t.Helper()
	seq := connectionSequence.Add(1)
	relation := fmt.Sprintf("public.dbe_block_%d", seq)
	insert := "INSERT INTO " + relation + " VALUES(1)"
	execControlEndpointCleanup(s, "DROP TABLE IF EXISTS "+relation)

	_, setup := s.open(nil)
	execControlCommand(s, nil, "CREATE TABLE "+relation+"(id integer PRIMARY KEY)", "CREATE TABLE")
	s.disconnect(nil, setup)

	var localPID int64
	if terminate {
		if err := s.c.QueryRowContext(s.p.Ctx, "SELECT pg_backend_pid()").Scan(&localPID); err != nil {
			s.t.Fatal(err)
		}
	}

	started := make(chan *fixture.ExternalSQLWire, 1)
	s.provider.ConfigureFaults(func(f *fixture.ExternalSQLFaults) {
		f.IgnoreExecuteCancellation = func(wire *fixture.ExternalSQLWire, command string) bool {
			if command != insert {
				return false
			}
			started <- wire
			return true
		}
	})
	defer s.provider.ConfigureFaults(func(f *fixture.ExternalSQLFaults) { f.IgnoreExecuteCancellation = nil })

	var connName string
	var establishedPID int32
	if established {
		connName = fmt.Sprintf("dbe_est_%d", seq)
		_, establishedPID = s.open(&connName)
	}

	blocker, err := fixture.Admin.Conn(s.p.Ctx)
	if err != nil {
		s.t.Fatal(err)
	}
	defer blocker.Close()
	holderPID := fixture.LockPID(s.t, s.p.Ctx, blocker)
	tx, err := blocker.BeginTx(s.p.Ctx, nil)
	if err != nil {
		s.t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(s.p.Ctx, "LOCK TABLE "+relation+" IN ACCESS EXCLUSIVE MODE"); err != nil {
		s.t.Fatal(err)
	}

	app := fmt.Sprintf("dbe_blk_%d", seq)
	target := s.conninfo(app, false)
	if established {
		target = connName
	}
	callCtx, cancelCall := context.WithCancel(s.p.Ctx)
	defer cancelCall()
	query := execCleanupQuery(s, "SELECT dbc_ext.dblink_exec($1::text,$2::text) AS value", target, insert)
	queryDone := make(chan error, 1)
	go func() { queryDone <- query(callCtx) }()
	joined := false
	var queryErr error
	joinQuery := func() error {
		if joined {
			return queryErr
		}
		select {
		case queryErr = <-queryDone:
			joined = true
			return queryErr
		case <-s.p.Ctx.Done():
			s.t.Fatal("blocked dblink_exec worker did not join", s.p.Ctx.Err())
			return s.p.Ctx.Err()
		}
	}
	defer func() {
		cancelCall()
		_ = tx.Rollback()
		if !joined {
			_ = joinQuery()
		}
	}()

	var wire *fixture.ExternalSQLWire
	select {
	case wire = <-started:
	case queryErr = <-queryDone:
		joined = true
		s.t.Fatal("dblink_exec ended before provider Execute", queryErr)
	case <-s.p.Ctx.Done():
		s.t.Fatal(s.p.Ctx.Err())
	}
	pid := wire.Info().BackendPID
	if established && pid != establishedPID {
		s.t.Fatalf("established PID = %d, want %d", pid, establishedPID)
	}
	fixture.LockWaitBehind(s.t, s.p.Ctx, int(pid), holderPID, fixture.LockOID(s.t, s.p.Ctx, relation), "RowExclusiveLock")

	const guard = 3 * time.Second
	if terminate {
		termCtx, cancelTerm := context.WithTimeout(s.p.Ctx, guard)
		defer cancelTerm()
		var killed bool
		if err := s.b.DB.QueryRowContext(termCtx, "SELECT pg_terminate_backend($1)", localPID).Scan(&killed); err != nil || !killed {
			execBlockedFallbackCancel(s, pid, guard)
			s.t.Fatalf("pg_terminate_backend(%d) = %v, %v", localPID, killed, err)
		}
	} else {
		cancelCall()
	}

	select {
	case queryErr = <-queryDone:
		joined = true
	case <-time.After(guard):
		execBlockedFallbackCancel(s, pid, guard)
		s.t.Fatal("blocked dblink_exec did not return after cancel/terminate")
	}

	if got := wire.Activity().Cancellations; got != 1 {
		s.t.Fatalf("transport Cancel count = %d, want 1", got)
	}
	if queryErr == nil {
		s.t.Fatal("blocked dblink_exec succeeded after cancel/terminate")
	}
	if !terminate && !errors.Is(queryErr, context.Canceled) {
		s.t.Fatalf("caller cancel error = %v, want context.Canceled", queryErr)
	}

	if err := tx.Rollback(); err != nil {
		s.t.Fatal(err)
	}
	s.provider.ConfigureFaults(func(f *fixture.ExternalSQLFaults) { f.IgnoreExecuteCancellation = nil })

	var count int
	if err := fixture.Admin.QueryRowContext(s.p.Ctx, "SELECT count(*) FROM "+relation).Scan(&count); err != nil || count != 0 {
		s.t.Fatalf("canceled dblink_exec wrote rows: count=%d err=%v", count, err)
	}

	if terminate {
		if err := s.c.Close(); err != nil && !errors.Is(err, sql.ErrConnDone) {
			s.t.Fatal(err)
		}
		if err := s.db.Close(); err != nil {
			s.t.Fatal(err)
		}
		s.closed = true
		s.assertClosed(pid)
		return
	}

	if !established {
		s.assertClosed(pid)
		s.list()
		return
	}

	// Recoverable caller cancel keeps the established endpoint session reusable.
	execControlCommand(s, &connName, "INSERT INTO "+relation+" VALUES(2)", "INSERT 0 1")
	if err := fixture.Admin.QueryRowContext(s.p.Ctx, "SELECT count(*) FROM "+relation+" WHERE id=2").Scan(&count); err != nil || count != 1 {
		s.t.Fatalf("reused established connection did not commit id=2: count=%d err=%v", count, err)
	}
	if got := wire.Info().BackendPID; got != establishedPID {
		s.t.Fatalf("reused endpoint PID = %d, want %d", got, establishedPID)
	}
	s.disconnect(&connName, establishedPID)
	s.list()
}

func execBlockedFallbackCancel(s *connectionScenario, pid int32, guard time.Duration) {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), guard)
	defer cancel()
	var signaled bool
	if err := fixture.Admin.QueryRowContext(ctx, "SELECT pg_cancel_backend($1)", pid).Scan(&signaled); err != nil || !signaled {
		s.t.Error("independent fallback cancellation failed", pid, signaled, err)
	}
}
