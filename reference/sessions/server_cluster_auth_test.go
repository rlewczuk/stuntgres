//go:build !noservertests

package reference_test

import (
	"context"
	"crypto/md5" // PostgreSQL's legacy verifier format, not a fixture secret store.
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/lib/pq"
	"stuntgres/reference/fixture"
)

const clusterAuthSecret = "cluster-auth-password"

func TestReferenceServerClusterAuth(t *testing.T) {
	const iterations = 8192
	for _, method := range []string{"scram-sha-256", "md5", "password"} {
		t.Run(method, func(t *testing.T) {
			opts := fixture.ServerClusterOptions{HBA: []string{
				"host all all 192.0.2.0/24 trust", // Nonmatching address must not bypass authentication.
				"host all all all " + method,
				"host all all all trust", // Authentication failure must not try this rule.
			}}
			if method == "scram-sha-256" {
				opts.Settings = []string{"scram_iterations=" + strconv.Itoa(iterations)}
			}
			fixture.RunServerCluster(t, opts, func(t *testing.T, c *fixture.ServerCluster) {
				admin := clusterAuthConnect(t, c.Ctx, c.DSN(c.User, c.Password, c.Database), "")
				digest := md5.Sum([]byte(clusterAuthSecret + "cluster_auth_md5"))
				clusterAuthExec(t, c.Ctx, admin, fmt.Sprintf("CREATE ROLE cluster_auth_md5 LOGIN PASSWORD 'md5%x';\n", digest)+`
SET password_encryption = 'scram-sha-256';
CREATE ROLE cluster_auth_on LOGIN PASSWORD 'cluster-auth-password';
CREATE ROLE cluster_auth_off NOLOGIN PASSWORD 'cluster-auth-password';
CREATE ROLE cluster_auth_expired LOGIN PASSWORD 'cluster-auth-password' VALID UNTIL '2000-01-01 00:00:00+00';
CREATE ROLE cluster_auth_future LOGIN PASSWORD 'cluster-auth-password' VALID UNTIL '2999-01-01 00:00:00+00';
CREATE ROLE cluster_auth_empty LOGIN PASSWORD NULL`)

				// These expectations reflect actual R messages: SASL=10, MD5=5,
				// and cleartext=3, not the method written in the HBA rule.
				scramMechanism := "scram-sha-256"
				if method == "password" {
					scramMechanism = "password"
				}
				for _, role := range []string{"cluster_auth_on", "cluster_auth_future"} {
					login := clusterAuthConnect(t, c.Ctx, c.DSN(role, clusterAuthSecret, c.Database), scramMechanism)
					clusterAuthScalar(t, c.Ctx, login, "SELECT session_user", role)
				}
				if method == "scram-sha-256" {
					clusterAuthPasswordRejected(t, c, "cluster_auth_md5", clusterAuthSecret, scramMechanism)
				} else {
					login := clusterAuthConnect(t, c.Ctx, c.DSN("cluster_auth_md5", clusterAuthSecret, c.Database), method)
					clusterAuthScalar(t, c.Ctx, login, "SELECT session_user", "cluster_auth_md5")
					clusterAuthPasswordRejected(t, c, "cluster_auth_md5", "wrong-password", method)
				}

				clusterAuthPasswordRejected(t, c, "cluster_auth_on", "wrong-password", scramMechanism)
				clusterAuthPasswordRejected(t, c, "cluster_auth_off", "wrong-password", scramMechanism)
				for _, role := range []string{"cluster_auth_expired", "cluster_auth_empty", "cluster_auth_unknown"} {
					clusterAuthPasswordRejected(t, c, role, clusterAuthSecret, scramMechanism)
				}
				clusterAuthRejected(t, c.Ctx, c.DSN("cluster_auth_off", clusterAuthSecret, c.Database), "28000", `role "cluster_auth_off" is not permitted to log in`)
				if method == "scram-sha-256" {
					t.Run("iterations", func(t *testing.T) {
						clusterSCRAMIterations(t, c, iterations)
					})
				}
			})
		})
	}
	t.Run("no_hba", clusterNoHBARule)
}

