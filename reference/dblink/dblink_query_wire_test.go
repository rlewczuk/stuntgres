package reference_test

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"stuntgres"
	"stuntgres/reference/fixture"
)

const (
	dblinkQueryLock    = "pg_catalog.pg_advisory_xact_lock(72594706::bigint)"
	dblinkQueryLockSQL = "SELECT " + dblinkQueryLock
	dblinkQueryTextSQL = "SELECT * FROM dbc_ext.dblink($1::text,$2::text) AS r(value text)"
)

func (e *dblinkQueryEndpoint) startLockedQuery(ctx, caller context.Context, arg string) (*sql.Tx, int32, <-chan error) {
	s := e.s
	s.t.Helper()
	holder, err := e.db.BeginTx(s.p.Ctx, nil)
	if err != nil {
		s.t.Fatal("begin endpoint lock holder", err)
	}
	var holderPID int32
	var locked any
	if err := holder.QueryRowContext(ctx, "SELECT pg_backend_pid(),"+dblinkQueryLock).Scan(&holderPID, &locked); err != nil {
		_ = holder.Rollback()
		s.t.Fatal("hold endpoint advisory lock", err)
	}
	query := func() *sql.Row { return s.c.QueryRowContext(caller, dblinkQueryTextSQL, arg, dblinkQueryLockSQL) }
	var stmt *sql.Stmt
	if s.prepared {
		stmt, err = s.c.PrepareContext(ctx, dblinkQueryTextSQL)
		if err != nil {
			_ = holder.Rollback()
			s.t.Fatal("prepare blocked dblink query", err)
		}
		query = func() *sql.Row { return stmt.QueryRowContext(caller, arg, dblinkQueryLockSQL) }
	}
	done := make(chan error, 1)
	go func() {
		defer close(done)
		var value string
		err := query().Scan(&value)
		if stmt != nil {
			_ = stmt.Close()
		}
		done <- err
	}()
	return holder, holderPID, done
}

func (e *dblinkQueryEndpoint) awaitLockedQuery(ctx context.Context, done <-chan error, holderPID, pid int32, app string) int32 {
	e.s.t.Helper()
	for {
		select {
		case err := <-done:
			e.s.t.Fatal("dblink query finished before endpoint lock wait", err)
		default:
		}
		var waitingPID int32
		err := fixture.Admin.QueryRowContext(ctx, `SELECT pid FROM pg_stat_activity
			WHERE (pid=$1 OR application_name=$2) AND datname=$3 AND usename=$4
			AND wait_event_type='Lock' AND wait_event='advisory' AND query=$5
			AND $6::integer=ANY(pg_blocking_pids(pid))`,
			pid, app, e.database, dblinkQueryReader, dblinkQueryLockSQL, holderPID).Scan(&waitingPID)
		if err == nil {
			return waitingPID
		}
		if err != sql.ErrNoRows {
			e.s.t.Fatal("observe blocked endpoint query", err)
		}
	}
}

func (s *connectionScenario) drainLockedQuery(cancel context.CancelFunc, holder *sql.Tx, done <-chan error) {
	// A failing assertion must not leave PostgreSQL draining blocked results.
	cancel()
	_ = holder.Rollback()
	select {
	case <-done:
	case <-time.After(fixture.Liveness):
		s.t.Error("blocked dblink query did not exit during cleanup")
	}
}

func (s *connectionScenario) cancelOracleDblinkQuery(ctx context.Context, holder *sql.Tx, callerPID int32) {
	s.t.Helper()
	var signaled bool
	if err := fixture.Admin.QueryRowContext(ctx, "SELECT pg_cancel_backend($1)", callerPID).Scan(&signaled); err != nil || !signaled {
		s.t.Fatal("cancel caller backend", signaled, err)
	}
	// Stock dblink drains the remote result after a local interrupt.
	if err := holder.Rollback(); err != nil {
		s.t.Fatal("release the oracle's remote statement", err)
	}
}

