package reference_test

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/lib/pq"
	"stuntgres/reference/fixture"
)

type statDatabaseBufferedFrame struct {
	serverFrame
	offset int
}

type statDatabaseBufferedCapture struct {
	bytes  []byte
	frames []statDatabaseBufferedFrame
	end    error // The actual underlying read result, not a cleanup-generated EOF.
	err    error
	readID int
}

type statDatabaseBufferedDelivery struct {
	readID, n, room int
	err             error
}

// One active reader owns the socket. The mutex protects only one-shot metadata;
// neither socket I/O nor the explicit release wait runs under it. Captured bytes
// become immutable before publication. The authenticated buffered reader remains
// the read authority until its completed, quiescent owner permanently retires it.
type statDatabaseBufferedConn struct {
	net.Conn
	mu           sync.Mutex
	armed        bool
	armedOnce    bool
	terminal     bool
	readID       int
	terminalEOF  error
	orderlyClose bool
	capture      chan statDatabaseBufferedCapture
	delivered    chan statDatabaseBufferedDelivery
	release      chan struct{}
	releaseOnce  sync.Once
	closeOnce    sync.Once
	closeErr     error
}

func statDatabaseBufferedWrap(c net.Conn) *statDatabaseBufferedConn {
	return &statDatabaseBufferedConn{
		Conn: c, capture: make(chan statDatabaseBufferedCapture, 1),
		delivered: make(chan statDatabaseBufferedDelivery, 1), release: make(chan struct{}),
	}
}

func (c *statDatabaseBufferedConn) arm(terminal bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.armedOnce {
		return errors.New("buffered witness Read was already armed")
	}
	c.armed, c.armedOnce, c.terminal = true, true, terminal
	return nil
}

func (c *statDatabaseBufferedConn) unblock() { c.releaseOnce.Do(func() { close(c.release) }) }

func (c *statDatabaseBufferedConn) physicalClose() error {
	c.closeOnce.Do(func() { c.closeErr = c.Conn.Close() })
	return c.closeErr
}

func (c *statDatabaseBufferedConn) Close() error {
	c.mu.Lock()
	orderly := c.orderlyClose
	c.mu.Unlock()
	var waitErr error
	if orderly {
		// pq has finished all reading and just sent its own real Terminate.
		// Keep client FIN behind actual server EOF, using the existing deadline.
		var b [1]byte
		n, err := c.Conn.Read(b[:])
		if n != 0 || !errors.Is(err, io.EOF) {
			waitErr = errors.Join(fmt.Errorf("orderly buffered witness close: got n=%d, want n=0 and EOF", n), err)
		}
	}
	// No wait holds closeOnce: forced cleanup can interrupt the EOF read.
	return errors.Join(waitErr, c.physicalClose())
}

func (c *statDatabaseBufferedConn) reads() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.readID
}

func (c *statDatabaseBufferedConn) Read(p []byte) (int, error) {
	c.mu.Lock()
	c.readID++
	id, armed, terminal, eof := c.readID, c.armed, c.terminal, c.terminalEOF
	c.armed = false
	c.mu.Unlock()
	if eof != nil {
		return 0, eof
	}
	if !armed {
		return c.Conn.Read(p)
	}
	capture := c.gather(terminal)
	capture.readID = id
	c.capture <- capture
	<-c.release
	var n int
	err := capture.err
	if err == nil && len(capture.bytes) > len(p) {
		err = fmt.Errorf("complete coalesced batch needs %d bytes; caller Read has %d", len(capture.bytes), len(p))
	}
	if err == nil {
		n = copy(p, capture.bytes)
		c.mu.Lock()
		c.terminalEOF = capture.end
		c.mu.Unlock()
	}
	c.delivered <- statDatabaseBufferedDelivery{readID: id, n: n, room: len(p), err: err}
	return n, err
}

