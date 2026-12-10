package fixture

import (
	"context"
	"database/sql"
	"net"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

const clusterSocketPort = 5432

// ServerClusterOptions supplies the same initdb credentials, HBA rules, and
// postmaster settings to each real server. NativeArgs are CLI-only controls.
type ServerClusterOptions struct {
	User, Password, Database  string
	HBA, Settings, NativeArgs []string
	Socket, Reference         bool
}

// ServerCluster is one disposable process, with genuine wire connections on
// its published endpoints. ReferenceDSN is the separate mirror, if requested.
type ServerCluster struct {
	Ctx                                      context.Context
	PG                                       bool
	User, Password, Database                 string
	Address, SocketDir, Logdir, ReferenceDSN string
	stop                                     func(*testing.T)
	postgres                                 *postgres.PostgresContainer
}

// RunServerCluster runs one scenario against the pinned oracle first (when
// enabled) and against the real native CLI second. Each owns a fresh cluster.
func RunServerCluster(t *testing.T, opts ServerClusterOptions, run func(*testing.T, *ServerCluster)) {
	t.Helper()
	if opts.User == "" {
		opts.User = ServerUser
	}
	if opts.Password == "" {
		opts.Password = ServerPassword
	}
	if opts.Database == "" {
		opts.Database = ServerDatabase
	}
	if *Mode {
		t.Run("postgres", func(t *testing.T) {
			run(t, startClusterPostgres(t, opts))
		})
	}
	t.Run("server", func(t *testing.T) {
		var referenceDSN string
		if opts.Reference {
			mirrorOpts := opts
			mirrorOpts.Socket = false
			mirrorOpts.NativeArgs = nil
			start := startClusterNative
			if *Mode {
				start = func(t *testing.T, opts ServerClusterOptions, _ string) *ServerCluster {
					return startClusterPostgres(t, opts)
				}
			}
			mirror := start(t, mirrorOpts, "")
			referenceDSN = mirror.DSN(mirror.User, mirror.Password, mirror.Database)
		}
		run(t, startClusterNative(t, opts, referenceDSN))
	})
}

func serverCluster(t *testing.T, opts ServerClusterOptions) *ServerCluster {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), ScenarioBudget)
	t.Cleanup(cancel)
	c := &ServerCluster{Ctx: ctx, User: opts.User, Password: opts.Password, Database: opts.Database}
	if opts.Socket {
		c.SocketDir = ServerSocketDir(t)
	}
	return c
}

// ServerSocketDir returns an owned short directory so the full socket pathname
// fits sockaddr_un, even in a deeply nested test checkout.
func ServerSocketDir(t *testing.T) string {
	t.Helper()
	root, err := os.MkdirTemp("", "stg-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	dir := filepath.Join(root, "socket")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func startClusterNative(t *testing.T, opts ServerClusterOptions, referenceDSN string) *ServerCluster {
	t.Helper()
	c := serverCluster(t, opts)
	c.ReferenceDSN = referenceDSN
	dir := t.TempDir()
	c.Logdir = filepath.Join(dir, "logs")
	f := &ServerFixture{Ctx: c.Ctx, Binary: builtServerCLI(t, c.Ctx), changed: make(chan struct{})}
	args := []string{"serve", "--cluster", "--listen=127.0.0.1:0", "-L", c.Logdir, "-p", filepath.Join(dir, "server.pid"),
		"--bootstrap-user", c.User, "--bootstrap-password", c.Password, "--bootstrap-database", c.Database}
	if opts.Socket {
		args = append(args, "--socket-dir", c.SocketDir, "-c", "port="+strconv.Itoa(clusterSocketPort))
	}
	for _, hba := range opts.HBA {
		args = append(args, "--hba", hba)
	}
	for _, setting := range opts.Settings {
		args = append(args, "-c", setting)
	}
	if referenceDSN != "" {
		u, err := url.Parse(referenceDSN)
		if err != nil {
			t.Fatal(err)
		}
		u.Path = ""
		args = append(args, "-q", "--reference-cluster", u.String())
	}
	c.stop = f.Stop
	t.Cleanup(func() { c.Stop(t) })
	f.startProcess(t, append(args, opts.NativeArgs...))
	c.Address = f.tcpReady(t)
	return c
}

func startClusterPostgres(t *testing.T, opts ServerClusterOptions) *ServerCluster {
	t.Helper()
	c := serverCluster(t, opts)
	c.PG = true
	args := []string{"-c", "listen_addresses=*"}
	var options []testcontainers.ContainerCustomizer
	for _, setting := range opts.Settings {
		args = append(args, "-c", setting)
	}
	if len(opts.HBA) != 0 {
		options = append(options, testcontainers.WithFiles(initialPostgresHBA(opts.HBA)...))
	}
	if opts.Socket {
		// The isolated host parent remains 0700. The mounted child must be
		// writable by the postmaster's distinct container UID.
		if err := os.Chmod(c.SocketDir, 0o777); err != nil {
			t.Fatal(err)
		}
		// The image's initdb psql clears PGHOST/PGHOSTADDR and uses its
		// compiled socket directory. Alias the same directory there during
		// initialization without changing the postmaster's command-line GUC.
		options = append(options, testcontainers.WithMounts(
			testcontainers.BindMount(c.SocketDir, testcontainers.ContainerMountTarget(c.SocketDir)),
			testcontainers.BindMount(c.SocketDir, "/run/postgresql"),
		))
		args = append(args, "-c", "unix_socket_directories="+c.SocketDir)
	}
	options = append(options, testcontainers.WithCmdArgs(args...))
	var err error
	c.postgres, err = startPinnedPostgres(c.Ctx, c.User, c.Password, c.Database, options...)
	if c.postgres != nil {
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			if err := c.postgres.Terminate(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	if err != nil {
		t.Fatal("cluster oracle startup:", err)
	}
	c.Address, err = c.postgres.PortEndpoint(c.Ctx, "5432/tcp", "")
	if err != nil {
		t.Fatal(err)
	}
	c.stop = func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), Liveness)
		defer cancel()
		if err := c.postgres.Stop(ctx, nil); err != nil {
			t.Fatal("cluster oracle shutdown:", err)
		}
	}
	c.verifyPostgres(t)
	return c
}

