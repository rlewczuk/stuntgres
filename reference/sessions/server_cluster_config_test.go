//go:build !noservertests

package reference_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"stuntgres/reference/fixture"
)

func TestReferenceServerClusterBootstrapSettings(t *testing.T) {
	const owner, password, database = "cluster_init_owner", "cluster-init-secret", "cluster_init_app"
	clusterCase(t, fixture.ServerClusterOptions{
		User: owner, Password: password, Database: database, Socket: true,
		Settings: []string{
			"port=5432", "max_connections=3", "max_connections=37", "shared_buffers=16MB", "work_mem=6MB", "work_mem=7MB",
			"fsync=off", "cluster.test_tag=alpha=beta",
		},
	}, func(t *testing.T, ctx context.Context, c *fixture.ServerCluster) {
		clusterStartupFailure(t, ctx, c.DSN(owner, "wrong-password", database), "28P01", `password authentication failed for user "cluster_init_owner"`, "")
		app := clusterPQ(t, ctx, c.DSN(owner, password, database))
		var user, selected string
		if err := app.QueryRowContext(ctx, "SELECT current_user, current_database()").Scan(&user, &selected); err != nil || user != owner || selected != database {
			t.Fatalf("bootstrap login = (%q, %q), %v; want (%q, %q)", user, selected, err, owner, database)
		}
		var oid int
		var super, login bool
		if err := app.QueryRowContext(ctx, "SELECT oid, rolsuper, rolcanlogin FROM pg_roles WHERE rolname = current_user").Scan(&oid, &super, &login); err != nil || oid != 10 || !super || !login {
			t.Fatalf("bootstrap role = (%d, %v, %v), %v; want (10, true, true)", oid, super, login, err)
		}
		var absent bool
		if err := app.QueryRowContext(ctx, "SELECT NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'postgres')").Scan(&absent); err != nil || !absent {
			t.Fatalf("legacy postgres role absent = %v, %v", absent, err)
		}
		for _, name := range []string{database, "postgres"} {
			var got string
			if err := app.QueryRowContext(ctx, "SELECT pg_get_userbyid(datdba) FROM pg_database WHERE datname = $1", name).Scan(&got); err != nil || got != owner {
				t.Fatalf("database %s owner = %q, %v; want %q", name, got, err, owner)
			}
		}

		listen := "127.0.0.1"
		if c.PG {
			// The published oracle port must reach its container bridge.
			listen = "*"
		}
		for _, want := range []struct{ name, show, setting, unit string }{
			{"port", "5432", "5432", ""},
			{"listen_addresses", listen, listen, ""},
			{"unix_socket_directories", c.SocketDir, c.SocketDir, ""},
			{"max_connections", "37", "37", ""},
			{"shared_buffers", "16MB", "2048", "8kB"},
			{"work_mem", "7MB", "7168", "kB"},
			{"fsync", "off", "off", ""},
		} {
			var show, value, reset, unit, source string
			if err := app.QueryRowContext(ctx, "SHOW "+want.name).Scan(&show); err != nil || show != want.show {
				t.Fatalf("SHOW %s = %q, %v; want %q", want.name, show, err, want.show)
			}
			if err := app.QueryRowContext(ctx, "SELECT setting, reset_val, coalesce(unit, ''), source FROM pg_settings WHERE name = $1", want.name).Scan(&value, &reset, &unit, &source); err != nil || value != want.setting || reset != want.setting || unit != want.unit || source != "command line" {
				t.Fatalf("pg_settings %s = (%q, %q, %q, %q), %v; want (%q, %q, %q, command line)", want.name, value, reset, unit, source, err, want.setting, want.setting, want.unit)
			}
		}
		clusterExec(t, ctx, app, "SET work_mem = '9MB'")
		var got string
		if err := app.QueryRowContext(ctx, "SHOW work_mem").Scan(&got); err != nil || got != "9MB" {
			t.Fatalf("work_mem after SET = %q, %v; want 9MB", got, err)
		}
		peer := clusterWire(t, ctx, c.DSN(owner, password, "postgres"))
		serverScalar(t, peer, "SHOW work_mem", "7MB")
		serverScalar(t, peer, "SHOW max_connections", "37")
		serverScalar(t, peer, "SHOW cluster.test_tag", "alpha=beta")
		serverScalar(t, peer, "SELECT count(*) FROM pg_settings WHERE name = 'cluster.test_tag'", "0")
		clusterExec(t, ctx, app, "RESET work_mem")
		if err := app.QueryRowContext(ctx, "SHOW work_mem").Scan(&got); err != nil || got != "7MB" {
			t.Fatalf("work_mem after RESET = %q, %v; want 7MB", got, err)
		}
		clusterStartupOptions(t, ctx, c, app)
	})
}

