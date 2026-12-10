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
	"stuntgres/internal/parser"
	"stuntgres/internal/pgsession"
	"stuntgres/internal/sqlstate"
)

var errPeerWatchUnsupported = errors.New("passive peer shutdown monitoring unavailable on this platform")

const terminalWriteBudget = time.Second

type server struct {
	users     serverauth.Accounts
	databases map[string]*database
	cluster   *cluster
	logs      *serverLogs
	dummy     serverauth.Account
	ctx       context.Context
	cancel    context.CancelFunc
	listener  net.Listener
	extraTCP  []net.Listener
	unix      *unixSocketListener
	// mu owns physical sockets and authenticated backend registrations.
	// Command-slot cancellation takes its leaf mutex under mu; no engine or socket I/O.
	mu              sync.Mutex
	admissionClosed bool          // mu; fences every workers.Add before shutdown Wait
	drained         chan struct{} // mu; nonnil fences registration during smart drain
	fastTerminated  chan struct{} // mu; nonnil once fast fences command slots
	nextID          uint32
	clients         map[*client]struct{}
	backends        map[uint32]*client
	failure         error // mu; first visible runtime/logging failure
	workers         sync.WaitGroup
	// Forced transport shutdown closes stopping, cancels every client context,
	// then closes canceled. Context cancellation reaches all descendants before
	// s.cancel returns, so once canceled is closed no current command can still
	// be granted a lock. Session teardown during shutdown waits for canceled:
	// otherwise one session's rollback could release a lock that a still-live
	// waiter of another session acquires and commits.
	listenersOnce sync.Once
	stopOnce      sync.Once
	stopping      chan struct{}
	canceled      chan struct{}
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
	messages       <-chan frontendMessage
	sessionEnded   <-chan error
	commands       pgsession.CommandSlot
	terminalWake   sync.Once // Socket deadline only; the serial writer owns all bytes.
	readDone       chan struct{}
	freeBuffers    chan []byte
	readFailure    error // Reader-owned; published by closing messages/readDone.
	stopPeerWatch  func()
	sessionDone    <-chan struct{}
	capture        *queryCapture // Serial dispatcher only; nil unless query.log is enabled.
	logSQL         parser.RolePasswordLog
	logRaw         bool                // undecodable SQL may contain a credential
	logStatement   int                 // active simple statement ordinal, or -1 before attribution
	reference      *referenceForwarder // Set before register; nil unless the database has a reference.
}

func (c *client) Send(tag byte, body []byte) error {
	err := c.wire.send(tag, body)
	if tag == 'C' && c.logStatement >= 0 {
		c.SimpleStatement(-1)
	}
	return err
}
func (c *client) Flush() error                       { return c.wire.flush() }
func (c *client) Messages() <-chan pgsession.Message { return c.messages }
func (c *client) Release(m pgsession.Message)        { c.releaseMessage(m) }
func (c *client) Ended() <-chan error                { return c.sessionEnded }

func (c *client) Step(tag, target byte, name string, context session.ProtocolContext) {
	if c.capture == nil {
		return
	}
	if c.server.cluster != nil && !c.logRaw {
		c.logSQL = parser.ProjectRolePasswords(context.Source, "")
	}
	query := c.logSQL.SQL
	if c.logRaw {
		query = "[REDACTED]"
	}
	c.capture.detail(tag, target, name, context, query)
}

func (c *client) SQLInputDecodeFailed(raw []byte) {
	c.logRaw = c.server.cluster != nil && parser.RawRolePasswordCandidate(raw)
}

func (c *client) SimpleStatement(index int) {
	c.logStatement = index
	if c.capture != nil {
		c.capture.sensitive = c.logRaw || c.logSQL.Sensitive(index)
	}
}

func (c *client) clearCredentialLog() {
	c.logSQL, c.logRaw, c.logStatement = parser.RolePasswordLog{}, false, -1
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
	return c.socket.SetWriteDeadline(time.Now().Add(terminalWriteBudget))
}

func (c *client) SQLError(ctx context.Context, source session.ProtocolContext, err error) error {
	query := source.Source
	projection := c.logSQL
	if c.capture == nil && c.server.cluster != nil && !c.logRaw {
		projection = parser.ProjectRolePasswords(query, "")
	}
	if projection.SQL != "" {
		query = projection.SQL
	}
	if c.logRaw {
		query = "[REDACTED]"
	}
	var params []loggedParameter
	if c.logRaw || projection.Sensitive(c.logStatement) {
		d := *pgsession.Diagnostic(err)
		d.Message = redactedCredentialDiagnostic
		err = &d
	} else {
		params = logParameters(source.Parameters)
	}
	if logErr := c.server.logs.sqlError(ctx, query, err, params, "connection_id", c.id, "database", c.database, "user", c.user); logErr != nil {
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
	if users == nil { // No userfile authentication on this server.
		return s, nil
	}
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
	if err := s.startupFenceLocked(); err != nil {
		return err
	}
	if _, ok := s.clients[c]; !ok || c.ctx.Err() != nil {
		return net.ErrClosed
	}
	s.backends[c.id] = c
	return nil
}

func (s *server) startupFence() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.startupFenceLocked()
}

