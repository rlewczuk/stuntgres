//go:build linux || darwin || dragonfly || freebsd || netbsd || openbsd

package pgserver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

const clusterTestPort = 5548

func clusterSocketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "sgs-") // Socket path length is bounded by sockaddr_un.
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func clusterSocketPath(dir string) string { return filepath.Join(dir, ".s.PGSQL.5548") }

func writeSocketLock(t *testing.T, path, record string) {
	t.Helper()
	if err := os.WriteFile(path+".lock", []byte(record), 0600); err != nil {
		t.Fatal(err)
	}
}

func stagedSocketLockRecord(t *testing.T, pid int, stage, socket string) (string, os.FileInfo) {
	t.Helper()
	dirInfo, err := os.Lstat(stage)
	if err != nil {
		t.Fatal(err)
	}
	socketInfo, err := os.Lstat(socket)
	if err != nil {
		t.Fatal(err)
	}
	d, s := dirInfo.Sys().(*syscall.Stat_t), socketInfo.Sys().(*syscall.Stat_t)
	return fmt.Sprintf("%010d\nstuntgres-unix-v1\n%s %d %d %d %d\n", pid, filepath.Base(stage), uint64(d.Dev), uint64(d.Ino), uint64(s.Dev), uint64(s.Ino)), socketInfo
}

func publishedSocketLockRecord(t *testing.T, pid int, socket string) string {
	t.Helper()
	stage := filepath.Join(filepath.Dir(socket), ".ABCDEFG")
	if err := os.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	record, _ := stagedSocketLockRecord(t, pid, stage, socket)
	if err := os.Remove(stage); err != nil {
		t.Fatal(err)
	}
	return record
}

func deadSocketOwner(t *testing.T) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testLiveness)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^$")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid
}

func testSocketListener(t *testing.T, path string) *net.UnixListener {
	t.Helper()
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	l.SetUnlinkOnClose(false)
	t.Cleanup(func() { _ = l.Close() })
	return l
}

func assertSocketFilesGone(t *testing.T, socket string) {
	t.Helper()
	for _, path := range []string{socket, socket + ".lock"} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected %s to be gone, stat error: %v", path, err)
		}
	}
}

func assertSocketDialDenied(t *testing.T, path string) {
	t.Helper()
	conn, err := net.DialTimeout("unix", path, testLiveness)
	if conn != nil {
		_ = conn.Close()
	}
	if !errors.Is(err, syscall.EACCES) {
		t.Fatalf("expected socket mode to deny dial, got %v", err)
	}
}

func TestServerClusterUnixPublishesOnlyOwnedInode(t *testing.T) {
	dir := clusterSocketDir(t)
	path := clusterSocketPath(dir)
	writeSocketLock(t, path, fmt.Sprintf("%d\n", os.Getpid()))
	record, err := os.Lstat(path + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	stage, err := newUnixSocketStage(path, record)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := stage.close(); err != nil {
			t.Error(err)
		}
	}()
	l := testSocketListener(t, stage.bindPath())
	defer l.Close()

	// Oppose publication with a symlink after bind but before setting the mode.
	// The chmod must still target the protected socket, and link must not replace
	// the public entry.
	victim := filepath.Join(dir, "ordinary")
	if err := os.WriteFile(victim, nil, 0600); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(victim)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, path); err != nil {
		t.Fatal(err)
	}
	if err := stage.setMode(0777); err != nil {
		t.Fatal(err)
	}
	if err := stage.publish(); !errors.Is(err, os.ErrExist) {
		t.Fatalf("publication over an occupied pathname: %v", err)
	}
	after, err := os.Stat(victim)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) || before.Mode() != after.Mode() {
		t.Fatal("configured socket mode changed an unrelated inode")
	}
	if got, err := os.Readlink(path); err != nil || got != victim {
		t.Fatalf("replacement symlink disturbed: %q, %v", got, err)
	}
}

