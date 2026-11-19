package pgserver

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"io"
	"log/slog"
	"math"
	"net"
	"stuntgres/internal/serverauth"
	"sync"
	"time"

	"stuntgres/internal/engine/session"
	"stuntgres/internal/pgsession"
	"stuntgres/internal/sqlstate"
)

var errPeerWatchUnsupported = errors.New("passive peer shutdown monitoring unavailable on this platform")

type server struct {
	users     serverauth.Accounts
	databases map[string]*database
	logs      *serverLogs
	dummy     serverauth.Account
	ctx       context.Context
	cancel    context.CancelFunc
	listener  net.Listener
	// mu owns physical sockets, authenticated backend registrations and their
	// current-command cancellation functions. No engine or socket I/O under mu.
	mu              sync.Mutex
	admissionClosed bool // mu; fences every workers.Add before shutdown Wait
	nextID          uint32
	clients         map[*client]struct{}
	backends        map[uint32]*client
	failure         error // mu; first visible runtime/logging failure
	workers         sync.WaitGroup
	// Shutdown order: stop closes stopping, cancels every client context, then
	// closes canceled. Context cancellation reaches all descendants before
	// s.cancel returns, so once canceled is closed no current command can still
	// be granted a lock. Session teardown during shutdown waits for canceled:
	// otherwise one session's rollback could release a lock that a still-live
	// waiter of another session acquires and commits.
	stopOnce sync.Once
	stopping chan struct{}
	canceled chan struct{}
	// referenceTimeout bounds each reference login and response wait.
	referenceTimeout time.Duration
}
type client struct {
	server         *server
	socket         net.Conn
	wire           *wireCodec
	ctx            context.Context
	cancel         context.CancelFunc
	session        *session.Session
	ps             *pgsession.Session
	db             *database
	database, user string
	id             uint32
	key            [32]byte
	keyLength      int
	cycle          *session.ProtocolCycle
	messages       <-chan frontendMessage
	sessionEnded   <-chan error
	commandCancel  context.CancelCauseFunc // server.mu
	terminalWake   sync.Once               // Socket deadline only; the serial writer owns all bytes.
	readDone       chan struct{}
	freeBuffers    chan []byte
	readFailure    error // Reader-owned; published by closing messages/readDone.
	stopPeerWatch  func()
	sessionDone    chan struct{}
	capture        *queryCapture       // Serial dispatcher only; nil unless query.log is enabled.
	reference      *referenceForwarder // Set before register; nil unless the database has a reference.
}

func (c *client) Send(tag byte, body []byte) error   { return c.wire.send(tag, body) }
func (c *client) Flush() error                       { return c.wire.flush() }
func (c *client) Messages() <-chan pgsession.Message { return c.messages }
func (c *client) Release(m pgsession.Message)        { c.releaseMessage(m) }
func (c *client) Ended() <-chan error                { return c.sessionEnded }

func (c *client) Step(tag, target byte, name string, context session.ProtocolContext) {
	c.capture.detail(tag, target, name, context)
}

func (c *client) CopyInput(m pgsession.Message) {
	c.capture.copyInput(m)
	if c.reference != nil {
		c.reference.forward(m)
	}
}

func (c *client) BeginFatal() error {
	if c.socket == nil {
		return nil
	}
	c.interruptTerminalWrite()
	return c.socket.SetWriteDeadline(time.Now().Add(time.Second))
}

func (c *client) SQLError(ctx context.Context, source session.ProtocolContext, err error) error {
	if logErr := c.server.logs.sqlError(ctx, source.Source, err, logParameters(source.Parameters), "connection_id", c.id, "database", c.database, "user", c.user); logErr != nil {
		c.server.fail(logErr)
		return logErr
	}
	return nil
}