func (c *statDatabaseBufferedConn) gather(terminal bool) statDatabaseBufferedCapture {
	var out statDatabaseBufferedCapture
	for {
		var header [5]byte
		n, err := io.ReadFull(c.Conn, header[:])
		if err != nil {
			out.bytes = append(out.bytes, header[:n]...)
			out.end = err
			if !terminal || n != 0 || !errors.Is(err, io.EOF) {
				out.err = fmt.Errorf("backend header after %d bytes: %w", len(out.bytes), err)
			}
			return out
		}
		offset := len(out.bytes)
		out.bytes = append(out.bytes, header[:]...)
		length := binary.BigEndian.Uint32(header[1:])
		if length < 4 || length > 1<<20 || len(out.bytes)+int(length)-4 > 1<<20 {
			out.err = fmt.Errorf("invalid captured frame length %d at %d", length, offset)
			return out
		}
		body := make([]byte, int(length)-4)
		n, err = io.ReadFull(c.Conn, body)
		out.bytes = append(out.bytes, body[:n]...)
		if err != nil {
			out.end, out.err = err, fmt.Errorf("backend body at %d: %w", offset, err)
			return out
		}
		out.frames = append(out.frames, statDatabaseBufferedFrame{serverFrame{header[0], body}, offset})
		// Exact header/body reads never borrow a suffix from the next command.
		if !terminal && header[0] == 'Z' {
			return out
		}
	}
}

// A separate public Connector.Dialer per disposable pq stream; no dependency
// internals, retained authenticated socket handoff, or alternate protocol reader.
type statDatabaseBufferedDialer struct {
	ctx context.Context
	mu  sync.Mutex
	c   *statDatabaseBufferedConn
}

func (d *statDatabaseBufferedDialer) dial(ctx context.Context, network, address string, timeout time.Duration) (net.Conn, error) {
	dialer := net.Dialer{Timeout: timeout}
	c, err := dialer.DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	if deadline, ok := d.ctx.Deadline(); ok {
		if err := c.SetDeadline(deadline); err != nil {
			closeErr := c.Close()
			return nil, errors.Join(err, closeErr)
		}
	}
	wrapped := statDatabaseBufferedWrap(c)
	d.mu.Lock()
	d.c = wrapped
	d.mu.Unlock()
	return wrapped, nil
}

func (d *statDatabaseBufferedDialer) Dial(network, address string) (net.Conn, error) {
	return d.dial(d.ctx, network, address, 0)
}

func (d *statDatabaseBufferedDialer) DialTimeout(network, address string, timeout time.Duration) (net.Conn, error) {
	return d.dial(d.ctx, network, address, timeout)
}

func (d *statDatabaseBufferedDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return d.dial(ctx, network, address, 0)
}

func (d *statDatabaseBufferedDialer) transport() *statDatabaseBufferedConn {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.c
}

type statDatabaseBufferedOperation struct {
	frames []serverFrame
	err    error
}

type statDatabaseBufferedOwner struct {
	ctx              context.Context
	cancel           context.CancelFunc
	c                *sql.Conn
	pool             *sql.DB
	dialer           *statDatabaseBufferedDialer
	wire             *statDatabaseBufferedConn
	done             chan statDatabaseBufferedOperation
	joined           bool
	healthy          bool
	terminalComplete bool
	disposed         bool
}

func (o *statDatabaseBufferedOwner) cleanup(t *testing.T) {
	t.Helper()
	if o.disposed {
		return
	}
	o.disposed = true
	c := o.wire
	if c == nil && o.dialer != nil {
		c = o.dialer.transport()
	}
	if c != nil {
		c.unblock()
	}
	interrupted := !o.healthy && !o.terminalComplete
	if o.done != nil && !o.joined && !interrupted {
		t.Error("completed buffered owner still has an unjoined operation")
		interrupted = true
	}
	if interrupted {
		// Wake gather, gated delivery and socket I/O before joining a worker.
		o.cancel()
		if c != nil {
			if err := c.physicalClose(); err != nil {
				t.Errorf("interrupt physical buffered witness: %v", err)
			}
		}
		if o.done != nil && !o.joined {
			ctx, cancel := context.WithTimeout(context.Background(), fixture.Liveness)
			defer cancel()
			select {
			case result := <-o.done:
				o.joined = true
				if result.err != nil {
					t.Logf("joined forcibly interrupted buffered witness worker: %v", result.err)
				}
			case <-ctx.Done():
				t.Errorf("join interrupted buffered witness worker: %v", ctx.Err())
			}
		}
	}
	if o.c != nil {
		if interrupted || o.terminalComplete {
			// This is disposal only, after evidence/join or forced interruption.
			called := false
			err := o.c.Raw(func(any) error {
				called = true
				return driver.ErrBadConn
			})
			if !errors.Is(err, driver.ErrBadConn) && !(interrupted && !called && errors.Is(err, sql.ErrConnDone)) {
				t.Errorf("discard buffered witness connection: %v", err)
			}
		} else {
			// Every driver result is drained and every worker joined. Permanently
			// retire pq's read ownership before its normal borrower/pool disposal.
			if c != nil {
				c.mu.Lock()
				c.orderlyClose = true
				c.mu.Unlock()
			}
			if err := o.c.Close(); err != nil {
				t.Errorf("return healthy buffered witness connection: %v", err)
			}
		}
		// Raw(ErrBadConn) already releases its borrower; never return it twice.
		o.c = nil
	}
	if o.pool != nil {
		// Healthy pq still owns its intact transport and sends real Terminate.
		if err := o.pool.Close(); err != nil {
			t.Errorf("close buffered witness pool: %v", err)
		}
		o.pool = nil
	} else if o.dialer == nil && c != nil && !interrupted {
		if err := c.physicalClose(); err != nil {
			t.Errorf("close completed owned wire witness: %v", err)
		}
	}
	o.cancel()
}