func TestServerClusterUnixOwnership(t *testing.T) {
	t.Run("fresh lock failure rolls back only its own creation", func(t *testing.T) {
		dir := clusterSocketDir(t)
		path := clusterSocketPath(dir)
		directory, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer directory.Close()
		noLocks := func(int, int) error { return syscall.ENOLCK }
		if _, _, _, err := claimSocketLock(directory, filepath.Base(path)+".lock", noLocks); !errors.Is(err, syscall.ENOLCK) {
			t.Fatalf("advisory lock failure not retained: %v", err)
		}
		assertSocketFilesGone(t, path)
		existingRecord := fmt.Sprintf("%d\n", os.Getpid())
		writeSocketLock(t, path, existingRecord)
		if _, _, _, err := claimSocketLock(directory, filepath.Base(path)+".lock", noLocks); !errors.Is(err, syscall.ENOLCK) {
			t.Fatalf("advisory lock failure on preexisting lock not retained: %v", err)
		}
		if got, err := os.ReadFile(path + ".lock"); err != nil || string(got) != existingRecord {
			t.Fatalf("preexisting lock disturbed on failure: %v", err)
		}
	})
	t.Run("same process keeps live owner", func(t *testing.T) {
		dir := clusterSocketDir(t)
		owner, err := listenUnix(dir, clusterTestPort, 0777)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { owner.stop(); _ = owner.release() })
		lockPath := clusterSocketPath(dir) + ".lock"
		before, err := os.ReadFile(lockPath)
		if err != nil {
			t.Fatal(err)
		}
		if other, err := listenUnix(dir, clusterTestPort, 0777); err == nil {
			other.stop()
			_ = other.release()
			t.Fatal("a second claimant in the same process replaced the live owner")
		}
		lock, err := os.ReadFile(lockPath)
		pidText, _, _ := strings.Cut(string(lock), "\n")
		pid, pidErr := strconv.Atoi(pidText)
		if err != nil || pidErr != nil || pid != os.Getpid() || string(lock) != string(before) {
			t.Fatalf("live lock record was not preserved: %q, %v", lock, err)
		}
		clusterDial(t, owner.Addr())
	})

	t.Run("dead native header before staging can restart", func(t *testing.T) {
		dir := clusterSocketDir(t)
		writeSocketLock(t, clusterSocketPath(dir), fmt.Sprintf("%010d\nstuntgres-unix-v1\n", deadSocketOwner(t)))
		owner, err := listenUnix(dir, clusterTestPort, 0777)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { owner.stop(); _ = owner.release() })
		clusterDial(t, owner.Addr())
	})

	t.Run("concurrent reclaimers leave one working owner", func(t *testing.T) {
		dir := clusterSocketDir(t)
		path := clusterSocketPath(dir)
		dead := deadSocketOwner(t)
		if err := testSocketListener(t, path).Close(); err != nil {
			t.Fatal(err)
		}
		writeSocketLock(t, path, publishedSocketLockRecord(t, dead, path))
		type result struct {
			l   *unixSocketListener
			err error
		}
		start := make(chan struct{})
		finished := make(chan result, 2)
		for range 2 {
			go func() {
				<-start
				l, err := listenUnix(dir, clusterTestPort, 0777)
				finished <- result{l: l, err: err}
			}()
		}
		close(start)
		first, second := <-finished, <-finished
		for _, r := range []result{first, second} {
			if r.l != nil {
				t.Cleanup(func() { r.l.stop(); _ = r.l.release() })
			}
		}
		if (first.err == nil) == (second.err == nil) {
			t.Fatalf("expected one owner, got %v and %v", first.err, second.err)
		}
		owner := first.l
		if owner == nil {
			owner = second.l
		}
		clusterDial(t, owner.Addr())
		owner.stop()
		if err := owner.release(); err != nil {
			t.Fatal(err)
		}
		assertSocketFilesGone(t, path)
	})

	t.Run("interrupted publication requires its recorded alias", func(t *testing.T) {
		dead := deadSocketOwner(t)
		for _, scenario := range []string{"recorded alias", "interrupted PID transfer", "private stage denies dial", "unrelated second alias", "unrelated third alias"} {
			t.Run(scenario, func(t *testing.T) {
				dir := clusterSocketDir(t)
				path := clusterSocketPath(dir)
				const entry = ".ABCDEFG"
				private := filepath.Join(dir, entry)
				if err := os.Mkdir(private, 0700); err != nil {
					t.Fatal(err)
				}
				staged := filepath.Join(private, "s")
				if err := testSocketListener(t, staged).Close(); err != nil {
					t.Fatal(err)
				}
				if scenario == "private stage denies dial" {
					if err := os.Chmod(staged, 0070); err != nil {
						t.Fatal(err)
					}
					if runtime.GOOS == "linux" && os.Geteuid() != 0 {
						assertSocketDialDenied(t, staged)
					}
				} else if err := os.Link(staged, path); err != nil {
					t.Fatal(err)
				}
				record, socketInfo := stagedSocketLockRecord(t, dead, private, staged)
				var tail string
				if scenario == "interrupted PID transfer" {
					_, tail, _ = strings.Cut(record, "\n")
					record = "2147483647\n" + tail
				}
				writeSocketLock(t, path, record)

				extra := filepath.Join(dir, "unrelated")
				switch scenario {
				case "interrupted PID transfer":
					// Leave exactly the bytes present after claiming the old
					// record, without advancing to any ownership cleanup.
					lock, err := os.OpenFile(path+".lock", os.O_RDWR, 0)
					if err != nil {
						t.Fatal(err)
					}
					writeErr := writeSocketOwnerPID(lock, dead)
					if err := errors.Join(writeErr, lock.Close()); err != nil {
						t.Fatal(err)
					}
					got, err := os.ReadFile(path + ".lock")
					if err != nil || string(got) != fmt.Sprintf("%010d\n%s", dead, tail) {
						t.Fatalf("interrupted transfer disturbed its recovery record: %q, %v", got, err)
					}
				case "unrelated second alias":
					if err := os.Rename(staged, extra); err != nil {
						t.Fatal(err)
					}
				case "unrelated third alias":
					if err := os.Link(staged, extra); err != nil {
						t.Fatal(err)
					}
				}
				owner, err := listenUnix(dir, clusterTestPort, 0777)
				if owner != nil {
					t.Cleanup(func() { owner.stop(); _ = owner.release() })
				}
				if scenario == "recorded alias" || scenario == "interrupted PID transfer" || scenario == "private stage denies dial" {
					if err != nil {
						t.Fatal(err)
					}
					if _, err := os.Lstat(private); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("abandoned private alias survived recovery: %v", err)
					}
					clusterDial(t, owner.Addr())
					return
				}
				if err == nil {
					t.Fatal("restart accepted a socket with an unrelated alias")
				}
				untouched := []string{path, extra}
				if scenario == "unrelated third alias" {
					untouched = append(untouched, staged)
				}
				for _, name := range untouched {
					if info, err := os.Lstat(name); err != nil || !os.SameFile(socketInfo, info) {
						t.Fatalf("refused recovery disturbed %q: %v", name, err)
					}
				}
				if got, err := os.ReadFile(path + ".lock"); err != nil || string(got) != record {
					t.Fatalf("refused recovery changed the dead owner's lock: %v", err)
				}
			})
		}
	})

	t.Run("unsafe collisions remain intact", func(t *testing.T) {
		dead := deadSocketOwner(t)
		kinds := []string{"malformed lock", "empty lock", "live PID", "symlink lock", "ordinary socket entry", "symlink socket entry", "live socket",
			"dead PostgreSQL-format lock", "unmarked PID-only lock"}
		if runtime.GOOS == "linux" && os.Geteuid() != 0 {
			kinds = append(kinds, "untracked public socket denies dial")
		}
		for _, kind := range kinds {
			t.Run(kind, func(t *testing.T) {
				dir := clusterSocketDir(t)
				path := clusterSocketPath(dir)
				lockRecord := fmt.Sprintf("%010d\nstuntgres-unix-v1\n", dead)
				var checkSocket bool
				switch kind {
				case "malformed lock":
					lockRecord += "unrelated contents\n"
				case "empty lock":
					lockRecord = ""
				case "live PID":
					lockRecord = fmt.Sprintf("%010d\nstuntgres-unix-v1\n", os.Getpid())
				case "ordinary socket entry":
					if err := os.WriteFile(path, []byte("not a socket"), 0600); err != nil {
						t.Fatal(err)
					}
					checkSocket = true
				case "symlink socket entry":
					if err := os.Symlink("missing", path); err != nil {
						t.Fatal(err)
					}
					checkSocket = true
				case "live socket":
					testSocketListener(t, path)
					lockRecord = publishedSocketLockRecord(t, dead, path)
					checkSocket = true
				case "untracked public socket denies dial":
					if err := testSocketListener(t, path).Close(); err != nil {
						t.Fatal(err)
					}
					if err := os.Chmod(path, 0070); err != nil {
						t.Fatal(err)
					}
					assertSocketDialDenied(t, path)
					checkSocket = true
				case "dead PostgreSQL-format lock", "unmarked PID-only lock":
					if err := testSocketListener(t, path).Close(); err != nil {
						t.Fatal(err)
					}
					if kind == "dead PostgreSQL-format lock" {
						lockRecord = fmt.Sprintf("%d\n/var/lib/postgresql/data\n1710000000\n%d\n%s\n", dead, clusterTestPort, dir)
					} else {
						lockRecord = fmt.Sprintf("%010d\n", dead)
					}
					checkSocket = true
				}
				if kind == "symlink lock" {
					if err := os.Symlink("missing", path+".lock"); err != nil {
						t.Fatal(err)
					}
				} else {
					writeSocketLock(t, path, lockRecord)
				}
				oldLock, err := os.Lstat(path + ".lock")
				if err != nil {
					t.Fatal(err)
				}
				var oldSocket os.FileInfo
				if checkSocket {
					oldSocket, err = os.Lstat(path)
					if err != nil {
						t.Fatal(err)
					}
				}
				if owner, err := listenUnix(dir, clusterTestPort, 0777); err == nil {
					owner.stop()
					_ = owner.release()
					t.Fatal("unsafe socket collision was accepted")
				}
				if got, err := os.Lstat(path + ".lock"); err != nil || !os.SameFile(oldLock, got) {
					t.Fatalf("foreign lock inode was disturbed: %v", err)
				}
				if oldLock.Mode().IsRegular() {
					if got, err := os.ReadFile(path + ".lock"); err != nil || string(got) != lockRecord {
						t.Fatalf("foreign lock contents were disturbed: %v", err)
					}
				}
				if checkSocket {
					if got, err := os.Lstat(path); err != nil || !os.SameFile(oldSocket, got) {
						t.Fatalf("foreign socket entry was disturbed: %v", err)
					}
				}
			})
		}
	})

	t.Run("cleanup preserves replacements", func(t *testing.T) {
		dir := clusterSocketDir(t)
		path := clusterSocketPath(dir)
		owner, err := listenUnix(dir, clusterTestPort, 0777)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { owner.stop(); _ = owner.release() })
		for _, entry := range []string{path, path + ".lock"} {
			if err := os.Rename(entry, entry+".old"); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(entry, []byte("replacement"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		owner.stop()
		if err := owner.release(); err == nil {
			t.Fatal("replacement collision was not reported")
		}
		for _, entry := range []string{path, path + ".lock"} {
			if got, err := os.ReadFile(entry); err != nil || string(got) != "replacement" {
				t.Fatalf("replacement %q was not preserved: %v", entry, err)
			}
		}
	})
}

func TestServerClusterUnixLifecycle(t *testing.T) {
	config := func(dir, listen string) Config {
		return Config{Listen: listen, Cluster: &ClusterConfig{
			Settings: []string{"unix_socket_directories=" + dir, "port=5548"},
			HBA:      []HBARule{{Type: "local", Method: "trust"}, {Type: "host", Address: "all", Method: "trust"}},
		}}
	}
	t.Run("socket uses effective permission bits", func(t *testing.T) {
		for _, tc := range []struct {
			assignment string
			mode       os.FileMode
		}{{"unix_socket_permissions=0700", 0700}, {"unix_socket_permissions=511", 0777}} {
			t.Run(tc.assignment, func(t *testing.T) {
				dir := clusterSocketDir(t)
				cfg := config(dir, "")
				cfg.Cluster.Settings = append(cfg.Cluster.Settings, tc.assignment)
				s := embeddedStart(t, cfg)
				path := clusterSocketPath(dir)
				info, err := os.Lstat(path)
				if err != nil {
					t.Fatal(err)
				}
				if info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != tc.mode {
					t.Fatalf("socket mode is %v, want socket with %04o permissions", info.Mode(), tc.mode)
				}
				conn, reader := clusterDial(t, s.UnixAddr())
				clusterStartupPacket(t, conn, "user", "postgres")
				expectClusterAuthOK(t, reader)
				clusterReadReady(t, reader)
			})
		}
	})
	t.Run("partial startup rolls back", func(t *testing.T) {
		tcp, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer tcp.Close()
		writer := new(embeddedSwitchWriter)
		dir := clusterSocketDir(t)
		cfg := config(dir, tcp.Addr().String())
		cfg.Cluster.Settings[1] = "port=" + fmt.Sprint(tcp.Addr().(*net.TCPAddr).Port)
		cfg.LogWriter = writer
		s := embeddedOpen(t, cfg)
		if err := s.Prepare(); err != nil {
			t.Fatal(err)
		}
		if err := s.Start(); err == nil {
			t.Fatal("bound occupied TCP port")
		}
		embeddedWait(t, s.Done())
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
			t.Fatalf("rollback left socket resources: %v, %v", entries, err)
		}
		if strings.Contains(writer.text(), "server started") || strings.Contains(writer.text(), "server stopped") {
			t.Fatal("failed startup reported a running server")
		}
	})
	t.Run("required log failure cleans the bound socket", func(t *testing.T) {
		dir := clusterSocketDir(t)
		cfg := config(dir, "")
		writer := new(embeddedSwitchWriter)
		cfg.LogWriter = writer
		s := embeddedOpen(t, cfg)
		if err := s.Prepare(); err != nil {
			t.Fatal(err)
		}
		failure := errors.New("required log failure")
		writer.set(failure)
		if err := s.Start(); !errors.Is(err, failure) {
			t.Fatalf("got %v", err)
		}
		embeddedWait(t, s.Done())
		assertSocketFilesGone(t, clusterSocketPath(dir))
	})
	for _, mode := range []string{"parent", "abort", "failed accept"} {
		t.Run(mode, func(t *testing.T) {
			parent, cancel := context.WithCancel(context.Background())
			defer cancel()
			dir := clusterSocketDir(t)
			s, err := Start(parent, config(dir, "127.0.0.1:0"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Close() })
			for _, addr := range []net.Addr{s.Addr(), s.UnixAddr()} {
				conn, reader := clusterDial(t, addr)
				clusterStartupPacket(t, conn, "user", "postgres")
				expectClusterAuthOK(t, reader)
				clusterReadReady(t, reader)
			}
			switch mode {
			case "parent":
				cancel()
			case "abort":
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
			case "failed accept":
				if err := s.core.unix.Close(); err != nil {
					t.Fatal(err)
				}
			}
			embeddedWait(t, s.Done())
			if mode == "failed accept" && !errors.Is(s.Err(), net.ErrClosed) {
				t.Fatalf("Unix accept error not retained: %v", s.Err())
			}
			assertSocketFilesGone(t, clusterSocketPath(dir))
			if conn, err := net.DialTimeout("tcp", s.Addr().String(), testLiveness); err == nil {
				_ = conn.Close()
				t.Fatal("TCP still admitted after complete Unix/TCP shutdown")
			}
		})
	}
}

