//go:build !noservertests

package reference_test

import (
	"bytes"
	"context"
	"database/sql"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/lib/pq"

	"stuntgres/reference/fixture"
)

func clusterCase(t *testing.T, options fixture.ServerClusterOptions, body func(*testing.T, context.Context, *fixture.ServerCluster)) {
	t.Helper()
	fixture.RunServerCluster(t, options, func(t *testing.T, c *fixture.ServerCluster) {
		ctx, cancel := context.WithTimeout(c.Ctx, 20*time.Second)
		defer cancel()
		body(t, ctx, c)
	})
}

func clusterDial(t *testing.T, ctx context.Context, dsn string) *serverWire {
	t.Helper()
	wire := serverDial(t, dsn)
	deadline, _ := ctx.Deadline()
	if err := wire.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	return wire
}

func clusterWire(t *testing.T, ctx context.Context, dsn string) *serverWire {
	t.Helper()
	wire := clusterDial(t, ctx, dsn)
	serverWantCode(t, wire.login(t, dsn, 196608), "")
	return wire
}

func clusterPQ(t *testing.T, ctx context.Context, dsn string) *sql.Conn {
	t.Helper()
	connector, err := pq.NewConnector(dsn)
	if err != nil {
		t.Fatal(err)
	}
	pool := sql.OpenDB(connector)
	t.Cleanup(func() { pool.Close() })
	conn, err := pool.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func clusterExec(t *testing.T, ctx context.Context, conn *sql.Conn, queries ...string) {
	t.Helper()
	for _, query := range queries {
		if _, err := conn.ExecContext(ctx, query); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
}

func clusterStartupFailure(t *testing.T, ctx context.Context, dsn, code, message, detail string) {
	t.Helper()
	conn, err := pgconn.Connect(ctx, dsn)
	if err == nil {
		conn.Close(ctx)
		t.Fatalf("startup succeeded; want FATAL %s: %s", code, message)
	}
	fixture.AssertDiagnostic(t, err, &fixture.Diagnostic{
		Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: code, Message: message, Detail: detail,
	})
}

func clusterBackendPID(t *testing.T, wire *serverWire) int64 {
	t.Helper()
	frames := wire.query(t, "SELECT pg_backend_pid()")
	serverWantCode(t, frames, "")
	rows := serverValues(t, frames)
	if len(rows) != 1 || len(rows[0]) != 1 {
		t.Fatalf("backend PID rows = %v", rows)
	}
	pid, err := strconv.ParseInt(rows[0][0], 10, 32)
	if err != nil || pid <= 0 {
		t.Fatalf("backend PID = %v, %v", rows[0][0], err)
	}
	return pid
}

func clusterAwaitBackendRetired(t *testing.T, ctx context.Context, c *fixture.ServerCluster, admin *sql.Conn, wire *serverWire, pid int64) {
	t.Helper()
	if !c.PG {
		// Native activity can vanish before the admission lease is released.
		// The close event for this wire ID is emitted after session cleanup.
		serverPipelineWaitClosed(t, ctx, filepath.Join(c.Logdir, "server.log"), wire.pid)
	}
	for {
		var present bool
		if err := admin.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE pid = $1)", pid).Scan(&present); err != nil {
			t.Fatalf("waiting for retired backend PID %d: %v", pid, err)
		}
		if !present {
			return
		}
		runtime.Gosched()
	}
}

