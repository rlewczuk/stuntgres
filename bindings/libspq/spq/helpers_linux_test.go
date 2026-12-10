//go:build linux

package spq

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"stuntgres/internal/pgsession"
)

var transportHostID atomic.Uint64

func testHost(t *testing.T) string {
	t.Helper()
	name := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '_'
	}, t.Name())
	host := fmt.Sprintf("transport_%s_%d", name, transportHostID.Add(1))
	t.Cleanup(func() {
		if err := dropCluster(host + ":5432"); err != nil {
			t.Error(err)
		}
	})
	return host
}

func openTest(t *testing.T) *Conn {
	t.Helper()
	c := Connect("host=" + testHost(t) + " dbname=app user=alice")
	t.Cleanup(c.Close)
	if c.Status() != ConnectionOK {
		t.Fatal(c.ErrorMessage())
	}
	return c
}

func openTestAt(t *testing.T, host string) *Conn {
	t.Helper()
	c := Connect("host=" + host + " dbname=app user=alice")
	t.Cleanup(c.Close)
	if c.Status() != ConnectionOK {
		t.Fatal(c.ErrorMessage())
	}
	return c
}

func waitReadable(t *testing.T, c *Conn) {
	t.Helper()
	fd := c.Socket()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var set syscall.FdSet
		if fd < 0 || fd/64 >= len(set.Bits) {
			t.Fatalf("invalid select fd %d", fd)
		}
		set.Bits[fd/64] |= 1 << uint(fd%64)
		left := time.Until(deadline)
		if left <= 0 {
			t.Fatal("readiness deadline expired")
		}
		tv := syscall.NsecToTimeval(left.Nanoseconds())
		n, err := syscall.Select(fd+1, &set, nil, nil, &tv)
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			t.Fatalf("select: %v", err)
		}
		if n != 1 {
			t.Fatal("readiness deadline expired")
		}
		return
	}
}

func fdIsReadable(fd int) bool { return fdReadable(fd) }

func transportJoined(t *testing.T, name string, done <-chan struct{}) {
	t.Helper()
	if done == nil {
		t.Errorf("%s completion absent", name)
		return
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Errorf("%s did not join", name)
	}
}

func transportRetired(t *testing.T, c *Conn, l *link, cancelDone <-chan struct{}) {
	t.Helper()
	for name, done := range map[string]<-chan struct{}{"worker": l.workerDone, "watcher": l.watchDone, "native": l.es.Completed, "cancel": cancelDone} {
		select {
		case <-done:
		default:
			t.Errorf("%s not completed when Close returned", name)
		}
	}
	if l.slot.Cancel(nil) {
		t.Error("command slot remains active")
	}
	if c.link.Load() != nil || c.cl != nil {
		t.Error("application ownership remains")
	}
}

func transportBadFDs(t *testing.T, fds ...int) {
	t.Helper()
	for _, fd := range fds {
		if fd < 0 {
			t.Errorf("missing original fd %d", fd)
			continue
		}
		_, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_GETFD, 0)
		if errno != syscall.EBADF {
			t.Errorf("fd %d not EBADF: %v", fd, errno)
		}
	}
}

func transportResourcesRetired(t *testing.T, c *Conn) {
	t.Helper()
	if c.Status() != ConnectionBad {
		t.Error("retired connection is not ConnectionBad")
	}
	if c.Socket() != -1 || c.CancelFD() != -1 || c.in.appFD != -1 || c.in.workFD != -1 {
		t.Error("retired connection retained descriptors")
	}
	if c.cancelR != nil || c.cancelDone != nil {
		t.Error("retired connection retained cancellation reader ownership")
	}
	if c.link.Load() != nil || c.cl != nil {
		t.Error("retired connection retained application ownership")
	}
}

func transportPartial(t *testing.T, cancel bool) (*Conn, []int, <-chan struct{}) {
	t.Helper()
	c := &Conn{connProto: connProto{status: ConnectionBad, params: make(map[string]string)}, cancelW: -1}
	c.in.appFD, c.in.workFD = -1, -1
	t.Cleanup(c.Close)
	if err := c.in.init(); err != nil {
		t.Fatal(err)
	}
	fds := []int{c.in.appFD, c.in.workFD}
	if cancel {
		r, w, err := socketpair()
		if err != nil {
			t.Fatal(err)
		}
		c.cancelR = os.NewFile(uintptr(r), "libspq-cancel-test")
		c.cancelW = w
		c.cancelDone = make(chan struct{})
		fds = append(fds, r, w)
		go c.cancelLoop()
	}
	return c, fds, c.cancelDone
}

func transportUnstarted(t *testing.T) (*Conn, *link) {
	t.Helper()
	host := testHost(t)
	c, _, _ := transportPartial(t, true)
	cl := clusterTestGet(t, host+":5432")
	es, id, _, err := cl.admit(context.Background(), "alice", "app", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { clusterTestEnd(t, es) })
	l := c.ownSession(cl, es, id)
	if c.link.Load() != l || c.cl != cl || cl.open != 1 {
		t.Fatal("native owner not published before startup")
	}
	return c, l
}

type transportPanic struct {
	transport
	fired bool
}

func (p *transportPanic) Send(tag byte, body []byte) error {
	if tag == 'T' && !p.fired {
		p.fired = true
		panic("dispatch witness")
	}
	return p.transport.Send(tag, body)
}

func transportTerminal(t *testing.T, c *Conn, l *link, code, text string) {
	t.Helper()
	transportJoined(t, "worker", l.workerDone)
	transportJoined(t, "watcher", l.watchDone)
	transportJoined(t, "native", l.es.Completed)
	if l.slot.Cancel(nil) {
		t.Error("command slot not cleared")
	}
	moved, dead := c.in.take()
	if !dead {
		t.Error("inbox not dead")
	}
	errors := 0
	for _, m := range moved {
		if m.tag != 'E' {
			continue
		}
		errors++
		fields, err := decodeErrorFields(m.body)
		if err != nil {
			t.Error(err)
			continue
		}
		values := make(map[byte]string)
		for _, f := range fields {
			values[f.Code] = f.Value
		}
		if values['S'] != "FATAL" || values['V'] != "FATAL" || values['C'] != code || values['M'] != text {
			t.Errorf("terminal fields=%v", values)
		}
	}
	if code == "" {
		if errors != 0 {
			t.Errorf("unexpected terminal errors: %d", errors)
		}
	} else if errors != 1 {
		t.Errorf("terminal errors=%d want 1", errors)
	}
	for range 2 {
		more, dead := c.in.take()
		if len(more) != 0 || !dead || !fdIsReadable(c.Socket()) {
			t.Error("dead readiness not persistent")
		}
	}
}

func transportNoFatal(t *testing.T, c *Conn, l *link) {
	t.Helper()
	if l.sess.FatalAttempted() || strings.Contains(c.ErrorMessage(), "FATAL") {
		t.Error("application Close attempted FATAL")
	}
	c.in.mu.Lock()
	defer c.in.mu.Unlock()
	for _, m := range c.in.q {
		if m.tag == 'E' {
			t.Error("application Close queued error diagnostic")
		}
	}
}

var _ pgsession.Transport = (*transportPanic)(nil)
