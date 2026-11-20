//go:build linux

package spq

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"sync"
	"syscall"
	"testing"
	"time"
)

// fdReadable deliberately panics on select errors: an invalid descriptor must
// fail the test, rather than masquerade as an empty inbox.
func fdReadable(fd int) bool {
	n, err := selectInboxFD(fd, false, 0, syscall.Select)
	if err != nil {
		panic(fmt.Sprintf("select(%d): %v", fd, err))
	}
	return n == 1
}

// selectInboxFD rebuilds select's in/out arguments after EINTR. A timed wait
// keeps its original deadline; a zero wait remains a nonblocking probe.
func selectInboxFD(fd int, writable bool, wait time.Duration, selectFn func(int, *syscall.FdSet, *syscall.FdSet, *syscall.FdSet, *syscall.Timeval) (int, error)) (int, error) {
	var set syscall.FdSet
	if fd < 0 || fd/64 >= len(set.Bits) {
		panic(fmt.Sprintf("descriptor outside select range: %d", fd))
	}
	var deadline time.Time
	if wait > 0 {
		deadline = time.Now().Add(wait)
	}
	for {
		set = syscall.FdSet{}
		set.Bits[fd/64] |= 1 << uint(fd%64)
		read, write := &set, (*syscall.FdSet)(nil)
		if writable {
			read, write = nil, &set
		}
		left := wait
		if wait > 0 {
			left = time.Until(deadline)
			if left <= 0 {
				return 0, nil
			}
		}
		tv := syscall.NsecToTimeval(left.Nanoseconds())
		n, err := selectFn(fd+1, read, write, nil, &tv)
		if err != syscall.EINTR {
			return n, err
		}
	}
}

func TestSPQInboxSelectInterrupted(t *testing.T) {
	for _, tt := range []struct {
		name     string
		queued   bool
		writable bool
		closed   bool
		wait     time.Duration
		want     int
		err      error
	}{
		{name: "idle"},
		{name: "readable", queued: true, want: 1},
		{name: "writable", writable: true, want: 1},
		{name: "timed readable", queued: true, wait: 10 * time.Second, want: 1},
		{name: "closed", closed: true, want: -1, err: syscall.EBADF},
	} {
		t.Run(tt.name, func(t *testing.T) {
			in := newInboxTest(t)
			fd := in.appFD
			if tt.queued {
				pushInboxTest(t, in, 'Q', []byte("q"))
			}
			if tt.closed {
				in.close()
			}
			interrupts := 2
			previous := tt.wait
			selectFn := func(nfd int, read, write, except *syscall.FdSet, tv *syscall.Timeval) (int, error) {
				set := read
				if tt.writable {
					set = write
				}
				if nfd != fd+1 || set == nil || except != nil || (read != nil) == tt.writable || (write != nil) != tt.writable {
					t.Fatal("select arguments lost descriptor or direction")
				}
				var want syscall.FdSet
				want.Bits[fd/64] |= 1 << uint(fd%64)
				if *set != want {
					t.Fatal("select descriptor set was not rebuilt")
				}
				left := time.Duration(tv.Sec)*time.Second + time.Duration(tv.Usec)*time.Microsecond
				if left < 0 || left > previous || (tt.wait == 0 && left != 0) {
					t.Fatalf("select timeout=%v after %v, original wait %v", left, previous, tt.wait)
				}
				previous = left
				if interrupts > 0 {
					interrupts--
					*set = syscall.FdSet{}
					*tv = syscall.Timeval{Sec: 3600}
					return -1, syscall.EINTR
				}
				return syscall.Select(nfd, read, write, except, tv)
			}
			n, err := selectInboxFD(fd, tt.writable, tt.wait, selectFn)
			if n != tt.want || err != tt.err {
				t.Fatalf("select after EINTR=%d %v, want %d %v", n, err, tt.want, tt.err)
			}
		})
	}
}

func newInboxTest(t *testing.T) *inbox {
	t.Helper()
	in := new(inbox)
	if err := in.init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { in.close() })
	if in.appFD < 0 || in.workFD < 0 || in.appFD == in.workFD {
		t.Fatalf("invalid socketpair: %d, %d", in.appFD, in.workFD)
	}
	return in
}

