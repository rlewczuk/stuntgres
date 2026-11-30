package reference_test

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"maps"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"stuntgres"
	"stuntgres/reference/fixture"
)

const (
	pfConnectionList         = "SELECT * FROM postgres_fdw_get_connections()"
	pfConnectionListChecked  = "SELECT * FROM postgres_fdw_get_connections(true)"
	pfConnectionListExplicit = "SELECT * FROM postgres_fdw_get_connections(false)"
	pfConnectionAll          = "SELECT postgres_fdw_disconnect_all()"
	pfConnectionNamed        = "SELECT postgres_fdw_disconnect('pf_server')"
	pfConnectionIdentity     = "SELECT pid,remote_user,remote_database FROM pf_identity"
	pfConnectionMapping      = " OPTIONS(user 'stuntgres',password 'stuntgres')"
	pfConnectionDropped      = "cannot close dropped server connection because it is still in use"
)

var pfConnectionRoles = []string{"pf_conn_public", "pf_conn_exact", "pf_conn_inspector"}

type pfConnectionRoute struct {
	t        *testing.T
	p        *fixture.Pair
	b        fixture.Backend
	conn     *sql.Conn
	prepared bool
	notices  *[]fixture.Diagnostic
}

func pfConnectionNoticeRoute(t *testing.T, p *fixture.Pair, b fixture.Backend, prepared bool) pfConnectionRoute {
	t.Helper()
	var notices []fixture.Diagnostic
	_, conn, recorder := fixture.NoticeReferencePool(t, p, b.PG, &notices)
	b.Recorder = recorder
	return pfConnectionRoute{t: t, p: p, b: b, conn: conn, prepared: prepared, notices: &notices}
}

// Pin setup, role changes, transactions, held statements and notices to their
// physical owner. The configured native connector also owns the real source.
func pfConnectionRoutes(t *testing.T, p *fixture.Pair, body func(pfConnectionRoute)) {
	t.Helper()
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			for _, prepared := range []bool{false, true} {
				name := "direct"
				if prepared {
					name = "prepared"
				}
				t.Run(name, func(t *testing.T) { body(pfConnectionNoticeRoute(t, p, b, prepared)) })
			}
		})
	}
}

func (r pfConnectionRoute) cleanup(queries ...string) {
	r.t.Helper()
	r.t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		for _, query := range queries {
			if _, err := r.conn.ExecContext(ctx, query); err != nil {
				r.t.Errorf("cleanup %s: %v", query, err)
			}
		}
	})
}

func (r pfConnectionRoute) install() {
	r.t.Helper()
	r.cleanup("ROLLBACK", "RESET ROLE", "DROP EXTENSION IF EXISTS postgres_fdw CASCADE")
	postgresFDWPhysicalInstall(r.t, r.b, r.run)
}

func (r pfConnectionRoute) run(s fixture.Step) {
	r.t.Helper()
	s.Prepared = r.prepared
	fixture.RunStep(r.t, r.p.Ctx, r.conn, r.b.Recorder, s)
}

func (r pfConnectionRoute) exec(query string) {
	r.t.Helper()
	r.run(fixture.Exec(query, 0))
}

func (r pfConnectionRoute) localUser() string {
	if r.b.PG {
		return "stuntgres"
	}
	return "postgres"
}

func (r pfConnectionRoute) closed(closed bool) any {
	// The pinned oracle runs on Linux even if the native host is elsewhere.
	if r.b.PG || runtime.GOOS == "linux" {
		return closed
	}
	return nil
}

func (r pfConnectionRoute) absent(server string) {
	r.t.Helper()
	postgresFDWQueryFailure(r.t, r.p, r.b, r.conn, "SELECT postgres_fdw_disconnect("+fileFDWLiteral(server)+")", r.prepared, fixture.Diagnostic{
		Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42704",
		Message: fmt.Sprintf(`server "%s" does not exist`, server),
	})
}

func (r pfConnectionRoute) createServer(server string) {
	r.t.Helper()
	host, port := "127.0.0.1", "5432"
	if !r.b.PG {
		config, err := pgconn.ParseConfig(fixture.DSN)
		if err != nil {
			r.t.Fatal(err)
		}
		host, port = config.Host, fmt.Sprint(config.Port)
	}
	r.exec("CREATE SERVER " + server + " FOREIGN DATA WRAPPER postgres_fdw OPTIONS(host " + fileFDWLiteral(host) + ",port " + fileFDWLiteral(port) + ",dbname 'stuntgres_reference',application_name 'pf_physical')")
	r.exec("CREATE USER MAPPING FOR CURRENT_USER SERVER " + server + pfConnectionMapping)
}

