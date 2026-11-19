package pgserver

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"stuntgres/internal/engine"
	"stuntgres/internal/engine/enginetest"
	"stuntgres/internal/engine/session"
	"stuntgres/internal/engine/statistics"
	"stuntgres/internal/pgsession"
	"stuntgres/internal/sqlstate"
)

// Err observes the real context result exactly once after arming. All context
// operations, including cancellation and its cause, remain the genuine ones.
type protocolFatalDrainContext struct {
	context.Context
	mu       sync.Mutex
	armed    bool
	observed chan error
	gate     chan struct{}
}

func (c *protocolFatalDrainContext) Err() error {
	err := c.Context.Err()
	var gate chan struct{}
	c.mu.Lock()
	if c.armed {
		c.armed = false
		c.observed <- err
		gate = c.gate
	}
	c.mu.Unlock()
	if gate != nil {
		<-gate
	}
	return err
}

func (c *protocolFatalDrainContext) arm() {
	c.mu.Lock()
	c.armed = true
	c.mu.Unlock()
}

// Count real writes as well as reusing the existing socket-entry observation.
// This distinguishes a latched bufio failure from another failed socket write.
type protocolFatalObservedConn struct {
	*signalObservedConn
	writes    atomic.Uint32
	deadlines atomic.Uint32
}

func (c *protocolFatalObservedConn) Write(p []byte) (int, error) {
	c.writes.Add(1)
	return c.signalObservedConn.Write(p)
}

func (c *protocolFatalObservedConn) SetWriteDeadline(deadline time.Time) error {
	c.deadlines.Add(1)
	return c.signalObservedConn.SetWriteDeadline(deadline)
}

type protocolFatalHarness struct {
	client     *client
	peer       net.Conn
	socket     *protocolFatalObservedConn
	guard      *protocolFatalDrainContext
	started    bool
	dispatched chan struct{}
	done       chan struct{}
	finishGate chan struct{}
	finishOnce sync.Once
}

func newProtocolFatalHarness(t *testing.T) *protocolFatalHarness {
	t.Helper()
	local, peer := net.Pipe()
	t.Cleanup(func() { _ = local.Close(); _ = peer.Close() })
	logs := &serverLogs{ops: logHandler(io.Discard, false), sql: logHandler(io.Discard, false)}
	s, err := newServer(context.Background(), nil, nil, logs)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.cancel)
	socket := &protocolFatalObservedConn{signalObservedConn: &signalObservedConn{Conn: local, entered: make(chan struct{})}}
	c, err := s.newClient(socket)
	if err != nil {
		t.Fatal(err)
	}
	guard := &protocolFatalDrainContext{Context: c.ctx, observed: make(chan error, 1)}
	c.ctx = guard
	h := &protocolFatalHarness{client: c, peer: peer, socket: socket, guard: guard, dispatched: make(chan struct{}), done: make(chan struct{})}
	// Registered before reader, watcher or dispatcher launch. Closing both ends
	// unblocks any real I/O even when an assertion interrupts the intended order.
	t.Cleanup(func() {
		h.releaseFinish()
		// Emergency-only authority: a failed entered-decoder assertion must
		// not leave its WithoutCancel context running for the SQL sleep.
		if t.Failed() && c.session != nil {
			c.session.RequestEnd(session.InvalidConnection)
		}
		c.cancel()
		_ = peer.Close()
		_ = socket.Close()
		if !h.started {
			h.started = true
			go func() {
				defer close(h.done)
				c.finish(session.InvalidConnection)
			}()
		}
		timer := time.NewTimer(testLiveness)
		defer timer.Stop()
		select {
		case <-h.done:
		case <-timer.C:
			t.Error("protocol dispatcher/finish did not join during cleanup")
		}
	})
	e := engine.New()
	c.session, err = enginetest.OpenSession(context.Background(), e, session.SessionStart{ID: enginetest.NextSessionID()})
	if err != nil {
		t.Fatal(err)
	}
	c.ps = pgsession.New(pgsession.Config{Session: c.session, Context: c.ctx, Transport: c, Observer: c})
	c.db = &database{engine: e}
	c.database, c.user = c.session.DatabaseName, "postgres"
	c.cycle = c.session.NewProtocolCycle()
	if err := s.register(c); err != nil {
		t.Fatal(err)
	}
	if err := peer.SetDeadline(time.Now().Add(testLiveness)); err != nil {
		t.Fatal(err)
	}
	c.messages = c.startReader()
	c.sessionEnded = c.watchSessionEnd()
	return h
}

