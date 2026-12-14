//go:build linux && !noservertests

package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	postgresTestStarting  = "starting PostgreSQL 18.0 compatible; embedded stuntgres"
	postgresTestReady     = "database system is ready to accept connections"
	postgresTestReload    = "received SIGHUP, reloading configuration files"
	postgresTestSmart     = "received smart shutdown request"
	postgresTestFast      = "received fast shutdown request"
	postgresTestImmediate = "received immediate shutdown request"
	postgresTestAborting  = "aborting any active transactions"
	postgresTestStopped   = "database system is shut down"
)

func TestServerPostgresCommand(t *testing.T) {
	t.Run("Probes", func(t *testing.T) {
		for _, flag := range []string{"-V", "--version", "--help"} {
			t.Run(flag, func(t *testing.T) {
				p := launchPostgresTest(t, "", nil, flag)
				p.finish(t, 0)
				if flag == "--help" {
					if !strings.Contains(p.stdout.String()+p.logs(), "Usage:") {
						t.Fatalf("help missing usage: stdout %q, stderr %q", p.stdout.String(), p.logs())
					}
				} else if got := p.stdout.String(); got != "postgres (PostgreSQL) 18.0\n" {
					t.Fatalf("version = %q; stderr: %s", got, p.logs())
				}
			})
		}
	})
	t.Run("Diagnostics", testPostgresCommandDiagnostics)
	t.Run("StartupOwnershipReloadAndSmart", testPostgresCommandLifecycle)
	t.Run("PartialBindWarns", testPostgresCommandPartialBind)
	t.Run("FastEscalatesSmart", testPostgresCommandFast)
	t.Run("CorruptNewest", testPostgresCommandCorrupt)
}

func testPostgresCommandPartialBind(t *testing.T) {
	dir, sockDir := postgresTestDataDir(t), postgresTestSocketDir(t)
	var busy net.Listener
	t.Cleanup(func() {
		if busy != nil {
			_ = busy.Close()
		}
	})
	p, port, _ := launchPostgresTestReadyWithPicker(t, dir, "", nil, false,
		func(t *testing.T, probeIPv6 bool) (int, bool) {
			if busy != nil {
				_ = busy.Close()
				busy = nil
			}
			for range postgresTestPortProbeAttempts {
				port, _ := postgresTestPort(t, probeIPv6)
				ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
				if err != nil {
					continue
				}
				busy = ln
				return port, false
			}
			t.Fatal("could not bind busy listener for PartialBindWarns")
			return 0, false
		},
		func(port int) []string {
			return postgresTestArgs(dir, sockDir, "127.0.0.1,127.0.0.2", port)
		},
	)
	warned := slices.ContainsFunc(p.lines, func(line string) bool {
		return strings.Contains(line, "WARNING:  could not bind") && strings.Contains(line, busy.Addr().String())
	})
	if !warned || strings.Contains(p.logs(), postgresTestTCP("IPv4", "127.0.0.1", port)) {
		t.Fatalf("partial startup did not identify its unavailable endpoint:\n%s", p.logs())
	}
	c := postgresTestConnect(t, p.ctx, "127.0.0.2", port)
	if err := c.Close(p.ctx); err != nil {
		t.Fatal(err)
	}
	p.signal(t, syscall.SIGINT)
	p.finish(t, 0)
}