func statDatabaseBufferedClient(t *testing.T, parent context.Context, dsn string) *statDatabaseBufferedOwner {
	t.Helper()
	ctx, cancel := context.WithCancel(parent)
	o := &statDatabaseBufferedOwner{ctx: ctx, cancel: cancel}
	t.Cleanup(func() { o.cleanup(t) })
	connector, err := pq.NewConnector(dsn)
	if err != nil {
		t.Fatal(err)
	}
	o.dialer = &statDatabaseBufferedDialer{ctx: ctx}
	connector.Dialer(o.dialer)
	o.pool = sql.OpenDB(connector)
	o.pool.SetMaxOpenConns(1)
	o.c, err = o.pool.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	o.wire = o.dialer.transport()
	if o.wire == nil {
		t.Fatal("pq did not authenticate an actual transport")
	}
	statDatabaseWireIdentity(t, ctx, o.c)
	var timeout string
	if err := o.c.QueryRowContext(ctx, "SHOW idle_session_timeout").Scan(&timeout); err != nil || timeout != "0" {
		t.Fatal("genuine initial idle_session_timeout", timeout, err)
	}
	o.healthy = true
	return o
}

func (o *statDatabaseBufferedOwner) startExec(query string) {
	o.healthy = false
	o.done = make(chan statDatabaseBufferedOperation, 1)
	go func() {
		_, err := o.c.ExecContext(o.ctx, query)
		o.done <- statDatabaseBufferedOperation{err: err}
	}()
}

func (o *statDatabaseBufferedOwner) join(t *testing.T) statDatabaseBufferedOperation {
	t.Helper()
	select {
	case result := <-o.done:
		o.joined = true
		if result.err != nil {
			t.Fatal("buffered owner command", result.err)
		}
		return result
	case <-o.ctx.Done():
		t.Fatal("join buffered owner command", o.ctx.Err())
		return statDatabaseBufferedOperation{}
	}
}

func statDatabaseBufferedFields(body []byte) (map[byte]string, error) {
	fields := make(map[byte]string)
	for len(body) > 0 && body[0] != 0 {
		key := body[0]
		end := bytes.IndexByte(body[1:], 0)
		if end < 0 {
			return nil, fmt.Errorf("unterminated diagnostic field %q", key)
		}
		if _, exists := fields[key]; exists {
			return nil, fmt.Errorf("duplicate diagnostic field %q", key)
		}
		fields[key], body = string(body[1:end+1]), body[end+2:]
	}
	if len(body) != 1 || body[0] != 0 {
		return nil, fmt.Errorf("invalid diagnostic terminator %q", body)
	}
	return fields, nil
}

func statDatabaseBufferedValidate(t *testing.T, frames []statDatabaseBufferedFrame, terminal bool) {
	t.Helper()
	state := 0
	for _, frame := range frames {
		body := frame.body
		switch frame.tag {
		case 'C':
			if state != 0 || !bytes.Equal(body, []byte("SET\x00")) {
				t.Fatal("captured SET completion/order", frame.offset, state, body)
			}
			state = 1
		case 'Z':
			if state != 1 || !bytes.Equal(body, []byte{'I'}) {
				t.Fatal("captured idle ReadyForQuery/order", frame.offset, state, body)
			}
			state = 2
		case 'E', 'N':
			fields, err := statDatabaseBufferedFields(body)
			if err != nil || state == 3 {
				t.Fatal("captured diagnostic/order", frame.offset, fields, err)
			}
			if frame.tag == 'E' {
				if !terminal || state != 2 || fields['S'] != "FATAL" || fields['V'] != "FATAL" || fields['C'] != "57P05" || fields['M'] != "terminating connection due to idle-session timeout" {
					t.Fatal("captured idle FATAL/order", frame.offset, state, fields)
				}
				state = 3
			}
		case 'S':
			parts := bytes.Split(body, []byte{0})
			if state == 3 || len(parts) != 3 || len(parts[0]) == 0 || len(parts[2]) != 0 {
				t.Fatal("captured ParameterStatus/order", frame.offset, state, body)
			}
		default:
			t.Fatal("unexpected captured backend frame", frame.offset, frame.tag, body)
		}
	}
	want := 2
	if terminal {
		want = 3
	}
	if state != want {
		t.Fatal("incomplete captured SET/Ready/terminal sequence", state, want)
	}
}