func TestReferenceServerClusterSocket(t *testing.T) {
	t.Run("trust", clusterUnixTransport)
	t.Run("permissions", clusterUnixSocketPermissions)
	t.Run("peer", clusterUnixPeer)
	t.Run("native_unix_only_daemon", clusterUnixOnlyDaemon)
}

func clusterUnixTransport(t *testing.T) {
	fixture.RunServerCluster(t, fixture.ServerClusterOptions{Socket: true, HBA: []string{
		"local all all trust",
		"host all all all scram-sha-256",
	}}, func(t *testing.T, c *fixture.ServerCluster) {
		socket := c.SocketPath()
		clusterSocketFile(t, socket, os.ModeSocket)
		clusterSocketFile(t, socket+".lock", 0)

		t.Run("shared_data", func(t *testing.T) {
			tcp := clusterAuthConnect(t, c.Ctx, c.DSN(c.User, c.Password, c.Database), "scram-sha-256")
			unix := clusterAuthConnect(t, c.Ctx, c.UnixDSN(c.User, "ignored-password", c.Database), "none")
			clusterAuthExec(t, c.Ctx, tcp, `CREATE TABLE cluster_socket_data (v integer);
INSERT INTO cluster_socket_data VALUES (7);
CREATE ROLE cluster_trust_empty LOGIN PASSWORD NULL;
CREATE ROLE cluster_trust_expired LOGIN PASSWORD 'cluster-auth-password' VALID UNTIL '2000-01-01 00:00:00+00';
CREATE ROLE cluster_trust_off NOLOGIN`)
			clusterAuthScalar(t, c.Ctx, unix, "SELECT v FROM cluster_socket_data", "7")
			clusterAuthExec(t, c.Ctx, unix, "INSERT INTO cluster_socket_data VALUES (9)")
			clusterAuthScalar(t, c.Ctx, tcp, "SELECT sum(v) FROM cluster_socket_data", "16")
			clusterAuthScalar(t, c.Ctx, unix, `SELECT (inet_client_addr() IS NULL AND inet_client_port() IS NULL
AND inet_server_addr() IS NULL AND inet_server_port() IS NULL)::text`, "true")
		})
		t.Run("trust", func(t *testing.T) {
			for _, role := range []string{"cluster_trust_empty", "cluster_trust_expired"} {
				unix := clusterAuthConnect(t, c.Ctx, c.UnixDSN(role, "", c.Database), "none")
				clusterAuthScalar(t, c.Ctx, unix, "SELECT session_user", role)
			}
			clusterAuthRejected(t, c.Ctx, c.UnixDSN("cluster_trust_off", "", c.Database), "28000", `role "cluster_trust_off" is not permitted to log in`)
			clusterAuthRejected(t, c.Ctx, c.UnixDSN("cluster_trust_unknown", "", c.Database), "28000", `role "cluster_trust_unknown" does not exist`)
		})

		c.Stop(t)
		clusterPathsGone(t, socket, socket+".lock")
	})
}

func clusterUnixSocketPermissions(t *testing.T) {
	fixture.RunServerCluster(t, fixture.ServerClusterOptions{
		Socket: true, Settings: []string{"unix_socket_permissions=0700"},
	}, func(t *testing.T, c *fixture.ServerCluster) {
		if got := clusterSocketFile(t, c.SocketPath(), os.ModeSocket).Perm(); got != 0o700 {
			t.Fatalf("actual Unix socket mode: got %04o want 0700", got)
		}
		admin := clusterAuthConnect(t, c.Ctx, c.DSN(c.User, c.Password, c.Database), "scram-sha-256")
		clusterAuthScalar(t, c.Ctx, admin, "SHOW unix_socket_permissions", "0700")
	})
}

func clusterNoHBARule(t *testing.T) {
	fixture.RunServerCluster(t, fixture.ServerClusterOptions{Socket: true, HBA: []string{
		"host all all all scram-sha-256",
	}}, func(t *testing.T, c *fixture.ServerCluster) {
		admin := clusterAuthConnect(t, c.Ctx, c.DSN(c.User, c.Password, c.Database), "scram-sha-256")
		clusterAuthScalar(t, c.Ctx, admin, "SELECT current_database()", c.Database)
		clusterAuthRejected(t, c.Ctx, c.UnixDSN(c.User, c.Password, c.Database), "28000",
			fmt.Sprintf("no pg_hba.conf entry for host \"[local]\", user %q, database %q, no encryption", c.User, c.Database))
	})
}