func testPostgresCommandDiagnostics(t *testing.T) {
	for _, tc := range []struct{ name, setting, diagnostic string }{
		{"UnknownParameter", "foo=bar", `FATAL:  unrecognized configuration parameter "foo"`},
		{"InvalidValue", "max_connections=abc", `FATAL:  invalid value for parameter "max_connections": "abc"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := launchPostgresTest(t, "", nil, "-D", postgresTestDataDir(t), "-c", tc.setting)
			p.reject(t)
			p.requireLogs(t, tc.diagnostic)
		})
	}
	t.Run("ConfigFileLine", func(t *testing.T) {
		dir := postgresTestDataDir(t)
		path := writeCLIConfig(t, dir, "postgresql.conf", "custom.x = 'a#b' # comment\nfoo = bad\n")
		p := launchPostgresTest(t, "", nil, "-D", dir)
		p.reject(t)
		p.requireLogs(t,
			fmt.Sprintf(`LOG:  unrecognized configuration parameter "foo" in file %q line 2`, path),
			fmt.Sprintf(`FATAL:  configuration file %q contains errors`, path))
	})
	t.Run("ConflictingStatistics", func(t *testing.T) {
		for _, tc := range []struct{ first, second string }{
			{"log_parser_stats", "log_statement_stats"},
			{"log_statement_stats", "log_parser_stats"},
		} {
			t.Run(tc.second, func(t *testing.T) {
				dir := postgresTestDataDir(t)
				path := writeCLIConfig(t, dir, "postgresql.conf", fmt.Sprintf("%s = on\n%s = on\n", tc.first, tc.second))
				p := launchPostgresTest(t, "", nil, "-D", dir)
				p.reject(t)
				p.requireLogs(t,
					fmt.Sprintf(`LOG:  invalid value for parameter %q: 1 in file %q line 2`, tc.second, path),
					fmt.Sprintf(`FATAL:  configuration file %q contains errors`, path))
				postgresTestAbsent(t, filepath.Join(dir, "postmaster.pid"), filepath.Join(dir, "stuntgres.state"))
			})
		}
	})
	t.Run("MalformedConfigFile", func(t *testing.T) {
		dir := postgresTestDataDir(t)
		path := writeCLIConfig(t, dir, "broken.conf", "# comment\n\ncustom.x = 'unterminated\n")
		p := launchPostgresTest(t, "", nil, "-D", dir, "-c", "config_file="+path)
		p.reject(t)
		p.requireLogs(t, fmt.Sprintf(`FATAL:  configuration file %q contains errors`, path))
		if !strings.Contains(p.logs(), fmt.Sprintf(`%q line 3`, path)) {
			t.Fatalf("missing syntax error location:\n%s", p.logs())
		}
	})
	t.Run("MissingDiscovery", func(t *testing.T) {
		p := launchPostgresTest(t, "", nil)
		p.reject(t)
		if got := p.logs(); got != "postgres does not know where to find the server configuration file.\n" {
			t.Fatalf("stderr = %q", got)
		}
	})
	t.Run("MissingDataDirectory", func(t *testing.T) {
		// An existing explicit configuration does not imply a storage path.
		path := writeCLIConfig(t, t.TempDir(), "postgresql.conf", "fsync = off\n")
		p := launchPostgresTest(t, "", nil, "-c", "config_file="+path)
		p.reject(t)
		if got := p.logs(); got != "postgres does not know where to find the database system data.\n" {
			t.Fatalf("stderr = %q", got)
		}
	})
	t.Run("MalformedPIDIsNotOwned", func(t *testing.T) {
		dir := postgresTestDataDir(t)
		const foreign = "unrecognized PID file from another owner\n"
		path := writeCLIConfig(t, dir, "postmaster.pid", foreign)
		p := launchPostgresTest(t, "", nil, "-D", dir, "-h", "", "-k", postgresTestSocketDir(t))
		p.reject(t)
		if !strings.Contains(p.logs(), "postmaster.pid") {
			t.Fatalf("missing PID conflict diagnostic:\n%s", p.logs())
		}
		if got := postgresTestRead(t, path); got != foreign {
			t.Fatalf("foreign PID file changed: %q", got)
		}
	})
}

func testPostgresCommandLifecycle(t *testing.T) {
	dir, sockDir := postgresTestDataDir(t), postgresTestSocketDir(t)
	unusedDiscovery := t.TempDir()
	writeCLIConfig(t, unusedDiscovery, "postgresql.conf", "foo = should-not-be-read\n")
	conf := writeCLIConfig(t, dir, "postgresql.conf", `custom.file = discarded
   custom.file 'a # b ''c'' \'d\'' # trailing comment
`)
	p, port, ipv6 := launchPostgresTestReady(t, dir, "", []string{"PGDATA=" + unusedDiscovery}, true, func(port int) []string {
		return []string{
			"-D", dir, "-c", "fsync=off", "-c", "max-connections=50", "-c", "custom.x=1",
			"--listen-addresses=", "-h127.0.0.1,::1", "--port=1", "-p" + strconv.Itoa(port), "-k", sockDir,
		}
	})
	socket := postgresTestSocket(sockDir, port)
	started := []string{postgresTestStarting, postgresTestTCP("IPv4", "127.0.0.1", port)}
	if ipv6 {
		started = append(started, postgresTestTCP("IPv6", "::1", port))
		postgresTestConnect(t, p.ctx, "::1", port).Close(p.ctx)
	}
	started = append(started, postgresTestUnix(socket), postgresTestReady)
	p.requireLifecycle(t, started...)
	pidPath := filepath.Join(dir, "postmaster.pid")
	pid := p.requirePID(t, dir, sockDir, "127.0.0.1", port)

	otherPort, _ := postgresTestPort(t, false)
	contender := launchPostgresTest(t, "", nil, "-D", dir, "-h", "127.0.0.1", "-p", strconv.Itoa(otherPort), "-k", postgresTestSocketDir(t))
	contender.reject(t)
	if !strings.Contains(contender.logs(), "postmaster.pid") || postgresTestRead(t, pidPath) != pid {
		t.Fatalf("contender did not report conflict or changed the owner's PID record:\n%s", contender.logs())
	}

	c := postgresTestConnect(t, p.ctx, sockDir, port)
	var arg, file, maxConnections string
	if err := c.QueryRow(p.ctx, "SELECT current_setting('custom.x'), current_setting('custom.file'), current_setting('max_connections')").Scan(&arg, &file, &maxConnections); err != nil || arg != "1" || file != "a # b 'c' 'd'" || maxConnections != "50" {
		t.Fatalf("startup settings: argv=%q file=%q max_connections=%q error=%v", arg, file, maxConnections, err)
	}
	writeCLIConfig(t, dir, filepath.Base(conf), "work_mem = '12MB'\n")
	p.signal(t, syscall.SIGHUP)
	p.waitLog(t, postgresTestReload)

	p.signal(t, syscall.SIGTERM)
	p.waitLog(t, postgresTestSmart)
	postgresTestWaitForFence(t, p.ctx, "127.0.0.1", port)
	postgresTestValue(t, p.ctx, c, "SELECT 1", 1)
	if got := postgresTestRead(t, pidPath); got != pid {
		t.Fatalf("PID record changed while the smart shutdown was draining: %q", got)
	}
	if err := c.Close(p.ctx); err != nil {
		t.Fatal(err)
	}
	p.finish(t, 0)
	p.requireLifecycle(t, append(started, postgresTestReload, postgresTestSmart, postgresTestStopped)...)
	postgresTestAbsent(t, pidPath, socket)
}

func testPostgresCommandFast(t *testing.T) {
	dir, sockDir := postgresTestDataDir(t), postgresTestSocketDir(t)
	p, port, _ := launchPostgresTestReady(t, dir, "", nil, false, func(port int) []string {
		return postgresTestArgs(dir, sockDir, "127.0.0.1", port)
	})
	socket := postgresTestSocket(sockDir, port)
	c := postgresTestConnect(t, p.ctx, "127.0.0.1", port)
	postgresTestExec(t, p.ctx, c, "BEGIN")
	p.signal(t, syscall.SIGTERM)
	p.waitLog(t, postgresTestSmart)
	postgresTestWaitForFence(t, p.ctx, "127.0.0.1", port)
	p.signal(t, syscall.SIGINT)
	message, err := c.PgConn().ReceiveMessage(p.ctx)
	var fatal *pgconn.PgError
	if !errors.As(err, &fatal) || fatal.Severity != "FATAL" || fatal.Code != "57P01" || fatal.Message != "terminating connection due to administrator command" {
		t.Fatalf("fast shutdown wire message = %#v, error = %v", message, err)
	}
	p.finish(t, 0)
	p.requireLifecycle(t, postgresTestStarting, postgresTestTCP("IPv4", "127.0.0.1", port), postgresTestUnix(socket),
		postgresTestReady, postgresTestSmart, postgresTestFast, postgresTestAborting, postgresTestStopped)
	postgresTestAbsent(t, filepath.Join(dir, "postmaster.pid"), socket)
}

func testPostgresCommandCorrupt(t *testing.T) {
	dir, sockDir := postgresTestDataDir(t), postgresTestSocketDir(t)
	p, port, _ := launchPostgresTestReady(t, dir, "", nil, false, func(port int) []string {
		return postgresTestArgs(dir, sockDir, "127.0.0.1", port)
	})
	args := postgresTestArgs(dir, sockDir, "127.0.0.1", port)
	p.signal(t, syscall.SIGINT)
	p.finish(t, 0)

	path := filepath.Join(dir, "stuntgres.state")
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	const corrupt = "not a native cluster image\n"
	writeCLIConfig(t, dir, "stuntgres.state", corrupt)
	p = launchPostgresTest(t, "", nil, args...)
	p.reject(t)
	if !strings.Contains(p.logs(), "FATAL:  ") || !strings.Contains(p.logs(), "state") {
		t.Fatalf("missing fatal state diagnostic:\n%s", p.logs())
	}
	if got := postgresTestRead(t, path); got != corrupt {
		t.Fatalf("corrupt image was overwritten: %q", got)
	}
	postgresTestAbsent(t, filepath.Join(dir, "postmaster.pid"), postgresTestSocket(sockDir, port))
}

func TestServerPostgresCommandSmoke(t *testing.T) {
	cwd, sockDir := t.TempDir(), postgresTestSocketDir(t)
	root, alias := t.TempDir(), filepath.Join(cwd, "cluster")
	if err := os.Symlink(root, alias); err != nil {
		t.Fatal(err)
	}
	dir, logical := filepath.Join(root, "data"), filepath.Join(alias, "data")
	other := postgresTestDataDir(t)
	// The explicit config wins over PGDATA's default file, and its relative
	// data_directory is resolved against the invocation directory.
	discovery := t.TempDir()
	writeCLIConfig(t, discovery, "postgresql.conf", "foo = should-not-be-read\n")
	writeCLIConfig(t, cwd, "selected.conf", "data_directory = 'cluster/data'\n")
	port, _ := postgresTestPort(t, false)
	socket := postgresTestSocket(sockDir, port)
	pidPath := filepath.Join(dir, "postmaster.pid")

	start := time.Now()
	init := launchPostgresTest(t, cwd, []string{"PGDATA=" + discovery},
		"-c", "config_file=selected.conf", "-c", "listen_addresses=", "-c", "fsync=off", "-p", strconv.Itoa(port), "-k", sockDir)
	init.waitLog(t, postgresTestReady)
	init.requirePID(t, logical, sockDir, "", port)
	dialer := net.Dialer{}
	if conn, err := dialer.DialContext(init.ctx, "tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port))); !errors.Is(err, syscall.ECONNREFUSED) {
		if conn != nil {
			conn.Close()
		}
		t.Fatalf("Unix-only phase TCP dial: %v; want connection refused", err)
	}
	c := postgresTestConnect(t, init.ctx, sockDir, port)
	var reportedDir string
	if err := c.QueryRow(init.ctx, "SHOW data_directory").Scan(&reportedDir); err != nil || reportedDir != logical {
		t.Fatalf("data_directory = %q, want %q; error = %v", reportedDir, logical, err)
	}
	postgresTestExec(t, init.ctx, c, "CREATE TABLE init_data (value integer)")
	postgresTestExec(t, init.ctx, c, "INSERT INTO init_data VALUES (7)")
	if err := c.Close(init.ctx); err != nil {
		t.Fatal(err)
	}
	// Redirect the configured path while the original cluster still owns PGDATA.
	nextAlias := alias + "-next"
	if err := os.Symlink(filepath.Dir(other), nextAlias); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(nextAlias, alias); err != nil {
		t.Fatal(err)
	}
	init.signal(t, syscall.SIGINT)
	init.finish(t, 0)
	init.requireLifecycle(t, postgresTestStarting, postgresTestUnix(socket), postgresTestReady, postgresTestFast, postgresTestAborting, postgresTestStopped)
	postgresTestAbsent(t, pidPath, socket, filepath.Join(other, "stuntgres.state"))

	tcp, tcpPort, _ := launchPostgresTestReady(t, dir, "", nil, false, func(port int) []string {
		return postgresTestArgs(dir, sockDir, "127.0.0.1", port)
	})
	tcpSocket := postgresTestSocket(sockDir, tcpPort)
	c = postgresTestConnect(t, tcp.ctx, "127.0.0.1", tcpPort)
	postgresTestValue(t, tcp.ctx, c, "SELECT value FROM init_data", 7)
	t.Logf("Unix init, fast shutdown and TCP restart with restored row: %s", time.Since(start))

	// This autocommitted change is visible, but QUIT must not replace the
	// generation published by the init phase's fast shutdown.
	postgresTestExec(t, tcp.ctx, c, "UPDATE init_data SET value = 9")
	postgresTestValue(t, tcp.ctx, c, "SELECT value FROM init_data", 9)
	tcp.signal(t, syscall.SIGTERM)
	tcp.waitLog(t, postgresTestSmart)
	postgresTestWaitForFence(t, tcp.ctx, "127.0.0.1", tcpPort)
	tcp.signal(t, syscall.SIGQUIT)
	tcp.finish(t, 0)
	tcp.requireLifecycle(t, postgresTestStarting, postgresTestTCP("IPv4", "127.0.0.1", tcpPort), postgresTestUnix(tcpSocket),
		postgresTestReady, postgresTestSmart, postgresTestImmediate)
	if got := strings.Count(init.logs()+tcp.logs(), postgresTestReady); got != 2 {
		t.Fatalf("two-phase ready count = %d, want 2", got)
	}
	postgresTestAbsent(t, pidPath, tcpSocket)

	probe, probePort, _ := launchPostgresTestReady(t, dir, "", []string{"PGDATA=" + dir}, false, func(port int) []string {
		return postgresTestArgs(dir, sockDir, "127.0.0.1", port)[2:]
	})
	probeSocket := postgresTestSocket(sockDir, probePort)
	c = postgresTestConnect(t, probe.ctx, "127.0.0.1", probePort)
	postgresTestValue(t, probe.ctx, c, "SELECT value FROM init_data", 7)
	if err := c.Close(probe.ctx); err != nil {
		t.Fatal(err)
	}
	probe.signal(t, syscall.SIGINT)
	probe.finish(t, 0)
	probe.requireLifecycle(t, postgresTestStarting, postgresTestTCP("IPv4", "127.0.0.1", probePort), postgresTestUnix(probeSocket),
		postgresTestReady, postgresTestFast, postgresTestAborting, postgresTestStopped)
	postgresTestAbsent(t, pidPath, probeSocket)
}

func TestServerPostgresCommandRetarget(t *testing.T) {
	// Keep both physical and configured paths below Linux's Unix socket limit.
	firstRoot, secondRoot, cwd := postgresTestSocketDir(t), postgresTestSocketDir(t), postgresTestSocketDir(t)
	firstDir, secondDir := filepath.Join(firstRoot, "data"), filepath.Join(secondRoot, "data")
	alias := filepath.Join(cwd, "current")
	for _, dir := range []string{firstDir, secondDir} {
		if err := os.MkdirAll(filepath.Join(dir, "sockets"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(firstRoot, alias); err != nil {
		t.Fatal(err)
	}
	port, _ := postgresTestPort(t, false)
	first := launchPostgresTest(t, cwd, nil, postgresTestArgs("current/data", "sockets", "", port)...)
	first.waitLog(t, postgresTestReady)
	second := launchPostgresTest(t, cwd, nil, postgresTestArgs(secondDir, "sockets", "", port)...)
	second.waitLog(t, postgresTestReady)

	firstSocketDir, secondSocketDir := filepath.Join(firstDir, "sockets"), filepath.Join(secondDir, "sockets")
	createRow := func(p *postgresTestProcess, dir string, value int) {
		conn := postgresTestConnect(t, p.ctx, dir, port)
		postgresTestExec(t, p.ctx, conn, "CREATE TABLE retarget_data (value integer)")
		postgresTestExec(t, p.ctx, conn, fmt.Sprintf("INSERT INTO retarget_data VALUES (%d)", value))
		if err := conn.Close(p.ctx); err != nil {
			t.Fatal(err)
		}
	}
	createRow(first, firstSocketDir, 7)
	createRow(second, secondSocketDir, 9)
	secondPID := filepath.Join(secondDir, "postmaster.pid")
	secondImage := filepath.Join(secondDir, "stuntgres.state")
	pidBefore, imageBefore := postgresTestRead(t, secondPID), postgresTestRead(t, secondImage)
	if err := os.Symlink(secondRoot, alias+"-next"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(alias+"-next", alias); err != nil {
		t.Fatal(err)
	}

	first.signal(t, syscall.SIGINT)
	first.finish(t, 0)
	firstSocket := postgresTestSocket(firstSocketDir, port)
	postgresTestAbsent(t, filepath.Join(firstDir, "postmaster.pid"), firstSocket, firstSocket+".lock")
	if postgresTestRead(t, secondPID) != pidBefore || postgresTestRead(t, secondImage) != imageBefore {
		t.Fatal("stopping first cluster changed live second cluster's PID record or state image")
	}
	secondConn := postgresTestConnect(t, second.ctx, secondSocketDir, port)
	postgresTestValue(t, second.ctx, secondConn, "SELECT value FROM retarget_data", 9)
	if err := secondConn.Close(second.ctx); err != nil {
		t.Fatal(err)
	}
	second.signal(t, syscall.SIGINT)
	second.finish(t, 0)

	restarted := launchPostgresTest(t, cwd, nil, postgresTestArgs(firstDir, "sockets", "", port)...)
	restarted.waitLog(t, postgresTestReady)
	conn := postgresTestConnect(t, restarted.ctx, firstSocketDir, port)
	postgresTestValue(t, restarted.ctx, conn, "SELECT value FROM retarget_data", 7)
	if err := conn.Close(restarted.ctx); err != nil {
		t.Fatal(err)
	}
	restarted.signal(t, syscall.SIGINT)
	restarted.finish(t, 0)
}

type postgresTestProcess struct {
	command *exec.Cmd
	ctx     context.Context
	started time.Time
	stderr  *bufio.Scanner
	stdout  bytes.Buffer
	lines   []string
	done    chan struct{}
	waitErr error
}

func launchPostgresTest(t *testing.T, cwd string, env []string, args ...string) *postgresTestProcess {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), testLiveness)
	t.Cleanup(cancel)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	defer w.Close()
	deadline, _ := ctx.Deadline()
	if err := r.SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	argv := append([]string{"-test.run=^TestServerPostgresCommandChild$", "--", "postgres"}, args...)
	cmd := exec.CommandContext(ctx, exe, argv...)
	cmd.Dir = cwd
	for _, entry := range cmd.Environ() {
		if !strings.HasPrefix(entry, "PG") && !strings.HasPrefix(entry, "POSTGRES_") && !strings.HasPrefix(entry, "STUNTGRES_") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Env = append(cmd.Env, "STUNTGRES_POSTGRES_COMMAND_TEST=1")
	cmd.Env = append(cmd.Env, env...)
	p := &postgresTestProcess{command: cmd, ctx: ctx, started: time.Now(), stderr: bufio.NewScanner(r), done: make(chan struct{})}
	cmd.Stderr, cmd.Stdout = w, &p.stdout
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		p.waitErr = cmd.Wait()
		close(p.done)
	}()
	t.Cleanup(func() {
		cancel()
		<-p.done
	})
	return p
}

func TestServerPostgresCommandChild(t *testing.T) {
	if os.Getenv("STUNTGRES_POSTGRES_COMMAND_TEST") != "1" {
		return
	}
	// Keep production argv dispatch, stdout/stderr and exit behavior intact.
	os.Args = append(os.Args[:1], os.Args[3:]...)
	main()
	os.Exit(0)
}

func (p *postgresTestProcess) logs() string {
	if len(p.lines) == 0 {
		return ""
	}
	return strings.Join(p.lines, "\n") + "\n"
}

func (p *postgresTestProcess) nextLog(t *testing.T) (string, bool) {
	t.Helper()
	if p.stderr.Scan() {
		line := p.stderr.Text()
		p.lines = append(p.lines, line)
		return line, true
	}
	if err := p.stderr.Err(); err != nil {
		t.Fatalf("reading child stderr: %v\n%s", err, p.logs())
	}
	return "", false
}

func (p *postgresTestProcess) waitLogOrExit(t *testing.T, message string) bool {
	t.Helper()
	for line, ok := p.nextLog(t); ok; line, ok = p.nextLog(t) {
		if strings.HasSuffix(line, "LOG:  "+message) {
			return true
		}
	}
	<-p.done
	return false
}

func (p *postgresTestProcess) waitLog(t *testing.T, message string) {
	t.Helper()
	if !p.waitLogOrExit(t, message) {
		t.Fatalf("child exited (%v) before logging %q:\n%s", p.waitErr, message, p.logs())
	}
}

func isPostgresTestBindConflict(logs string) bool {
	return strings.Contains(logs, "could not bind TCP/IP address") &&
		strings.Contains(logs, syscall.EADDRINUSE.Error())
}

func launchPostgresTestReady(
	t *testing.T,
	dataDir, cwd string,
	env []string,
	probeIPv6 bool,
	buildArgs func(port int) []string,
) (*postgresTestProcess, int, bool) {
	t.Helper()
	return launchPostgresTestReadyWithPicker(t, dataDir, cwd, env, probeIPv6, postgresTestPort, buildArgs)
}

func launchPostgresTestReadyWithPicker(
	t *testing.T,
	dataDir, cwd string,
	env []string,
	probeIPv6 bool,
	pickPort func(t *testing.T, probeIPv6 bool) (int, bool),
	buildArgs func(port int) []string,
) (*postgresTestProcess, int, bool) {
	t.Helper()
	if pickPort == nil {
		pickPort = postgresTestPort
	}
	_, stateErr := os.Stat(filepath.Join(dataDir, "stuntgres.state"))
	if stateErr != nil && !errors.Is(stateErr, os.ErrNotExist) {
		t.Fatal(stateErr)
	}
	hadState := stateErr == nil
	for attempt := 1; attempt <= postgresTestStartMaxAttempts; attempt++ {
		if attempt > 1 && !hadState && dataDir != "" {
			for _, name := range []string{"PG_VERSION", "stuntgres.state"} {
				if err := os.Remove(filepath.Join(dataDir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
			}
		}
		port, ipv6 := pickPort(t, probeIPv6)
		p := launchPostgresTest(t, cwd, env, buildArgs(port)...)
		if p.waitLogOrExit(t, postgresTestReady) {
			return p, port, ipv6
		}
		if attempt < postgresTestStartMaxAttempts && isPostgresTestBindConflict(p.logs()) {
			continue
		}
		t.Fatalf("child exited (%v) before logging %q:\n%s", p.waitErr, postgresTestReady, p.logs())
	}
	t.Fatalf("postgres did not start after %d attempts", postgresTestStartMaxAttempts)
	return nil, 0, false
}

func (p *postgresTestProcess) finish(t *testing.T, status int) {
	t.Helper()
	for _, ok := p.nextLog(t); ok; _, ok = p.nextLog(t) {
	}
	p.requireExit(t, status)
}

func (p *postgresTestProcess) reject(t *testing.T) {
	t.Helper()
	for line, ok := p.nextLog(t); ok; line, ok = p.nextLog(t) {
		if strings.Contains(line, postgresTestReady) || strings.Contains(line, "LOG:  listening on ") {
			t.Fatalf("failing startup reached a listener:\n%s", p.logs())
		}
	}
	p.requireExit(t, 1)
}

func (p *postgresTestProcess) requireExit(t *testing.T, status int) {
	t.Helper()
	<-p.done
	if got := p.command.ProcessState.ExitCode(); got != status {
		t.Fatalf("child exit = %d (%v), want %d; stdout %q, stderr:\n%s", got, p.waitErr, status, p.stdout.String(), p.logs())
	}
}

func (p *postgresTestProcess) signal(t *testing.T, signal syscall.Signal) {
	t.Helper()
	if err := p.command.Process.Signal(signal); err != nil {
		t.Fatalf("signal %v: %v\n%s", signal, err, p.logs())
	}
}

var postgresTestPrefix = regexp.MustCompile(`^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}\.\d{3} \S+ \[(\d+)\] `)

func (p *postgresTestProcess) requireLogs(t *testing.T, want ...string) {
	t.Helper()
	p.requireLogSequence(t, func(msg string) bool { return slices.Contains(want, msg) }, want)
}

func (p *postgresTestProcess) requireLifecycle(t *testing.T, messages ...string) {
	t.Helper()
	want := make([]string, len(messages))
	for i, message := range messages {
		want[i] = "LOG:  " + message
	}
	p.requireLogSequence(t, func(msg string) bool {
		return strings.HasPrefix(msg, "LOG:  starting ") || strings.HasPrefix(msg, "LOG:  listening on ") ||
			strings.HasPrefix(msg, "LOG:  received ") || msg == "LOG:  "+postgresTestAborting ||
			msg == "LOG:  "+postgresTestReady || msg == "LOG:  "+postgresTestStopped
	}, want)
}

func (p *postgresTestProcess) requireLogSequence(t *testing.T, match func(string) bool, want []string) {
	t.Helper()
	var got []string
	pid := strconv.Itoa(p.command.Process.Pid)
	for _, line := range p.lines {
		prefix := postgresTestPrefix.FindStringSubmatch(line)
		if prefix == nil || !match(strings.TrimPrefix(line, prefix[0])) {
			continue
		}
		if prefix[1] != pid {
			t.Fatalf("log PID = %s, want child PID %s: %q", prefix[1], pid, line)
		}
		got = append(got, strings.TrimPrefix(line, prefix[0]))
	}
	if !slices.Equal(got, want) {
		t.Fatalf("ordered child logs = %q, want %q; stderr:\n%s", got, want, p.logs())
	}
}

func (p *postgresTestProcess) requirePID(t *testing.T, dir, sockDir, address string, port int) string {
	t.Helper()
	path := filepath.Join(dir, "postmaster.pid")
	for _, target := range []struct {
		path string
		mode os.FileMode
	}{{dir, 0o700}, {path, 0o600}} {
		info, err := os.Stat(target.path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != target.mode {
			t.Fatalf("%s permissions = %o, want %o", target.path, got, target.mode)
		}
	}
	pid := postgresTestRead(t, path)
	lines := strings.Split(pid, "\n")
	if len(lines) != 9 || lines[0] != strconv.Itoa(p.command.Process.Pid) || lines[1] != dir ||
		lines[3] != strconv.Itoa(port) || lines[4] != sockDir || lines[5] != address || lines[7] != "ready   " || lines[8] != "" {
		t.Fatalf("postmaster.pid at readiness: %q", lines)
	}
	started, err := strconv.ParseInt(lines[2], 10, 64)
	if err != nil || started < p.started.Unix() || started > time.Now().Unix() {
		t.Fatalf("postmaster.pid startup time = %q, outside child lifetime", lines[2])
	}
	if marker := postgresTestRead(t, filepath.Join(dir, "PG_VERSION")); marker != "18\n" {
		t.Fatalf("PG_VERSION at readiness = %q, want 18\\n", marker)
	}
	return pid
}

func postgresTestDataDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "data")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func postgresTestSocketDir(t *testing.T) string {
	t.Helper()
	// Linux sockaddr_un has a 108-byte pathname field. A nested t.TempDir
	// can be longer than that once the PostgreSQL socket basename is added.
	dir, err := os.MkdirTemp("/tmp", "stuntgres-pg-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

const (
	postgresTestDefaultLocalPortRangeLo = 32768
	postgresTestDefaultLocalPortRangeHi = 60999
	postgresTestNonEphemeralMinPort     = 10000
	postgresTestNonEphemeralMaxPort     = 65534
	postgresTestPortProbeAttempts       = 64
	postgresTestStartMaxAttempts        = 10
)

func parsePostgresTestLocalPortRange(raw string) (lo, hi int, ok bool) {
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

func nonEphemeralPostgresTestPortRanges(lo, hi int) [][2]int {
	var ranges [][2]int
	if highLo := max(postgresTestNonEphemeralMinPort, hi+1); highLo <= postgresTestNonEphemeralMaxPort {
		ranges = append(ranges, [2]int{highLo, postgresTestNonEphemeralMaxPort})
	}
	if lowHi := min(postgresTestNonEphemeralMaxPort, lo-1); postgresTestNonEphemeralMinPort <= lowHi {
		ranges = append(ranges, [2]int{postgresTestNonEphemeralMinPort, lowHi})
	}
	return ranges
}

func probePostgresTestIPv6(port int) (available, ok bool, err error) {
	v6, err := net.Listen("tcp6", net.JoinHostPort("::1", strconv.Itoa(port)))
	if err == nil {
		if closeErr := v6.Close(); closeErr != nil {
			return false, false, closeErr
		}
		return true, true, nil
	}
	if errors.Is(err, syscall.EAFNOSUPPORT) || errors.Is(err, syscall.EADDRNOTAVAIL) || errors.Is(err, syscall.EPROTONOSUPPORT) {
		return false, true, nil
	}
	if errors.Is(err, syscall.EADDRINUSE) {
		return false, false, nil
	}
	return false, false, err
}

func postgresTestPort(t *testing.T, probeIPv6 bool) (int, bool) {
	t.Helper()
	lo, hi := postgresTestDefaultLocalPortRangeLo, postgresTestDefaultLocalPortRangeHi
	if raw, err := os.ReadFile("/proc/sys/net/ipv4/ip_local_port_range"); err == nil {
		if parsedLo, parsedHi, ok := parsePostgresTestLocalPortRange(string(raw)); ok {
			lo, hi = parsedLo, parsedHi
		}
	}
	for _, r := range nonEphemeralPostgresTestPortRanges(lo, hi) {
		span := r[1] - r[0] + 1
		for range postgresTestPortProbeAttempts {
			port := r[0] + rand.IntN(span)
			v4, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
			if err != nil {
				continue
			}
			ipv6 := false
			if probeIPv6 {
				var ok bool
				ipv6, ok, err = probePostgresTestIPv6(port)
				if err != nil {
					_ = v4.Close()
					t.Fatal(err)
				}
				if !ok {
					_ = v4.Close()
					continue
				}
			}
			if err := v4.Close(); err != nil {
				t.Fatal(err)
			}
			return port, ipv6
		}
	}
	for range postgresTestPortProbeAttempts {
		v4, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := v4.Addr().(*net.TCPAddr).Port
		ipv6 := false
		if probeIPv6 {
			var ok bool
			ipv6, ok, err = probePostgresTestIPv6(port)
			if err != nil {
				_ = v4.Close()
				t.Fatal(err)
			}
			if !ok {
				_ = v4.Close()
				continue
			}
		}
		if err := v4.Close(); err != nil {
			t.Fatal(err)
		}
		return port, ipv6
	}
	t.Fatal("could not find an available TCP port")
	return 0, false
}

func postgresTestSocket(dir string, port int) string {
	return filepath.Join(dir, ".s.PGSQL."+strconv.Itoa(port))
}

func postgresTestArgs(dir, sockDir, addresses string, port int) []string {
	return []string{"-D", dir, "-h", addresses, "-p", strconv.Itoa(port), "-k", sockDir}
}

func postgresTestTCP(family, addr string, port int) string {
	return fmt.Sprintf(`listening on %s address %q, port %d`, family, addr, port)
}

func postgresTestUnix(socket string) string {
	return fmt.Sprintf(`listening on Unix socket %q`, socket)
}

func postgresTestRead(t *testing.T, path string) string {
	t.Helper()
	value, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(value)
}

func postgresTestAbsent(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected %s to be absent: stat error %v", path, err)
		}
	}
}

func postgresTestConnectConfig(t *testing.T, host string, port int) *pgx.ConnConfig {
	t.Helper()
	t.Setenv("PGSERVICE", "")
	dsn := fmt.Sprintf("host=%s port=%d user=postgres dbname=postgres sslmode=disable target_session_attrs=any connect_timeout=0", host, port)
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.RuntimeParams = nil
	return cfg
}

func postgresTestConnect(t *testing.T, ctx context.Context, host string, port int) *pgx.Conn {
	t.Helper()
	c, err := pgx.ConnectConfig(ctx, postgresTestConnectConfig(t, host, port))
	if err != nil {
		t.Fatalf("connect to %s on port %d: %v", host, port, err)
	}
	t.Cleanup(func() { c.Close(ctx) })
	return c
}

func postgresTestWaitForFence(t *testing.T, ctx context.Context, host string, port int) {
	t.Helper()
	cfg := postgresTestConnectConfig(t, host, port)
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		c, err := pgx.ConnectConfig(ctx, cfg)
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.Is(err, syscall.ECONNREFUSED) ||
				(errors.As(err, &pgErr) && pgErr.Severity == "FATAL" && pgErr.Code == "57P03" && pgErr.Message == "the database system is shutting down") {
				return
			}
			t.Fatalf("unexpected result from a new startup during smart shutdown: %v", err)
		}
		if err := c.Close(ctx); err != nil {
			t.Fatal(err)
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			t.Fatal("smart shutdown kept admitting new sessions")
		}
	}
}

func postgresTestExec(t *testing.T, ctx context.Context, c *pgx.Conn, statement string) {
	t.Helper()
	if _, err := c.Exec(ctx, statement); err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
}

func postgresTestValue(t *testing.T, ctx context.Context, c *pgx.Conn, query string, want int) {
	t.Helper()
	var got int
	if err := c.QueryRow(ctx, query).Scan(&got); err != nil || got != want {
		t.Fatalf("%s = %d, %v; want %d", query, got, err, want)
	}
}

func TestServerPostgresCommandPortAllocation(t *testing.T) {
	t.Run("parse", func(t *testing.T) {
		valid := []struct {
			raw    string
			lo, hi int
		}{
			{"32768\t60999\n", 32768, 60999},
			{"1024 65535", 1024, 65535},
			{"  49152   65535 \n", 49152, 65535},
			{"1 1", 1, 1},
		}
		for _, tc := range valid {
			lo, hi, ok := parsePostgresTestLocalPortRange(tc.raw)
			if !ok || lo != tc.lo || hi != tc.hi {
				t.Errorf("parsePostgresTestLocalPortRange(%q) = (%d, %d, %v), want (%d, %d, true)", tc.raw, lo, hi, ok, tc.lo, tc.hi)
			}
		}

		invalid := []string{
			"",
			"32768",
			"32768 60999 70000",
			"abc 60999",
			"32768 def",
			"0 60999",
			"32768 65536",
			"60999 32768",
		}
		for _, raw := range invalid {
			if lo, hi, ok := parsePostgresTestLocalPortRange(raw); ok {
				t.Errorf("parsePostgresTestLocalPortRange(%q) = (%d, %d, true), want ok=false", raw, lo, hi)
			}
		}
	})

	t.Run("ranges", func(t *testing.T) {
		cases := []struct {
			name   string
			lo, hi int
			want   [][2]int
		}{
			{"linux-default", 32768, 60999, [][2]int{{61000, 65534}, {10000, 32767}}},
			{"covers-all", 1024, 65535, nil},
			{"covers-bounds", 10000, 65534, nil},
			{"below-min", 1024, 5000, [][2]int{{10000, 65534}}},
			{"above-max", 65535, 65535, [][2]int{{10000, 65534}}},
			{"only-low", 20000, 65534, [][2]int{{10000, 19999}}},
			{"only-high", 1024, 60000, [][2]int{{60001, 65534}}},
		}
		for _, tc := range cases {
			got := nonEphemeralPostgresTestPortRanges(tc.lo, tc.hi)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("%s: nonEphemeralPostgresTestPortRanges(%d, %d) = %v, want %v", tc.name, tc.lo, tc.hi, got, tc.want)
			}
		}
	})

	t.Run("allocate", func(t *testing.T) {
		lo, hi := postgresTestDefaultLocalPortRangeLo, postgresTestDefaultLocalPortRangeHi
		if raw, err := os.ReadFile("/proc/sys/net/ipv4/ip_local_port_range"); err == nil {
			if parsedLo, parsedHi, ok := parsePostgresTestLocalPortRange(string(raw)); ok {
				lo, hi = parsedLo, parsedHi
			}
		}
		hasNonEphemeral := len(nonEphemeralPostgresTestPortRanges(lo, hi)) > 0

		for _, probeIPv6 := range []bool{false, true} {
			for range 8 {
				port, _ := postgresTestPort(t, probeIPv6)
				if hasNonEphemeral {
					if port < postgresTestNonEphemeralMinPort || port > postgresTestNonEphemeralMaxPort {
						t.Fatalf("postgresTestPort(probeIPv6=%v) port = %d, want in [%d, %d]", probeIPv6, port, postgresTestNonEphemeralMinPort, postgresTestNonEphemeralMaxPort)
					}
					if port >= lo && port <= hi {
						t.Fatalf("postgresTestPort(probeIPv6=%v) port = %d lies inside ephemeral range [%d, %d]", probeIPv6, port, lo, hi)
					}
				}
				ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
				if err != nil {
					t.Fatalf("allocated port 127.0.0.1:%d is not free to bind: %v", port, err)
				}
				_ = ln.Close()
			}
		}
	})

	t.Run("bindConflict", func(t *testing.T) {
		positive := fmt.Sprintf(
			`2026-12-14 11:32:48.754 CET [7172] FATAL:  could not create any TCP/IP sockets for listen_addresses "127.0.0.1": could not bind TCP/IP address "127.0.0.1:41343": listen tcp4 127.0.0.1:41343: bind: %s`,
			syscall.EADDRINUSE.Error(),
		)
		if !isPostgresTestBindConflict(positive) {
			t.Fatalf("isPostgresTestBindConflict(%q) = false, want true", positive)
		}

		negatives := []string{
			"",
			`FATAL:  syntax error in file "/tmp/postgresql.conf" line 3`,
			`FATAL:  could not bind TCP/IP address "127.0.0.1:80": permission denied`,
			fmt.Sprintf(`FATAL:  unrelated error: %s`, syscall.EADDRINUSE.Error()),
		}
		for _, log := range negatives {
			if isPostgresTestBindConflict(log) {
				t.Errorf("isPostgresTestBindConflict(%q) = true, want false", log)
			}
		}
	})

	t.Run("retryBindConflict", func(t *testing.T) {
		busy, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer busy.Close()
		busyPort := busy.Addr().(*net.TCPAddr).Port

		dir, sockDir := postgresTestDataDir(t), postgresTestSocketDir(t)
		const confBody = "custom.retry_preserved = 'kept'\n"
		confPath := writeCLIConfig(t, dir, "postgresql.conf", confBody)

		attempts := 0
		p, port, _ := launchPostgresTestReadyWithPicker(t, dir, "", nil, false,
			func(t *testing.T, probeIPv6 bool) (int, bool) {
				attempts++
				if attempts == 1 {
					return busyPort, false
				}
				return postgresTestPort(t, probeIPv6)
			},
			func(port int) []string {
				return postgresTestArgs(dir, sockDir, "127.0.0.1", port)
			},
		)
		if attempts != 2 {
			t.Fatalf("launchPostgresTestReadyWithPicker attempts = %d, want 2", attempts)
		}
		if port == busyPort {
			t.Fatalf("port remained on occupied port %d", busyPort)
		}
		if got := postgresTestRead(t, confPath); got != confBody {
			t.Fatalf("postgresql.conf = %q, want %q", got, confBody)
		}
		c := postgresTestConnect(t, p.ctx, "127.0.0.1", port)
		var setting string
		if err := c.QueryRow(p.ctx, "SELECT current_setting('custom.retry_preserved')").Scan(&setting); err != nil || setting != "kept" {
			t.Fatalf("custom.retry_preserved = %q, err = %v; want %q", setting, err, "kept")
		}
		if err := c.Close(p.ctx); err != nil {
			t.Fatal(err)
		}
		p.signal(t, syscall.SIGINT)
		p.finish(t, 0)
	})
}
