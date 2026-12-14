package fixture

import (
	"context"
	"fmt"
	"net"
	"os"
	"reflect"
	"runtime"
	"strconv"
	"syscall"
	"testing"
	"time"
)

func TestPostgresCommandLocalPortRange(t *testing.T) {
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
			lo, hi, ok := parseLocalPortRange(tc.raw)
			if !ok || lo != tc.lo || hi != tc.hi {
				t.Errorf("parseLocalPortRange(%q) = (%d, %d, %v), want (%d, %d, true)", tc.raw, lo, hi, ok, tc.lo, tc.hi)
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
			if lo, hi, ok := parseLocalPortRange(raw); ok {
				t.Errorf("parseLocalPortRange(%q) = (%d, %d, true), want ok=false", raw, lo, hi)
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
			got := nonEphemeralPortRanges(tc.lo, tc.hi)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("%s: nonEphemeralPortRanges(%d, %d) = %v, want %v", tc.name, tc.lo, tc.hi, got, tc.want)
			}
		}
	})
}

func TestPostgresCommandNativeLoopbackHost(t *testing.T) {
	seen := make(map[string]struct{}, 64)
	for i := 0; i < 64; i++ {
		host := nativeLoopbackHost()
		if host == "127.0.0.1" {
			t.Fatalf("nativeLoopbackHost returned 127.0.0.1")
		}
		ip := net.ParseIP(host).To4()
		if ip == nil {
			t.Fatalf("nativeLoopbackHost returned invalid IPv4 address %q", host)
		}
		if ip[0] != 127 || ip[1] < 1 || ip[1] > 254 || ip[3] < 1 || ip[3] > 254 {
			t.Fatalf("nativeLoopbackHost returned out-of-range loopback address %q", host)
		}
		seen[host] = struct{}{}
	}
	if len(seen) < 2 {
		t.Fatalf("nativeLoopbackHost produced only %d distinct address across 64 calls", len(seen))
	}
	if runtime.GOOS == "linux" {
		host := nativeLoopbackHost()
		listener, err := net.Listen("tcp4", net.JoinHostPort(host, "0"))
		if err != nil {
			t.Fatalf("listen on %s:0 failed: %v", host, err)
		}
		if err := listener.Close(); err != nil {
			t.Fatalf("close listener on %s: %v", host, err)
		}
	}
}

func TestPostgresCommandAllocateNativePort(t *testing.T) {
	lo, hi := 32768, 60999
	if raw, err := os.ReadFile("/proc/sys/net/ipv4/ip_local_port_range"); err == nil {
		if parsedLo, parsedHi, ok := parseLocalPortRange(string(raw)); ok {
			lo, hi = parsedLo, parsedHi
		}
	}
	hasNonEphemeral := len(nonEphemeralPortRanges(lo, hi)) > 0

	for i := 0; i < 8; i++ {
		port, addr := allocateNativePort(t)
		wantAddr := fmt.Sprintf("127.0.0.1:%d", port)
		if addr != wantAddr {
			t.Fatalf("allocateNativePort addr = %q, want %q", addr, wantAddr)
		}
		if hasNonEphemeral {
			if port < 10000 || port > 65534 {
				t.Fatalf("allocateNativePort port = %d, want in [10000, 65534]", port)
			}
			if port >= lo && port <= hi {
				t.Fatalf("allocateNativePort port = %d lies inside ephemeral range [%d, %d]", port, lo, hi)
			}
		}
		ln, err := net.Listen("tcp4", addr)
		if err != nil {
			t.Fatalf("allocated port %s is not free to bind: %v", addr, err)
		}
		_ = ln.Close()
	}
}

func TestPostgresCommandIsNativeBindConflict(t *testing.T) {
	positive := fmt.Sprintf(
		`2026-12-14 10:34:51.029 CET [18720] FATAL:  could not create any TCP/IP sockets for listen_addresses "127.0.0.1": could not bind TCP/IP address "127.0.0.1:46203": listen tcp4 127.0.0.1:46203: bind: %s`,
		syscall.EADDRINUSE.Error(),
	)
	if !isNativeBindConflict(positive) {
		t.Fatalf("isNativeBindConflict(%q) = false, want true", positive)
	}

	negatives := []string{
		"",
		`FATAL:  syntax error in file "/tmp/postgresql.conf" line 3`,
		`FATAL:  could not bind TCP/IP address "127.0.0.1:80": permission denied`,
		fmt.Sprintf(`FATAL:  unrelated error: %s`, syscall.EADDRINUSE.Error()),
	}
	for _, log := range negatives {
		if isNativeBindConflict(log) {
			t.Errorf("isNativeBindConflict(%q) = true, want false", log)
		}
	}
}

func TestPostgresCommandStartNativeInitialRetriesBindConflict(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("native postgres process mode requires Linux")
	}

	busy, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	busyPort := busy.Addr().(*net.TCPAddr).Port
	busyAddr := busy.Addr().String()

	buildCtx, buildCancel := context.WithTimeout(context.Background(), ScenarioBudget)
	defer buildCancel()
	binary := builtServerCLI(t, buildCtx)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)

	f := &PostgresCommandFixture{
		Ctx:       ctx,
		User:      ServerUser,
		Password:  ServerPassword,
		Database:  ServerDatabase,
		SocketDir: ServerSocketDir(t),
		binary:    binary,
	}
	f.initNative(t)

	attempts := 0
	const configBody = "work_mem = '8MB'\n"
	f.startNativeInitial(t, configBody, func(t *testing.T) (string, int, string) {
		attempts++
		if attempts == 1 {
			return "127.0.0.1", busyPort, busyAddr
		}
		return allocateNativeEndpoint(t)
	})
	defer f.Stop(t)

	if attempts != 2 {
		t.Fatalf("startNativeInitial attempts = %d, want 2", attempts)
	}
	if f.Address == busyAddr {
		t.Fatalf("f.Address remained on occupied address %s", busyAddr)
	}
	if wantAddr := net.JoinHostPort(f.listenHost, strconv.Itoa(f.Port)); f.Address != wantAddr {
		t.Fatalf("f.Address = %q, want %q", f.Address, wantAddr)
	}
	cfgBytes, err := os.ReadFile(f.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	wantCfg := fmt.Sprintf("port = %d\n%s", f.Port, configBody)
	if string(cfgBytes) != wantCfg {
		t.Fatalf("postgresql.conf = %q, want %q", string(cfgBytes), wantCfg)
	}
}
