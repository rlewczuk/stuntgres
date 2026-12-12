package remote

import (
	"context"
	"errors"
	"sync"
	"time"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqlstate"
)

type connection struct {
	holder          *Holder
	provider        *catalog.ExternalSQLProviderDefinition
	raw             catalog.ExternalSQLConnection
	info            catalog.ExternalSQLConnectionInfo
	postgres        *postgresEntry // Immutable link; Holder.mu protects entry state.
	dblink          dblinkConnectionKind
	dblinkName      string // Canonical key for a named link; immutable after Open.
	command         sync.Mutex
	cursorOwned     bool // Protected by command.
	cursorOpenCount int  // Protected by command.
	mu              sync.Mutex
	active, closing bool
	lost            bool // A dblink transport failed; its handle stays published until disconnect. Protected by mu.
	abortDispatched bool // Only the active command; protected by mu.
	activeCancel    context.CancelFunc
	lastError       string            // Last libpq-formatted error on this dblink handle; protected by mu.
	async           dblinkAsyncFlight // Protected by mu.
	cancels         sync.WaitGroup
	closeOnce       sync.Once
	closeError      error
}

func (c *connection) Info() catalog.ExternalSQLConnectionInfo { return c.info }

func (c *connection) check(ctx context.Context) error {
	if err := c.holder.check(ctx); err != nil {
		return err
	}
	if active, ok := catalog.ExternalSQLContextCapability(ctx).(contextAuthority); ok && active.ExternalSQLProviderToken() != c.provider {
		return errors.New("stuntgres: foreign external SQL provider context")
	}
	return nil
}

func (c *connection) begin(ctx context.Context, keepWire bool) (context.Context, error) {
	if err := c.check(ctx); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closing {
		return nil, errors.New("stuntgres: external SQL connection is closed")
	}
	if keepWire {
		// A caller interrupt sends Cancel out of band. Let Execute read
		// the terminal response unless recovery fails or the owner closes.
		ctx = context.WithoutCancel(ctx)
	}
	managed, cancel := context.WithCancel(ctx)
	c.active, c.activeCancel, c.abortDispatched = true, cancel, false
	return managed, nil
}
func (c *connection) end() {
	c.mu.Lock()
	cancel := c.activeCancel
	c.active, c.activeCancel = false, nil
	c.mu.Unlock()
	cancel()
}

func (c *connection) Execute(ctx context.Context, sql string) ([]catalog.ExternalSQLResult, error) {
	results, _, err := c.executeSQL(ctx, sql, nil, false, nil)
	return results, err
}

func (c *connection) ExecuteParams(ctx context.Context, sql string, params []catalog.ExternalSQLCell) ([]catalog.ExternalSQLResult, error) {
	results, _, err := c.executeSQL(ctx, sql, params, true, nil)
	return results, err
}

// admit is the dblink-only authority fence after waiting for the wire. Other
// consumers preserve the usual nil-results-on-error contract.
func (c *connection) execute(ctx context.Context, sql string, admit func() error) ([]catalog.ExternalSQLResult, *sqlstate.Error, error) {
	return c.executeSQL(ctx, sql, nil, false, admit)
}