func (h *protocolFatalHarness) releaseFinish() {
	h.finishOnce.Do(func() {
		if h.finishGate != nil {
			close(h.finishGate)
		}
	})
}

func (h *protocolFatalHarness) start() {
	h.started = true
	go func() {
		defer close(h.done)
		reason := session.InvalidConnection
		defer func() { h.client.emitQuery(); h.client.finish(reason) }()
		reason = h.client.dispatch()
		close(h.dispatched)
		if h.finishGate != nil {
			<-h.finishGate
		}
	}()
}

func (h *protocolFatalHarness) publishProtocolFailure(t *testing.T) {
	t.Helper()
	if n, err := h.peer.Write([]byte{'?'}); n != 1 || err != nil {
		t.Fatalf("real unknown frontend tag: wrote %d: %v", n, err)
	}
	embeddedWait(t, h.client.readDone)
	// This is the watcher's actual completion, not an invented end request.
	// Canonical native cleanup must cancel held input before serial finish.
	embeddedWait(t, h.client.sessionDone)
}

func (h *protocolFatalHarness) query(t *testing.T, source string) {
	t.Helper()
	body := append([]byte(source), 0)
	packet := framingPacket('Q', uint32(len(body)+4), body)
	if n, err := h.peer.Write(packet); n != len(packet) || err != nil {
		t.Fatalf("real simple-query frame: wrote %d/%d: %v", n, len(packet), err)
	}
}

func (h *protocolFatalHarness) readFrame(t *testing.T) (byte, []byte) {
	t.Helper()
	var header [5]byte
	if _, err := io.ReadFull(h.peer, header[:]); err != nil {
		t.Fatal("backend frame header:", err)
	}
	length := binary.BigEndian.Uint32(header[1:])
	if length < 5 || length > maxSmallMessageLength {
		t.Fatalf("backend frame header: %x", header)
	}
	body := make([]byte, int(length)-4)
	if _, err := io.ReadFull(h.peer, body); err != nil {
		t.Fatal("complete backend frame body:", err)
	}
	return header[0], body
}

func (h *protocolFatalHarness) readFatal(t *testing.T) {
	t.Helper()
	h.readTerminal(t, "08P01", "invalid frontend message type 63")
}

func (h *protocolFatalHarness) readTerminal(t *testing.T, code, message string) {
	t.Helper()
	tag, body := h.readFrame(t)
	if tag != 'E' {
		t.Fatalf("terminal ErrorResponse tag: %q", tag)
	}
	fields := framingFields(t, body)
	if fields['S'] != "FATAL" || fields['V'] != "FATAL" || fields['C'] != code || fields['M'] != message {
		t.Fatalf("protocol primary replaced: %#v", fields)
	}
	var next [5]byte
	if n, err := h.peer.Read(next[:]); n != 0 || err != io.EOF {
		t.Fatalf("FATAL must be followed by EOF, not another frame: %d / %v", n, err)
	}
}

func (h *protocolFatalHarness) retired(t *testing.T) {
	t.Helper()
	h.retiredAs(t, session.DisconnectFatal, statistics.DatabaseFact{Sessions: 1, Fatal: 1})
}