func clusterOptionsDSN(t *testing.T, dsn, options string) string {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	params := u.Query()
	params.Set("options", options)
	u.RawQuery = strings.ReplaceAll(params.Encode(), "+", "%20")
	return u.String()
}

func clusterStartupOptions(t *testing.T, ctx context.Context, c *fixture.ServerCluster, admin *sql.Conn) {
	t.Helper()
	const role, password, initialRole = "cluster_options_login", "cluster-options-secret", "cluster_options_target"
	clusterExec(t, ctx, admin,
		"CREATE ROLE cluster_options_login LOGIN CONNECTION LIMIT 2 PASSWORD 'cluster-options-secret'",
		"CREATE ROLE "+initialRole)
	dsn := c.DSN(role, password, c.Database)
	const replica = "-c session_replication_role=replica"
	roleDSN := clusterOptionsDSN(t, dsn, "-c role="+initialRole)
	clusterStartupFailure(t, ctx, clusterOptionsDSN(t, dsn, replica), "42501", `permission denied to set parameter "session_replication_role"`, "")
	clusterStartupFailure(t, ctx, roleDSN, "42501", `permission denied to set role "cluster_options_target"`, "")
	clusterExec(t, ctx, admin,
		"GRANT SET ON PARAMETER session_replication_role TO "+role,
		"GRANT "+initialRole+" TO "+role)

	// Both accepted borrowers stay on separate physical connections to this
	// two-slot login; a reservation leaked by either denial prevents admission.
	client := clusterPQ(t, ctx, clusterOptionsDSN(t, dsn, replica+" -c cluster.test_tag=client"))
	peer := clusterPQ(t, ctx, roleDSN)
	clusterStartupFailure(t, ctx, dsn, "53300", `too many connections for role "cluster_options_login"`, "")
	require := func(conn *sql.Conn, query, want string) {
		t.Helper()
		var got string
		if err := conn.QueryRowContext(ctx, query).Scan(&got); err != nil || got != want {
			t.Fatalf("%s = %q, %v; want %q", query, got, err, want)
		}
	}
	require(client, "SHOW session_replication_role", "replica")
	const showTag = "SHOW cluster.test_tag"
	require(client, showTag, "client")
	clusterExec(t, ctx, client, "SET cluster.test_tag = 'session'")
	require(client, showTag, "session")
	require(peer, showTag, "alpha=beta")
	require(peer, "SHOW session_replication_role", "origin")
	const identity = "SELECT current_user::text || '/' || session_user::text"
	require(peer, identity, initialRole+"/"+role)
	clusterExec(t, ctx, peer, "SET ROLE NONE")
	require(peer, identity, role+"/"+role)
	clusterExec(t, ctx, peer, "RESET ROLE")
	require(peer, identity, initialRole+"/"+role)
	clusterExec(t, ctx, client, "RESET cluster.test_tag")
	require(client, showTag, "client")
	require(client, "SELECT count(*) FROM pg_settings WHERE name = 'cluster.test_tag'", "0")
}

