//go:build linux

package spq

import (
	"fmt"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

func cancelState(t *testing.T, c *Conn, want TransactionStatus) {
	t.Helper()
	if got := c.TransactionStatus(); got != want {
		t.Fatalf("transaction status %v, want %v", got, want)
	}
}

func cancelOne(t *testing.T, r *Result) {
	t.Helper()
	if r == nil || r.Status() != TuplesOK || r.NTuples() != 1 || r.NFields() != 1 {
		t.Fatalf("select 1: want one-row, one-field TuplesOK, got %+v", r)
	}
	v, null := r.Value(0, 0)
	if null || string(v) != "1" {
		t.Fatalf("select 1 value %q, null=%v", v, null)
	}
}

func cancelError(t *testing.T, r *Result) {
	t.Helper()
	if r == nil || r.Status() != FatalError {
		t.Fatalf("want FatalError, got %+v", r)
	}
	for field, want := range map[byte]string{'C': "57014", 'M': "canceling statement due to user request"} {
		got, present := r.ErrorField(field)
		if !present || got != want {
			t.Fatalf("diagnostic %c = %q, present=%v, want %q", field, got, present, want)
		}
	}
}

func cancelCollect(t *testing.T, c *Conn, started time.Time) {
	t.Helper()
	rs := collect(t, c) // Uses waitReadable's ten-second readiness bound through terminal.
	if time.Since(started) >= 10*time.Second {
		t.Fatal("cancellation-to-terminal exceeded ten seconds")
	}
	if len(rs) != 1 {
		t.Fatalf("cancellation returned %d results, want exactly one", len(rs))
	}
	cancelError(t, rs[0])
}

func cancelSleep(t *testing.T, c, observer *Conn) {
	t.Helper()
	pid := c.BackendPID()
	query := "select pg_sleep(30)"
	if !c.SendQuery(&query) {
		t.Fatal(c.ErrorMessage())
	}
	probe := fmt.Sprintf("select exists (select 1 from pg_stat_activity where pid = %d and state = 'active' and query = 'select pg_sleep(30)' and wait_event = 'PgSleep')", pid)
	deadline := time.Now().Add(10 * time.Second)
	for {
		r := exec(t, observer, probe)
		if r == nil || r.Status() != TuplesOK || r.NTuples() != 1 || r.NFields() != 1 {
			t.Fatalf("PgSleep observer: want one boolean row, got %+v", r)
		}
		v, null := r.Value(0, 0)
		if null || (string(v) != "t" && string(v) != "f") {
			t.Fatalf("PgSleep observer value %q, null=%v", v, null)
		}
		if time.Now().After(deadline) {
			t.Fatalf("PgSleep admission deadline, last observation %q", v)
		}
		if string(v) == "t" {
			return
		}
		runtime.Gosched()
	}
}

// Stack headers, not optimized receiver arguments, identify goroutines.
func cancelStacks() map[string]string {
	buf := make([]byte, 65536)
	for {
		n := runtime.Stack(buf, true)
		if n == len(buf) {
			buf = make([]byte, len(buf)*2)
			continue
		}
		stacks := make(map[string]string)
		for _, stack := range strings.Split(string(buf[:n]), "\n\n") {
			header, _, _ := strings.Cut(stack, "\n")
			fields := strings.Fields(header)
			if len(fields) >= 2 && fields[0] == "goroutine" {
				stacks[fields[1]] = stack
			}
		}
		return stacks
	}
}

func cancelReaderID(t *testing.T, before map[string]string) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var ids []string
		for id, stack := range cancelStacks() {
			if _, existed := before[id]; !existed && strings.Contains(stack, "(*Conn).cancelLoop(") {
				ids = append(ids, id)
			}
		}
		if len(ids) == 1 {
			return ids[0]
		}
		if len(ids) > 1 || time.Now().After(deadline) {
			t.Fatalf("want one newly opened cancellation reader, got %v", ids)
		}
		runtime.Gosched()
	}
}