func (h *protocolFatalHarness) retiredAs(t *testing.T, wantCause session.DisconnectCause, want statistics.DatabaseFact) {
	t.Helper()
	embeddedWait(t, h.done)
	c := h.client
	for _, join := range []struct {
		name string
		done <-chan struct{}
	}{{"reader", c.readDone}, {"watcher", c.sessionDone}, {"native cleanup", c.session.Completed}} {
		select {
		case <-join.done:
		default:
			t.Fatalf("finish returned before %s joined", join.name)
		}
	}
	c.session.Mu.Lock()
	state, cause, leases, operations := c.session.State, c.session.DisconnectCause, c.session.Leases, len(c.session.Operations)
	resources, removed := 0, len(c.session.Removed)
	for _, resource := range c.session.Resources {
		if resource != nil {
			resources++
		}
	}
	c.session.Mu.Unlock()
	if state != session.Ended || cause != wantCause || leases != 0 || operations != 0 || resources != 0 || removed == 0 {
		t.Fatalf("native retirement: state=%v cause=%v leases=%d operations=%d resources=%d removed=%d", state, cause, leases, operations, resources, removed)
	}
	c.server.mu.Lock()
	clients, backends := len(c.server.clients), len(c.server.backends)
	c.server.mu.Unlock()
	if clients != 0 || backends != 0 {
		t.Fatalf("retained physical registrations: clients=%d backends=%d", clients, backends)
	}
	// finish has joined the real worker's Done, not a test-only replacement.
	c.server.workers.Wait()
	e := c.db.engine
	key := statistics.Key{Object: e.Catalog.Domain.Ref(0, e.Catalog.DatabaseAddress()), Category: statistics.Database}
	fact := e.Statistics.Read(key).Database
	if fact.Sessions != want.Sessions || fact.Fatal != want.Fatal || fact.Abandoned != want.Abandoned || fact.Killed != want.Killed || fact.Commits != want.Commits || fact.Rollbacks != want.Rollbacks {
		t.Fatalf("real first cause must be counted exactly once: got=%+v want=%+v", fact, want)
	}
	// Repeat cleanup only after genuine dispatcher/finish retirement. It must
	// neither reclassify the accepted '?' nor count another physical session.
	c.session.RequestEnd(session.InvalidConnection)
	joined, cancel := context.WithTimeout(context.Background(), testLiveness)
	defer cancel()
	if err := c.session.WaitEnd(joined); err != nil {
		t.Fatal(err)
	}
	again := e.Statistics.Read(key).Database
	if again.Sessions != fact.Sessions || again.Fatal != fact.Fatal || again.Abandoned != fact.Abandoned || again.Killed != fact.Killed || again.Commits != fact.Commits || again.Rollbacks != fact.Rollbacks {
		t.Fatalf("repeated cleanup recounted the terminal cause: before=%+v after=%+v", fact, again)
	}
}