func (s *server) startupFenceLocked() error {
	if s.admissionClosed || s.ctx.Err() != nil {
		return net.ErrClosed
	}
	if s.drained != nil {
		return startupError("57P03", "the database system is shutting down")
	}
	return nil
}
func (s *server) cancelCommand(id uint32, key []byte) {
	var reference *referenceForwarder
	s.mu.Lock()
	if c := s.backends[id]; c != nil && len(key) == c.keyLength && subtle.ConstantTimeCompare(c.key[:c.keyLength], key) == 1 && c.commands.Cancel(session.UserCancelCause) {
		// The leaf slot mutex fences cancellation of the current command;
		// mu preserves the authenticated physical registration during lookup.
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
	c.server.mu.Lock()
	defer c.server.mu.Unlock()
	if c.server.admissionClosed {
		return nil, nil
	}
	return c.commands.Begin(c.ctx)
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

func (c *client) watchSessionEnd() <-chan error {
	events, done := pgsession.WatchEnd(c.ctx, c.session, pgsession.EndHooks{
		Abandon: func() {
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
		},
		Terminate: func(fatal *sqlstate.Error) {
			// A partial frame cannot be repaired with a FATAL. Wake a blocked
			// socket write so its serial owner can retire and release engine leases.
			// The intact serial writer replaces this with a bounded FATAL budget.
			c.interruptTerminalWrite()
			c.commands.Cancel(fatal)
		},
	})
	c.sessionDone = done
	return events
}

// Both watcher and writer join this one-shot wake before the writer installs its
// bounded terminal budget. A late watcher can never re-arm an expired deadline.
func (c *client) interruptTerminalWrite() {
	c.terminalWake.Do(func() {
		if c.socket != nil {
			deadline := time.Now()
			if c.server.fastTermination() != nil {
				// Let an already-admitted frame finish if writable; expiring the
				// deadline immediately could poison an otherwise intact writer.
				deadline = deadline.Add(terminalWriteBudget)
			}
			_ = c.socket.SetWriteDeadline(deadline)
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
	if _, registered := c.server.backends[c.id]; registered {
		delete(c.server.backends, c.id)
		if c.server.drained != nil && len(c.server.backends) == 0 {
			close(c.server.drained)
		}
	}
	delete(c.server.clients, c)
	c.server.mu.Unlock()
	if c.session != nil {
		if err := c.session.WaitEnd(context.Background()); err != nil {
			c.server.log(slog.LevelError, "session cleanup failed", "connection_id", c.id, "database", c.database, "user", c.user, "error", err.Error())
		}
	}
	c.server.log(slog.LevelInfo, "connection closed", "connection_id", c.id, "database", c.database, "user", c.user)
	c.server.workers.Done()
}

// fenceShutdown makes the change visible to registration and command admission
// before any client is touched outside the registry lock.
func (s *server) fenceShutdown(mode terminalMode) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch mode {
	case terminalSmart:
		// Unclassified sockets keep their startup deadline and may still
		// carry a CancelRequest. Normal logins hit the startup/registration fence.
		s.drained = make(chan struct{})
		if len(s.backends) == 0 {
			close(s.drained)
		}
	case terminalFast:
		s.admissionClosed = true
		s.fastTerminated = make(chan struct{})
		broadcast := make(chan struct{})
		for _, c := range s.backends {
			c.commands.Cancel(session.ShutdownCancellation(broadcast))
		}
		close(broadcast)
	default:
		s.closeAdmissionLocked()
	}
}

func (s *server) startupClientsLocked() []*client {
	var clients []*client
	for c := range s.clients {
		if s.backends[c.id] == nil {
			clients = append(clients, c)
		}
	}
	return clients
}

func closeClients(clients []*client) {
	for _, c := range clients {
		c.cancel()
		_ = c.socket.Close()
	}
}

func (s *server) fastStop() {
	s.mu.Lock()
	startups := s.startupClientsLocked()
	backends := make([]*client, 0, len(s.backends))
	for _, c := range s.backends {
		backends = append(backends, c)
	}
	terminated := s.fastTerminated
	s.mu.Unlock()

	s.closeListeners()
	closeClients(startups)
	// All command slots are fenced and canceled before the first native
	// termination can start rollback. Only published backends expose a session.
	for _, c := range backends {
		c.session.Mu.Lock()
		c.session.TerminateLocked()
		c.session.Mu.Unlock()
		if c.reference != nil {
			c.reference.closeSocket()
		}
		// Also covers the interval between backend registration and the end
		// watcher starting, when the serial owner may still be writing startup.
		c.interruptTerminalWrite()
	}
	close(terminated)
}

func (s *server) stop() {
	s.mu.Lock()
	s.closeAdmissionLocked()
	s.mu.Unlock()
	s.stopOnce.Do(func() {
		s.cancel()
		close(s.canceled)
		s.closeListeners()
		s.mu.Lock()
		sockets := make([]net.Conn, 0, len(s.clients))
		for c := range s.clients {
			sockets = append(sockets, c.socket)
		}
		s.mu.Unlock()
		for _, socket := range sockets {
			_ = socket.Close()
		}
	})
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

// releaseUnix runs after stop and joined accept/client ownership, or during
// startup rollback before any worker was launched.
func (s *server) releaseUnix() error {
	if s.unix == nil {
		return nil
	}
	return s.unix.release()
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

func (s *server) closeAdmissionLocked() {
	s.admissionClosed = true
	select {
	case <-s.stopping:
	default:
		close(s.stopping)
	}
}

func (s *server) admissionIsClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.admissionClosed || s.ctx.Err() != nil
}
