package remote

import (
	"context"
	"errors"
	"strings"
	"time"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqlstate"
)

type dblinkAsyncPhase uint8

const (
	dblinkAsyncIdle dblinkAsyncPhase = iota
	dblinkAsyncRunning
	dblinkAsyncReady
	dblinkAsyncSentinel
)

const dblinkAsyncCancelTimeout = 30 * time.Second

// dblinkAsyncFlight holds the single-flight async state on a managed dblink
// connection. All fields are protected by connection.mu.
type dblinkAsyncFlight struct {
	phase        dblinkAsyncPhase
	done         chan struct{}
	results      []catalog.ExternalSQLResult
	terminal     *sqlstate.Error
	pendingError string
	lostSession  *sqlstate.Error
	transport    error
}

// DblinkAsyncResult is one drained item from an async dblink flight: either the
// final empty sentinel (or idle handle), one protocol result, a terminal
// remote SQL diagnostic, or the follow-up lost-session diagnostic after FATAL.
type DblinkAsyncResult struct {
	Empty       bool
	Result      catalog.ExternalSQLResult
	Terminal    *sqlstate.Error
	LostSession *sqlstate.Error
}

func (l DblinkQueryLink) check(ctx context.Context) error {
	c := l.connection
	if err := c.check(ctx); err != nil {
		return err
	}
	o := c.holder
	o.mu.Lock()
	current := !o.closed && o.dblinkGeneration == l.generation
	o.mu.Unlock()
	if !current {
		return ids.ErrCatalogReplaced
	}
	return nil
}

func (c *connection) publishPendingErrorLocked() {
	if c.async.pendingError != "" {
		c.lastError += c.async.pendingError
		c.async.pendingError = ""
	}
}

func (c *connection) asyncBusyNoticeLocked() string {
	c.lastError += "another command is already in progress\n"
	return "could not send query: " + strings.TrimRight(c.lastError, "\n")
}

func (c *connection) asyncLostNoticeLocked() string {
	if c.async.phase == dblinkAsyncIdle {
		c.lastError = ""
	}
	c.lastError += "no connection to the server\n"
	return "could not send query: " + strings.TrimRight(c.lastError, "\n")
}

// SendAsync dispatches one asynchronous SQL command on a named dblink handle.
// Overlapping commands or lost connections return sent=false with the exact
// PostgreSQL NOTICE message without disturbing an active flight.
func (l DblinkQueryLink) SendAsync(ctx context.Context, sql string, admit func() error) (bool, string, error) {
	if err := l.check(ctx); err != nil {
		return false, "", err
	}
	c := l.connection
	c.mu.Lock()
	if c.lost {
		notice := c.asyncLostNoticeLocked()
		c.mu.Unlock()
		return false, notice, nil
	}
	if c.closing {
		c.mu.Unlock()
		return false, "", errors.New("stuntgres: external SQL connection is closed")
	}
	if c.active || c.async.phase != dblinkAsyncIdle {
		notice := c.asyncBusyNoticeLocked()
		c.mu.Unlock()
		return false, notice, nil
	}
	c.mu.Unlock()

	c.command.Lock()
	if err := l.check(ctx); err != nil {
		c.command.Unlock()
		return false, "", err
	}
	if admit != nil {
		if err := admit(); err != nil {
			c.command.Unlock()
			return false, "", err
		}
	}
	if err := ctx.Err(); err != nil {
		c.command.Unlock()
		return false, "", err
	}

	c.mu.Lock()
	if c.lost {
		notice := c.asyncLostNoticeLocked()
		c.mu.Unlock()
		c.command.Unlock()
		return false, notice, nil
	}
	if c.closing {
		c.mu.Unlock()
		c.command.Unlock()
		return false, "", errors.New("stuntgres: external SQL connection is closed")
	}
	if c.active || c.async.phase != dblinkAsyncIdle {
		notice := c.asyncBusyNoticeLocked()
		c.mu.Unlock()
		c.command.Unlock()
		return false, notice, nil
	}
	wire, wireCancel := context.WithCancel(context.WithoutCancel(ctx))
	done := make(chan struct{})
	c.lastError = ""
	c.active = true
	c.activeCancel = wireCancel
	c.abortDispatched = false
	c.async = dblinkAsyncFlight{phase: dblinkAsyncRunning, done: done}
	c.mu.Unlock()

	// The worker inherits c.command ownership and unlocks it on exit.
	go c.runAsync(wire, sql, done)
	return true, "", nil
}

