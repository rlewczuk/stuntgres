package fixture

import (
	"context"
	cryptorand "crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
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
	verifyClusterPostgres(t, c.Ctx, c.DSN(c.User, c.Password, c.Database))
}

func verifyClusterPostgres(t *testing.T, ctx context.Context, dsn string) {
	t.Helper()
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var version, encoding, collate, ctype string
	if err := db.QueryRowContext(ctx, `SELECT current_setting('server_version_num'), current_setting('server_encoding'), datcollate, datctype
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
	return clusterDSN(c.Address, user, password, database, "", 0)
}

func (c *ServerCluster) UnixDSN(user, password, database string) string {
	return clusterDSN("", user, password, database, c.SocketDir, clusterSocketPort)
}

func clusterDSN(address, user, password, database, socketDir string, port int) string {
	u := url.URL{Scheme: "postgres", Host: address, Path: "/" + database, User: url.UserPassword(user, password)}
	q := u.Query()
	q.Set("sslmode", "disable")
	if socketDir != "" {
		q.Set("host", socketDir)
		q.Set("port", strconv.Itoa(port))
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

// PostgresCommandOptions supplies bootstrap credentials, literal config bytes
// after the fixture's port on line 1, and actual postgres argv.
type PostgresCommandOptions struct {
	User, Password, Database string
	Config                   string
	Args                     []string
}

// PostgresCommandFixture owns an opt-in postgres CLI lifecycle and its data
// directory. The oracle runs in its own pinned container, not the package oracle.
type PostgresCommandFixture struct {
	Ctx                            context.Context
	User, Password, Database       string
	Address, SocketDir, ConfigFile string
	Port                           int
	PG                             bool

	binary, dataDir, logPath string
	listenHost               string
	args                     []string
	oracle                   *testcontainers.DockerContainer
	child                    *exec.Cmd
	done                     chan error
	logStart                 int
}

// RunServerPostgresCommand runs the pinned oracle when enabled and the native
// postmaster on Linux.
func RunServerPostgresCommand(t *testing.T, opts PostgresCommandOptions, run func(*testing.T, *PostgresCommandFixture)) {
	t.Helper()
	start := func(t *testing.T, pg bool) {
		t.Helper()
		f := &PostgresCommandFixture{
			User: opts.User, Password: opts.Password, Database: opts.Database,
			PG: pg, SocketDir: ServerSocketDir(t), args: opts.Args,
		}
		if !pg {
			ctx, cancel := context.WithTimeout(context.Background(), ScenarioBudget)
			defer cancel()
			f.binary = builtServerCLI(t, ctx)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		t.Cleanup(cancel)
		f.Ctx = ctx
		if pg {
			f.initOracle(t)
			f.writeConfig(t, fmt.Sprintf("port = %d\n%s", f.Port, opts.Config))
			f.start(t, f.User, f.Password, f.Database)
		} else {
			f.initNative(t)
			f.startNativeInitial(t, opts.Config, allocateNativeEndpoint)
		}
		if pg {
			if f.Database != "postgres" {
				// The oracle creates the named database after postmaster start.
				// Allow this setup connection to write even when public clients default to read-only.
				f.oracleCommand(t, "gosu", "postgres", "env", "PGOPTIONS=-c default_transaction_read_only=off",
					"createdb", "-h", f.SocketDir, "-p", strconv.Itoa(f.Port), "-U", f.User, f.Database)
			}
			verifyClusterPostgres(t, f.Ctx, f.DSN(f.User, f.Password, f.Database))
		}
		run(t, f)
	}
	if *Mode {
		t.Run("postgres", func(t *testing.T) { start(t, true) })
	}
	t.Run("server", func(t *testing.T) {
		if runtime.GOOS != "linux" {
			t.Skip("native postgres process mode requires Linux")
		}
		start(t, false)
	})
}

func (f *PostgresCommandFixture) initOracle(t *testing.T) {
	t.Helper()
	// Only the mounted child is shared with the host; the parent is private.
	if err := os.Chmod(f.SocketDir, 0o777); err != nil {
		t.Fatal(err)
	}
	const root = "/tmp/stuntgres-postgres-command"
	f.Port = clusterSocketPort
	f.dataDir = filepath.Join(root, "data")
	f.ConfigFile = filepath.Join(root, "postgresql.conf")
	f.logPath = filepath.Join(root, "postmaster.log")
	// Keeping the container alive separately from postgres lets SIGINT stop
	// the actual postmaster before a second launch over the same PGDATA.
	var err error
	f.oracle, err = testcontainers.Run(f.Ctx, referenceImage,
		testcontainers.WithEntrypoint("sh", "-c", "trap 'exit 0' TERM INT; sleep infinity & wait"),
		testcontainers.WithExposedPorts("5432/tcp"),
		testcontainers.WithMounts(testcontainers.BindMount(f.SocketDir, testcontainers.ContainerMountTarget(f.SocketDir))))
	if f.oracle != nil {
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := f.oracle.Terminate(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	if err != nil {
		t.Fatal("postgres command oracle container:", err)
	}
	f.Address, err = f.oracle.PortEndpoint(f.Ctx, "5432/tcp", "")
	if err != nil {
		t.Fatal(err)
	}
	f.oracleCommand(t, "install", "-d", "-o", "postgres", "-g", "postgres", "-m", "0700", root)
	pwfile := filepath.Join(root, "password")
	if err := f.oracle.CopyToContainer(f.Ctx, []byte(f.Password+"\n"), pwfile, 0o600); err != nil {
		t.Fatal(err)
	}
	f.oracleCommand(t, "chown", "postgres:postgres", pwfile)
	f.oracleCommand(t, "gosu", "postgres", "initdb", "--no-sync", "-D", f.dataDir,
		"--locale=C", "--encoding=UTF8", "--auth-local=trust", "--auth-host=scram-sha-256",
		"--username", f.User, "--pwfile", pwfile)
	f.oracleCommand(t, "rm", "--", pwfile)
	// The host-side driver reaches PostgreSQL via the container bridge, not
	// necessarily via one of the loopback rules generated by initdb.
	f.oracleCommand(t, "sh", "-ec", `printf '%s\n' 'host all all all scram-sha-256' >> "$1"`, "sh", filepath.Join(f.dataDir, "pg_hba.conf"))
}

const (
	postgresReadyLog          = "LOG:  database system is ready to accept connections\n"
	defaultLocalPortRangeLo   = 32768
	defaultLocalPortRangeHi   = 60999
	nativeNonEphemeralMinPort = 10000
	nativeNonEphemeralMaxPort = 65534
	nativePortProbeAttempts   = 64
	nativeStartMaxAttempts    = 10
)

func parseLocalPortRange(raw string) (lo, hi int, ok bool) {
	fields := strings.Fields(raw)
	if len(fields) != 2 {
		return 0, 0, false
	}
	lo, err1 := strconv.Atoi(fields[0])
	hi, err2 := strconv.Atoi(fields[1])
	if err1 != nil || err2 != nil || lo < 1 || hi > 65535 || lo > hi {
		return 0, 0, false
	}
	return lo, hi, true
}

func nonEphemeralPortRanges(lo, hi int) [][2]int {
	var ranges [][2]int
	if highLo := max(nativeNonEphemeralMinPort, hi+1); highLo <= nativeNonEphemeralMaxPort {
		ranges = append(ranges, [2]int{highLo, nativeNonEphemeralMaxPort})
	}
	if lowHi := min(nativeNonEphemeralMaxPort, lo-1); nativeNonEphemeralMinPort <= lowHi {
		ranges = append(ranges, [2]int{nativeNonEphemeralMinPort, lowHi})
	}
	return ranges
}

func nativeLoopbackHost() string {
	var b [3]byte
	if _, err := cryptorand.Read(b[:]); err != nil {
		panic(err)
	}
	// Avoid 127.0.0.1 (heavy ephemeral-port contention), .0 and .255 octets.
	octet2 := 1 + int(b[0])%254
	octet3 := int(b[1])
	octet4 := 1 + int(b[2])%254
	return fmt.Sprintf("127.%d.%d.%d", octet2, octet3, octet4)
}

func allocateNativePortOnHost(t *testing.T, host string) (int, string, error) {
	t.Helper()
	lo, hi := defaultLocalPortRangeLo, defaultLocalPortRangeHi
	if raw, err := os.ReadFile("/proc/sys/net/ipv4/ip_local_port_range"); err == nil {
		if parsedLo, parsedHi, ok := parseLocalPortRange(string(raw)); ok {
			lo, hi = parsedLo, parsedHi
		}
	}
	for _, r := range nonEphemeralPortRanges(lo, hi) {
		span := r[1] - r[0] + 1
		for range nativePortProbeAttempts {
			port := r[0] + rand.IntN(span)
			listener, err := net.Listen("tcp4", net.JoinHostPort(host, strconv.Itoa(port)))
			if err != nil {
				if errors.Is(err, syscall.EADDRNOTAVAIL) {
					return 0, "", err
				}
				continue
			}
			addr := listener.Addr().String()
			if err := listener.Close(); err != nil {
				t.Fatal(err)
			}
			return port, addr, nil
		}
	}
	listener, err := net.Listen("tcp4", net.JoinHostPort(host, "0"))
	if err != nil {
		return 0, "", err
	}
	port := listener.Addr().(*net.TCPAddr).Port
	addr := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return port, addr, nil
}

func allocateNativePort(t *testing.T) (int, string) {
	t.Helper()
	port, addr, err := allocateNativePortOnHost(t, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	return port, addr
}

func allocateNativeEndpoint(t *testing.T) (string, int, string) {
	t.Helper()
	host := nativeLoopbackHost()
	port, addr, err := allocateNativePortOnHost(t, host)
	if errors.Is(err, syscall.EADDRNOTAVAIL) {
		host = "127.0.0.1"
		port, addr, err = allocateNativePortOnHost(t, host)
	}
	if err != nil {
		t.Fatal(err)
	}
	return host, port, addr
}

func isNativeBindConflict(attemptLog string) bool {
	return strings.Contains(attemptLog, "could not bind TCP/IP address") &&
		strings.Contains(attemptLog, syscall.EADDRINUSE.Error())
}

func (f *PostgresCommandFixture) initNative(t *testing.T) {
	t.Helper()
	root := t.TempDir()
	f.dataDir = filepath.Join(root, "data")
	f.ConfigFile = filepath.Join(root, "postgresql.conf")
	f.logPath = filepath.Join(root, "postmaster.log")
	t.Cleanup(func() {
		if f.child != nil {
			_ = f.child.Process.Kill()
			<-f.done
		}
		if t.Failed() {
			t.Logf("native postgres log:\n%s", f.readLog(t))
		}
	})
}

func (f *PostgresCommandFixture) startNativeAttempt(t *testing.T, user, password, database string) (bool, error) {
	t.Helper()
	f.logStart = len(f.readLog(t))
	host := f.listenHost
	if host == "" {
		host = "127.0.0.1"
	}
	args := append([]string{"-h", host, "-k", f.SocketDir, "-c", "config_file=" + f.ConfigFile}, f.args...)
	pwfile := filepath.Join(filepath.Dir(f.dataDir), "password")
	if err := os.WriteFile(pwfile, []byte(password+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(pwfile)
	args = append([]string{"postgres", "-D", f.dataDir, "--username", user, "--pwfile", pwfile,
		"--hba", "local all all trust", "--hba", "host all all 127.0.0.0/8 scram-sha-256"}, args...)
	log, err := os.OpenFile(f.logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	cmd := exec.CommandContext(f.Ctx, f.binary, args...)
	cmd.Env = append(os.Environ(), "POSTGRES_DB="+database, "STUNTGRES_BOOTSTRAP_DATABASE=",
		"POSTGRES_PASSWORD=", "POSTGRES_PASSWORD_FILE=")
	cmd.Stderr = log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	f.child, f.done = cmd, done
	go func() { done <- cmd.Wait() }()
	return f.pollOrExit(t, postgresReadyLog, func() bool {
		return strings.Contains(f.readLog(t)[f.logStart:], postgresReadyLog)
	})
}

func (f *PostgresCommandFixture) startNativeInitial(t *testing.T, configBody string, pickEndpoint func(*testing.T) (string, int, string)) {
	t.Helper()
	if pickEndpoint == nil {
		pickEndpoint = allocateNativeEndpoint
	}
	for attempt := 1; attempt <= nativeStartMaxAttempts; attempt++ {
		if attempt > 1 {
			if err := os.RemoveAll(f.dataDir); err != nil {
				t.Fatal(err)
			}
		}
		f.listenHost, f.Port, f.Address = pickEndpoint(t)
		f.writeConfig(t, fmt.Sprintf("port = %d\n%s", f.Port, configBody))
		exited, err := f.startNativeAttempt(t, f.User, f.Password, f.Database)
		if !exited {
			return
		}
		logs := f.readLog(t)
		if attempt < nativeStartMaxAttempts && isNativeBindConflict(logs[f.logStart:]) {
			continue
		}
		t.Fatalf("postgres exited before %q: %v\n%s", postgresReadyLog, err, logs)
	}
}

func (f *PostgresCommandFixture) start(t *testing.T, user, password, database string) {
	t.Helper()
	if !f.PG {
		if exited, err := f.startNativeAttempt(t, user, password, database); exited {
			t.Fatalf("postgres exited before %q: %v\n%s", postgresReadyLog, err, f.readLog(t))
		}
		return
	}
	f.logStart = len(f.readLog(t))
	args := append([]string{"-h", "*", "-k", f.SocketDir, "-c", "config_file=" + f.ConfigFile}, f.args...)
	// pg_ctl passes -o to a shell. Quote each real postgres argv token.
	for i, arg := range args {
		args[i] = "'" + strings.ReplaceAll(arg, "'", `'"'"'`) + "'"
	}
	out, err := authContainerCommand(f.Ctx, f.oracle, "gosu", "postgres", "pg_ctl", "-D", f.dataDir, "-l", f.logPath, "-w", "start", "-o", strings.Join(args, " "))
	if err != nil {
		t.Fatalf("oracle postgres startup: %v\n%s\n%s", err, out, f.readLog(t))
	}
	f.waitLog(t, f.logStart, postgresReadyLog)
}