func statDatabaseBufferedCaptured(t *testing.T, ctx context.Context, c *statDatabaseBufferedConn, terminal bool) statDatabaseBufferedCapture {
	t.Helper()
	select {
	case capture := <-c.capture:
		if capture.err != nil {
			t.Fatal("physical capture before cleanup", capture.err, capture.end, capture.bytes)
		}
		if terminal && !errors.Is(capture.end, io.EOF) || !terminal && capture.end != nil {
			t.Fatal("physical capture boundary", terminal, capture.end)
		}
		statDatabaseBufferedValidate(t, capture.frames, terminal)
		offsets := make([]int, len(capture.frames))
		for i, frame := range capture.frames {
			offsets[i] = frame.offset
		}
		t.Logf("physical capture before release/cleanup: read=%d bytes=%d offsets=%v EOF=%v", capture.readID, len(capture.bytes), offsets, capture.end)
		return capture
	case <-ctx.Done():
		t.Fatal("await physical capture", ctx.Err())
		return statDatabaseBufferedCapture{}
	}
}

func statDatabaseBufferedDelivered(t *testing.T, ctx context.Context, c *statDatabaseBufferedConn, capture statDatabaseBufferedCapture) {
	t.Helper()
	select {
	case delivered := <-c.delivered:
		if delivered.err != nil || delivered.readID != capture.readID || delivered.n != len(capture.bytes) || delivered.n > delivered.room || c.reads() != capture.readID {
			t.Fatal("entire capture must reach owner in one successful Read with no later Read", delivered, len(capture.bytes), c.reads())
		}
		t.Logf("actual one-Read delivery: read=%d bytes=%d caller_room=%d", delivered.readID, delivered.n, delivered.room)
	case <-ctx.Done():
		t.Fatal("await actual Read delivery", ctx.Err())
	}
}

func statDatabaseBufferedWireIdentity(t *testing.T, w *serverWire) {
	t.Helper()
	frames := w.query(t, "SELECT current_database(),d.oid::bigint,s.datid::bigint FROM pg_catalog.pg_database d JOIN pg_catalog.pg_stat_database s ON s.datname=d.datname WHERE d.datname=current_database()")
	serverWantCode(t, frames, "")
	rows := serverValues(t, frames)
	if len(rows) != 1 || len(rows[0]) != 3 || rows[0][0] != fixture.ServerSecondDatabase {
		t.Fatal("actual owned wire database identity", rows)
	}
	oid, err := strconv.ParseInt(rows[0][1], 10, 64)
	statOID, statErr := strconv.ParseInt(rows[0][2], 10, 64)
	if err != nil || statErr != nil || oid <= 0 || statOID != oid {
		t.Fatal("owned wire catalog/statistics identity", rows, err, statErr)
	}
	serverScalar(t, w, "SHOW idle_session_timeout", "0")
}