func (c *connection) runAsync(wire context.Context, sql string, done chan struct{}) {
	retire := false
	defer func() {
		c.command.Unlock()
		if retire {
			_ = c.closeWire(context.Background())
		}
	}()

	results, err := c.raw.Execute(wire, sql)
	var terminal *sqlstate.Error
	err = exec.ForeignCallbackError(err)
	if err != nil {
		var establishment *catalog.ExternalSQLConnectError
		if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) &&
			!errors.As(err, &establishment) {
			errors.As(err, &terminal)
		}
	}
	var transport error
	if err != nil && terminal == nil {
		transport = err
	}
	if transport == nil {
		for _, result := range results {
			if verr := ValidateResult(result); verr != nil {
				transport = verr
				results = nil
				terminal = nil
				break
			}
		}
	}
	// libpq normal mode (used by dblink_send_query) discards partial tuple rows
	// from a statement interrupted mid-stream by an error.
	if terminal != nil && len(results) > 0 {
		last := results[len(results)-1]
		if last.Tuple && last.CommandTag == "" {
			results = results[:len(results)-1]
		}
	}

	var lostSession *sqlstate.Error
	if terminal != nil && EndsRemoteSession(terminal) {
		lostSession = terminal
	}
	var pendingError string
	if terminal != nil {
		pendingError = formatDblinkError(terminal, sql)
	} else if transport != nil {
		pendingError = formatTransportError(transport)
	}
	lostNow := wire.Err() != nil || transport != nil || lostSession != nil
	if !lostNow && c.cursorOwned {
		c.reconcileCursorOwnershipLocked()
	}
	c.mu.Lock()
	cancel := c.activeCancel
	c.active, c.activeCancel = false, nil
	if lostNow {
		retire = !c.closing
		c.lost = c.lost || retire
		c.closing = true
	}
	c.async.results = results
	c.async.terminal = terminal
	c.async.pendingError = pendingError
	c.async.lostSession = lostSession
	c.async.transport = transport
	if len(results) == 0 && terminal == nil && lostSession == nil && transport == nil {
		c.async.phase = dblinkAsyncSentinel
	} else {
		c.async.phase = dblinkAsyncReady
	}
	close(done)
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (c *connection) checkAsyncOverlap(ctx context.Context, admit func() error) error {
	c.mu.Lock()
	busy := c.async.phase != dblinkAsyncIdle && !c.lost && !c.closing
	completed := c.async.phase == dblinkAsyncReady || c.async.phase == dblinkAsyncSentinel
	c.mu.Unlock()
	if !busy {
		return nil
	}
	if err := c.check(ctx); err != nil {
		return err
	}
	if err := admit(); err != nil {
		return err
	}
	msg := "could not send query: another command is already in progress"
	c.mu.Lock()
	if c.async.phase != dblinkAsyncIdle && !c.lost && !c.closing {
		c.lastError += "another command is already in progress\n"
		msg = "could not send query: " + strings.TrimRight(c.lastError, "\n")
		if completed && (c.async.phase == dblinkAsyncReady || c.async.phase == dblinkAsyncSentinel) {
			// Matches PostgreSQL dblink.c materializeQueryResult PG_CATCH(), which
			// drains completed results before re-throwing XX000.
			c.publishPendingErrorLocked()
			c.async = dblinkAsyncFlight{phase: dblinkAsyncIdle}
		}
	}
	c.mu.Unlock()
	return sqlstate.New("XX000", msg)
}

// IsBusy reports whether an async command is still executing on the wire.
func (l DblinkQueryLink) IsBusy(ctx context.Context) (bool, error) {
	if err := l.check(ctx); err != nil {
		return false, err
	}
	c := l.connection
	c.mu.Lock()
	busy := c.async.phase == dblinkAsyncRunning && !c.lost
	closed := c.closing && !c.lost
	if !busy && !closed && len(c.async.results) == 0 {
		c.publishPendingErrorLocked()
	}
	c.mu.Unlock()
	if closed {
		return false, errors.New("stuntgres: external SQL connection is closed")
	}
	return busy, nil
}