func TestReferenceServerClusterSelection(t *testing.T) {
	clusterCase(t, fixture.ServerClusterOptions{}, func(t *testing.T, ctx context.Context, c *fixture.ServerCluster) {
		const role, password = "cluster_db_selected", "cluster-selection-secret"
		admin := clusterPQ(t, ctx, c.DSN(c.User, c.Password, "postgres"))
		clusterExec(t, ctx, admin,
			"CREATE ROLE cluster_db_selected LOGIN PASSWORD 'cluster-selection-secret'",
			"CREATE DATABASE cluster_db_selected OWNER cluster_db_selected",
			"CREATE DATABASE cluster_db_peer OWNER cluster_db_selected")
		selected := c.DSN(role, password, role)
		pgxConn, err := pgx.Connect(ctx, selected)
		if err != nil {
			t.Fatal(err)
		}
		defer pgxConn.Close(ctx)
		var database, user string
		if err := pgxConn.QueryRow(ctx, "SELECT current_database(), current_user").Scan(&database, &user); err != nil || database != role || user != role {
			t.Fatalf("pgx startup identity = (%q, %q), %v; want (%q, %q)", database, user, err, role, role)
		}
		if _, err := pgxConn.Exec(ctx, "CREATE TABLE cluster_selection_payload(v integer PRIMARY KEY, label text)"); err != nil {
			t.Fatal(err)
		}
		if result, err := pgxConn.Exec(ctx, "INSERT INTO cluster_selection_payload VALUES ($1, $2)", 7, "selected"); err != nil || result.RowsAffected() != 1 {
			t.Fatalf("pgx insert = %s, %v; want INSERT 0 1", result, err)
		}

		pqConn := clusterPQ(t, ctx, selected)
		stmt, err := pqConn.PrepareContext(ctx, "SELECT label FROM cluster_selection_payload WHERE v = $1")
		if err != nil {
			t.Fatal(err)
		}
		defer stmt.Close()
		var label string
		if err := stmt.QueryRowContext(ctx, 7).Scan(&label); err != nil || label != "selected" {
			t.Fatalf("lib/pq prepared lookup = %q, %v; want selected", label, err)
		}
		peer := clusterPQ(t, ctx, c.DSN(role, password, "cluster_db_peer"))
		var number int
		err = peer.QueryRowContext(ctx, "SELECT v FROM cluster_selection_payload").Scan(&number)
		fixture.AssertDiagnostic(t, err, &fixture.Diagnostic{
			Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "42P01",
			Message: `relation "cluster_selection_payload" does not exist`, Position: fixture.Position(15),
		})
		clusterExec(t, ctx, peer,
			"CREATE TABLE cluster_selection_payload(v integer PRIMARY KEY, label text)",
			"INSERT INTO cluster_selection_payload VALUES (7, 'peer')")
		if err := peer.QueryRowContext(ctx, "SELECT label FROM cluster_selection_payload WHERE v = 7").Scan(&label); err != nil || label != "peer" {
			t.Fatalf("peer database value = %q, %v; want peer", label, err)
		}

		// Prove the server, not a driver's conninfo defaults, picks the role's
		// database when the startup packet omits its database field entirely.
		wire := clusterDial(t, ctx, selected)
		wire.send(t, serverStartup(196608, "user", role))
		serverWantCode(t, wire.authenticate(t, role, password), "")
		serverScalar(t, wire, "SELECT current_database()", role)
		serverScalar(t, wire, "SELECT label FROM cluster_selection_payload WHERE v = 7", "selected")
	})
}

func TestReferenceServerClusterAdmission(t *testing.T) {
	clusterCase(t, fixture.ServerClusterOptions{}, func(t *testing.T, ctx context.Context, c *fixture.ServerCluster) {
		const role, password = "cluster_db_login", "cluster-admission-secret"
		const limited = "cluster_db_limited"
		admin := clusterPQ(t, ctx, c.DSN(c.User, c.Password, "postgres"))
		clusterExec(t, ctx, admin,
			"CREATE ROLE cluster_db_login LOGIN PASSWORD 'cluster-admission-secret'",
			"CREATE DATABASE cluster_db_limited CONNECTION LIMIT 1",
			"REVOKE CONNECT ON DATABASE cluster_db_limited FROM PUBLIC")
		fail := func(database, user, pass, code, message, detail string) {
			t.Helper()
			clusterStartupFailure(t, ctx, c.DSN(user, pass, database), code, message, detail)
		}
		fail("cluster_db_absent", role, "wrong-password", "28P01", `password authentication failed for user "cluster_db_login"`, "")
		fail("cluster_db_absent", role, password, "3D000", `database "cluster_db_absent" does not exist`, "")
		missingDSN := c.DSN(role, password, "cluster_db_absent")
		startup := clusterDial(t, ctx, missingDSN).login(t, missingDSN, 196608)
		serverWantCode(t, startup, "3D000")
		n := len(startup)
		if n < 2 || startup[n-1].tag != 'E' || startup[n-2].tag != 'R' || !bytes.Equal(startup[n-2].body, []byte{0, 0, 0, 0}) {
			t.Fatalf("database admission error did not follow AuthenticationOk: %s", serverTags(startup))
		}
		fail(limited, role, password, "42501", `permission denied for database "cluster_db_limited"`, "User does not have CONNECT privilege.")
		clusterExec(t, ctx, admin, "GRANT CONNECT ON DATABASE cluster_db_limited TO cluster_db_login", "ALTER DATABASE cluster_db_limited ALLOW_CONNECTIONS false")
		fail(limited, c.User, c.Password, "55000", `database "cluster_db_limited" is not currently accepting connections`, "")
		clusterExec(t, ctx, admin, "CREATE DATABASE cluster_db_template IS_TEMPLATE true ALLOW_CONNECTIONS false")
		fail("cluster_db_template", c.User, c.Password, "55000", `database "cluster_db_template" is not currently accepting connections`, "")
		clusterExec(t, ctx, admin, "ALTER DATABASE cluster_db_template ALLOW_CONNECTIONS true")
		template := clusterWire(t, ctx, c.DSN(c.User, c.Password, "cluster_db_template"))
		serverScalar(t, template, "SELECT current_database()", "cluster_db_template")
		statDatabaseWireTerminate(t, template)

		clusterExec(t, ctx, admin, "ALTER DATABASE cluster_db_limited ALLOW_CONNECTIONS true")
		dsn := c.DSN(role, password, limited)
		owner := clusterWire(t, ctx, dsn)
		serverScalar(t, owner, "SELECT current_database()", limited)
		ownerPID := clusterBackendPID(t, owner)
		fail(limited, role, password, "53300", `too many connections for database "cluster_db_limited"`, "")
		peer := clusterWire(t, ctx, c.DSN(role, password, "postgres"))
		serverScalar(t, peer, "SELECT current_database()", "postgres")
		statDatabaseWireTerminate(t, peer)
		statDatabaseWireTerminate(t, owner)
		clusterAwaitBackendRetired(t, ctx, c, admin, owner, ownerPID)
		fresh := clusterWire(t, ctx, dsn)
		serverScalar(t, fresh, "SELECT current_database()", limited)
	})
}