func checkInboxTest(t *testing.T, in *inbox, count, size int, dead bool) {
	t.Helper()
	in.mu.Lock()
	defer in.mu.Unlock()
	wantWake := count > 0 || dead
	if len(in.q) != count || in.size != size || in.dead != dead || in.wakeSet != wantWake {
		t.Fatalf("state: count=%d size=%d dead=%v wake=%v; want %d %d %v %v",
			len(in.q), in.size, in.dead, in.wakeSet, count, size, dead, wantWake)
	}
	if got := fdReadable(in.appFD); got != wantWake {
		t.Fatalf("readability=%v, want %v", got, wantWake)
	}
}

func pushInboxTest(t *testing.T, in *inbox, tag byte, body []byte) {
	t.Helper()
	if err := in.push(tag, body); err != nil {
		t.Fatal(err)
	}
}

func TestSPQInboxInvariant(t *testing.T) {
	if inboxLimit != 1048576 {
		t.Fatalf("inboxLimit=%d, want 1048576", inboxLimit)
	}
	in := newInboxTest(t)
	checkInboxTest(t, in, 0, 0, false)
	first, second := []byte("alpha"), []byte("beta")
	pushInboxTest(t, in, 'A', first)
	first[0] = 'X'
	checkInboxTest(t, in, 1, 5, false)
	pushInboxTest(t, in, 'B', second)
	second[0] = 'Y'
	checkInboxTest(t, in, 2, 9, false)
	moved, dead := in.take()
	if dead || len(moved) != 2 {
		t.Fatalf("take: len=%d dead=%v", len(moved), dead)
	}
	if moved[0].tag != 'A' || string(moved[0].body) != "alpha" || moved[1].tag != 'B' || string(moved[1].body) != "beta" {
		t.Fatalf("copy/FIFO mismatch: %+v", moved)
	}
	checkInboxTest(t, in, 0, 0, false)
	for range 2 {
		moved, dead = in.take()
		if len(moved) != 0 || dead {
			t.Fatalf("empty take: len=%d dead=%v", len(moved), dead)
		}
		checkInboxTest(t, in, 0, 0, false)
	}
	in.setClosing(true)
	checkInboxTest(t, in, 0, 0, false)
	if err := in.push('R', []byte("rejected")); err != errClosing || err == nil || err.Error() != "libspq: connection is closing" {
		t.Fatalf("closing error: %v", err)
	}
	checkInboxTest(t, in, 0, 0, false)
	in.setClosing(false)
	checkInboxTest(t, in, 0, 0, false)
	pushInboxTest(t, in, 'P', []byte("pending"))
	checkInboxTest(t, in, 1, 7, false)
	for range 2 {
		in.markDead()
		checkInboxTest(t, in, 1, 7, true)
	}
	moved, dead = in.take()
	if !dead || len(moved) != 1 || moved[0].tag != 'P' || string(moved[0].body) != "pending" {
		t.Fatalf("dead take: %+v, %v", moved, dead)
	}
	checkInboxTest(t, in, 0, 0, true)
	for range 2 {
		moved, dead = in.take()
		if len(moved) != 0 || !dead {
			t.Fatalf("terminal take: len=%d dead=%v", len(moved), dead)
		}
		checkInboxTest(t, in, 0, 0, true)
	}
	pushInboxTest(t, in, 'D', []byte("discard"))
	checkInboxTest(t, in, 1, 7, true)
	in.setClosing(true)
	checkInboxTest(t, in, 1, 7, true)
	a, b := in.appFD, in.workFD
	in.reset()
	checkInboxTest(t, in, 0, 0, false)
	in.mu.Lock()
	closing := in.closing
	in.mu.Unlock()
	if closing || in.appFD != a || in.workFD != b {
		t.Fatal("reset changed descriptors or retained closing")
	}
	pushInboxTest(t, in, 'N', []byte("new"))
	checkInboxTest(t, in, 1, 3, false)
	moved, dead = in.take()
	if dead || len(moved) != 1 || moved[0].tag != 'N' || string(moved[0].body) != "new" {
		t.Fatalf("post-reset take: %+v %v", moved, dead)
	}
	checkInboxTest(t, in, 0, 0, false)

	t.Run("pushNow", func(t *testing.T) {
		in := newInboxTest(t)
		full := bytes.Repeat([]byte{'f'}, 1048576)
		pushInboxTest(t, in, 'F', full)
		checkInboxTest(t, in, 1, 1048576, false)
		in.setClosing(true)
		owned := []byte("owned")
		done := make(chan struct{})
		go func() { in.pushNow(message{tag: 'O', body: owned}); close(done) }()
		t.Cleanup(func() {
			in.setClosing(true)
			in.take()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Error("pushNow did not join")
			}
		})
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("pushNow waited at capacity while closing")
		}
		owned[0] = 'O'
		checkInboxTest(t, in, 2, 1048581, false)
		moved, dead := in.take()
		if dead || len(moved) != 2 || moved[0].tag != 'F' || !bytes.Equal(moved[0].body, full) || moved[1].tag != 'O' || string(moved[1].body) != "Owned" {
			t.Fatalf("pushNow ownership/FIFO mismatch: count=%d dead=%v", len(moved), dead)
		}
		checkInboxTest(t, in, 0, 0, false)
		in.pushNow(message{tag: 'Z', body: []byte("drop")})
		checkInboxTest(t, in, 1, 4, false)
		in.reset()
		checkInboxTest(t, in, 0, 0, false)
	})

	t.Run("descriptor lifecycle", func(t *testing.T) {
		in := new(inbox)
		if err := in.init(); err != nil {
			t.Fatal(err)
		}
		closed := false
		t.Cleanup(func() {
			if !closed {
				in.close()
			}
		})
		a, b := in.appFD, in.workFD
		for _, fd := range []int{a, b} {
			for _, flag := range []struct{ cmd, mask int }{{syscall.F_GETFL, syscall.O_NONBLOCK}, {syscall.F_GETFD, syscall.FD_CLOEXEC}} {
				value, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), uintptr(flag.cmd), 0)
				if errno != 0 || int(value)&flag.mask == 0 {
					t.Fatalf("fcntl(%d,%d)=%d %v", fd, flag.cmd, value, errno)
				}
			}
			kind, err := syscall.GetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_TYPE)
			if err != nil || kind != syscall.SOCK_STREAM {
				t.Fatalf("socket type=%d error=%v", kind, err)
			}
		}
		writable := func() {
			t.Helper()
			n, err := selectInboxFD(a, true, 0, syscall.Select)
			if err != nil || n != 1 {
				t.Fatalf("writable select=%d %v", n, err)
			}
		}
		checkInboxTest(t, in, 0, 0, false)
		writable()
		pushInboxTest(t, in, 'Q', []byte("q"))
		checkInboxTest(t, in, 1, 1, false)
		writable()
		in.markDead()
		checkInboxTest(t, in, 1, 1, true)
		writable()
		in.reset()
		checkInboxTest(t, in, 0, 0, false)
		if in.appFD != a || in.workFD != b {
			t.Fatal("reset replaced descriptors")
		}
		closed = true
		in.close()
		// No descriptor-allocating operation occurs between close and fcntl.
		for _, fd := range []int{a, b} {
			_, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_GETFD, 0)
			if errno != syscall.EBADF {
				t.Errorf("closed descriptor %d: %v, want EBADF", fd, errno)
			}
		}
		if in.appFD != -1 || in.workFD != -1 {
			t.Fatalf("closed fields=%d,%d", in.appFD, in.workFD)
		}
	})
}