// DSN connects to this launch's published TCP listener.
func (f *PostgresCommandFixture) DSN(user, password, database string) string {
	return clusterDSN(f.Address, user, password, database, "", 0)
}

// UnixDSN uses the actual postgres port in the Unix socket pathname.
func (f *PostgresCommandFixture) UnixDSN(user, password, database string) string {
	return clusterDSN("", user, password, database, f.SocketDir, f.Port)
}

// SocketPath returns the filesystem name the actual frontend should use.
func (f *PostgresCommandFixture) SocketPath() string {
	return filepath.Join(f.SocketDir, ".s.PGSQL."+strconv.Itoa(f.Port))
}

// Stop sends SIGINT and waits for clean shutdown.
func (f *PostgresCommandFixture) Stop(t *testing.T) {
	t.Helper()
	f.Signal(t, syscall.SIGINT)
	f.WaitStopped(t)
}

func (f *PostgresCommandFixture) writeConfig(t *testing.T, contents string) {
	t.Helper()
	temp := f.ConfigFile + ".new"
	if f.PG {
		if err := f.oracle.CopyToContainer(f.Ctx, []byte(contents), temp, 0o644); err != nil {
			t.Fatal(err)
		}
		f.oracleCommand(t, "mv", "--", temp, f.ConfigFile)
	} else {
		if err := os.WriteFile(temp, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(temp, f.ConfigFile); err != nil {
			t.Fatal(err)
		}
	}
}

// Reload replaces the complete configuration and signals the real postmaster.
// Wait for the reload log and, for rejected input, the requested diagnostic.
func (f *PostgresCommandFixture) Reload(t *testing.T, contents, diagnostic string) {
	t.Helper()
	offset := len(f.readLog(t))
	f.writeConfig(t, contents)
	f.Signal(t, syscall.SIGHUP)
	f.waitLog(t, offset, "LOG:  received SIGHUP, reloading configuration files\n")
	if diagnostic != "" {
		f.waitLog(t, offset, diagnostic)
	}
}

// Signal sends sig to the postmaster, not to the server's logging or test process.
func (f *PostgresCommandFixture) Signal(t *testing.T, sig syscall.Signal) {
	t.Helper()
	if f.PG {
		f.oracleCommand(t, "sh", "-ec", `read -r pid < "$1"; kill -"$2" "$pid"`, "sh",
			filepath.Join(f.dataDir, "postmaster.pid"), strconv.Itoa(int(sig)))
	} else if err := f.child.Process.Signal(sig); err != nil {
		t.Fatal(err)
	}
}

// WaitStopped joins the process after a clean smart or fast shutdown.
func (f *PostgresCommandFixture) WaitStopped(t *testing.T) {
	t.Helper()
	if f.PG {
		f.poll(t, "oracle postmaster exit", func() bool {
			return f.oracleCommand(t, "sh", "-ec", `if [ ! -e "$1" ]; then echo stopped; fi`, "sh",
				filepath.Join(f.dataDir, "postmaster.pid")) == "stopped\n"
		})
	} else {
		select {
		case err := <-f.done:
			f.child, f.done = nil, nil
			if err != nil {
				t.Fatalf("native postgres shutdown: %v\n%s", err, f.readLog(t))
			}
		case <-f.Ctx.Done():
			t.Fatalf("native postgres shutdown: %v\n%s", f.Ctx.Err(), f.readLog(t))
		}
	}
	if logs := f.readLog(t); !strings.Contains(logs[f.logStart:], "LOG:  database system is shut down") {
		t.Fatalf("missing clean shutdown diagnostic:\n%s", logs)
	}
}

// Restart reuses PGDATA. Native gets new bootstrap inputs, which must not be
// applied to an existing cluster; the real oracle skips its initdb phase.
func (f *PostgresCommandFixture) Restart(t *testing.T, user, password, database string) {
	t.Helper()
	f.start(t, user, password, database)
}

func (f *PostgresCommandFixture) oracleCommand(t *testing.T, args ...string) string {
	t.Helper()
	out, err := authContainerCommand(f.Ctx, f.oracle, args...)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func (f *PostgresCommandFixture) readLog(t *testing.T) string {
	t.Helper()
	if f.PG {
		return f.oracleCommand(t, "sh", "-ec", `if [ -f "$1" ]; then cat "$1"; fi`, "sh", f.logPath)
	}
	data, err := os.ReadFile(f.logPath)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(data)
}

func (f *PostgresCommandFixture) waitLog(t *testing.T, offset int, want string) {
	t.Helper()
	f.poll(t, want, func() bool {
		return strings.Contains(f.readLog(t)[offset:], want)
	})
}

func (f *PostgresCommandFixture) pollOrExit(t *testing.T, want string, ready func() bool) (bool, error) {
	t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if ready() {
			return false, nil
		}
		select {
		case err := <-f.done:
			f.child, f.done = nil, nil
			return true, err
		case <-f.Ctx.Done():
			t.Fatalf("waiting for %q: %v\n%s", want, f.Ctx.Err(), f.readLog(t))
		case <-ticker.C:
		}
	}
}

func (f *PostgresCommandFixture) poll(t *testing.T, want string, ready func() bool) {
	t.Helper()
	if exited, err := f.pollOrExit(t, want, ready); exited {
		t.Fatalf("postgres exited before %q: %v\n%s", want, err, f.readLog(t))
	}
}