func (c *client) BeforeReady(ctx context.Context) {
	if c.reference != nil {
		c.reference.await(ctx)
	}
}
func newServer(ctx context.Context, users serverauth.Accounts, databases map[string]*database, logs *serverLogs) (*server, error) {
	ctx, cancel := context.WithCancel(ctx)
	s := &server{users: users, databases: databases, logs: logs, ctx: ctx, cancel: cancel, nextID: 1, clients: make(map[*client]struct{}), backends: make(map[uint32]*client),
		stopping: make(chan struct{}), canceled: make(chan struct{})}
	s.dummy = serverauth.Account{Salt: make([]byte, 16), Key: make([]byte, 32)}
	if _, err := rand.Read(s.dummy.Salt); err != nil {
		cancel()
		return nil, err
	}
	if _, err := rand.Read(s.dummy.Key); err != nil {
		cancel()
		return nil, err
	}
	return s, nil
}
func (s *server) newClient(socket net.Conn) (*client, error) {
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.admissionClosed || s.ctx.Err() != nil {
		return nil, net.ErrClosed
	}
	if s.nextID >= math.MaxInt32 {
		return nil, errors.New("backend identity exhausted")
	}
	s.nextID++
	ctx, cancel := context.WithCancel(s.ctx)
	c := &client{server: s, socket: socket, wire: newWire(socket), ctx: ctx, cancel: cancel, id: s.nextID, key: secret, keyLength: 4}
	s.clients[c] = struct{}{}
	s.workers.Add(1)
	return c, nil
}
func (s *server) register(c *client) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.clients[c]; !ok || s.ctx.Err() != nil {
		return errors.New("connection is closing")
	}
	s.backends[c.id] = c
	return nil
}
func (s *server) cancelCommand(id uint32, key []byte) {
	var reference *referenceForwarder
	s.mu.Lock()
	if c := s.backends[id]; c != nil && len(key) == c.keyLength && subtle.ConstantTimeCompare(c.key[:c.keyLength], key) == 1 && c.commandCancel != nil {
		// context cancellation has no engine callback or external I/O. Holding mu
		// fences this exact registration against a later command replacing it.
		c.commandCancel(session.UserCancelCause)
		reference = c.reference
	}
	s.mu.Unlock()
	if reference != nil {
		// Only immutable session identity is read; the socket I/O runs unlocked
		// on this cancel connection's own goroutine.
		reference.cancelRequest()
	}
}
func (c *client) beginCommand() (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(c.ctx)
	c.server.mu.Lock()
	c.commandCancel = cancel
	c.server.mu.Unlock()
	return ctx, func() { c.server.mu.Lock(); c.commandCancel = nil; c.server.mu.Unlock(); cancel(nil) }
}

// startReader provides two owned reusable buffers: the executing message and
// at most one queued message. A passive transport watcher detects peer shutdown
// independently of this bounded queue without consuming frontend bytes.
func (c *client) startReader() <-chan frontendMessage {
	messages := make(chan frontendMessage, 1)
	c.freeBuffers = make(chan []byte, 2)
	c.freeBuffers <- nil
	c.freeBuffers <- nil
	c.readDone = make(chan struct{})
	go func() {
		defer close(c.readDone)
		defer close(messages)
		for {
			var buffer []byte
			select {
			case buffer = <-c.freeBuffers:
			case <-c.ctx.Done():
				return
			}
			message, err := c.wire.readMessage(buffer)
			if err != nil {
				cause := session.DisconnectAbandoned
				var protocol *sqlstate.Error
				if errors.As(err, &protocol) && protocol.Code == "08P01" {
					cause = session.DisconnectFatal
				}
				c.session.ReserveDisconnectCause(cause)
				if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, errInvalidFrame) {
					c.cancel()
					_ = c.socket.Close()
					return
				}
				// Only a recognizable unknown tag has a writable FATAL reply.
				c.readFailure = err
				c.cancel()
				return
			}
			if message.Tag == 'X' {
				c.session.ReserveDisconnectCause(session.DisconnectNormal)
			}
			select {
			case messages <- message:
			case <-c.ctx.Done():
				return
			}
			if message.Tag == 'X' {
				return
			}
		}
	}()
	return messages
}
func (c *client) releaseMessage(message frontendMessage) {
	select {
	case c.freeBuffers <- message.Body:
	case <-c.ctx.Done():
	}
}