func TestReferenceStatDatabaseWireBufferedReadOwnership(t *testing.T) {
	f := fixture.NewServerFixture(t)
	for _, b := range f.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			dsn := f.DSNForDatabase(b, fixture.ServerSecondDatabase)
			observer := statDatabaseBufferedClient(t, f.Ctx, dsn)
			if _, err := observer.c.ExecContext(f.Ctx, "SET stats_fetch_consistency=none"); err != nil {
				t.Fatal(err)
			}
			for _, kind := range []string{"pq_prefetch", "healthy_control", "owned_reader"} {
				t.Run(kind, func(t *testing.T) {
					ctx, cancel := context.WithTimeout(f.Ctx, fixture.Liveness)
					t.Cleanup(cancel)
					before := statDatabaseWireRead(t, ctx, observer.c)
					var owner *statDatabaseBufferedOwner
					var w *serverWire
					if kind == "owned_reader" {
						w = serverDial(t, dsn)
						ownerCtx, ownerCancel := context.WithCancel(ctx)
						owner = &statDatabaseBufferedOwner{ctx: ownerCtx, cancel: ownerCancel, wire: statDatabaseBufferedWrap(w.Conn)}
						t.Cleanup(func() { owner.cleanup(t) })
						deadline, _ := ctx.Deadline()
						if err := w.SetDeadline(deadline); err != nil {
							t.Fatal(err)
						}
						w.login(t, dsn, 196608)
						statDatabaseBufferedWireIdentity(t, w)
						w.Conn = owner.wire
					} else {
						owner = statDatabaseBufferedClient(t, ctx, dsn)
					}
					live := before
					live.sessions++
					live.backends++
					statDatabaseBufferedAwait(t, ctx, observer.c, live)
					terminal := kind != "healthy_control"
					owner.healthy = false
					if err := owner.wire.arm(terminal); err != nil {
						t.Fatal(err)
					}
					query := "SET idle_session_timeout='10ms'"
					if !terminal {
						query = "SET idle_session_timeout=0"
					}
					if w != nil {
						w.send(t, serverPacket('Q', append([]byte(query), 0)))
						owner.done = make(chan statDatabaseBufferedOperation, 1)
						go func() {
							var result statDatabaseBufferedOperation
							for {
								frame, err := w.readFrame()
								if err != nil {
									result.err = err
									break
								}
								result.frames = append(result.frames, frame)
								if frame.tag == 'Z' {
									break
								}
							}
							owner.done <- result
						}()
					} else {
						owner.startExec(query)
					}
					capture := statDatabaseBufferedCaptured(t, ctx, owner.wire, terminal)
					want := live
					if terminal {
						want.backends--
						want.fatal++
					}
					// Independent parameterized pq inquiries while owner Read is gated.
					statDatabaseBufferedAwait(t, ctx, observer.c, want)
					t.Logf("independent exact vector before release: %+v", want)
					owner.wire.unblock()
					result := owner.join(t)
					statDatabaseBufferedDelivered(t, ctx, owner.wire, capture)
					if w != nil {
						frames := make([]statDatabaseBufferedFrame, len(result.frames))
						for i, frame := range result.frames {
							frames[i] = statDatabaseBufferedFrame{serverFrame: frame}
						}
						statDatabaseBufferedValidate(t, frames, false)
						statDatabaseWireFatal(t, w, "57P05", "terminating connection due to idle-session timeout")
						owner.terminalComplete = true
						owner.cleanup(t)
					} else if !terminal {
						var value int
						if err := owner.c.QueryRowContext(ctx, "SELECT 42").Scan(&value); err != nil || value != 42 {
							t.Fatal("healthy control remains usable", value, err)
						}
						statDatabaseWireIdentity(t, ctx, observer.c)
						statDatabaseBufferedAwait(t, ctx, observer.c, live)
						owner.healthy = true
						owner.cleanup(t)
						want.backends--
						statDatabaseBufferedAwait(t, ctx, observer.c, want)
					} else {
						owner.terminalComplete = true
						owner.cleanup(t)
					}
				})
			}
		})
	}
}

// Publication inquiries share the leaf's original bound; they never refresh a
// command context or retry a failed query. Each query checks the whole vector.
func statDatabaseBufferedAwait(t *testing.T, ctx context.Context, observer *sql.Conn, want statDatabaseWireVector) {
	t.Helper()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	var last statDatabaseWireVector
	haveLast := false
	for {
		var got statDatabaseWireVector
		if err := observer.QueryRowContext(ctx, "SELECT sessions,sessions_abandoned,sessions_fatal,sessions_killed,numbackends FROM pg_stat_database WHERE datname=$1", fixture.ServerSecondDatabase).Scan(&got.sessions, &got.abandoned, &got.fatal, &got.killed, &got.backends); err != nil {
			t.Fatalf("buffered witness publication query: %v; last=%+v haveLast=%t want=%+v context=%v", err, last, haveLast, want, ctx.Err())
		}
		last, haveLast = got, true
		if got == want {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("buffered witness publication: last=%+v haveLast=%t want=%+v context=%v", last, haveLast, want, ctx.Err())
		case <-tick.C:
		}
	}
}
