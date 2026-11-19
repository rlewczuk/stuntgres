//go:build libspq && cgo && linux && libspqtest

package main

import (
	"context"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"stuntgres/bindings/libspq/spq"
)

func TestSPQConnRecoveredDescriptorLifetime(t *testing.T) {
	const childEnv = "LIBSPQ_TEST_DESCRIPTOR_LIFETIME"
	if os.Getenv(childEnv) != "1" {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSPQConnRecoveredDescriptorLifetime$", "-test.count=1")
		cmd.Env = append(os.Environ(), childEnv+"=1")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("descriptor subprocess: %v (%v)\n%s", err, ctx.Err(), output)
		}
		return
	}
	for _, recoverConn := range []bool{true, false} {
		name := "normal finish"
		if recoverConn {
			name = "recovered connection"
		}
		t.Run(name, func(t *testing.T) {
			host := "t-cabi-lifetime-normal"
			if recoverConn {
				host = "t-cabi-lifetime-recovery"
			}
			c := lifetimeConnect("host=" + host + " dbname=postgres user=postgres")
			if c.c == nil {
				t.Fatal("SPQconnectdb returned NULL")
			}
			t.Cleanup(func() {
				if c.c != nil {
					c.finish()
				}
			})
			if c.status() != int(spq.ConnectionOK) {
				t.Fatal(c.errorMessage())
			}
			g := c.goConn()
			fds := []int{g.Socket(), g.CancelFD()}
			if fds[0] < 0 || fds[1] < 0 || fds[0] == fds[1] {
				t.Fatalf("invalid actual Go descriptors: %v", fds)
			}
			if c.socket() != fds[0] || c.cancelFD() != fds[1] {
				t.Fatal("C getters do not expose actual Go descriptors")
			}
			original := []syscall.Stat_t{lifetimeStat(t, fds[0]), lifetimeStat(t, fds[1])}
			if recoverConn {
				// Corrupt only the actual connection's parameter map. The ordinary
				// ParameterStatus message must panic inside parse/recoverCall.
				params := reflect.ValueOf(g).Elem().FieldByName("params")
				*(*map[string]string)(unsafe.Pointer(params.UnsafeAddr())) = nil
				query := "SET application_name = 'cabi-lifetime-recovery'"
				if !g.SendQuery(&query) {
					t.Fatal(g.ErrorMessage())
				}
				deadline := time.Now().Add(10 * time.Second)
				for g.Status() == spq.ConnectionOK {
					if time.Now().After(deadline) {
						t.Fatal("recovery deadline expired")
					}
					result, wait := g.GetResult()
					if g.Status() == spq.ConnectionBad {
						break
					}
					if wait {
						lifetimeWaitReadable(t, g.Socket(), deadline)
					} else if result == nil {
						t.Fatal("SET completed without genuine recovery")
					}
				}
				if !strings.Contains(g.ErrorMessage(), "libspq: internal error: assignment to entry in nil map\n") {
					t.Fatalf("wrong recovery diagnostic: %q", g.ErrorMessage())
				}
			} else {
				c.finish()
			}
			if g.Status() != spq.ConnectionBad || g.Socket() != -1 || g.CancelFD() != -1 {
				t.Fatal("actual Go descriptors were not retired")
			}
			for _, fd := range fds {
				var stat syscall.Stat_t
				if err := syscall.Fstat(fd, &stat); err != syscall.EBADF {
					t.Fatalf("original descriptor %d not closed: %v", fd, err)
				}
			}
			sentinels := lifetimeReuse(t, fds, original)
			for _, sentinel := range sentinels {
				sentinel.check(t)
			}
			if recoverConn {
				if c.status() != int(spq.ConnectionBad) || c.socket() != -1 || c.cancelFD() != -1 {
					t.Fatal("C exposes a stale recovered descriptor or status")
				}
				if !strings.Contains(c.errorMessage(), "libspq: internal error: assignment to entry in nil map\n") {
					t.Fatal("recovered C error is not readable")
				}
				for _, sentinel := range sentinels {
					sentinel.check(t)
				}
				c.finish()
			}
			for _, sentinel := range sentinels {
				sentinel.check(t)
			}
			// SPQfinish deleted the C object, not this retained Go reference.
			// A repeated Go Close must not retire reused descriptor numbers.
			g.Close()
			for _, sentinel := range sentinels {
				sentinel.check(t)
			}
		})
	}
}

