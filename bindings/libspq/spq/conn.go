package spq

import (
	"context"
	"fmt"
	"os"
	"sync"
	"sync/atomic"

	"stuntgres/internal/engine/session"
	"stuntgres/internal/pgsession"
)

type asyncStatus uint8

const (
	asyncIdle asyncStatus = iota
	asyncBusy
	asyncReady
	asyncReadyMore
	asyncCopyIn
	asyncCopyOut
)

type cmdClass uint8

const (
	cmdNone cmdClass = iota
	cmdStartup
	cmdSimple
	cmdExtended
	cmdPrepare
	cmdDescribe
	cmdClose
	cmdBind
)

// connProto holds the serial-caller-owned protocol, parser, and execution state
// that Reset() clears in one assignment.
type connProto struct {
	status                          ConnStatus
	async                           asyncStatus
	cmd                             cmdClass
	cmdActive                       bool
	cmdQuery                        string
	result, saved                   *Result
	errorResult, partial, singleRow bool
	maxChunk                        int
	xact                            TransactionStatus
	rbuf                            []message
	lost                            bool
	errMsg                          []byte
	errReported                     int
	params                          map[string]string
	sversion, clientEnc             int
	stdStrings                      bool
	backendPID                      int
	notices                         []*Result
	notifies                        []*Notification
	execStarted                     bool
	execLast                        *Result
}

// Conn fields belong to the serial application caller except the inbox, link,
// cancellation writer (cancelMu), and command identity (cancelStateMu).
type Conn struct {
	connProto
	options                      []Option
	target                       target
	nonblocking                  bool
	verbosity                    Verbosity
	showContext                  ContextVisibility
	closed                       bool
	cl                           *cluster
	in                           inbox
	link                         atomic.Pointer[link]
	cancelMu                     sync.Mutex // Never nested; guards cancelW after publication.
	cancelW                      int        // -1 when absent or retired.
	cancelR                      *os.File   // File owns the read fd; stable until cancelDone joins.
	cancelDone                   chan struct{}
	cancelStateMu                sync.Mutex // Ordered before slot.mu; never held across socket I/O.
	cancelGeneration             uint64     // Conn lifetime identity; retained across Reset.
	cancelActiveGeneration       uint64     // Current slot identity, zero between Dispatch calls.
	cancelCycle, cancelRequested bool       // Accepted command and pending request; guarded by cancelStateMu.
	cancelTarget                 *link      // Guarded by cancelStateMu, nil between commands.
}

// Protocol state is confined to startup, then the worker. The watcher only
// touches the synchronized inbox/slot. workerStarted belongs to the caller.
type link struct {
	c                                 *Conn
	es                                *session.Session
	sess                              *pgsession.Session
	slot                              pgsession.CommandSlot
	ctx                               context.Context
	stop                              context.CancelFunc
	outbox                            chan pgsession.Message
	ended                             <-chan error
	watchDone                         <-chan struct{}
	workerDone                        chan struct{}
	closing                           atomic.Bool
	starting, workerStarted, terminal bool
}

const outboxCap = 64

func Connect(conninfo string) (c *Conn) {
	defer func() {
		if r := recover(); r != nil {
			c = connect(nil, fmt.Errorf("libspq: internal error: %v", r))
			c.lost = true
		}
	}()
	options, err := ParseConninfo(conninfo)
	return connect(options, err)
}

func connect(options []Option, perr error) (c *Conn) {
	c = &Conn{
		connProto:   connProto{status: ConnectionBad, params: make(map[string]string)},
		options:     options,
		verbosity:   ErrorsDefault,
		showContext: ShowContextErrors,
		cancelW:     -1,
	}
	c.in.appFD, c.in.workFD = -1, -1
	defer c.recoverCall()
	defer func() {
		if c.status != ConnectionOK {
			defer c.releaseDescriptors()
			c.stopSession()
		}
	}()
	if perr != nil {
		c.appendError(perr.Error())
		return c
	}
	var err error
	c.target, err = resolve(options)
	if err != nil {
		c.appendError(err.Error())
		return c
	}
	if err = c.in.init(); err != nil {
		c.appendError(err.Error())
		return c
	}
	r, w, err := cancelSocketpair()
	if err != nil {
		c.appendError(err.Error())
		return c
	}
	c.cancelW = w
	c.cancelR = os.NewFile(uintptr(r), "libspq-cancel")
	c.cancelDone = make(chan struct{})
	go c.cancelLoop()
	if err = c.startSession(); err != nil {
		c.connectionFailure(err)
	}
	return c
}