func cancelToken(t *testing.T, fd int) [8]byte {
	t.Helper()
	var token [8]byte
	if n, _, err := syscall.Recvfrom(fd, token[:], syscall.MSG_PEEK|syscall.MSG_DONTWAIT); err != nil || n != len(token) {
		t.Fatalf("cancel identity snapshot: n=%d err=%v", n, err)
	}
	return token
}

func cancelAdmissionBlocked(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		for _, stack := range cancelStacks() {
			header, _, _ := strings.Cut(stack, "\n")
			waiting := strings.Contains(header, "[sync.Mutex.Lock") || strings.Contains(header, "[semacquire")
			refreshing := strings.Contains(stack, "(*Session).refreshEncoding(") ||
				strings.Contains(stack, "(*SettingsStore).ClientEncoding(")
			if waiting && refreshing && strings.Contains(stack, "internal/pgsession.(*Session).Dispatch(") {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("Dispatch did not block in encoding refresh at the settings gate")
		}
		runtime.Gosched()
	}
}

func cancelIdleAcknowledged(t *testing.T, c *Conn, readerID string) {
	t.Helper()
	raw, err := c.cancelR.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		var n int
		var peekErr error
		var b [8]byte
		if err := raw.Control(func(fd uintptr) {
			n, _, peekErr = syscall.Recvfrom(int(fd), b[:], syscall.MSG_PEEK|syscall.MSG_DONTWAIT)
		}); err != nil {
			t.Fatal(err)
		}
		empty := peekErr == syscall.EAGAIN || peekErr == syscall.EWOULDBLOCK
		if !empty && (peekErr != nil || n == 0) {
			t.Fatalf("cancel queue peek: n=%d err=%v", n, peekErr)
		}
		// Ordering matters: only a stack sampled AFTER an empty queue is evidence.
		if empty {
			stack := cancelStacks()[readerID]
			header, _, _ := strings.Cut(stack, "\n")
			if strings.Contains(header, "[IO wait") && strings.Contains(stack, "(*Conn).cancelLoop(") &&
				strings.Contains(stack, "os.(*File).Read(") && strings.Contains(stack, "runtime_pollWait(") {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("reader %s did not acknowledge cancellation request", readerID)
		}
		runtime.Gosched()
	}
}

func cancelJoined(t *testing.T, name string, done <-chan struct{}) {
	t.Helper()
	transportJoined(t, name, done)
	select {
	case <-done:
	default:
		t.Fatalf("%s remains active", name)
	}
}

func cancelClosed(t *testing.T, c *Conn, readerDone <-chan struct{}) {
	t.Helper()
	select {
	case <-readerDone:
	default:
		t.Fatal("Close returned before cancellation reader joined")
	}
	if c.CancelFD() != -1 || c.RequestCancel() {
		t.Fatal("closed connection exports a cancellation writer")
	}
}

func TestSPQCancelRunning(t *testing.T) {
	host := testHost(t)
	c, observer := openTestAt(t, host), openTestAt(t, host)
	cancelSleep(t, c, observer)
	started := time.Now()
	done := make(chan struct{})
	var requested bool
	go func() { requested = c.RequestCancel(); close(done) }()
	t.Cleanup(func() { transportJoined(t, "RequestCancel", done) })
	cancelJoined(t, "RequestCancel", done)
	if !requested {
		t.Fatal("live RequestCancel returned false")
	}
	cancelCollect(t, c, started)
	cancelState(t, c, TransIdle)
	cancelOne(t, exec(t, c, "select 1"))
	cancelState(t, c, TransIdle)
}

func TestSPQCancelIdle(t *testing.T) {
	before := cancelStacks()
	c := openTest(t)
	readerID := cancelReaderID(t, before)
	cancelState(t, c, TransIdle)
	if !c.RequestCancel() {
		t.Fatal("idle RequestCancel returned false")
	}
	cancelOne(t, exec(t, c, "select 1"))
	cancelState(t, c, TransIdle)
	cancelIdleAcknowledged(t, c, readerID)
	for range 2 {
		cancelOne(t, exec(t, c, "select 1"))
		cancelState(t, c, TransIdle)
	}
}