func (c *connection) executeSQL(ctx context.Context, sql string, params []catalog.ExternalSQLCell, parameterized bool, admit func() error) ([]catalog.ExternalSQLResult, *sqlstate.Error, error) {
	persistent := admit != nil && (c.dblink == dblinkDefault || c.dblink == dblinkNamed)
	if persistent {
		if err := c.checkAsyncOverlap(ctx, admit); err != nil {
			return nil, nil, err
		}
	}
	c.command.Lock()
	retire := false
	defer func() {
		c.command.Unlock()
		if retire {
			_ = c.closeWire(context.Background())
		}
	}()
	if persistent {
		if err := c.checkAsyncOverlap(ctx, admit); err != nil {
			return nil, nil, err
		}
	}
	wire, err := c.begin(ctx, persistent)
	if err != nil {
		if admit != nil {
			c.mu.Lock()
			lost := c.lost
			c.mu.Unlock()
			if lost && c.check(ctx) == nil {
				if persistent {
					c.mu.Lock()
					c.lastError = "no connection to the server\n"
					c.mu.Unlock()
				}
				err = sqlstate.New("XX000", "could not send query: no connection to the server")
			}
		}
		return nil, nil, err
	}
	defer c.end()
	if admit != nil {
		if err := admit(); err != nil {
			return nil, nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		if err := wire.Err(); err != nil {
			return nil, nil, err
		}
	}
	var results []catalog.ExternalSQLResult
	if admit != nil {
		if persistent {
			c.clearLastError()
		}
		results, err = c.executeDblink(ctx, wire, sql, persistent)
	} else if parameterized {
		executor, ok := c.raw.(catalog.ExternalSQLParameterizedConnection)
		if !ok {
			return nil, nil, &catalog.ExternalSQLUnavailableError{Capability: "parameterized remote execution"}
		}
		results, err = executor.ExecuteParams(wire, sql, params)
	} else {
		results, err = c.raw.Execute(wire, sql)
	}
	var terminal *sqlstate.Error
	err = exec.ForeignCallbackError(err)
	if admit != nil && err != nil {
		var establishment *catalog.ExternalSQLConnectError
		if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) &&
			!errors.As(err, &establishment) {
			errors.As(err, &terminal)
		}
	}
	if persistent {
		c.recordSyncError(ctx, sql, terminal, err)
	}
	if persistent && (wire.Err() != nil || err != nil && (terminal == nil || EndsRemoteSession(terminal))) {
		// Fence queued commands before surrendering command ownership. The
		// wire closes unlocked; the dead handle keeps its name or default
		// slot, so a later query cannot reach another connection instead.
		c.mu.Lock()
		retire = !c.closing
		c.lost = c.lost || retire
		c.closing = true
		c.mu.Unlock()
	}
	if persistent && c.cursorOwned && !retire {
		c.reconcileCursorOwnershipLocked()
	}
	if admit != nil {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
	}
	if err != nil && terminal == nil {
		return nil, nil, err
	}
	if err := c.check(wire); err != nil {
		return nil, nil, err
	}
	for _, result := range results {
		if err := ValidateResult(result); err != nil {
			return nil, nil, err
		}
	}
	return results, terminal, nil
}

// EndsRemoteSession reports a diagnostic after which the server disconnects.
func EndsRemoteSession(terminal *sqlstate.Error) bool {
	severity := terminal.SeverityUnlocalized
	if severity == "" {
		severity = terminal.Severity
	}
	return severity == "FATAL" || severity == "PANIC"
}

const dblinkCancelGrace = time.Second

func (c *connection) executeDblink(ctx, wire context.Context, sql string, persistent bool) ([]catalog.ExternalSQLResult, error) {
	var drained chan struct{}
	if persistent {
		drained = make(chan struct{})
	}
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(done)
		c.cancelDblink(ctx, drained)
	})
	results, err := c.raw.Execute(wire, sql)
	if drained != nil {
		close(drained)
	}
	if !stop() {
		<-done
	}
	return results, err
}

func (c *connection) cancelDblink(ctx context.Context, drained <-chan struct{}) {
	c.mu.Lock()
	claimed := c.claimAbortLocked()
	hardAbort := c.activeCancel
	c.mu.Unlock()
	if !claimed {
		return
	}
	request, stop := context.WithTimeout(context.WithoutCancel(ctx), dblinkCancelGrace)
	defer stop()
	if drained == nil {
		_ = c.raw.Cancel(request)
		return
	}

	// Bound both dispatch and drain. Session end first cancels operations
	// and waits for their leases, so it must not wait for the grace period.
	ending := c.holder.session.EndRequested()
	deadline := request.Done()
	dispatched := make(chan error, 1)
	go func() { dispatched <- c.raw.Cancel(request) }()
	abort := func() {
		// A drained wire is reusable, whatever the request's own outcome.
		select {
		case <-drained:
		default:
			if drained != nil {
				hardAbort()
			}
		}
		drained = nil
	}
	for drained != nil || dispatched != nil {
		select {
		case <-drained:
			drained = nil
		case err := <-dispatched:
			dispatched = nil
			if err != nil {
				abort()
			}
		case <-ending:
			abort()
			ending = nil
		case <-deadline:
			abort()
			ending, deadline = nil, nil
		}
	}
}

func (c *connection) claimAbortLocked() bool {
	if !c.active || c.abortDispatched {
		return false
	}
	c.abortDispatched = true
	return true
}

