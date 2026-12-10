//go:build !noservertests

package reference_test

import (
	"database/sql"
	"fmt"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferencePostgresCommandRestart(t *testing.T) {
	const (
		owner     = "pgcmd_bootstrap"
		password  = "pgcmd-bootstrap-password"
		database  = "pgcmd_main"
		peer      = "pgcmd Peer"
		login     = "pgcmd_login"
		loginPass = "pgcmd-login-password"
		ignored   = "pgcmd_ignored"
	)
	fixture.RunServerPostgresCommand(t, fixture.PostgresCommandOptions{
		User: owner, Password: password, Database: database,
	}, func(t *testing.T, f *fixture.PostgresCommandFixture) {
		ctx := f.Ctx
		dsn := f.DSN(owner, password, database)
		clusterStartupFailure(t, ctx, f.DSN(owner, "not-the-bootstrap-password", database),
			"28P01", `password authentication failed for user "pgcmd_bootstrap"`, "")
		boot := clusterAuthConnect(t, ctx, dsn, "scram-sha-256")
		clusterAuthScalar(t, ctx, boot, `SELECT current_user::text || '/' || current_database()`, "pgcmd_bootstrap/pgcmd_main")
		admin := clusterPQ(t, ctx, dsn)
		clusterExec(t, ctx, admin,
			`DROP DATABASE postgres`,
			`CREATE TABLE pgcmd_rows (v integer)`, `INSERT INTO pgcmd_rows VALUES (7)`,
			`CREATE FOREIGN DATA WRAPPER pgcmd_wrapper`,
			`CREATE SERVER pgcmd_server FOREIGN DATA WRAPPER pgcmd_wrapper`,
			`CREATE FOREIGN TABLE pgcmd_foreign (v integer) SERVER pgcmd_server`,
			`CREATE ROLE pgcmd_group NOLOGIN`, `CREATE ROLE pgcmd_grantor LOGIN`,
			`CREATE ROLE pgcmd_login LOGIN PASSWORD 'pgcmd-login-password'`,
			`GRANT pgcmd_group TO pgcmd_grantor WITH ADMIN TRUE, INHERIT FALSE`,
			`GRANT pgcmd_group TO pgcmd_login WITH ADMIN TRUE, INHERIT FALSE, SET TRUE GRANTED BY pgcmd_grantor`,
			`CREATE DATABASE "pgcmd Peer" OWNER pgcmd_group IS_TEMPLATE true CONNECTION LIMIT 5`,
			`REVOKE CONNECT ON DATABASE "pgcmd Peer" FROM PUBLIC`,
			`GRANT CONNECT ON DATABASE "pgcmd Peer" TO pgcmd_login`,
			`ALTER ROLE ALL SET work_mem TO '5MB'`,
			`ALTER DATABASE "pgcmd Peer" SET work_mem TO '6MB'`,
			`ALTER ROLE pgcmd_login SET work_mem TO '7MB'`,
			`ALTER ROLE pgcmd_login IN DATABASE "pgcmd Peer" SET work_mem TO '8MB'`,
			`GRANT SET ON PARAMETER session_replication_role TO pgcmd_login`,
		)
		peerConn := clusterPQ(t, ctx, f.DSN(owner, password, peer))
		clusterExec(t, ctx, peerConn, `CREATE TABLE pgcmd_rows (v integer)`, `INSERT INTO pgcmd_rows VALUES (9)`)
		if err := peerConn.Close(); err != nil {
			t.Fatal(err)
		}
		clusterExec(t, ctx, admin, `ALTER DATABASE "pgcmd Peer" ALLOW_CONNECTIONS false`)

		postgresCommandFastStop(t, f, dsn)
		f.Restart(t, ignored, "must-not-replace-the-bootstrap-password", ignored)

		restored := clusterAuthConnect(t, ctx, dsn, "scram-sha-256")
		clusterAuthScalar(t, ctx, restored, `SELECT v FROM pgcmd_rows ORDER BY v`, "7")
		clusterAuthScalar(t, ctx, restored, `SELECT datname FROM pg_stat_activity WHERE pid=pg_backend_pid()`, database)
		clusterStartupFailure(t, ctx, f.DSN(owner, password, "postgres"),
			"3D000", `database "postgres" does not exist`, "")
		clusterAuthScalar(t, ctx, restored, `SELECT pg_get_userbyid(w.fdwowner)::text || '/' ||
pg_get_userbyid(s.srvowner)::text || '/' || pg_get_userbyid(c.relowner)::text
FROM pg_foreign_table f JOIN pg_class c ON c.oid=f.ftrelid
JOIN pg_foreign_server s ON s.oid=f.ftserver JOIN pg_foreign_data_wrapper w ON w.oid=s.srvfdw
WHERE c.relname='pgcmd_foreign' AND s.srvname='pgcmd_server' AND w.fdwname='pgcmd_wrapper'`, owner+"/"+owner+"/"+owner)
		clusterAuthScalar(t, ctx, restored, `SHOW work_mem`, "5MB")
		clusterAuthScalar(t, ctx, restored, `SELECT (NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname='pgcmd_ignored')
AND NOT EXISTS (SELECT 1 FROM pg_database WHERE datname='pgcmd_ignored'))::text`, "true")
		clusterStartupFailure(t, ctx, f.UnixDSN("pgcmd_group", "", database),
			"28000", `role "pgcmd_group" is not permitted to log in`, "")
		clusterStartupFailure(t, ctx, f.DSN(login, "not-the-role-password", database),
			"28P01", `password authentication failed for user "pgcmd_login"`, "")

		admin = clusterPQ(t, ctx, dsn)
		postgresCommandRestoredAuthority(t, f, admin, peer)
		clusterStartupFailure(t, ctx, f.DSN(owner, password, peer),
			"55000", `database "pgcmd Peer" is not currently accepting connections`, "")
		clusterExec(t, ctx, admin, `ALTER DATABASE "pgcmd Peer" ALLOW_CONNECTIONS true`)
		clusterStartupFailure(t, ctx, f.UnixDSN("pgcmd_grantor", "", peer),
			"42501", `permission denied for database "pgcmd Peer"`, "User does not have CONNECT privilege.")

		peerBoot := clusterAuthConnect(t, ctx, f.DSN(owner, password, peer), "scram-sha-256")
		clusterAuthScalar(t, ctx, peerBoot, `SELECT v FROM pgcmd_rows ORDER BY v`, "9")
		clusterAuthScalar(t, ctx, peerBoot, `SHOW work_mem`, "6MB")
		mainLogin := clusterAuthConnect(t, ctx, f.DSN(login, loginPass, database), "scram-sha-256")
		clusterAuthScalar(t, ctx, mainLogin, `SHOW work_mem`, "7MB")
		peerLogin := clusterAuthConnect(t, ctx, f.DSN(login, loginPass, peer), "scram-sha-256")
		clusterAuthScalar(t, ctx, peerLogin, `SHOW work_mem`, "8MB")
		clusterAuthExec(t, ctx, peerLogin, `SET work_mem = '13MB'`)
		clusterAuthScalar(t, ctx, peerLogin, `SHOW work_mem`, "13MB")
		clusterAuthExec(t, ctx, peerLogin, `RESET work_mem`)
		clusterAuthScalar(t, ctx, peerLogin, `SHOW work_mem`, "8MB")
		clusterAuthExec(t, ctx, peerLogin, `SET session_replication_role = 'replica'`)
		clusterAuthScalar(t, ctx, peerLogin, `SHOW session_replication_role`, "replica")
		clusterAuthExec(t, ctx, peerLogin, `RESET session_replication_role; SET ROLE pgcmd_group`)
		clusterAuthScalar(t, ctx, peerLogin, `SELECT current_user`, "pgcmd_group")
		clusterExec(t, ctx, admin,
			`CREATE ROLE postgres SUPERUSER`,
			`ALTER FOREIGN DATA WRAPPER pgcmd_wrapper OWNER TO postgres`,
			`ALTER FOREIGN TABLE pgcmd_foreign OWNER TO postgres`,
		)
		f.Reload(t, fmt.Sprintf("port = %d\ndefault_transaction_read_only = on\n", f.Port), "")
		f.Stop(t)
		f.Restart(t, ignored, "must-not-replace-the-bootstrap-password", ignored)

		readOnly := clusterAuthConnect(t, ctx, dsn, "scram-sha-256")
		clusterAuthScalar(t, ctx, readOnly, `SHOW default_transaction_read_only`, "on")
		clusterAuthScalar(t, ctx, readOnly, `SELECT v FROM pgcmd_rows ORDER BY v`, "7")
		clusterAuthScalar(t, ctx, readOnly, `SELECT pg_get_userbyid(w.fdwowner)::text || '/' ||
pg_get_userbyid(s.srvowner)::text || '/' || pg_get_userbyid(c.relowner)::text
FROM pg_foreign_table f JOIN pg_class c ON c.oid=f.ftrelid
JOIN pg_foreign_server s ON s.oid=f.ftserver JOIN pg_foreign_data_wrapper w ON w.oid=s.srvfdw
WHERE c.relname='pgcmd_foreign' AND s.srvname='pgcmd_server' AND w.fdwname='pgcmd_wrapper'`, "postgres/"+owner+"/postgres")
		_, err := readOnly.Exec(ctx, `INSERT INTO pgcmd_rows VALUES (99)`).ReadAll()
		fixture.AssertDiagnostic(t, err, &fixture.Diagnostic{
			Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "25006",
			Message: "cannot execute INSERT in a read-only transaction",
		})
		f.Stop(t)
	})
}

func TestReferencePostgresCommandBootstrapEnvironment(t *testing.T) {
	t.Setenv("STUNTGRES_BOOTSTRAP_DATABASE", "unexpected_fixture_database")
	fixture.RunServerPostgresCommand(t, fixture.PostgresCommandOptions{
		User: fixture.ServerUser, Password: fixture.ServerPassword, Database: fixture.ServerDatabase,
		Config: "default_transaction_read_only = on\n",
	}, func(t *testing.T, f *fixture.PostgresCommandFixture) {
		conn := clusterAuthConnect(t, f.Ctx, f.DSN(f.User, f.Password, f.Database), "scram-sha-256")
		clusterAuthScalar(t, f.Ctx, conn, `SELECT current_database()`, f.Database)
		clusterAuthScalar(t, f.Ctx, conn, `SHOW default_transaction_read_only`, "on")
		f.Stop(t)
	})
}

func postgresCommandRestoredAuthority(t *testing.T, f *fixture.PostgresCommandFixture, conn *sql.Conn, peer string) {
	t.Helper()
	var owner string
	var template, connects bool
	var limit int
	if err := conn.QueryRowContext(f.Ctx, `SELECT pg_get_userbyid(datdba),datistemplate,datallowconn,datconnlimit
FROM pg_database WHERE datname=$1`, peer).Scan(&owner, &template, &connects, &limit); err != nil || owner != "pgcmd_group" || !template || connects || limit != 5 {
		t.Fatalf("restored database = (%q, %t, %t, %d), %v; want (pgcmd_group, true, false, 5)", owner, template, connects, limit, err)
	}
	var grantor string
	var admin, inherit, set bool
	if err := conn.QueryRowContext(f.Ctx, `SELECT pg_get_userbyid(grantor),admin_option,inherit_option,set_option
FROM pg_auth_members WHERE roleid='pgcmd_group'::regrole AND member='pgcmd_login'::regrole`).Scan(&grantor, &admin, &inherit, &set); err != nil || grantor != "pgcmd_grantor" || !admin || inherit || !set {
		t.Fatalf("restored membership = (%q, %t, %t, %t), %v; want (pgcmd_grantor, true, false, true)", grantor, admin, inherit, set, err)
	}
}