func (c *ServerCluster) verifyPostgres(t *testing.T) {
	t.Helper()
	db, err := sql.Open("postgres", c.DSN(c.User, c.Password, c.Database))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var version, encoding, collate, ctype string
	if err := db.QueryRowContext(c.Ctx, `SELECT current_setting('server_version_num'), current_setting('server_encoding'), datcollate, datctype
		FROM pg_database WHERE datname=current_database()`).Scan(&version, &encoding, &collate, &ctype); err != nil {
		t.Fatal("cluster oracle provenance:", err)
	}
	if version != "180006" || encoding != "UTF8" || collate != "C" || ctype != "C" {
		t.Fatalf("cluster oracle provenance: version=%q encoding=%q collation=%q ctype=%q", version, encoding, collate, ctype)
	}
}

func (c *ServerCluster) Stop(t *testing.T) {
	t.Helper()
	if c.stop != nil {
		stop := c.stop
		c.stop = nil
		stop(t)
	}
}

func (c *ServerCluster) DSN(user, password, database string) string {
	return clusterDSN(c.Address, user, password, database, "")
}

func (c *ServerCluster) UnixDSN(user, password, database string) string {
	return clusterDSN("", user, password, database, c.SocketDir)
}

func clusterDSN(address, user, password, database, socketDir string) string {
	u := url.URL{Scheme: "postgres", Host: address, Path: "/" + database, User: url.UserPassword(user, password)}
	q := u.Query()
	q.Set("sslmode", "disable")
	if socketDir != "" {
		q.Set("host", socketDir)
		q.Set("port", strconv.Itoa(clusterSocketPort))
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// SocketPath returns the filesystem name the actual frontend should use.
func (c *ServerCluster) SocketPath() string {
	return filepath.Join(c.SocketDir, ".s.PGSQL."+strconv.Itoa(clusterSocketPort))
}

// PeerRole resolves the connecting UID in the server's own user database.
// A disposable Docker container may lack an entry for the host caller's UID.
func (c *ServerCluster) PeerRole(t *testing.T) string {
	t.Helper()
	uid := strconv.Itoa(os.Geteuid())
	if c.PG {
		entry, err := authContainerCommand(c.Ctx, c.postgres, "sh", "-ec", `
			getent passwd "$1" || {
				useradd --uid "$1" --no-create-home cluster_os_peer
				getent passwd "$1"
			}`, "peer", uid)
		if err != nil {
			t.Fatal(err)
		}
		name, _, ok := strings.Cut(string(entry), ":")
		if !ok || name == "" {
			t.Fatalf("peer user entry: %q", entry)
		}
		return name
	}
	account, err := user.LookupId(uid)
	if err != nil {
		t.Fatal(err)
	}
	return account.Username
}

// ConnectObservedAuthentication uses pgconn's real startup exchanges, observing
// backend Authentication codes without capturing passwords or SASL payloads.
// It reports the completed mechanism on success, or the observed challenge
// on failure so a rejected connection cannot hide an early role lookup.
func ConnectObservedAuthentication(ctx context.Context, dsn string) (*pgconn.PgConn, string, error) {
	var observation externalSQLAuthObservation
	conn, err := connectWithAuthObservation(ctx, dsn, &observation)
	if err != nil && observation.candidate != "" {
		return conn, observation.candidate, err
	}
	return conn, observation.mechanism(), err
}

// ConnectObservedSCRAMIterations returns the iteration count in the real
// server-first challenge even when the subsequent password proof fails.
func ConnectObservedSCRAMIterations(ctx context.Context, dsn string) (*pgconn.PgConn, int, error) {
	var iterations scramIterationObservation
	observation := externalSQLAuthObservation{scramIterations: &iterations}
	conn, err := connectWithAuthObservation(ctx, dsn, &observation)
	return conn, iterations.count, err
}

func connectWithAuthObservation(ctx context.Context, dsn string, observation *externalSQLAuthObservation) (*pgconn.PgConn, error) {
	cfg, err := pgconn.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	cfg.AfterNetConnect = func(_ context.Context, _ *pgconn.Config, conn net.Conn) (net.Conn, error) {
		return &externalSQLAuthConn{Conn: conn, observation: observation}, nil
	}
	return pgconn.ConnectConfig(ctx, cfg)
}

// RunPostgresClusterCLI executes the genuine pinned postgres command without
// replacing or reconfiguring the suite's running oracle.
func RunPostgresClusterCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	if err := EnsureStarted(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := authCommand(ctx, append([]string{"gosu", "postgres", "postgres"}, args...)...)
	return string(out), err
}

// ServerClusterReferenceDSN reaches the package-owned pinned oracle directly.
func ServerClusterReferenceDSN(t *testing.T) string {
	t.Helper()
	if err := EnsureStarted(); err != nil {
		t.Fatal(err)
	}
	return DSN
}