// Only Cond.Wait calls this Unlock; push's ordinary unlock uses in.mu directly.
// The notification therefore witnesses registration of a real condition waiter.
type inboxWaitLocker struct {
	mu      *sync.Mutex
	waiting chan struct{}
}

func (l *inboxWaitLocker) Lock() { l.mu.Lock() }
func (l *inboxWaitLocker) Unlock() {
	select {
	case l.waiting <- struct{}{}:
	default:
	}
	l.mu.Unlock()
}

func TestSPQInboxBackpressure(t *testing.T) {
	for _, closing := range []bool{false, true} {
		t.Run(fmt.Sprintf("closing=%v", closing), func(t *testing.T) {
			in := newInboxTest(t)
			waiting := make(chan struct{}, 1)
			in.space = sync.NewCond(&inboxWaitLocker{mu: &in.mu, waiting: waiting})
			full := bytes.Repeat([]byte{'f'}, 1048576)
			pushInboxTest(t, in, 'F', full)
			checkInboxTest(t, in, 1, 1048576, false)
			done := make(chan error, 1)
			joined := make(chan struct{})
			go func() { defer close(joined); done <- in.push('S', []byte("small")) }()
			t.Cleanup(func() {
				in.setClosing(true)
				select {
				case <-joined:
				case <-time.After(10 * time.Second):
					t.Error("blocked pusher did not join")
				}
			})
			select {
			case <-waiting:
			case <-time.After(10 * time.Second):
				t.Fatal("push did not enter Cond.Wait")
			}
			in.mu.Lock()
			in.mu.Unlock()
			select {
			case err := <-done:
				t.Fatalf("push completed before release: %v", err)
			default:
			}
			checkInboxTest(t, in, 1, 1048576, false)
			if closing {
				in.setClosing(true)
				select {
				case err := <-done:
					if err != errClosing {
						t.Fatalf("closing result: %v", err)
					}
				case <-time.After(10 * time.Second):
					t.Fatal("closing did not release push")
				}
				checkInboxTest(t, in, 1, 1048576, false)
			} else {
				var drained []message
				var dead bool
				select {
				case err := <-func() <-chan error { drained, dead = in.take(); return done }():
					if err != nil {
						t.Fatal(err)
					}
				case <-time.After(10 * time.Second):
					t.Fatal("take did not release push")
				}
				if dead || len(drained) != 1 || drained[0].tag != 'F' || !bytes.Equal(drained[0].body, full) {
					t.Fatal("full body was not drained intact")
				}
				checkInboxTest(t, in, 1, 5, false)
			}
			moved, dead := in.take()
			if dead || len(moved) != 1 {
				t.Fatalf("final take: %d %v", len(moved), dead)
			}
			if closing {
				if moved[0].tag != 'F' || !bytes.Equal(moved[0].body, full) {
					t.Fatal("closing changed queued bytes")
				}
			} else if moved[0].tag != 'S' || string(moved[0].body) != "small" {
				t.Fatal("resumed push body mismatch")
			}
			checkInboxTest(t, in, 0, 0, false)
		})
	}
	t.Run("threshold and empty bodies", func(t *testing.T) {
		in := newInboxTest(t)
		pushInboxTest(t, in, 'Z', nil)
		pushInboxTest(t, in, 'Y', []byte{})
		checkInboxTest(t, in, 2, 0, false)
		in.take()
		checkInboxTest(t, in, 0, 0, false)
		large := bytes.Repeat([]byte{'L'}, 1048577)
		pushInboxTest(t, in, 'L', large)
		checkInboxTest(t, in, 1, 1048577, false)
		moved, dead := in.take()
		if dead || len(moved) != 1 || moved[0].tag != 'L' || !bytes.Equal(moved[0].body, large) {
			t.Fatal("oversized body mismatch")
		}
		checkInboxTest(t, in, 0, 0, false)
		below := bytes.Repeat([]byte{'b'}, 1048575)
		pushInboxTest(t, in, 'B', below)
		checkInboxTest(t, in, 1, 1048575, false)
		pushInboxTest(t, in, 'C', []byte("xy"))
		checkInboxTest(t, in, 2, 1048577, false)
		moved, dead = in.take()
		if dead || len(moved) != 2 || moved[0].tag != 'B' || !bytes.Equal(moved[0].body, below) || moved[1].tag != 'C' || string(moved[1].body) != "xy" {
			t.Fatal("crossing threshold mismatch")
		}
		checkInboxTest(t, in, 0, 0, false)
	})
}