func (s *connectionScenario) assertCanceledDblinkQuery(ctx context.Context, done <-chan error) {
	s.t.Helper()
	select {
	case err := <-done:
		if s.b.PG {
			fixture.AssertDiagnostic(s.t, err, &fixture.Diagnostic{
				Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "57014", Message: "canceling statement due to user request",
			})
		} else {
			fixture.LexicalOrdinary(s.t, err, context.Canceled)
		}
	case <-ctx.Done():
		s.t.Fatal("dblink query did not finish after cancellation", ctx.Err())
	}
}

func TestReferenceDblinkQueryPersistentCancellation(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		e := newDblinkQueryEndpoint(s)
		const name = "dq_cancel"
		pid := e.open(name)
		s.run(connectionText(dblinkQueryTextSQL, "CREATE TABLE", name, "CREATE TEMP TABLE dq_cancel_state (payload text)"))
		s.run(connectionText(dblinkQueryTextSQL, "INSERT 0 1", name, "INSERT INTO dq_cancel_state VALUES ('retained')"))
		state := fixture.Select("SELECT * FROM dbc_ext.dblink($1::text,$2::text) AS r(pid integer,payload text)",
			[]string{"pid", "payload"}, []string{"INT4", "TEXT"}, [][]any{{int64(pid), "retained"}},
			name, "SELECT pg_backend_pid(),payload FROM pg_temp.dq_cancel_state")
		s.run(state)

		ctx, cancel := context.WithTimeout(s.p.Ctx, fixture.Liveness)
		defer cancel()
		var callerPID int32
		if s.b.PG {
			if err := s.c.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&callerPID); err != nil {
				s.t.Fatal("observe caller backend", err)
			}
		}

		caller, cancelCaller := context.WithCancel(ctx)
		defer cancelCaller()
		holder, holderPID, done := e.startLockedQuery(ctx, caller, name)
		defer s.drainLockedQuery(cancelCaller, holder, done)
		e.awaitLockedQuery(ctx, done, holderPID, pid, "")

		if s.b.PG {
			s.cancelOracleDblinkQuery(ctx, holder, callerPID)
		} else {
			// Keep the endpoint locked: native must interrupt the remote statement,
			// not wait for it to finish successfully or abandon its connection.
			cancelCaller()
		}
		s.assertCanceledDblinkQuery(ctx, done)
		s.run(state)
		s.disconnect(new(name), pid)
	})
}

func TestReferenceDblinkQueryTransientReset(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		e := newDblinkQueryEndpoint(s)
		app := fmt.Sprintf("dq_transient_%d", connectionSequence.Add(1))
		conninfo := e.applicationConninfo(app)
		ctx, cancel := context.WithTimeout(s.p.Ctx, fixture.Liveness)
		defer cancel()
		var callerPID int32
		var dump string
		if s.b.PG {
			if err := s.c.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&callerPID); err != nil {
				s.t.Fatal("observe caller backend", err)
			}
		} else {
			dump = fixture.ExtensionDump(s.t, ctx, s.p.Native)
		}

		// The Reset deadline must not cancel the query or unlock the endpoint.
		caller, cancelCaller := context.WithCancel(s.p.Ctx)
		defer cancelCaller()
		holder, holderPID, done := e.startLockedQuery(ctx, caller, conninfo)
		defer s.drainLockedQuery(cancelCaller, holder, done)
		pid := e.awaitLockedQuery(ctx, done, holderPID, 0, app)

		if s.b.PG {
			s.cancelOracleDblinkQuery(ctx, holder, callerPID)
		} else {
			wire := s.wire(pid)
			activity := wire.Activity()
			if fixture.ExtensionDump(s.t, ctx, s.p.Native) != dump || wire.Activity() != activity {
				s.t.Fatal("Dump serialized the active transient operation or touched its wire")
			}
			resetDone := make(chan error, 1)
			go func() { resetDone <- stuntgres.Reset(ctx, s.p.Native) }()
			select {
			case err := <-resetDone:
				if err != nil || wire.Activity().Closes != 1 {
					s.t.Fatal("Reset did not join the transient wire close", err, wire.Activity())
				}
			case <-ctx.Done():
				cancelCaller()
				_ = holder.Rollback()
				select {
				case <-resetDone:
				case <-time.After(fixture.Liveness):
					s.t.Error("Reset did not exit during cleanup")
				}
				s.t.Fatal("Reset did not finish while the endpoint was locked", ctx.Err())
			}
		}
		s.assertCanceledDblinkQuery(ctx, done)
		if s.b.PG {
			connectionGone(s.t, ctx, pid)
		} else {
			s.assertClosed(pid)
			s.exec("CREATE SCHEMA dbc_ext")
			s.exec("CREATE EXTENSION dblink SCHEMA dbc_ext")
		}

		// Reuse the same caller, but require an entirely fresh endpoint backend.
		before := len(s.provider.Snapshot())
		s.run(connectionText(dblinkQueryTextSQL, "ready", conninfo, "SELECT 'ready'::text WHERE "+dblinkQueryPID+" > 0"))
		if fresh := e.closedTransient(before); fresh == pid {
			s.t.Fatal("transient query reused the canceled endpoint backend", pid)
		}
		s.list()
	})
}