func (c *Conn) Status() ConnStatus   { return c.status }
func (c *Conn) ErrorMessage() string { return string(c.errMsg) }
func (c *Conn) DB() string           { return c.target.database }
func (c *Conn) User() string         { return c.target.user }
func (c *Conn) Password() string     { return c.target.password }
func (c *Conn) Host() string         { return c.target.host }
func (c *Conn) Port() string         { return c.target.port }
func (c *Conn) Options() string      { return c.target.optionsText }
func (c *Conn) ProtocolVersion() int {
	if c.status == ConnectionOK {
		return 3
	}
	return 0
}
func (c *Conn) BackendPID() int {
	if c.status == ConnectionOK {
		return c.backendPID
	}
	return 0
}
func (c *Conn) Socket() int {
	if c.closed {
		return -1
	}
	return c.in.appFD
}
func (c *Conn) Conninfo() []Option {
	out := newOptions()
	for i := range out {
		o := &out[i]
		o.Val = o.Compiled
		for _, given := range c.options {
			if given.Keyword == o.Keyword && given.Val != nil {
				o.Val = new(*given.Val)
				break
			}
		}
		if o.Keyword == "user" {
			o.Val = new(c.target.user)
		}
		if o.Keyword == "dbname" {
			o.Val = new(c.target.database)
		}
		if o.Keyword == "host" {
			o.Val = new(c.target.host)
		}
		if o.Keyword == "port" {
			o.Val = new(c.target.port)
		}
	}
	return out
}
func (c *Conn) clearError() {
	if !c.cmdActive {
		c.errMsg = c.errMsg[:0]
		c.errReported = 0
	}
}
func (c *Conn) appendError(text string) {
	c.errMsg = append(c.errMsg, text...)
	c.errMsg = append(c.errMsg, '\n')
}
func diagnosticFields(err error, severity string, includePosContext bool) []ErrorField {
	d := pgsession.Diagnostic(err)
	sev, sevV := d.Severity, d.SeverityUnlocalized
	if severity != "" {
		sev, sevV = severity, severity
	}
	all := [...]ErrorField{
		{'S', sev}, {'V', sevV}, {'C', d.Code}, {'M', d.Message},
		{'D', d.Detail}, {'H', d.Hint}, {'P', d.Position}, {'W', d.Context},
	}
	n := 6
	if includePosContext {
		n = len(all)
	}
	fields := make([]ErrorField, 0, n)
	for _, f := range all[:n] {
		if f.Value != "" {
			fields = append(fields, f)
		}
	}
	return fields
}
func (c *Conn) connectionFailure(err error) {
	fields := diagnosticFields(err, "FATAL", true)
	c.errMsg = []byte(fmt.Sprintf("connection to server at %q, port %s failed: %s", c.target.host, c.target.port, FormatError(fields, "", 6, true, ErrorsDefault, ShowContextErrors)))
}
func (c *Conn) recoverCall() {
	if r := recover(); r != nil {
		c.status = ConnectionBad
		c.lost = true
		c.appendError(fmt.Sprintf("libspq: internal error: %v", r))
		defer c.releaseDescriptors()
		c.stopSession()
	}
}
func (c *Conn) releaseDescriptors() {
	c.cancelMu.Lock()
	w := c.cancelW
	c.cancelW = -1
	c.cancelMu.Unlock()
	if w >= 0 {
		closeFD(w)
	}
	if c.cancelR != nil {
		_ = c.cancelR.Close()
	}
	if c.cancelDone != nil {
		<-c.cancelDone
	}
	c.cancelR = nil
	c.cancelDone = nil
	c.in.close()
}
func (c *Conn) Close() {
	defer c.recoverCall()
	if c.closed {
		return
	}
	c.stopSession()
	c.releaseDescriptors()
	c.status = ConnectionBad
	c.closed = true
}
func (c *Conn) EscapeStringConn(from []byte) (to []byte, ok bool) {
	defer c.recoverCall()
	c.clearError()
	var err error
	to, err = EscapeString(c.clientEnc, c.stdStrings, from)
	if err != nil {
		c.appendError(err.Error())
		return to, false
	}
	return to, true
}
func (c *Conn) EscapeLiteral(from []byte) (to []byte, ok bool) {
	defer c.recoverCall()
	c.clearError()
	var err error
	to, err = EscapeLiteral(c.clientEnc, from)
	if err != nil {
		c.appendError(err.Error())
		return nil, false
	}
	return to, true
}
func (c *Conn) EscapeIdentifier(from []byte) (to []byte, ok bool) {
	defer c.recoverCall()
	c.clearError()
	var err error
	to, err = EscapeIdentifier(c.clientEnc, from)
	if err != nil {
		c.appendError(err.Error())
		return nil, false
	}
	return to, true
}
func (c *Conn) EscapeByteaConn(from []byte) (to []byte) {
	defer c.recoverCall()
	c.clearError()
	return EscapeBytea(c.stdStrings, true, from)
}

var staticEncoding atomic.Int32
var staticStdStrings atomic.Bool

func EscapeStringStatic(from []byte) []byte {
	to, _ := EscapeString(int(staticEncoding.Load()), staticStdStrings.Load(), from)
	return to
}
func EscapeByteaStatic(from []byte) []byte { return EscapeBytea(staticStdStrings.Load(), false, from) }