type pfConnectionQuery struct {
	route  pfConnectionRoute
	source fixture.Executor
	query  string
}

func (r pfConnectionRoute) hold(query string) pfConnectionQuery {
	r.t.Helper()
	var source fixture.Executor = r.conn
	if r.prepared {
		stmt, err := r.conn.PrepareContext(r.p.Ctx, query)
		if err != nil {
			r.t.Fatalf("prepare %s: %v", query, err)
		}
		r.t.Cleanup(func() {
			if err := stmt.Close(); err != nil {
				r.t.Errorf("close %s: %v", query, err)
			}
		})
		source = fixture.HeldStatement{Executor: r.conn, Statement: stmt, SQL: query}
	}
	return pfConnectionQuery{route: r, source: source, query: query}
}

func (q pfConnectionQuery) list(want ...[]any) {
	q.route.t.Helper()
	s := fixture.Select(q.query,
		[]string{"server_name", "user_name", "valid", "used_in_xact", "closed", "remote_backend_pid"},
		[]string{"TEXT", "TEXT", "BOOL", "BOOL", "BOOL", "INT4"}, want)
	s.Bag = true
	fixture.RunStep(q.route.t, q.route.p.Ctx, q.source, q.route.b.Recorder, s)
}

func pfConnectionRow(server, user any, valid, used bool, closed any, pid int32) []any {
	return []any{server, user, valid, used, closed, int64(pid)}
}

func pfConnectionWarning(server string) string {
	return fmt.Sprintf(`cannot close connection for server "%s" because it is still in use`, server)
}

func (q pfConnectionQuery) disconnect(result bool, warnings ...string) {
	r := q.route
	r.t.Helper()
	*r.notices = nil
	column := "postgres_fdw_disconnect"
	if q.query == pfConnectionAll {
		column = "postgres_fdw_disconnect_all"
	}
	fixture.RunStep(r.t, r.p.Ctx, q.source, r.b.Recorder, fixture.Select(q.query, []string{column}, []string{"BOOL"}, [][]any{{result}}))
	want := make(map[fixture.Diagnostic]int, len(warnings))
	for _, message := range warnings {
		want[fixture.Diagnostic{Severity: "WARNING", SeverityUnlocalized: "WARNING", Code: "01000", Message: message}]++
	}
	got := make(map[fixture.Diagnostic]int, len(*r.notices))
	for _, diagnostic := range *r.notices {
		got[diagnostic]++
	}
	if !maps.Equal(got, want) {
		r.t.Fatalf("%s diagnostics: got %#v, want %#v", q.query, got, want)
	}
}

func (q pfConnectionQuery) scanOne(ctx context.Context, dest ...any) {
	t := q.route.t
	t.Helper()
	rows, err := q.source.QueryContext(ctx, q.query)
	if err != nil {
		t.Fatalf("%s: %v", q.query, err)
	}
	defer rows.Close()
	if !rows.Next() {
		t.Fatalf("%s: missing row, err=%v", q.query, rows.Err())
	}
	if err := rows.Scan(dest...); err != nil {
		t.Fatalf("%s: %v", q.query, err)
	}
	if rows.Next() || rows.Err() != nil {
		t.Fatalf("%s: expected exactly one row, err=%v", q.query, rows.Err())
	}
}

func (q pfConnectionQuery) pid() int32 {
	r := q.route
	r.t.Helper()
	var pid int32
	var user, database string
	q.scanOne(r.p.Ctx, &pid, &user, &database)
	if pid <= 0 || user != "stuntgres" || database != "stuntgres_reference" {
		r.t.Fatalf("actual source identity: pid=%d user=%q database=%q", pid, user, database)
	}
	pfConnectionObserve(r, pid, false)
	return pid
}