func TestServerProtocolFatalRetirement(t *testing.T) {
	t.Run("late_drain", func(t *testing.T) {
		h := newProtocolFatalHarness(t)
		// The real drain guard must observe nil before reader cancellation;
		// TransactionState then cannot proceed until watcher completion below.
		h.client.session.Transactions.Mu.Lock()
		var releaseOnce sync.Once
		release := func() { releaseOnce.Do(h.client.session.Transactions.Mu.Unlock) }
		t.Cleanup(release)
		h.guard.arm()
		h.start()
		if err := embeddedResult(t, h.guard.observed); err != nil {
			t.Fatal("drain guard was not live before protocol publication:", err)
		}
		h.publishProtocolFailure(t)
		release()
		h.readFatal(t)
		h.retired(t)
	})
	t.Run("early_cancel", func(t *testing.T) {
		h := newProtocolFatalHarness(t)
		h.publishProtocolFailure(t)
		h.guard.arm()
		h.start()
		if err := embeddedResult(t, h.guard.observed); !errors.Is(err, context.Canceled) {
			t.Fatal("drain guard did not observe prior real cancellation:", err)
		}
		h.readFatal(t)
		h.retired(t)
	})
	t.Run("unread_peer", func(t *testing.T) {
		h := newProtocolFatalHarness(t)
		h.publishProtocolFailure(t)
		h.start()
		embeddedWait(t, h.socket.entered)
		// There is deliberately no backend reader. Only the production terminal
		// budget may release this real write before the liveness hang guard.
		h.retired(t)
		if writes := h.socket.writes.Load(); writes != 1 {
			t.Fatalf("unread protocol terminal attempted %d physical writes", writes)
		}
		if !h.client.ps.FatalAttempted() || h.client.ps.FatalSent() {
			t.Fatalf("unread terminal attempt: attempted=%v sent=%v", h.client.ps.FatalAttempted(), h.client.ps.FatalSent())
		}
		if err := h.client.wire.flush(); err == nil || h.socket.writes.Load() != 1 {
			t.Fatal("unread protocol writer was resurrected:", err)
		}
	})
	t.Run("partial_frame", func(t *testing.T) {
		h := newProtocolFatalHarness(t)
		// Let the actual dispatcher return before calling real finish, so the
		// latched writer can be checked while the genuine socket is still open.
		h.finishGate = make(chan struct{})
		h.publishProtocolFailure(t)
		h.start()
		embeddedWait(t, h.socket.entered)
		var prefix [7]byte
		if _, err := io.ReadFull(h.peer, prefix[:]); err != nil {
			t.Fatal("real partial terminal prefix:", err)
		}
		if prefix[0] != 'E' || binary.BigEndian.Uint32(prefix[1:5]) <= uint32(len(prefix)-1) {
			t.Fatalf("not a partial ErrorResponse: %x", prefix)
		}
		// A genuine deadline failure interrupts the remaining bytes. No second
		// writer or fabricated transport error replaces the live pipe operation.
		if err := h.socket.SetWriteDeadline(time.Now()); err != nil {
			t.Fatal(err)
		}
		embeddedWait(t, h.dispatched)
		writeErr := h.client.wire.flush()
		if writeErr == nil {
			t.Fatal("partial terminal frame did not latch a writer failure")
		}
		if err := h.socket.SetWriteDeadline(time.Time{}); err != nil {
			t.Fatal(err)
		}
		if err := h.client.wire.flush(); err != writeErr {
			t.Fatalf("clearing deadline replaced latched bufio failure: %v / %v", writeErr, err)
		}
		if !h.client.ps.FatalAttempted() || h.client.ps.FatalSent() {
			t.Fatalf("partial terminal attempt: attempted=%v sent=%v", h.client.ps.FatalAttempted(), h.client.ps.FatalSent())
		}
		deadlines := h.socket.deadlines.Load()
		h.client.ps.Fatal(h.client.readFailure) // Same genuine primary cannot be retried.
		if again := h.socket.deadlines.Load(); again != deadlines {
			t.Fatalf("partial terminal retried deadline installation: %d -> %d", deadlines, again)
		}
		if writes := h.socket.writes.Load(); writes != 1 {
			t.Fatalf("partial protocol terminal attempted %d physical writes", writes)
		}
		h.releaseFinish()
		h.retired(t)
		if n, err := h.peer.Read(prefix[:]); n != 0 || err != io.EOF {
			t.Fatalf("partial protocol output was resurrected: %d / %v", n, err)
		}
	})
	t.Run("deadline_install_failure", func(t *testing.T) {
		h := newProtocolFatalHarness(t)
		h.finishGate = make(chan struct{})
		h.publishProtocolFailure(t)
		if err := h.socket.Close(); err != nil {
			t.Fatal(err)
		}
		h.start()
		embeddedWait(t, h.dispatched)
		if !h.client.ps.FatalAttempted() || h.client.ps.FatalSent() || h.socket.writes.Load() != 0 {
			t.Fatalf("deadline failure disposition: attempted=%v sent=%v writes=%d", h.client.ps.FatalAttempted(), h.client.ps.FatalSent(), h.socket.writes.Load())
		}
		deadlines := h.socket.deadlines.Load()
		if deadlines != 2 {
			t.Fatalf("terminal must use one wake and one failed bounded budget: %d", deadlines)
		}
		h.client.ps.Fatal(h.client.readFailure)
		if again := h.socket.deadlines.Load(); again != deadlines {
			t.Fatalf("failed deadline installation was attempted again: %d -> %d", deadlines, again)
		}
		h.releaseFinish()
		h.retired(t)
	})
	for _, tc := range []struct {
		name, source string
		tag          byte
	}{
		{"active_query_output", "SELECT '" + strings.Repeat("x", 8192) + "'", 'T'},
		{"active_copy_output", "COPY (SELECT 1) TO STDOUT", 'H'},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newProtocolFatalHarness(t)
			h.finishGate = make(chan struct{})
			h.start()
			h.query(t, tc.source)
			embeddedWait(t, h.socket.entered)
			var prefix [7]byte
			if _, err := io.ReadFull(h.peer, prefix[:]); err != nil {
				t.Fatal("real active-output prefix:", err)
			}
			if prefix[0] != tc.tag || binary.BigEndian.Uint32(prefix[1:5]) <= uint32(len(prefix)-1) {
				t.Fatalf("not the expected partial active frame: %x", prefix)
			}
			// The reader accepts the actual protocol failure while the query
			// or COPY owns a blocked real write. Only the watcher may wake it.
			h.publishProtocolFailure(t)
			embeddedWait(t, h.dispatched)
			if !h.client.ps.FatalAttempted() || h.client.ps.FatalSent() {
				t.Fatalf("active-output return skipped terminal decision: attempted=%v sent=%v", h.client.ps.FatalAttempted(), h.client.ps.FatalSent())
			}
			writeErr := h.client.wire.flush()
			if writeErr == nil {
				t.Fatal("interrupted active frame did not latch a writer failure")
			}
			if err := h.socket.SetWriteDeadline(time.Time{}); err != nil {
				t.Fatal(err)
			}
			deadlines := h.socket.deadlines.Load()
			h.client.ps.Fatal(h.client.readFailure)
			if err := h.client.wire.flush(); err != writeErr || h.socket.writes.Load() != 1 || h.socket.deadlines.Load() != deadlines {
				t.Fatalf("active frame was resurrected or terminal retried: %v / %v, writes=%d", writeErr, err, h.socket.writes.Load())
			}
			h.releaseFinish()
			h.retiredAs(t, session.DisconnectFatal, statistics.DatabaseFact{Sessions: 1, Fatal: 1, Rollbacks: 1})
			if n, err := h.peer.Read(prefix[:]); n != 0 || err != io.EOF {
				t.Fatalf("broken active output emitted another frame: %d / %v", n, err)
			}
		})
	}
	t.Run("active_copy_input", func(t *testing.T) {
		h := newProtocolFatalHarness(t)
		enginetest.SessionSQL(t, h.client.session, "CREATE TEMP TABLE protocol_fatal_input (n integer)")
		h.start()
		h.query(t, "COPY protocol_fatal_input FROM STDIN")
		tag, body := h.readFrame(t)
		if tag != 'G' || string(body) != "\x00\x00\x01\x00\x00" {
			t.Fatalf("real text COPY input was not started: %q / %x", tag, body)
		}
		h.publishProtocolFailure(t)
		h.readFatal(t)
		h.retiredAs(t, session.DisconnectFatal, statistics.DatabaseFact{Sessions: 1, Fatal: 1, Commits: 1, Rollbacks: 1})
	})
	t.Run("administrator_primary_first", func(t *testing.T) {
		h := newProtocolFatalHarness(t)
		held, _, err := h.client.session.AcquireCommand(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(held.Done)
		signalWriterTerminate(h.client)
		embeddedWait(t, h.client.sessionDone)
		h.publishProtocolFailure(t)
		held.Done()
		h.start()
		h.readTerminal(t, "57P01", "terminating connection due to administrator command")
		h.retiredAs(t, session.DisconnectKilled, statistics.DatabaseFact{Sessions: 1, Killed: 1})
	})
	t.Run("idle_timeout_primary_first", func(t *testing.T) {
		h := newProtocolFatalHarness(t)
		// Use the genuine native setting and idle timer, not a fabricated
		// timeout diagnostic or end request. The dispatcher has not started.
		enginetest.SessionSQL(t, h.client.session, "SET idle_session_timeout = '1ms'")
		// SessionSQL uses native-control Acquire, which intentionally does not
		// arm idle budgets. Complete the real wire command activity boundary.
		idle, _, err := h.client.session.AcquireCommand(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		idle.Done()
		embeddedWait(t, h.client.sessionDone)
		h.publishProtocolFailure(t)
		h.start()
		h.readTerminal(t, "57P05", "terminating connection due to idle-session timeout")
		h.retiredAs(t, session.DisconnectFatal, statistics.DatabaseFact{Sessions: 1, Fatal: 1, Commits: 1})
	})
	t.Run("entered_masked_copy_decoder", func(t *testing.T) {
		h := newProtocolFatalHarness(t)
		h.finishGate = make(chan struct{})
		s := h.client.session
		enginetest.SessionSQL(t, s, "CREATE DOMAIN protocol_fatal_checked AS integer CHECK (VALUE IS NULL OR pg_sleep(600) IS NOT NULL)")
		enginetest.SessionSQL(t, s, "CREATE TEMP TABLE protocol_fatal_held (n protocol_fatal_checked)")
		h.start()
		const source = "COPY protocol_fatal_held FROM STDIN"
		h.query(t, source)
		tag, body := h.readFrame(t)
		if tag != 'G' || string(body) != "\x00\x00\x01\x00\x00" {
			t.Fatalf("real text COPY input was not started: %q / %x", tag, body)
		}
		c := h.client
		c.server.cancelCommand(c.id, c.key[:c.keyLength])
		s.Mu.Lock()
		var active *session.Operation
		for op := range s.Operations {
			if op.OriginalSQL == source && !op.Released {
				active = op
			}
		}
		pending := active != nil && context.Cause(active.Ctx) == session.UserCancelCause
		s.Mu.Unlock()
		if !pending || c.ctx.Err() != nil {
			t.Fatal("actual COPY command did not retain genuine user cancellation with live physical context")
		}
		packet := framingPacket('d', 6, []byte("1\n"))
		if n, err := h.peer.Write(packet); n != len(packet) || err != nil {
			t.Fatalf("real CopyData: %d/%d: %v", n, len(packet), err)
		}
		deadline := time.NewTimer(testLiveness)
		defer deadline.Stop()
		poll := time.NewTicker(time.Millisecond)
		defer poll.Stop()
	entry:
		for {
			a := c.db.engine.Statistics.CaptureActivities()[s.SessionToken]
			if a.Active && a.Query == source && a.WaitType == "Timeout" && a.Wait == "PgSleep" {
				break entry
			}
			select {
			case <-poll.C:
			case <-deadline.C:
				t.Fatalf("genuine COPY decoder never entered pg_sleep: %+v", a)
			}
		}
		s.Mu.Lock()
		masked := active.CopyInput.Masked
		held := !active.Released && active.Lease != nil && active.CopyInput.Held() && masked != nil && masked.Err() == nil && context.Cause(active.Ctx) == session.UserCancelCause
		s.Mu.Unlock()
		if !held {
			t.Fatal("entered decoder did not own a live held mask and original user cause")
		}
		h.publishProtocolFailure(t)
		select {
		case <-s.EndRequested():
		default:
			t.Fatal("protocol watcher returned without canonical RequestEnd")
		}
		embeddedWait(t, masked.Done())
		h.releaseFinish()
		h.readFatal(t)
		h.retiredAs(t, session.DisconnectFatal, statistics.DatabaseFact{Sessions: 1, Fatal: 1, Commits: 2, Rollbacks: 1})
	})
	for _, idle := range []bool{false, true} {
		name, code, message := "administrator_cancel_window", "57P01", "terminating connection due to administrator command"
		if idle {
			name, code, message = "idle_timeout_cancel_window", "57P05", "terminating connection due to idle-session timeout"
		}
		t.Run(name, func(t *testing.T) {
			h := newProtocolFatalHarness(t)
			c := h.client
			if idle {
				enginetest.SessionSQL(t, c.session, "SET idle_session_timeout = '1ms'")
			}
			_, commandDone := c.beginCommand()
			t.Cleanup(commandDone)
			delivered := make(chan error, 1)
			c.server.mu.Lock()
			original := c.commandCancel
			c.commandCancel = func(err error) {
				delivered <- err
				original(err)
			}
			c.server.mu.Unlock()
			gate := make(chan struct{})
			var once sync.Once
			release := func() { once.Do(func() { close(gate) }) }
			t.Cleanup(release)
			h.guard.mu.Lock()
			h.guard.gate, h.guard.armed = gate, true
			h.guard.mu.Unlock()
			held, _, err := c.session.AcquireCommand(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(held.Done)
			if idle {
				held.Done()
			} else {
				signalWriterTerminate(c)
			}
			if err := embeddedResult(t, h.guard.observed); err != nil {
				t.Fatal("native watcher guard was not live:", err)
			}
			if n, err := h.peer.Write([]byte{'?'}); n != 1 || err != nil {
				t.Fatalf("real unknown frontend tag: %d: %v", n, err)
			}
			embeddedWait(t, c.readDone)
			select {
			case <-c.ctx.Done():
			default:
				t.Fatal("reader did not cancel physical context")
			}
			release()
			embeddedWait(t, c.sessionDone)
			actual := embeddedResult(t, delivered)
			var native *sqlstate.Error
			if !errors.As(actual, &native) || native.Severity != "FATAL" || native.SeverityUnlocalized != "FATAL" || native.Code != code || native.Message != message {
				t.Fatalf("watcher replaced genuine native fatal before serial selection: %#v", actual)
			}
			commandDone()
			held.Done()
			h.start()
			h.readTerminal(t, code, message)
			want, cause := statistics.DatabaseFact{Sessions: 1, Killed: 1}, session.DisconnectKilled
			if idle {
				want, cause = statistics.DatabaseFact{Sessions: 1, Fatal: 1, Commits: 1}, session.DisconnectFatal
			}
			h.retiredAs(t, cause, want)
		})
	}
}