// GetResult waits for and pops the next result from the async flight, or
// returns Empty=true on the required final sentinel or an idle handle.
// Canceling ctx aborts only this local wait without disturbing the remote flight.
func (l DblinkQueryLink) GetResult(ctx context.Context) (DblinkAsyncResult, error) {
	c := l.connection
	for {
		if err := l.check(ctx); err != nil {
			return DblinkAsyncResult{}, err
		}
		c.mu.Lock()
		switch c.async.phase {
		case dblinkAsyncRunning:
			wait := c.async.done
			c.mu.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return DblinkAsyncResult{}, ctx.Err()
			}
		case dblinkAsyncIdle:
			closed := c.closing && !c.lost
			c.mu.Unlock()
			if closed {
				return DblinkAsyncResult{}, errors.New("stuntgres: external SQL connection is closed")
			}
			return DblinkAsyncResult{Empty: true}, nil
		case dblinkAsyncSentinel:
			closed := c.closing && !c.lost
			c.async = dblinkAsyncFlight{phase: dblinkAsyncIdle}
			c.mu.Unlock()
			if closed {
				return DblinkAsyncResult{}, errors.New("stuntgres: external SQL connection is closed")
			}
			return DblinkAsyncResult{Empty: true}, nil
		case dblinkAsyncReady:
			if c.closing && !c.lost {
				c.async = dblinkAsyncFlight{phase: dblinkAsyncIdle}
				c.mu.Unlock()
				return DblinkAsyncResult{}, errors.New("stuntgres: external SQL connection is closed")
			}
			if len(c.async.results) > 0 {
				res := c.async.results[0]
				c.async.results[0] = catalog.ExternalSQLResult{}
				c.async.results = c.async.results[1:]
				if len(c.async.results) == 0 && c.async.terminal == nil && c.async.lostSession == nil && c.async.transport == nil {
					c.async.phase = dblinkAsyncSentinel
				}
				c.mu.Unlock()
				return DblinkAsyncResult{Result: res}, nil
			}
			if c.async.terminal != nil {
				terminal := c.async.terminal
				c.async.terminal = nil
				c.publishPendingErrorLocked()
				if c.async.lostSession == nil && c.async.transport == nil {
					c.async.phase = dblinkAsyncSentinel
				}
				c.mu.Unlock()
				return DblinkAsyncResult{Terminal: terminal}, nil
			}
			if c.async.lostSession != nil {
				lost := c.async.lostSession
				c.async.lostSession = nil
				c.publishPendingErrorLocked()
				c.lastError += dblinkLostSessionSuffix
				if c.async.transport == nil {
					c.async.phase = dblinkAsyncSentinel
				}
				c.mu.Unlock()
				return DblinkAsyncResult{LostSession: lost}, nil
			}
			if c.async.transport != nil {
				transport := c.async.transport
				c.async.transport = nil
				c.publishPendingErrorLocked()
				c.async.phase = dblinkAsyncSentinel
				c.mu.Unlock()
				return DblinkAsyncResult{}, transport
			}
			c.async = dblinkAsyncFlight{phase: dblinkAsyncIdle}
			c.mu.Unlock()
			return DblinkAsyncResult{Empty: true}, nil
		default:
			c.mu.Unlock()
			return DblinkAsyncResult{Empty: true}, nil
		}
	}
}

// CancelAsync dispatches an out-of-band cancel request on the named handle
// with PostgreSQL's 30 s cancel timeout. Remote cancel failures return text
// messages rather than SQL errors; local ctx cancellation returns ctx.Err().
func (l DblinkQueryLink) CancelAsync(ctx context.Context) (string, error) {
	if err := l.check(ctx); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	c := l.connection
	c.mu.Lock()
	if c.lost {
		c.mu.Unlock()
		return "connection not open", nil
	}
	if c.closing {
		c.mu.Unlock()
		return "", errors.New("stuntgres: external SQL connection is closed")
	}
	c.cancels.Add(1)
	c.mu.Unlock()
	defer c.cancels.Done()

	reqCtx, stop := context.WithTimeout(ctx, dblinkAsyncCancelTimeout)
	defer stop()
	err := exec.ForeignCallbackError(c.raw.Cancel(reqCtx))
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err == nil {
		return "OK", nil
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "cancel request timed out", nil
	}
	c.mu.Lock()
	lost := c.lost
	c.mu.Unlock()
	if lost {
		return "connection not open", nil
	}
	msg := strings.TrimRight(err.Error(), "\r\n")
	if msg == "" {
		return "cancel request failed", nil
	}
	return msg, nil
}