func TestReferenceServerClusterSnapshotRestore(t *testing.T) {
	clusterCase(t, fixture.ServerClusterOptions{}, func(t *testing.T, ctx context.Context, c *fixture.ServerCluster) {
		const app, snap, owner = "cluster_snapshot_app", "cluster_snapshot_copy", "cluster_snapshot_owner"
		const password = "cluster-snapshot-secret"
		admin := clusterPQ(t, ctx, c.DSN(c.User, c.Password, "postgres"))
		clusterExec(t, ctx, admin,
			"CREATE ROLE cluster_snapshot_owner LOGIN PASSWORD 'cluster-snapshot-secret'",
			"CREATE DATABASE cluster_snapshot_app OWNER cluster_snapshot_owner")
		appDSN := c.DSN(owner, password, app)
		const lookup = "SELECT v FROM cluster_snapshot_payload"
		source := clusterWire(t, ctx, appDSN)
		serverWantCode(t, source.query(t, "CREATE TABLE cluster_snapshot_payload(v integer); INSERT INTO cluster_snapshot_payload VALUES (17)"), "")
		serverScalar(t, source, lookup, "17")
		sourcePID := clusterBackendPID(t, source)
		statDatabaseWireTerminate(t, source)
		clusterAwaitBackendRetired(t, ctx, c, admin, source, sourcePID)

		clusterExec(t, ctx, admin,
			"CREATE DATABASE cluster_snapshot_copy WITH TEMPLATE cluster_snapshot_app OWNER cluster_snapshot_owner",
			"ALTER DATABASE cluster_snapshot_copy WITH IS_TEMPLATE = true")
		var isTemplate bool
		if err := admin.QueryRowContext(ctx, "SELECT datistemplate FROM pg_database WHERE datname = $1", snap).Scan(&isTemplate); err != nil || !isTemplate {
			t.Fatalf("snapshot template flag = %v, %v; want true", isTemplate, err)
		}
		snapshot := clusterWire(t, ctx, c.DSN(owner, password, snap))
		serverScalar(t, snapshot, lookup, "17")
		appSession := clusterWire(t, ctx, appDSN)
		serverWantCode(t, appSession.query(t, "UPDATE cluster_snapshot_payload SET v = 99"), "")
		serverScalar(t, appSession, lookup, "99")
		serverScalar(t, snapshot, lookup, "17")

		pid := clusterBackendPID(t, snapshot)
		appPID := clusterBackendPID(t, appSession)
		// testcontainers Restore sends the one-argument, signal-only form.
		const terminate = `SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = '` + snap + `' AND pid <> pg_backend_pid()`
		var terminated bool
		if err := admin.QueryRowContext(ctx, terminate).Scan(&terminated); err != nil || !terminated {
			t.Fatalf("pg_terminate_backend(snapshot PID %d) = %v, %v", pid, terminated, err)
		}
		statDatabaseWireFatal(t, snapshot, "57P01", "terminating connection due to administrator command")
		clusterAwaitBackendRetired(t, ctx, c, admin, snapshot, pid)
		serverScalar(t, appSession, lookup, "99")

		clusterExec(t, ctx, admin, `DROP DATABASE IF EXISTS "`+app+`" with (FORCE)`)
		statDatabaseWireFatal(t, appSession, "57P01", "terminating connection due to administrator command")
		clusterAwaitBackendRetired(t, ctx, c, admin, appSession, appPID)
		clusterStartupFailure(t, ctx, appDSN, "3D000", `database "cluster_snapshot_app" does not exist`, "")
		clusterExec(t, ctx, admin, "CREATE DATABASE cluster_snapshot_app WITH TEMPLATE cluster_snapshot_copy OWNER cluster_snapshot_owner")
		restored := clusterPQ(t, ctx, appDSN)
		var value int
		if err := restored.QueryRowContext(ctx, lookup).Scan(&value); err != nil || value != 17 {
			t.Fatalf("lib/pq restored snapshot value = %d, %v; want 17", value, err)
		}
		var dbOwner string
		if err := restored.QueryRowContext(ctx, "SELECT pg_get_userbyid(datdba) FROM pg_database WHERE datname = current_database()").Scan(&dbOwner); err != nil || dbOwner != owner {
			t.Fatalf("restored database owner = %q, %v; want %q", dbOwner, err, owner)
		}
		clusterExec(t, ctx, admin, "ALTER DATABASE cluster_snapshot_copy WITH IS_TEMPLATE = false")
	})
}