func clusterUnixPeer(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("SO_PEERCRED is a Linux transport contract")
	}
	fixture.RunServerCluster(t, fixture.ServerClusterOptions{Socket: true, HBA: []string{
		"local all all peer",
		"host all all all scram-sha-256",
	}}, func(t *testing.T, c *fixture.ServerCluster) {
		admin := clusterAuthConnect(t, c.Ctx, c.DSN(c.User, c.Password, c.Database), "scram-sha-256")
		role := c.PeerRole(t)
		if role != c.User {
			clusterAuthExec(t, c.Ctx, admin, "CREATE ROLE "+pq.QuoteIdentifier(role)+" LOGIN")
		}
		unix := clusterAuthConnect(t, c.Ctx, c.UnixDSN(role, "", c.Database), "none")
		clusterAuthScalar(t, c.Ctx, unix, "SELECT session_user", role)

		const other = "cluster_peer_mismatch"
		clusterAuthExec(t, c.Ctx, admin, "CREATE ROLE "+other+" LOGIN PASSWORD 'cluster-auth-password'")
		matchedTCP := clusterAuthConnect(t, c.Ctx, c.DSN(other, clusterAuthSecret, c.Database), "scram-sha-256")
		clusterAuthScalar(t, c.Ctx, matchedTCP, "SELECT session_user", other)
		clusterAuthRejected(t, c.Ctx, c.UnixDSN(other, clusterAuthSecret, c.Database), "28000", `Peer authentication failed for user "cluster_peer_mismatch"`)
	})
}

func clusterUnixOnlyDaemon(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("daemon PID control is Linux-only")
	}
	// Reserve the same port on loopback. A Unix-only daemon must start
	// even though a TCP bind for its configured port would fail.
	tcp, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	port := strconv.Itoa(tcp.Addr().(*net.TCPAddr).Port)
	socketDir := fixture.ServerSocketDir(t)
	socket := filepath.Join(socketDir, ".s.PGSQL."+port)
	pidFile := filepath.Join(t.TempDir(), "server.pid")
	const user, database = "cluster_daemon_admin", "cluster_daemon_app"

	stop := func() (string, error) { return fixture.RunServerCLI(t, "stop", "-p", pidFile) }
	t.Cleanup(func() {
		if _, err := os.Lstat(pidFile); errors.Is(err, os.ErrNotExist) {
			return
		}
		if out, err := stop(); err != nil {
			t.Errorf("daemon cleanup: %v\n%s", err, out)
		}
	})
	out, err := fixture.RunServerCLI(t, "start", "--cluster", "--listen=", "-c", "unix_socket_directories="+socketDir,
		"--bootstrap-user", user, "--bootstrap-password", clusterAuthSecret, "--bootstrap-database", database,
		"--hba", "local all all scram-sha-256", "-c", "port="+port, "-c", "fsync=off", "-p", pidFile)
	if err != nil {
		t.Fatalf("Unix-only daemon readiness: %v\n%s", err, out)
	}
	clusterSocketFile(t, pidFile, 0)
	clusterSocketFile(t, socket, os.ModeSocket)
	clusterSocketFile(t, socket+".lock", 0)

	t.Run("sql", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), fixture.ScenarioBudget)
		t.Cleanup(cancel)
		dsn := url.URL{Scheme: "postgres", User: url.UserPassword(user, clusterAuthSecret), Path: "/" + database,
			RawQuery: url.Values{"host": {socketDir}, "port": {port}, "sslmode": {"disable"}}.Encode()}
		conn := clusterAuthConnect(t, ctx, dsn.String(), "scram-sha-256")
		clusterAuthScalar(t, ctx, conn, "SELECT current_user::text || '/' || current_database()", user+"/"+database)
		clusterAuthScalar(t, ctx, conn, "SHOW port", port)
		clusterAuthScalar(t, ctx, conn, "SHOW listen_addresses", "")
		clusterAuthScalar(t, ctx, conn, "SHOW unix_socket_directories", socketDir)
		clusterAuthScalar(t, ctx, conn, "SELECT setting || '/' || source FROM pg_settings WHERE name='fsync'", "off/command line")
	})

	if out, err := stop(); err != nil {
		t.Fatalf("Unix-only daemon stop: %v\n%s", err, out)
	}
	clusterPathsGone(t, pidFile, socket, socket+".lock")
}