func TestReferenceServerClusterDeferredStartupOptions(t *testing.T) {
	const parameter = "pgcrypto.builtin_crypto_enabled"
	clusterCase(t, fixture.ServerClusterOptions{Settings: []string{parameter + "=on"}}, func(t *testing.T, ctx context.Context, c *fixture.ServerCluster) {
		const role, password = "cluster_crypto_login", "cluster-crypto-secret"
		admin := clusterPQ(t, ctx, c.DSN(c.User, c.Password, c.Database))
		clusterExec(t, ctx, admin, "CREATE EXTENSION pgcrypto", "CREATE ROLE cluster_crypto_login LOGIN PASSWORD 'cluster-crypto-secret'")
		dsn := clusterOptionsDSN(t, c.DSN(role, password, c.Database), "-c "+parameter+"=off")

		check := func(wantPolicy string, wantNotices ...fixture.Diagnostic) {
			t.Helper()
			config, err := pgx.ParseConfig(dsn)
			if err != nil {
				t.Fatal(err)
			}
			var notices []fixture.Diagnostic
			config.OnNotice = func(_ *pgconn.PgConn, n *pgconn.Notice) {
				notices = append(notices, fixture.ExtractDiagnostic(t, (*pgconn.PgError)(n)))
			}
			conn, err := pgx.ConnectConfig(ctx, config)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close(ctx)
			var registered int
			if err := conn.QueryRow(ctx, "SELECT count(*) FROM pg_settings WHERE name = $1", parameter).Scan(&registered); err != nil || registered != 0 {
				t.Fatalf("pgcrypto settings before first use = %d, %v; want no registered setting", registered, err)
			}
			var value string
			if err := conn.QueryRow(ctx, "SHOW "+parameter).Scan(&value); err != nil || value != "off" || len(notices) != 0 {
				t.Fatalf("startup placeholder = %q, %v with notices %+v; want off and no notices", value, err, notices)
			}

			// A benign pgcrypto call registers the privileged parameter in this
			// same login. Promotion must still honor the original client's ACL.
			const digest = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
			if err := conn.QueryRow(ctx, "SELECT encode(digest('abc','sha256'), 'hex')").Scan(&value); err != nil || value != digest {
				t.Fatalf("digest = %q, %v; want %q", value, err, digest)
			}
			if !slices.Equal(notices, wantNotices) {
				t.Fatalf("pgcrypto promotion notices = %+v; want %+v", notices, wantNotices)
			}
			if err := conn.QueryRow(ctx, "SHOW "+parameter).Scan(&value); err != nil || value != wantPolicy {
				t.Fatalf("promoted crypto policy = %q, %v; want %q", value, err, wantPolicy)
			}
			err = conn.QueryRow(ctx, "SELECT crypt('foox', 'NB')").Scan(&value)
			if wantPolicy == "off" {
				fixture.AssertDiagnostic(t, err, &fixture.Diagnostic{
					Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "XX000", Message: "use of built-in crypto functions is disabled",
				})
				for _, step := range []struct{ query, want string }{
					{"SET " + parameter + " = 'on'", "on"},
					{"RESET " + parameter, "off"},
				} {
					if _, err := conn.Exec(ctx, step.query); err != nil {
						t.Fatalf("%s: %v", step.query, err)
					}
					if err := conn.QueryRow(ctx, "SHOW "+parameter).Scan(&value); err != nil || value != step.want {
						t.Fatalf("crypto policy after %s = %q, %v; want %q", step.query, value, err, step.want)
					}
				}
			} else if err != nil || value != "NB53EGGqrrb5E" {
				t.Fatalf("crypt = %q, %v; want NB53EGGqrrb5E", value, err)
			}
		}
		check("on", fixture.Diagnostic{
			Severity: "WARNING", SeverityUnlocalized: "WARNING", Code: "42501",
			Message: `permission denied to set parameter "pgcrypto.builtin_crypto_enabled"`,
		})
		clusterExec(t, ctx, admin, "GRANT SET ON PARAMETER "+parameter+" TO "+role)
		check("off")
	})
}