func lifetimeWaitReadable(t *testing.T, fd int, deadline time.Time) {
	t.Helper()
	p := struct {
		fd              int32
		events, revents int16
	}{fd: int32(fd), events: 1}
	for {
		left := time.Until(deadline)
		if fd < 0 || left <= 0 {
			t.Fatal("readiness deadline expired or descriptor retired prematurely")
		}
		n, _, errno := syscall.Syscall(syscall.SYS_POLL, uintptr(unsafe.Pointer(&p)), 1, uintptr((left+time.Millisecond-1)/time.Millisecond))
		if errno == syscall.EINTR {
			continue
		}
		if errno != 0 || n != 1 || p.revents&1 == 0 {
			t.Fatalf("readiness poll: n=%d events=%#x error=%v", n, p.revents, errno)
		}
		return
	}
}

func lifetimeStat(t *testing.T, fd int) syscall.Stat_t {
	t.Helper()
	var stat syscall.Stat_t
	if err := syscall.Fstat(fd, &stat); err != nil {
		t.Fatalf("fstat(%d): %v", fd, err)
	}
	return stat
}

func lifetimeSameFD(a, b syscall.Stat_t) bool {
	return a.Dev == b.Dev && a.Ino == b.Ino && a.Mode == b.Mode && a.Rdev == b.Rdev
}

type lifetimeSentinel struct {
	fd, peer int
	stat     syscall.Stat_t
}

func lifetimeReuse(t *testing.T, targets []int, original []syscall.Stat_t) []lifetimeSentinel {
	t.Helper()
	var found []lifetimeSentinel
	for range 256 {
		pair, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM|syscall.SOCK_CLOEXEC|syscall.SOCK_NONBLOCK, 0)
		if err != nil {
			t.Fatalf("allocate owned sentinel pair: %v", err)
		}
		t.Cleanup(func() {
			for _, fd := range pair {
				if err := syscall.Close(fd); err != nil {
					t.Errorf("close owned sentinel %d: %v", fd, err)
				}
			}
		})
		for end, fd := range pair {
			for i, target := range targets {
				if fd == target {
					stat := lifetimeStat(t, fd)
					if lifetimeSameFD(stat, original[i]) {
						t.Fatalf("descriptor %d still has original identity", fd)
					}
					found = append(found, lifetimeSentinel{fd, pair[1-end], stat})
				}
			}
		}
		if len(found) == len(targets) {
			return found
		}
	}
	t.Fatalf("could not reacquire retired descriptors %v using owned allocations", targets)
	return nil
}

func (s lifetimeSentinel) check(t *testing.T) {
	t.Helper()
	if !lifetimeSameFD(lifetimeStat(t, s.fd), s.stat) {
		t.Fatalf("sentinel %d identity changed", s.fd)
	}
	flags, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(s.fd), syscall.F_GETFD, 0)
	if errno != 0 || flags != syscall.FD_CLOEXEC {
		t.Fatalf("sentinel %d descriptor flags changed: %#x %v", s.fd, flags, errno)
	}
	for _, ends := range [][2]int{{s.fd, s.peer}, {s.peer, s.fd}} {
		if n, err := syscall.Write(ends[0], []byte{'s'}); err != nil || n != 1 {
			t.Fatalf("sentinel write(%d): %d %v", ends[0], n, err)
		}
		var data [1]byte
		if n, err := syscall.Read(ends[1], data[:]); err != nil || n != 1 || data[0] != 's' {
			t.Fatalf("sentinel read(%d): %d %q %v", ends[1], n, data, err)
		}
	}
}