// Native session expiry owns its timers and teardown. Observe the end request,
// not cleanup completion: an active COPY lease must be interruptible before
// WaitEnd can finish. The serial writer still owns the canonical FATAL reply.
func (c *client) watchSessionEnd() <-chan error {
	events := make(chan error, 1)
	c.sessionDone = make(chan struct{})
	go func() {
		defer close(c.sessionDone)
		select {
		case <-c.session.EndRequested():
		case <-c.ctx.Done():
			// A held COPY codec may already have the user-cancel cause.
			// Publish physical retirement through the independent session
			// authority now, before waiting for its operation lease to drain.
			c.server.awaitCancellation()
			// A passive FIN is provisional: the actual decoder decides whether
			// a complete Terminate or a protocol failure preceded transport loss.
			if c.readDone != nil {
				<-c.readDone
			}
			var protocol *sqlstate.Error
			if errors.As(c.readFailure, &protocol) && protocol.Code == "08P01" && protocol.Severity == "FATAL" {
				// Wake active output without surrendering the published primary.
				// RequestEnd also cancels held COPY decoding independently of
				// an already-pending user cancellation.
				c.interruptTerminalWrite()
			}
			c.session.RequestEnd(session.InvalidConnection)
			return
		}
		if c.ctx.Err() != nil {
			return
		}
		fatal := *pgsession.Diagnostic(c.session.Check(context.Background()))
		fatal.Severity, fatal.SeverityUnlocalized = "FATAL", "FATAL"
		// A partial frame cannot be repaired with a FATAL. Wake a blocked
		// socket write so its serial owner can retire and release engine leases.
		// The intact serial writer replaces this with a bounded FATAL budget.
		c.interruptTerminalWrite()
		c.server.mu.Lock()
		if c.commandCancel != nil {
			c.commandCancel(&fatal)
		}
		c.server.mu.Unlock()
		select {
		case events <- &fatal:
		case <-c.ctx.Done():
		}
	}()
	return events
}

// Both watcher and writer join this one-shot wake before the writer installs its
// bounded terminal budget. A late watcher can never re-arm an expired deadline.
func (c *client) interruptTerminalWrite() {
	c.terminalWake.Do(func() {
		if c.socket != nil {
			_ = c.socket.SetWriteDeadline(time.Now())
		}
	})
}
func (c *client) finish(reason session.EndReason) {
	c.server.awaitCancellation()
	if reason == session.InvalidConnection {
		c.cancel()
		_ = c.socket.Close()
		if c.readDone != nil {
			<-c.readDone
		}
	}
	if c.session != nil {
		// Preserve the chosen clean/fatal/init reason before canceling the
		// physical context observed by the existing end-request watcher.
		c.session.RequestEnd(reason)
	}
	c.cancel()
	_ = c.socket.Close()
	if c.stopPeerWatch != nil {
		c.stopPeerWatch()
	}
	if c.reference != nil {
		c.reference.close()
	}
	if c.readDone != nil {
		<-c.readDone
	}
	if c.sessionDone != nil {
		<-c.sessionDone
	}
	c.server.mu.Lock()
	delete(c.server.backends, c.id)
	delete(c.server.clients, c)
	c.commandCancel = nil
	c.server.mu.Unlock()
	if c.session != nil {
		if err := c.session.WaitEnd(context.Background()); err != nil {
			c.server.log(slog.LevelError, "session cleanup failed", "connection_id", c.id, "database", c.database, "user", c.user, "error", err.Error())
		}
	}
	c.server.log(slog.LevelInfo, "connection closed", "connection_id", c.id, "database", c.database, "user", c.user)
	c.server.workers.Done()
}
func (s *server) stop() {
	s.closeAdmission()
	s.stopOnce.Do(func() {
		close(s.stopping)
		s.cancel()
		close(s.canceled)
	})
	if s.listener != nil {
		_ = s.listener.Close()
	}
	s.mu.Lock()
	sockets := make([]net.Conn, 0, len(s.clients))
	for c := range s.clients {
		sockets = append(sockets, c.socket)
	}
	s.mu.Unlock()
	for _, socket := range sockets {
		_ = socket.Close()
	}
}

// awaitCancellation holds a session end requested by shutdown until every
// client's current command is canceled. Client-only retirement (peer EOF,
// protocol failure) is never delayed.
func (s *server) awaitCancellation() {
	select {
	case <-s.stopping:
		<-s.canceled
	default:
	}
}
func (s *server) shutdown() {
	s.stop()
	s.workers.Wait()
}
func (s *server) log(level slog.Level, message string, args ...any) {
	if err := s.logs.operational(context.Background(), level, message, args...); err != nil {
		// Required log failures terminate serving rather than silently discarding
		// records. The CLI reports the retained failure on orderly shutdown.
		s.fail(err)
	}
}
func (s *server) fail(err error) {
	s.mu.Lock()
	if s.failure == nil {
		s.failure = err
	}
	s.mu.Unlock()
	s.stop()
}
func (s *server) runtimeError() error { s.mu.Lock(); defer s.mu.Unlock(); return s.failure }

func (s *server) closeAdmission() {
	s.mu.Lock()
	s.admissionClosed = true
	s.mu.Unlock()
}

func (s *server) admissionIsClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.admissionClosed || s.ctx.Err() != nil
}