func TestReferenceDblinkQueryWireResults(t *testing.T) {
	connectionCase(t, true, func(s *connectionScenario) {
		e := newDblinkQueryEndpoint(s)
		const name = "dq_wire"
		pid := e.open(name)
		e.run(fixture.Exec(`CREATE FUNCTION public.dq_raise() RETURNS text LANGUAGE plpgsql AS $$BEGIN RAISE EXCEPTION USING
			ERRCODE='22023', MESSAGE='dq remote failure', DETAIL='dq remote detail', HINT='dq remote hint',
			SCHEMA='dq_schema', TABLE='dq_table', COLUMN='dq_column', DATATYPE='dq_type', CONSTRAINT='dq_constraint'; END;$$`, 0))
		const remote = "SELECT public.dq_raise()"
		want := fixture.Diagnostic{
			Code: "22023", Message: "dq remote failure", Detail: "dq remote detail", Hint: "dq remote hint",
			Context: "PL/pgSQL function dq_raise() line 1 at RAISE",
		}
		endpointWant := want
		endpointWant.Schema, endpointWant.Table, endpointWant.Column = "dq_schema", "dq_table", "dq_column"
		endpointWant.DataType, endpointWant.Constraint = "dq_type", "dq_constraint"
		endpointError := fixture.ImplicitError(remote, endpointWant)
		endpointError.SelectRows, endpointError.ErrorStage = true, "execute"
		e.run(endpointError)

		want.Context += "\n" + `while executing query on dblink connection named "dq_wire"`
		const withFlag = "SELECT * FROM dbc_ext.dblink($1::text,$2::text,$3::boolean) AS r(value text)"
		dblinkQueryError(s, withFlag, want, name, remote, true)
		empty := fixture.Select(withFlag, []string{"value"}, []string{"TEXT"}, nil, name, remote, false)
		empty.CheckMetadata = func(t *testing.T, rows *sql.Rows) { connectionTextMetadata(t, rows, false) }
		dblinkQueryNotice(s, empty, want)

		e.run(fixture.Exec("GRANT CREATE ON SCHEMA public TO "+dblinkQueryReader, 0))
		const command = "SELECT * FROM dbc_ext.dblink($1::text,$2::text) AS r(value text)"
		s.run(connectionText(command, "SELECT 1", name, "CREATE TABLE public.dq_ctas AS SELECT 1 AS payload"))
		e.run(fixture.Select("SELECT payload FROM public.dq_ctas", []string{"payload"}, []string{"INT4"}, [][]any{{int64(1)}}))
		dblinkQueryError(s, command, fixture.Diagnostic{
			Code: "42804", Message: "remote query result rowtype does not match the specified FROM clause rowtype",
		}, name, "SELECT FROM generate_series(1,0)")
		s.disconnect(new(name), pid)
	})
}