func clusterSCRAMIterations(t *testing.T, c *fixture.ServerCluster, want int) {
	t.Helper()
	for _, tc := range []struct {
		role    string
		unknown bool
	}{
		{role: "cluster_auth_on"},
		{role: "cluster_auth_unknown", unknown: true},
	} {
		conn, count, err := fixture.ConnectObservedSCRAMIterations(c.Ctx, c.DSN(tc.role, clusterAuthSecret, c.Database))
		if conn != nil {
			if err := conn.Close(c.Ctx); err != nil {
				t.Error(err)
			}
		}
		if tc.unknown {
			fixture.AssertDiagnostic(t, err, &fixture.Diagnostic{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: "28P01",
				Message: fmt.Sprintf("password authentication failed for user %q", tc.role)})
		} else if err != nil {
			t.Fatal(err)
		}
		if count != want {
			t.Errorf("SCRAM server-first iteration count for %q: got %d want %d", tc.role, count, want)
		}
	}
}

func clusterAuthConnect(t *testing.T, ctx context.Context, dsn, wantMechanism string) *pgconn.PgConn {
	t.Helper()
	conn, mechanism, err := fixture.ConnectObservedAuthentication(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), fixture.Liveness)
		defer cancel()
		if err := conn.Close(closeCtx); err != nil {
			t.Error(err)
		}
	})
	if wantMechanism != "" && mechanism != wantMechanism {
		t.Fatalf("wire authentication mechanism: got %q, want %q", mechanism, wantMechanism)
	}
	return conn
}

func clusterAuthPasswordRejected(t *testing.T, c *fixture.ServerCluster, role, password, wantChallenge string) {
	t.Helper()
	got := clusterAuthRejected(t, c.Ctx, c.DSN(role, password, c.Database), "28P01", fmt.Sprintf("password authentication failed for user %q", role))
	if got != wantChallenge {
		t.Fatalf("wire challenge for rejected role %q: got %q, want %q", role, got, wantChallenge)
	}
}

func clusterAuthRejected(t *testing.T, ctx context.Context, dsn, code, message string) string {
	t.Helper()
	conn, mechanism, err := fixture.ConnectObservedAuthentication(ctx, dsn)
	if conn != nil {
		_ = conn.Close(ctx)
	}
	fixture.AssertDiagnostic(t, err, &fixture.Diagnostic{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: code, Message: message})
	return mechanism
}

func clusterAuthExec(t *testing.T, ctx context.Context, conn *pgconn.PgConn, command string) {
	t.Helper()
	if _, err := conn.Exec(ctx, command).ReadAll(); err != nil {
		t.Fatal(err)
	}
}

func clusterAuthScalar(t *testing.T, ctx context.Context, conn *pgconn.PgConn, query, want string) {
	t.Helper()
	results, err := conn.Exec(ctx, query).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || len(results[0].Rows) != 1 || len(results[0].Rows[0]) != 1 {
		t.Fatalf("%s: expected one cell, got %#v", query, results)
	}
	if got := results[0].Rows[0][0]; got == nil || string(got) != want {
		t.Fatalf("%s: got %q, want %q", query, got, want)
	}
}

func clusterSocketFile(t *testing.T, path string, kind os.FileMode) os.FileMode {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Type() != kind {
		t.Fatalf("path %q has mode %v, want type %v", path, info.Mode(), kind)
	}
	return info.Mode()
}

func clusterPathsGone(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("path %q after shutdown: want not-exist, got %v", path, err)
		}
	}
}
