package pgsession

import (
	"context"

	"stuntgres/internal/engine/core"
	"stuntgres/internal/engine/session"
)

// Message is one frontend message without its length word. Body is borrowed
// from the transport until the session calls Transport.Release for it.
type Message struct {
	Tag  byte
	Body []byte
}

// Transport is the consumer's side of one connection. All methods are called
// on the goroutine that calls the Session, never concurrently. No engine mutex
// is held during a call, but the command's operation lease usually is, and
// Send may run inside the engine's lock-releasing statement I/O (rows, COPY,
// notices, ProtocolOutput). A Transport method must not call back into the
// Session or the engine. A blocked Send or Flush keeps the statement open, so
// a transport that can block must become interruptible when the session ends.
type Transport interface {
	// Send delivers one backend message. body is valid only during the call.
	// Any error ends the connection. Return *sqlstate.Error only for a
	// message-size violation: in description, notice and COPY-notice paths
	// that type is treated as a statement error, every other error as a
	// transport failure.
	Send(tag byte, body []byte) error
	Flush() error
	// BeginFatal bounds the terminal write. Any error ends the connection.
	BeginFatal() error
	Messages() <-chan Message
	Release(m Message)
	Ended() <-chan error
}

// Observer receives the hooks pgserver needs for error.log, query.log and
// reference forwarding. A nil Observer disables all of them.
type Observer interface {
	// Step reports the decoded statement or portal name, Describe/Close
	// target and SQL context of the message being dispatched. It may run
	// while the statement admission is held: it must not block or enter the
	// engine.
	Step(tag, target byte, name string, context session.ProtocolContext)
	// SelectSQLError selects a published read failure after cause normalization.
	// It must not join a live reader, perform socket I/O or reenter Session.
	// The physical owner may consult EndRequested-gated native Check authority.
	SelectSQLError(err error) error
	// SQLError runs before ErrorResponse; an error ends the connection.
	SQLError(ctx context.Context, source session.ProtocolContext, err error) error
	// BeforeReady runs at each ready boundary before notifications,
	// ParameterStatus and ReadyForQuery are produced.
	BeforeReady(ctx context.Context)
	// CopyInput observes each COPY frame synchronously before interpretation.
	// Body is borrowed and valid only during the call.
	CopyInput(m Message)
}

type Config struct {
	Session   *session.Session // required; the engine is core.EngineOf(Session)
	Context   context.Context  // physical connection lifetime
	Transport Transport        // required
	Observer  Observer         // optional
}

// Session orchestrates the protocol for one engine session. It is confined to
// one goroutine. It does not end the engine session; its owner does
// (session.RequestEnd, then WaitEnd).
type Session struct {
	engine         *core.Engine
	session        *session.Session
	cycle          *session.ProtocolCycle
	ctx            context.Context
	transport      Transport
	observer       Observer
	codec          TextCodec
	fatalAttempted bool
	fatalSent      bool
	lastSettings   map[string]string
	state          protocolState
	copyStream     ProtocolCopy
	copyHooks      core.CopyProtocolHooks
	copyDrain      [8192]byte
}

func New(cfg Config) *Session {
	s := &Session{engine: core.EngineOf(cfg.Session), session: cfg.Session, cycle: cfg.Session.NewProtocolCycle(),
		ctx: cfg.Context, transport: cfg.Transport, observer: cfg.Observer, lastSettings: make(map[string]string)}
	s.RefreshEncoding()
	s.copyStream.session = s
	s.copyHooks = core.CopyProtocolHooks{Start: s.copyStream.start, FinishInput: s.copyStream.finishInput, Notices: s.copyStream.notices}
	return s
}

// Codec is the session's client-encoding text codec, for a transport that
// must encode its own diagnostics identically.
func (s *Session) Codec() *TextCodec { return &s.codec }

// RefreshEncoding is a temporary export, unexported in step 16.
func (s *Session) RefreshEncoding() {
	if s.session != nil {
		s.codec.Set(s.session.Settings.ClientEncoding())
	}
}

func (s *Session) Recovering() bool { return s.state == protocolRecovery }

// SetRecovery is a temporary export, removed in step 16.
func (s *Session) SetRecovery(on bool) {
	if on {
		s.state = protocolRecovery
	} else {
		s.state = protocolNormal
	}
}

type protocolState uint8

const (
	protocolNormal protocolState = iota
	protocolExtended
	protocolCopyIn
	protocolCopyOut
	protocolRecovery
)
