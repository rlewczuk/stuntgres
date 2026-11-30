package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferencePostgresFDWConnectionGoRollback(t *testing.T) {
	p, _ := postgresFDWPhysicalScenario(t)
	fixture.ExternalSQLPasswordAuthentication(t, p, "stuntgres", "stuntgres")
	pfConnectionRoutes(t, p, func(r pfConnectionRoute) {
		r.install()
		list, identity := r.hold(pfConnectionList), r.hold(pfConnectionIdentity)
		tx, err := r.conn.BeginTx(p.Ctx, nil)
		if err != nil {
			r.t.Fatal("BeginTx:", err)
		}
		defer tx.Rollback()
		inTx := func(q pfConnectionQuery) pfConnectionQuery {
			if held, ok := q.source.(fixture.HeldStatement); ok {
				held.Executor = tx
				held.Statement = tx.StmtContext(p.Ctx, held.Statement)
				q.source = held
			} else {
				q.source = tx
			}
			return q
		}

		pid := inTx(identity).pid()
		pfConnectionObserve(r, pid, true)
		active := pfConnectionRow("pf_server", r.localUser(), true, true, nil, pid)
		activeList := inTx(list)
		activeList.list(active)
		var terminated bool
		if err := fixture.Admin.QueryRowContext(p.Ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity
			WHERE pid=$1 AND usename='stuntgres' AND datname='stuntgres_reference' AND application_name='pf_physical'`, pid).Scan(&terminated); err != nil || !terminated {
			r.t.Fatalf("terminate witnessed source PID %d: %t, %v", pid, terminated, err)
		}
		postgresFDWObserveGone(r.t, p, pid)
		activeList.list(active)

		*r.notices = nil
		if err := tx.Rollback(); err != nil {
			r.t.Fatalf("Go rollback of terminated connection: %v; notices: %#v", err, *r.notices)
		}
		wantWarning := fixture.Diagnostic{
			Severity: "WARNING", SeverityUnlocalized: "WARNING", Code: "08006",
			Message: "FATAL:  terminating connection due to administrator command\nserver closed the connection unexpectedly\n\tThis probably means the server terminated abnormally\n\tbefore or while processing the request.",
			Context: "remote SQL command: ABORT TRANSACTION",
		}
		if got := *r.notices; len(got) != 1 || got[0] != wantWarning {
			r.t.Fatalf("Go rollback of terminated connection: got %#v, want %#v", got, wantWarning)
		}
		list.list()
		fresh := identity.pid()
		if fresh == pid {
			r.t.Fatalf("demand after Go rollback reused terminated PID %d", pid)
		}
		list.list(pfConnectionRow("pf_server", r.localUser(), true, false, nil, fresh))
		r.hold(pfConnectionAll).disconnect(true)
		postgresFDWObserveGone(r.t, p, fresh)
	})
}