func TestSPQCancelFD(t *testing.T) {
	host := testHost(t)
	c, observer := openTestAt(t, host), openTestAt(t, host)
	cancelSleep(t, c, observer)
	if c.CancelFD() < 0 {
		t.Fatal("live cancellation fd absent")
	}
	started := time.Now()
	token := cancelToken(t, c.CancelFD())
	if n, err := syscall.Write(c.CancelFD(), token[:]); n != len(token) || err != nil {
		t.Fatalf("cancel fd write: n=%d err=%v", n, err)
	}
	cancelCollect(t, c, started)
	cancelState(t, c, TransIdle)
}

func TestSPQCancelStaleFD(t *testing.T) {
	for _, reset := range []bool{false, true} {
		t.Run(fmt.Sprintf("reset=%v", reset), func(t *testing.T) {
			before := cancelStacks()
			c := openTest(t)
			readerID := cancelReaderID(t, before)
			cancelOne(t, exec(t, c, "select 1"))
			fd, err := syscall.Dup(c.CancelFD())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { syscall.Close(fd) })
			// Snapshot a genuine prior command, but delay its request until the
			// successor has entered Dispatch with a different command identity.
			stale := cancelToken(t, fd)
			if reset {
				c.Reset()
				if c.Status() != ConnectionOK {
					t.Fatal(c.ErrorMessage())
				}
			}
			l := c.link.Load()
			l.es.Settings.Mu.Lock()
			held := true
			t.Cleanup(func() {
				if held {
					l.es.Settings.Mu.Unlock()
				}
			})
			query := "select 1"
			if !c.SendQuery(&query) {
				t.Fatal(c.ErrorMessage())
			}
			cancelAdmissionBlocked(t)
			if n, err := syscall.Write(fd, stale[:]); err != nil || n != len(stale) {
				t.Fatalf("delayed cancel write: n=%d err=%v", n, err)
			}
			// A drained queue plus the reader back in IO wait proves the stale
			// request was processed while successor execution remained gated.
			cancelIdleAcknowledged(t, c, readerID)
			l.es.Settings.Mu.Unlock()
			held = false
			rs := collect(t, c)
			if len(rs) != 1 {
				t.Fatalf("successor returned %d results, want one", len(rs))
			}
			cancelOne(t, rs[0])
			cancelState(t, c, TransIdle)
			cancelOne(t, exec(t, c, "select 1"))
		})
	}
}

func TestSPQCancelInTransaction(t *testing.T) {
	host := testHost(t)
	c, observer := openTestAt(t, host), openTestAt(t, host)
	if r := exec(t, c, "begin"); r == nil || r.Status() != CommandOK {
		t.Fatalf("begin: %+v", r)
	}
	cancelState(t, c, TransInTrans)
	cancelSleep(t, c, observer)
	started := time.Now()
	if !c.RequestCancel() {
		t.Fatal("transaction RequestCancel returned false")
	}
	cancelCollect(t, c, started)
	cancelState(t, c, TransInError)
	if r := exec(t, c, "rollback"); r == nil || r.Status() != CommandOK {
		t.Fatalf("rollback: %+v", r)
	}
	cancelState(t, c, TransIdle)
	cancelOne(t, exec(t, c, "select 1"))
	cancelState(t, c, TransIdle)
}