func TestSPQInboxConcurrent(t *testing.T) {
	in := newInboxTest(t)
	done := make(chan error, 1)
	joined := make(chan struct{})
	go func() {
		defer close(joined)
		for i := range 10000 {
			var body [4]byte
			binary.BigEndian.PutUint32(body[:], uint32(i))
			if err := in.push('N', body[:]); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	t.Cleanup(func() {
		in.setClosing(true)
		select {
		case <-joined:
		case <-time.After(10 * time.Second):
			t.Error("producer did not join")
		}
	})
	next := 0
	for next < 10000 {
		n, err := selectInboxFD(in.appFD, false, 10*time.Second, syscall.Select)
		if err != nil || n != 1 {
			t.Fatalf("wait readable: %d %v (received %d)", n, err, next)
		}
		moved, dead := in.take()
		if dead {
			t.Fatal("unexpected terminal state")
		}
		for _, m := range moved {
			if next >= 10000 || m.tag != 'N' || len(m.body) != 4 {
				t.Fatalf("invalid numbered message at %d: %+v", next, m)
			}
			if got := binary.BigEndian.Uint32(m.body); got != uint32(next) {
				t.Fatalf("sequence: got %d want %d", got, next)
			}
			next++
		}
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("producer did not complete")
	}
	<-joined
	checkInboxTest(t, in, 0, 0, false)
	moved, dead := in.take()
	if len(moved) != 0 || dead || next != 10000 {
		t.Fatalf("final count=%d pending=%d dead=%v", next, len(moved), dead)
	}
	checkInboxTest(t, in, 0, 0, false)
}