func TestServerPostgresSmartDrainPreservesPendingCancel(t *testing.T) {
	dir := clusterSocketDir(t)
	s := embeddedStart(t, Config{Postgres: true, Cluster: &ClusterConfig{
		Settings: []string{"listen_addresses=", "unix_socket_directories=" + dir, "port=5548"},
		HBA:      []HBARule{{Type: "local", Method: "trust"}},
	}})
	mutateClusterRoles(t, s.cluster, "CREATE TABLE drain_input (n integer)")
	conn, reader := clusterDial(t, s.UnixAddr())
	clusterStartupPacket(t, conn, "user", "postgres")
	expectClusterAuthOK(t, reader)
	var cancelPacket []byte
startup:
	for {
		tag, body := nextClusterFrame(t, reader)
		switch tag {
		case 'K':
			cancelPacket = append(appendInt32(appendInt32(nil, uint32(8+len(body))), cancelRequestCode), body...)
		case 'Z':
			break startup
		case 'E':
			t.Fatalf("startup failed: %v", errorFields(body))
		}
	}
	if len(cancelPacket) != 16 {
		t.Fatalf("missing protocol 3.0 BackendKeyData: cancel packet length %d", len(cancelPacket))
	}
	send := func(conn net.Conn, packet []byte) {
		t.Helper()
		if n, err := conn.Write(packet); n != len(packet) || err != nil {
			t.Fatalf("write %d of %d bytes: %v", n, len(packet), err)
		}
	}
	query := appendString(nil, "COPY drain_input FROM STDIN")
	send(conn, framingPacket('Q', uint32(4+len(query)), query))
	if tag, _ := nextClusterFrame(t, reader); tag != 'G' {
		t.Fatalf("expected CopyInResponse, got %c", tag)
	}

	cancelConn, cancelReader := clusterDial(t, s.UnixAddr())
	send(cancelConn, appendInt32(appendInt32(nil, 8), sslRequestCode))
	// The negotiation reply proves this socket is owned before the fence,
	// without classifying the following startup message as a login or cancel.
	if reply, err := cancelReader.ReadByte(); reply != 'N' || err != nil {
		t.Fatalf("encryption negotiation: %q, %v", reply, err)
	}
	send(cancelConn, cancelPacket[:8])
	wait, cancelWait := context.WithCancel(context.Background())
	cancelWait()
	if err := s.PostgresShutdown(wait, PostgresSmart); !errors.Is(err, context.Canceled) {
		t.Fatalf("smart shutdown did not wait for the COPY session: %v", err)
	}
	fresh, freshReader := clusterDial(t, s.UnixAddr())
	clusterStartupPacket(t, fresh, "user", "postgres")
	tag, body := nextClusterFrame(t, freshReader)
	fields := errorFields(body)
	if tag != 'E' || fields["severity"] != "FATAL" || fields["code"] != "57P03" ||
		fields["message"] != "the database system is shutting down" {
		t.Fatalf("fresh startup during smart drain: %c %v", tag, fields)
	}

	send(cancelConn, cancelPacket[8:])
	if _, err := cancelReader.ReadByte(); !errors.Is(err, io.EOF) {
		t.Fatalf("expected the CancelRequest socket to close without a reply, got %v", err)
	}
	// Complete one COPY record to reach the engine's logical cancel boundary.
	send(conn, framingPacket('d', 6, []byte("1\n")))
	send(conn, framingPacket('c', 4, nil))
	tag, body = nextClusterFrame(t, reader)
	fields = errorFields(body)
	if tag != 'E' || fields["code"] != "57014" || fields["message"] != "canceling statement due to user request" {
		t.Fatalf("pre-fence CancelRequest did not cancel COPY: %c %v", tag, fields)
	}
	if tag, _ := nextClusterFrame(t, reader); tag != 'Z' {
		t.Fatalf("expected ReadyForQuery after cancellation, got %c", tag)
	}
	send(conn, framingPacket('X', 4, nil))
	ctx, cancel := context.WithTimeout(context.Background(), testLiveness)
	defer cancel()
	if err := s.PostgresShutdown(ctx, PostgresSmart); err != nil {
		t.Fatal(err)
	}
}