func clusterRunRejectedCLI(t *testing.T, flags ...string) (string, error) {
	t.Helper()
	dir, err := os.MkdirTemp("", "stunt-cl-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	args := []string{"serve", "--cluster", "--bootstrap-password", "cluster-control-secret", "--listen=", "--socket-dir", dir, "-p", filepath.Join(dir, "cluster.pid")}
	out, runErr := fixture.RunServerCLI(t, append(args, flags...)...)
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 0 || strings.Contains(out, "server started") {
		t.Fatalf("rejected startup left listener/PID artifacts or announced readiness: files=%v error=%v output=%s", files, err, out)
	}
	return out, runErr
}

func clusterRequireCLIError(t *testing.T, output string, err error, message string) {
	t.Helper()
	if err == nil || !strings.Contains(output, message) {
		t.Fatalf("process startup: %v, %s; want rejection %q", err, output, message)
	}
}

func TestReferenceServerClusterStartupSettingsErrors(t *testing.T) {
	check := func(t *testing.T, run func(*testing.T, string) (string, error)) {
		for _, tc := range []struct{ setting, message string }{
			{"foo=bar", `unrecognized configuration parameter "foo"`},
			{"max_connections=abc", `invalid value for parameter "max_connections": "abc"`},
			{"max_connections=3", `"superuser_reserved_connections" (3) plus "reserved_connections" (0) must be less than "max_connections" (3)`},
		} {
			out, err := run(t, tc.setting)
			clusterRequireCLIError(t, out, err, tc.message)
		}
	}
	if *fixture.Mode {
		t.Run("postgres", func(t *testing.T) {
			check(t, func(t *testing.T, setting string) (string, error) {
				// Full startup checks combinations after the -C early-exit path.
				return fixture.RunPostgresClusterCLI(t, "-c", setting)
			})
		})
	}
	t.Run("server", func(t *testing.T) {
		check(t, func(t *testing.T, setting string) (string, error) {
			return clusterRunRejectedCLI(t, "-c", setting)
		})
	})
}

// Native dump/restore has no PostgreSQL startup analogue.
func TestReferenceServerClusterRejectsPersistence(t *testing.T) {
	for _, name := range []string{"dump", "restore"} {
		t.Run(name, func(t *testing.T) {
			flags := []string{"-r"}
			if name == "dump" {
				flags = []string{"-d", t.TempDir()}
			}
			out, err := clusterRunRejectedCLI(t, flags...)
			clusterRequireCLIError(t, out, err, "cluster mode does not support dump or restore")
		})
	}
}

func TestReferenceServerClusterDualQueryLog(t *testing.T) {
	clusterCase(t, fixture.ServerClusterOptions{Reference: true}, func(t *testing.T, ctx context.Context, c *fixture.ServerCluster) {
		const database = "cluster_dual_created"
		const create = "CREATE DATABASE " + database
		const lookup = "SELECT v + 0 AS value FROM cluster_dual_data"
		admin := clusterWire(t, ctx, c.DSN(c.User, c.Password, "postgres"))
		created := admin.query(t, create)
		serverWantTags(t, created, "CZ")
		serverWantCode(t, admin.query(t, "CREATE TABLE cluster_dual_data(v integer); INSERT INTO cluster_dual_data VALUES (13)"), "")
		maintenance := admin.query(t, lookup)
		serverWantTags(t, maintenance, "TDCZ")
		serverWantRaw(t, maintenance, [][][]byte{{[]byte("13")}})
		statDatabaseWireTerminate(t, admin)
		app := clusterWire(t, ctx, c.DSN(c.User, c.Password, database))
		serverWantCode(t, app.query(t, "CREATE TABLE cluster_dual_data(v integer); INSERT INTO cluster_dual_data VALUES (41)"), "")
		matching := app.query(t, lookup)
		serverWantTags(t, matching, "TDCZ")
		serverWantRaw(t, matching, [][][]byte{{[]byte("41")}})
		if c.PG {
			statDatabaseWireTerminate(t, app)
			return
		}

		// The mirror is reachable in the dynamically created database, not just
		// the database named in --reference-cluster. Change only the mirror.
		refURL, err := url.Parse(c.ReferenceDSN)
		if err != nil || refURL.Host == "" {
			t.Fatalf("invalid cluster reference endpoint: %v", err)
		}
		refURL.Path, refURL.RawPath = "/"+database, ""
		refPassword, _ := refURL.User.Password()
		ref := clusterPQ(t, ctx, refURL.String())
		var refValue int
		if err := ref.QueryRowContext(ctx, lookup).Scan(&refValue); err != nil || refValue != 41 {
			t.Fatalf("mirror's new database value = %d, %v; want 41", refValue, err)
		}
		clusterExec(t, ctx, ref, "UPDATE cluster_dual_data SET v = 83")
		different := app.query(t, lookup)
		serverWantTags(t, different, "TDCZ")
		serverWantRaw(t, different, [][][]byte{{[]byte("41")}})
		statDatabaseWireTerminate(t, app)
		c.Stop(t)

		var createCount, maintenanceCount int
		var lookupRecords []map[string]any
		for _, record := range serverLogRecords(t, filepath.Join(c.Logdir, "query.log")) {
			logged := fmt.Sprint(record)
			if strings.Contains(logged, c.Password) || refPassword != "" && strings.Contains(logged, refPassword) {
				t.Fatal("cluster query.log leaked credentials")
			}
			switch record["query"] {
			case create:
				createCount++
				if record["database"] != "postgres" {
					t.Fatalf("CREATE DATABASE logged against %v; want postgres", record["database"])
				}
				serverWantDualRecord(t, 0, record, serverDualCycle{frontend: "Q", query: create, frames: created, refTags: "CZ"})
			case lookup:
				switch record["database"] {
				case "postgres":
					maintenanceCount++
					serverWantDualRecord(t, 0, record, serverDualCycle{frontend: "Q", query: lookup, frames: maintenance, refTags: "TDCZ"})
					continue
				case database:
				default:
					t.Fatalf("lookup logged against unexpected database %v", record["database"])
				}
				lookupRecords = append(lookupRecords, record)
			}
		}
		if createCount != 1 || maintenanceCount != 1 || len(lookupRecords) != 2 {
			t.Fatalf("query.log: %d CREATE, %d maintenance lookups, %d application lookups; want 1, 1, 2", createCount, maintenanceCount, len(lookupRecords))
		}
		serverWantDualRecord(t, 0, lookupRecords[0], serverDualCycle{frontend: "Q", query: lookup, frames: matching, refTags: "TDCZ"})
		serverWantDualRecord(t, 1, lookupRecords[1], serverDualCycle{
			frontend: "Q", query: lookup, frames: different, refTags: "TDCZ",
			diff: []string{`#1 DataRow values[0]: stuntgres "41", reference "83"`},
		})
	})
}