func pfConnectionObserve(r pfConnectionRoute, pid int32, inTransaction bool) {
	r.t.Helper()
	var found bool
	if err := fixture.Admin.QueryRowContext(r.p.Ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity
		WHERE pid=$1 AND usename='stuntgres' AND datname='stuntgres_reference' AND application_name='pf_physical'
		AND (NOT $2::boolean OR xact_start IS NOT NULL))`, pid, inTransaction).Scan(&found); err != nil || !found {
		r.t.Fatalf("independent source witness: pid=%d require transaction=%t found=%t err=%v", pid, inTransaction, found, err)
	}
}

func pfConnectionNoIO(r pfConnectionRoute, provider *fixture.ExternalSQLProvider, body func()) {
	r.t.Helper()
	if r.b.PG {
		body()
		return
	}
	opens, wires := provider.OpenCalls(), provider.Snapshot()
	before := make([]fixture.ExternalSQLActivity, len(wires))
	for i, wire := range wires {
		before[i] = wire.Activity()
	}
	body()
	if got := provider.OpenCalls(); got != opens {
		r.t.Fatalf("connection management opened source transport: %d -> %d", opens, got)
	}
	for i, wire := range wires {
		if got := wire.Activity(); got != before[i] {
			r.t.Fatalf("unexpected source I/O for PID %d: before=%+v after=%+v", wire.Info().BackendPID, before[i], got)
		}
	}
}

func TestReferencePostgresFDWConnectionLifecycle(t *testing.T) {
	fixture.RoleReferenceCleanup(t, pfConnectionRoles)
	p, provider := postgresFDWPhysicalScenario(t)
	fixture.ExternalSQLPasswordAuthentication(t, p, "stuntgres", "stuntgres")
	pfConnectionRoutes(t, p, func(r pfConnectionRoute) {
		r.cleanup("ROLLBACK", "RESET ROLE", "DROP OWNED BY "+strings.Join(pfConnectionRoles, ","), "DROP ROLE "+strings.Join(pfConnectionRoles, ","))
		r.install()
		for _, role := range pfConnectionRoles {
			r.exec("CREATE ROLE " + role)
		}
		r.exec("GRANT USAGE ON SCHEMA public TO " + strings.Join(pfConnectionRoles, ","))
		r.exec("GRANT USAGE ON FOREIGN SERVER pf_server TO pf_conn_public,pf_conn_exact")
		r.exec("GRANT SELECT ON pf_identity TO pf_conn_public,pf_conn_exact")
		r.createServer("pf_conn_other")
		r.exec(`CREATE FOREIGN TABLE pf_conn_other_identity(pid integer,remote_user text,remote_database text) SERVER pf_conn_other OPTIONS(schema_name 'pf source "quoted',table_name 'identity')`)

		list, checked := r.hold(pfConnectionList), r.hold(pfConnectionListChecked)
		named, all := r.hold(pfConnectionNamed), r.hold(pfConnectionAll)
		identity := r.hold(pfConnectionIdentity)
		pfConnectionNoIO(r, provider, func() {
			list.list()
			r.exec("BEGIN")
			checked.list()
			r.exec("COMMIT")
			r.exec("BEGIN")
			list.list()
			r.exec("ROLLBACK")
			named.disconnect(false)
			all.disconnect(false)
		})

		local := r.localUser()
		ownerPID := identity.pid()
		ownerIdle := pfConnectionRow("pf_server", local, true, false, nil, ownerPID)
		list.list(ownerIdle)
		// A failing lookup in autocommit must not destroy or change a nonempty cache.
		r.absent("pf_conn_missing")
		list.list(ownerIdle)

		peer := pfConnectionNoticeRoute(r.t, p, r.b, r.prepared)
		peerList, peerIdentity := peer.hold(pfConnectionList), peer.hold(pfConnectionIdentity)
		peerList.list()
		peerPID := peerIdentity.pid()
		if peerPID == ownerPID {
			r.t.Fatal("separate physical SQL sessions shared one source connection")
		}
		peerIdle := pfConnectionRow("pf_server", local, true, false, nil, peerPID)
		peerList.list(peerIdle)
		list.list(ownerIdle)

		otherPID := r.hold("SELECT pid,remote_user,remote_database FROM pf_conn_other_identity").pid()
		otherIdle := pfConnectionRow("pf_conn_other", local, true, false, nil, otherPID)
		r.exec("CREATE USER MAPPING FOR PUBLIC SERVER pf_server" + pfConnectionMapping)
		r.exec("SET ROLE pf_conn_public")
		publicPID := identity.pid()
		r.exec("SET ROLE pf_conn_exact")
		if got := identity.pid(); got != publicPID {
			r.t.Fatalf("two local roles resolving the same PUBLIC mapping: PIDs %d and %d", publicPID, got)
		}
		r.exec("RESET ROLE")
		r.exec("CREATE USER MAPPING FOR pf_conn_exact SERVER pf_server" + pfConnectionMapping)
		r.exec("SET ROLE pf_conn_exact")
		exactPID := identity.pid()
		if exactPID == publicPID {
			r.t.Fatal("exact mapping reused the PUBLIC mapping's source connection")
		}
		list.list(ownerIdle, otherIdle,
			pfConnectionRow("pf_server", "public", true, false, nil, publicPID),
			pfConnectionRow("pf_server", "pf_conn_exact", true, false, nil, exactPID))

		r.exec("BEGIN")
		if got := identity.pid(); got != exactPID {
			r.t.Fatalf("exact mapping was not reused in explicit transaction: %d -> %d", exactPID, got)
		}
		r.exec("SET ROLE pf_conn_public")
		if got := identity.pid(); got != publicPID {
			r.t.Fatalf("PUBLIC mapping was not reused in explicit transaction: %d -> %d", publicPID, got)
		}
		r.exec("SET ROLE pf_conn_inspector")
		r.run(fixture.Select("SELECT current_user::text AS role,has_server_privilege('pf_conn_inspector','pf_server','USAGE') AS usage",
			[]string{"role", "usage"}, []string{"TEXT", "BOOL"}, [][]any{{"pf_conn_inspector", false}}))
		publicActive := pfConnectionRow("pf_server", "public", true, true, nil, publicPID)
		exactActive := pfConnectionRow("pf_server", "pf_conn_exact", true, true, nil, exactPID)
		pfConnectionNoIO(r, provider, func() {
			list.list(ownerIdle, otherIdle, publicActive, exactActive)
			closed := r.closed(false)
			checked.list(
				pfConnectionRow("pf_server", local, true, false, closed, ownerPID),
				pfConnectionRow("pf_conn_other", local, true, false, closed, otherPID),
				pfConnectionRow("pf_server", "public", true, true, closed, publicPID),
				pfConnectionRow("pf_server", "pf_conn_exact", true, true, closed, exactPID))
		})
		warning := pfConnectionWarning("pf_server")
		named.disconnect(true, warning, warning)
		postgresFDWObserveGone(r.t, p, ownerPID)
		list.list(otherIdle, publicActive, exactActive)
		pfConnectionObserve(r, otherPID, false)
		pfConnectionNoIO(r, provider, func() {
			named.disconnect(false, warning, warning)
			list.list(otherIdle, publicActive, exactActive)
		})
		all.disconnect(true, warning, warning)
		postgresFDWObserveGone(r.t, p, otherPID)
		list.list(publicActive, exactActive)
		pfConnectionObserve(r, publicPID, true)
		pfConnectionObserve(r, exactPID, true)
		peerList.list(peerIdle)
		pfConnectionObserve(peer, peerPID, false)
		r.exec("COMMIT")
		list.list(pfConnectionRow("pf_server", "public", true, false, nil, publicPID),
			pfConnectionRow("pf_server", "pf_conn_exact", true, false, nil, exactPID))
		named.disconnect(true)
		named.disconnect(false)
		all.disconnect(false)
		list.list()
		postgresFDWObserveGone(r.t, p, publicPID)
		postgresFDWObserveGone(r.t, p, exactPID)
		peer.hold(pfConnectionAll).disconnect(true)
		postgresFDWObserveGone(r.t, p, peerPID)

		r.exec("RESET ROLE")
		r.exec("BEGIN")
		abortPID := identity.pid()
		list.list(pfConnectionRow("pf_server", local, true, true, nil, abortPID))
		r.exec("ROLLBACK")
		list.list(pfConnectionRow("pf_server", local, true, false, nil, abortPID))
		all.disconnect(true)
		all.disconnect(false)
		postgresFDWObserveGone(r.t, p, abortPID)

		r.exec("ALTER SERVER pf_server OPTIONS(ADD keep_connections 'false')")
		var previous int32
		for _, settlement := range []string{"COMMIT", "ROLLBACK"} {
			r.exec("BEGIN")
			pid := identity.pid()
			if pid == previous {
				r.t.Fatalf("keep_connections=false reused closed PID %d", pid)
			}
			list.list(pfConnectionRow("pf_server", local, true, true, nil, pid))
			r.exec(settlement)
			list.list()
			postgresFDWObserveGone(r.t, p, pid)
			previous = pid
		}
	})
}

func TestReferencePostgresFDWConnectionInvalidation(t *testing.T) {
	p, provider := postgresFDWPhysicalScenario(t)
	fixture.ExternalSQLPasswordAuthentication(t, p, "stuntgres", "stuntgres")
	for _, tc := range []struct{ name, alter, settlement string }{
		{"alter_server", "ALTER SERVER pf_server OPTIONS(SET fetch_size '3')", "COMMIT"},
		{"alter_mapping", "ALTER USER MAPPING FOR CURRENT_USER SERVER pf_server OPTIONS(SET password 'stuntgres')", "ROLLBACK"},
		{"drop_mapping", "", "ROLLBACK"},
		{"drop_server", "", "ROLLBACK"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pfConnectionRoutes(t, p, func(r pfConnectionRoute) {
				r.install()
				local := r.localUser()
				list, checked := r.hold(pfConnectionList), r.hold(pfConnectionListChecked)
				named, all := r.hold(pfConnectionNamed), r.hold(pfConnectionAll)
				identity := r.hold(pfConnectionIdentity)
				var idlePID int32
				if tc.alter != "" {
					idlePID = identity.pid()
					list.list(pfConnectionRow("pf_server", local, true, false, nil, idlePID))
					r.exec(tc.alter)
					list.list()
					postgresFDWObserveGone(r.t, p, idlePID)
				}
				r.exec("BEGIN")
				pid := identity.pid()
				if pid == idlePID {
					r.t.Fatalf("reused invalidated idle PID %d", pid)
				}
				list.list(pfConnectionRow("pf_server", local, true, true, nil, pid))
				var server, user any = "pf_server", local
				settledServer := "pf_server"
				warning := pfConnectionWarning("pf_server")
				switch tc.name {
				case "alter_server", "alter_mapping":
					r.exec(tc.alter)
					checked.list(pfConnectionRow(server, user, false, true, r.closed(false), pid))
					if tc.name == "alter_server" {
						r.exec("ALTER SERVER pf_server RENAME TO pf_conn_renamed")
						settledServer = "pf_conn_renamed"
						server = settledServer
						warning = pfConnectionWarning("pf_conn_renamed")
					}
				case "drop_mapping":
					r.exec("DROP USER MAPPING FOR CURRENT_USER SERVER pf_server")
					user = nil
					checked.list(pfConnectionRow(server, nil, false, true, r.closed(false), pid))
					r.exec("CREATE USER MAPPING FOR CURRENT_USER SERVER pf_server" + pfConnectionMapping)
				case "drop_server":
					r.exec("DROP SERVER pf_server CASCADE")
					server, user, warning = nil, nil, pfConnectionDropped
					checked.list(pfConnectionRow(nil, nil, false, true, r.closed(false), pid))
					r.exec("SAVEPOINT before_absent_server")
					r.absent("pf_server")
					r.exec("ROLLBACK TO SAVEPOINT before_absent_server")
					all.disconnect(false, warning)
					r.createServer("pf_server")
					// The held named call must resolve the new OID at execution, not
					// close or warn about the still-enlisted old backend.
					named.disconnect(false)
				}
				pfConnectionNoIO(r, provider, func() {
					checked.list(pfConnectionRow(server, user, false, true, r.closed(false), pid))
					all.disconnect(false, warning)
					list.list(pfConnectionRow(server, user, false, true, nil, pid))
				})
				pfConnectionObserve(r, pid, true)
				r.exec(tc.settlement)
				list.list()
				postgresFDWObserveGone(r.t, p, pid)
				fresh := identity.pid()
				if fresh == pid {
					r.t.Fatalf("demand reused retired PID %d", pid)
				}
				list.list(pfConnectionRow(settledServer, local, true, false, nil, fresh))
				all.disconnect(true)
				postgresFDWObserveGone(r.t, p, fresh)
			})
		})
	}
	t.Run("native_controls", func(t *testing.T) {
		for _, control := range []string{"reset", "restore"} {
			for _, prepared := range []bool{false, true} {
				route := "direct"
				if prepared {
					route = "prepared"
				}
				t.Run(control+"/"+route, func(t *testing.T) {
					pfConnectionControl(t, p, provider, control, prepared)
				})
			}
		}
	})
}

// Native catalog replacement has no PostgreSQL SQL counterpart. Inspect the
// target and an unrelated database through their actual physical SQL owners.
func pfConnectionControl(t *testing.T, p *fixture.Pair, provider *fixture.ExternalSQLProvider, control string, prepared bool) {
	t.Helper()
	b := externalSQLNativeBackend(p)
	r := pfConnectionNoticeRoute(t, p, b, prepared)
	r.install()
	const database = "pf_conn_unrelated"
	r.exec("CREATE DATABASE " + database)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if _, err := b.DB.ExecContext(ctx, "DROP DATABASE IF EXISTS "+database+" WITH (FORCE)"); err != nil {
			t.Error("unrelated database cleanup:", err)
		}
	})
	wrapped, _, recorder := fixture.DatabaseScenarioPool(t, p, false, database, "")
	conn, err := wrapped.Conn(p.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := conn.Close(); err != nil {
			t.Error("unrelated SQL connection cleanup:", err)
		}
	})
	b.Recorder = recorder
	other := pfConnectionRoute{t: t, p: p, b: b, conn: conn, prepared: prepared}
	other.install()
	var dump bytes.Buffer
	if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
		t.Fatal(err)
	}
	list, otherList := r.hold(pfConnectionList), other.hold(pfConnectionList)
	other.exec("BEGIN")
	otherPID := other.hold(pfConnectionIdentity).pid()
	otherActive := pfConnectionRow("pf_server", other.localUser(), true, true, nil, otherPID)
	r.exec("BEGIN")
	pid := r.hold(pfConnectionIdentity).pid()
	if pid == otherPID {
		t.Fatal("unrelated database shared the source PID")
	}

	restore := func(ctx context.Context, contents string) error {
		return stuntgres.Restore(ctx, p.Native, strings.NewReader(contents))
	}
	checkFailedControls := func(want []any) {
		pfConnectionNoIO(r, provider, func() {
			canceled, cancel := context.WithCancel(p.Ctx)
			cancel()
			for _, attempt := range []struct {
				name string
				run  func() error
			}{
				{"failed restore", func() error { return restore(p.Ctx, dump.String()+"\nSELECT missing_pf_connection_restore_name;") }},
				{"canceled reset", func() error { return stuntgres.Reset(canceled, p.Native) }},
				{"canceled restore", func() error { return restore(canceled, dump.String()) }},
			} {
				if err := attempt.run(); err == nil {
					t.Fatalf("%s unexpectedly succeeded", attempt.name)
				}
				list.list(want)
				otherList.list(otherActive)
			}
		})
	}
	active := pfConnectionRow("pf_server", r.localUser(), true, true, nil, pid)
	list.list(active)
	checkFailedControls(active)
	r.exec("ALTER SERVER pf_server OPTIONS(SET fetch_size '3')")
	invalid := pfConnectionRow("pf_server", r.localUser(), false, true, nil, pid)
	list.list(invalid)
	checkFailedControls(invalid)
	pfConnectionObserve(r, pid, true)
	pfConnectionObserve(other, otherPID, true)
	opens := provider.OpenCalls()
	if control == "reset" {
		err = stuntgres.Reset(p.Ctx, p.Native)
	} else {
		err = restore(p.Ctx, dump.String())
	}
	if err != nil {
		t.Fatal(control, err)
	}
	postgresFDWObserveGone(t, p, pid)
	pfConnectionObserve(other, otherPID, true)
	otherList.list(otherActive)
	// The retired transaction may report an ordinary retirement error, but the
	// incumbent physical SQL session must continue to see the new catalog.
	if _, err := r.conn.ExecContext(p.Ctx, "ROLLBACK"); err != nil {
		t.Log("retired transaction rollback:", err)
	}
	if control == "reset" {
		r.run(fixture.Select("SELECT count(*) AS members FROM pg_proc WHERE proname = 'postgres_fdw_get_connections'",
			[]string{"members"}, []string{"INT8"}, [][]any{{int64(0)}}))
		if err := restore(p.Ctx, dump.String()); err != nil {
			t.Fatal("reinstall definitions after Reset:", err)
		}
	}
	replacement := r.hold(pfConnectionList)
	replacement.list()
	if provider.OpenCalls() != opens {
		t.Fatal("catalog replacement or inspection opened source transport before demand")
	}
	fresh := r.hold(pfConnectionIdentity).pid()
	if fresh == pid || fresh == otherPID {
		t.Fatalf("replacement borrowed an old or unrelated PID: fresh=%d retired=%d other=%d", fresh, pid, otherPID)
	}
	replacement.list(pfConnectionRow("pf_server", r.localUser(), true, false, nil, fresh))
	r.hold(pfConnectionAll).disconnect(true)
	postgresFDWObserveGone(t, p, fresh)
	otherList.list(otherActive)
	other.exec("ROLLBACK")
	otherList.list(pfConnectionRow("pf_server", other.localUser(), true, false, nil, otherPID))
	other.exec("DROP EXTENSION postgres_fdw CASCADE")
	postgresFDWObserveGone(t, p, otherPID)
}

func TestReferencePostgresFDWConnectionLiveness(t *testing.T) {
	p, provider := postgresFDWPhysicalScenario(t)
	fixture.ExternalSQLPasswordAuthentication(t, p, "stuntgres", "stuntgres")
	pfConnectionRoutes(t, p, func(r pfConnectionRoute) {
		r.install()
		list, checked, explicit := r.hold(pfConnectionList), r.hold(pfConnectionListChecked), r.hold(pfConnectionListExplicit)
		poll := r.hold("SELECT closed FROM postgres_fdw_get_connections(true)")
		identity := r.hold(pfConnectionIdentity)
		all := r.hold(pfConnectionAll)
		r.exec("BEGIN")
		pid := identity.pid()
		pfConnectionObserve(r, pid, true)
		unchecked := pfConnectionRow("pf_server", r.localUser(), true, true, nil, pid)
		pfConnectionNoIO(r, provider, func() {
			list.list(unchecked)
			explicit.list(unchecked)
			checked.list(pfConnectionRow("pf_server", r.localUser(), true, true, r.closed(false), pid))
		})

		var terminated bool
		if err := fixture.Admin.QueryRowContext(p.Ctx, `SELECT pg_terminate_backend(pid) FROM pg_stat_activity
			WHERE pid=$1 AND usename='stuntgres' AND datname='stuntgres_reference' AND application_name='pf_physical'`, pid).Scan(&terminated); err != nil || !terminated {
			r.t.Fatalf("terminate witnessed source PID %d: %t, %v", pid, terminated, err)
		}
		postgresFDWObserveGone(r.t, p, pid)
		pfConnectionNoIO(r, provider, func() {
			if r.closed(true) != nil {
				pfConnectionWaitClosed(poll)
			}
			closed := pfConnectionRow("pf_server", r.localUser(), true, true, r.closed(true), pid)
			checked.list(closed)
			list.list(unchecked)
			explicit.list(unchecked)
			checked.list(closed)
		})
		*r.notices = nil
		r.exec("ROLLBACK")
		wantWarning := fixture.Diagnostic{
			Severity: "WARNING", SeverityUnlocalized: "WARNING", Code: "08006",
			Message: "FATAL:  terminating connection due to administrator command\nserver closed the connection unexpectedly\n\tThis probably means the server terminated abnormally\n\tbefore or while processing the request.",
			Context: "remote SQL command: ABORT TRANSACTION",
		}
		if got := *r.notices; len(got) != 1 || got[0] != wantWarning {
			r.t.Fatalf("rollback of terminated connection: got %#v, want %#v", got, wantWarning)
		}
		list.list()
		fresh := identity.pid()
		if fresh == pid {
			r.t.Fatalf("demand after rollback reused terminated PID %d", pid)
		}
		list.list(pfConnectionRow("pf_server", r.localUser(), true, false, nil, fresh))
		all.disconnect(true)
		postgresFDWObserveGone(r.t, p, fresh)
	})
}

func pfConnectionWaitClosed(q pfConnectionQuery) {
	r := q.route
	r.t.Helper()
	ctx, cancel := context.WithTimeout(r.p.Ctx, 3*time.Second)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var closed sql.NullBool
		q.scanOne(ctx, &closed)
		if !closed.Valid {
			r.t.Fatal("supported socket inspection returned NULL")
		}
		if closed.Bool {
			return
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			r.t.Fatalf("socket hangup did not become visible: %v", ctx.Err())
		}
	}
}