func TestSPQCancelAfterClose(t *testing.T) {
	t.Run("duplicate_writer", func(t *testing.T) {
		c := openTest(t)
		readerDone, fd := c.cancelDone, c.CancelFD()
		if fd < 0 {
			t.Fatal("live cancellation fd absent")
		}
		dup, err := syscall.Dup(fd)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { syscall.Close(dup) })
		if dup < 0 || dup == fd {
			t.Fatalf("invalid duplicate %d of %d", dup, fd)
		}
		done := make(chan struct{})
		started := time.Now()
		go func() { c.Close(); close(done) }()
		t.Cleanup(func() { transportJoined(t, "Close", done) })
		cancelJoined(t, "Close", done)
		if time.Since(started) >= 10*time.Second {
			t.Fatal("Close exceeded ten seconds with duplicate writer open")
		}
		cancelClosed(t, c, readerDone)
		// The independently owned duplicate remains open throughout Close and this request.
		requestCancelFD(dup)
	})
	t.Run("concurrent_close", func(t *testing.T) {
		c := openTest(t)
		readerDone, fd := c.cancelDone, c.CancelFD()
		if fd < 0 {
			t.Fatal("live cancellation fd absent")
		}
		requestDone, closeDone := make(chan struct{}), make(chan struct{})
		c.cancelMu.Lock()
		held := true
		// Registered last: release the test gate and join before connection cleanup.
		t.Cleanup(func() {
			if held {
				c.cancelMu.Unlock()
			}
			transportJoined(t, "RequestCancel", requestDone)
			transportJoined(t, "Close", closeDone)
		})
		go func() { c.RequestCancel(); close(requestDone) }()
		go func() { c.Close(); close(closeDone) }()
		deadline := time.Now().Add(10 * time.Second)
		for {
			requestBlocked, closeBlocked := false, false
			for _, stack := range cancelStacks() {
				header, _, _ := strings.Cut(stack, "\n")
				waiting := strings.Contains(header, "[sync.Mutex.Lock") || strings.Contains(header, "[semacquire")
				if !waiting {
					continue
				}
				requestBlocked = requestBlocked || strings.Contains(stack, "(*Conn).RequestCancel(")
				closeBlocked = closeBlocked || (strings.Contains(stack, "(*Conn).releaseDescriptors(") && strings.Contains(stack, "(*Conn).Close("))
			}
			select {
			case <-requestDone:
				t.Fatal("RequestCancel bypassed held writer guard")
			case <-closeDone:
				t.Fatal("Close bypassed held writer guard")
			default:
			}
			if requestBlocked && closeBlocked {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("writer guard overlap absent: request=%v Close=%v", requestBlocked, closeBlocked)
			}
			runtime.Gosched()
		}
		started := time.Now()
		c.cancelMu.Unlock()
		held = false
		cancelJoined(t, "RequestCancel", requestDone)
		cancelJoined(t, "Close", closeDone)
		if time.Since(started) >= 10*time.Second {
			t.Fatal("overlapping cancellation and Close exceeded ten seconds")
		}
		transportBadFDs(t, fd)
		cancelClosed(t, c, readerDone)
	})
	t.Run("admission_close", func(t *testing.T) {
		c := openTest(t)
		l := c.link.Load()
		readerDone, endRequested := c.cancelDone, l.es.EndRequested()
		var closeDone chan struct{}
		l.es.Settings.Mu.Lock()
		held := true
		t.Cleanup(func() {
			if held {
				l.es.Settings.Mu.Unlock()
			}
			if closeDone != nil {
				transportJoined(t, "Close", closeDone)
			}
		})
		query := "select 1"
		if !c.SendQuery(&query) {
			t.Fatal(c.ErrorMessage())
		}
		cancelAdmissionBlocked(t)
		closeDone = make(chan struct{})
		go func() { c.Close(); close(closeDone) }()
		deadline := time.Now().Add(10 * time.Second)
		for {
			joiningWorker := false
			for _, stack := range cancelStacks() {
				header, _, _ := strings.Cut(stack, "\n")
				if strings.Contains(header, "[chan receive") && strings.Contains(stack, "(*Conn).stopSession(") &&
					strings.Contains(stack, "(*Conn).Close(") {
					joiningWorker = true
					break
				}
			}
			select {
			case <-closeDone:
				t.Fatal("Close completed while Dispatch admission was held")
			default:
			}
			if joiningWorker {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("Close did not reach its worker join while admission was held")
			}
			runtime.Gosched()
		}
		// Observe only the saved channel: native controls can acquire session locks.
		select {
		case <-endRequested:
			t.Fatal("Close requested native end before Dispatch admission exited")
		default:
		}
		l.es.Settings.Mu.Unlock()
		held = false
		cancelJoined(t, "Close", closeDone)
		transportNoFatal(t, c, l)
		cancelClosed(t, c, readerDone)
	})
}