func ValidateResult(r catalog.ExternalSQLResult) error {
	if r.RowCount < 0 || r.RowsAffected < 0 || !r.Tuple && (len(r.Columns) != 0 || len(r.Cells) != 0 || r.RowCount != 0) {
		return errors.New("stuntgres: malformed external SQL result")
	}
	if r.RowCount == 0 && (r.DateStyle != "" || r.IntervalStyle != "") {
		return errors.New("stuntgres: external SQL result settings require a row")
	}
	width := len(r.Columns)
	if width == 0 {
		if len(r.Cells) != 0 {
			return errors.New("stuntgres: malformed external SQL row width")
		}
	} else if len(r.Cells)%width != 0 || len(r.Cells)/width != r.RowCount {
		return errors.New("stuntgres: malformed external SQL row width")
	}
	for _, column := range r.Columns {
		if column.TypeOID == 0 || column.Format != 0 {
			return errors.New("stuntgres: external SQL result requires typed text columns")
		}
	}
	for _, cell := range r.Cells {
		if cell.Null && cell.Text != "" {
			return errors.New("stuntgres: external SQL NULL has text")
		}
	}
	return nil
}

func (c *connection) Cancel(ctx context.Context) error {
	if err := c.check(ctx); err != nil {
		return err
	}
	c.mu.Lock()
	if c.closing {
		c.mu.Unlock()
		return errors.New("stuntgres: external SQL connection is closed")
	}
	c.cancels.Add(1)
	c.mu.Unlock()
	defer c.cancels.Done()
	return exec.ForeignCallbackError(c.raw.Cancel(ctx))
}

func (c *connection) DrainNotifications(ctx context.Context) ([]catalog.ExternalSQLNotification, error) {
	c.command.Lock()
	defer c.command.Unlock()
	ctx, err := c.begin(ctx, false)
	if err != nil {
		return nil, err
	}
	defer c.end()
	events, err := c.raw.DrainNotifications(ctx)
	if err != nil {
		return nil, exec.ForeignCallbackError(err)
	}
	if err := c.check(ctx); err != nil {
		return nil, err
	}
	return events, nil
}

func (c *connection) checkClosed(ctx context.Context) (closed, known bool, err error) {
	c.command.Lock()
	defer c.command.Unlock()
	if err := c.check(ctx); err != nil {
		return false, false, err
	}
	c.mu.Lock()
	closing := c.closing
	c.mu.Unlock()
	status, supported := c.raw.(catalog.ExternalSQLConnectionStatus)
	if closing || !supported {
		return false, false, nil
	}
	// Do not mark this passive observation as active protocol work. Close
	// waits for the command lock without sending a cancellation for the probe.
	closed, known = status.CheckClosed()
	if err := c.check(ctx); err != nil {
		return false, false, err
	}
	return closed, known, nil
}

func (c *connection) Close(ctx context.Context) error {
	if token, ok := ctx.Value(cleanupKey{}).(ids.SessionToken); ok && token != c.holder.session.Token() {
		return errors.New("stuntgres: foreign external SQL cleanup context")
	}
	if active, ok := catalog.ExternalSQLContextCapability(ctx).(contextAuthority); ok &&
		(active.ExternalSQLSessionToken() != c.holder.session.Token() || active.ExternalSQLProviderToken() != c.provider) {
		return errors.New("stuntgres: foreign external SQL connection context")
	}
	err := c.closeWire(ctx)
	c.holder.removeConnection(c)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lost {
		// Its query already reported the loss; disconnecting still succeeds.
		return nil
	}
	return err
}

func (c *connection) closeWire(ctx context.Context) error {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closing = true
		abort := c.claimAbortLocked()
		cancel := c.activeCancel
		c.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		if abort {
			request := context.WithoutCancel(ctx)
			if c.dblink != dblinkNone {
				var stop context.CancelFunc
				request, stop = context.WithTimeout(request, dblinkCancelGrace)
				defer stop()
			}
			_ = c.raw.Cancel(request)
		}
		c.command.Lock()
		defer c.command.Unlock()
		c.cancels.Wait()
		c.closeError = exec.ForeignCallbackError(c.raw.Close(context.WithoutCancel(ctx)))
	})
	return c.closeError
}
