package remote

import (
	"context"
	"errors"
	"strconv"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqlstate"
)

type DblinkCursorPhase uint8

const (
	DblinkCursorPhaseCommand DblinkCursorPhase = iota
	DblinkCursorPhaseBegin
	DblinkCursorPhaseCommit
)

type DblinkCursorOutcome struct {
	Results  []catalog.ExternalSQLResult
	Terminal *sqlstate.Error
	Phase    DblinkCursorPhase
}

func (l DblinkQueryLink) wrapAdmit(admit func() error) func() error {
	c := l.connection
	return func() error {
		if err := admit(); err != nil {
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
}

func (c *connection) reconcileCursorOwnershipLocked() {
	status, ok := c.raw.(catalog.ExternalSQLTransactionStatus)
	if !ok {
		return
	}
	if s, known := status.TransactionStatus(); known && s == 'I' {
		c.cursorOwned = false
		c.cursorOpenCount = 0
	}
}

func (c *connection) observeTransactionStatusLocked() (byte, error) {
	status, ok := c.raw.(catalog.ExternalSQLTransactionStatus)
	if !ok {
		return 0, &catalog.ExternalSQLUnavailableError{Capability: "transaction status observation"}
	}
	s, known := status.TransactionStatus()
	if !known || (s != 'I' && s != 'T' && s != 'E') {
		return 0, &catalog.ExternalSQLUnavailableError{Capability: "transaction status observation"}
	}
	if s == 'I' {
		c.cursorOwned = false
		c.cursorOpenCount = 0
	}
	return s, nil
}

func (c *connection) checkCursorAsyncOverlap(ctx context.Context, admit func() error) (*sqlstate.Error, error) {
	c.mu.Lock()
	busy := c.async.phase != dblinkAsyncIdle && !c.lost && !c.closing
	c.mu.Unlock()
	if !busy {
		return nil, nil
	}
	if err := c.check(ctx); err != nil {
		return nil, err
	}
	if err := admit(); err != nil {
		return nil, err
	}
	return &sqlstate.Error{Code: "08006", Message: "another command is already in progress"}, nil
}

func (c *connection) runCursorCommandLocked(ctx, wire context.Context, sql string, admit func() error) ([]catalog.ExternalSQLResult, *sqlstate.Error, bool, error) {
	if err := admit(); err != nil {
		return nil, nil, false, err
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, false, err
	}
	if err := wire.Err(); err != nil {
		return nil, nil, false, err
	}
	c.clearLastError()
	results, err := c.executeDblink(ctx, wire, sql, true)
	var terminal *sqlstate.Error
	err = exec.ForeignCallbackError(err)
	if err != nil {
		var establishment *catalog.ExternalSQLConnectError
		if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) &&
			!errors.As(err, &establishment) {
			errors.As(err, &terminal)
		}
	}
	c.recordSyncError(ctx, sql, terminal, err)
	retire := false
	if wire.Err() != nil || err != nil && (terminal == nil || EndsRemoteSession(terminal)) {
		c.mu.Lock()
		retire = !c.closing
		c.lost = c.lost || retire
		c.closing = true
		c.mu.Unlock()
	}
	if err == nil || terminal != nil {
		for _, result := range results {
			if vErr := ValidateResult(result); vErr != nil {
				return nil, nil, retire, vErr
			}
		}
	}
	return results, terminal, retire, err
}

func (c *connection) beginCursorLocked(ctx context.Context) (context.Context, error) {
	wire, err := c.begin(ctx, true)
	if err != nil {
		c.mu.Lock()
		lost := c.lost
		c.mu.Unlock()
		if lost && c.check(ctx) == nil {
			c.mu.Lock()
			c.lastError = "no connection to the server\n"
			c.mu.Unlock()
			err = sqlstate.New("XX000", "could not send query: no connection to the server")
		}
		return nil, err
	}
	return wire, nil
}

func (l DblinkQueryLink) OpenCursor(ctx context.Context, cursorName, query string, admit func() error) (DblinkCursorOutcome, error) {
	c := l.connection
	check := l.wrapAdmit(admit)
	if overlap, err := c.checkCursorAsyncOverlap(ctx, check); err != nil || overlap != nil {
		return DblinkCursorOutcome{Terminal: overlap, Phase: DblinkCursorPhaseCommand}, err
	}
	c.command.Lock()
	retire := false
	defer func() {
		c.command.Unlock()
		if retire {
			_ = c.closeWire(context.Background())
		}
	}()
	if overlap, err := c.checkCursorAsyncOverlap(ctx, check); err != nil || overlap != nil {
		return DblinkCursorOutcome{Terminal: overlap, Phase: DblinkCursorPhaseCommand}, err
	}
	wire, err := c.beginCursorLocked(ctx)
	if err != nil {
		return DblinkCursorOutcome{}, err
	}
	defer c.end()
	if err := check(); err != nil {
		return DblinkCursorOutcome{}, err
	}
	if err := ctx.Err(); err != nil {
		return DblinkCursorOutcome{}, err
	}
	txStatus, err := c.observeTransactionStatusLocked()
	if err != nil {
		return DblinkCursorOutcome{}, err
	}
	if txStatus == 'I' {
		_, beginTerminal, beginRetire, beginErr := c.runCursorCommandLocked(ctx, wire, "BEGIN", check)
		retire = retire || beginRetire
		if beginErr == nil && beginTerminal == nil && !retire {
			c.cursorOwned = true
			c.cursorOpenCount = 0
		}
		if err := ctx.Err(); err != nil {
			return DblinkCursorOutcome{}, err
		}
		if beginTerminal != nil {
			return DblinkCursorOutcome{Terminal: beginTerminal, Phase: DblinkCursorPhaseBegin}, nil
		}
		if beginErr != nil {
			return DblinkCursorOutcome{}, beginErr
		}
	}
	if err := check(); err != nil {
		return DblinkCursorOutcome{}, err
	}
	if err := ctx.Err(); err != nil {
		return DblinkCursorOutcome{}, err
	}
	if err := wire.Err(); err != nil {
		return DblinkCursorOutcome{}, err
	}
	if c.cursorOwned {
		c.cursorOpenCount++
	}
	cmd := "DECLARE " + cursorName + " CURSOR FOR " + query
	results, terminal, cmdRetire, cmdErr := c.runCursorCommandLocked(ctx, wire, cmd, check)
	retire = retire || cmdRetire
	if !retire {
		c.reconcileCursorOwnershipLocked()
	}
	if err := ctx.Err(); err != nil {
		return DblinkCursorOutcome{}, err
	}
	if cmdErr != nil && terminal == nil {
		return DblinkCursorOutcome{}, cmdErr
	}
	if err := c.check(wire); err != nil {
		return DblinkCursorOutcome{}, err
	}
	return DblinkCursorOutcome{Results: results, Terminal: terminal, Phase: DblinkCursorPhaseCommand}, nil
}

func (l DblinkQueryLink) FetchCursor(ctx context.Context, cursorName string, count int32, admit func() error) (DblinkCursorOutcome, error) {
	c := l.connection
	check := l.wrapAdmit(admit)
	if overlap, err := c.checkCursorAsyncOverlap(ctx, check); err != nil || overlap != nil {
		return DblinkCursorOutcome{Terminal: overlap, Phase: DblinkCursorPhaseCommand}, err
	}
	c.command.Lock()
	retire := false
	defer func() {
		c.command.Unlock()
		if retire {
			_ = c.closeWire(context.Background())
		}
	}()
	if overlap, err := c.checkCursorAsyncOverlap(ctx, check); err != nil || overlap != nil {
		return DblinkCursorOutcome{Terminal: overlap, Phase: DblinkCursorPhaseCommand}, err
	}
	wire, err := c.beginCursorLocked(ctx)
	if err != nil {
		return DblinkCursorOutcome{}, err
	}
	defer c.end()
	cmd := "FETCH " + strconv.FormatInt(int64(count), 10) + " FROM " + cursorName
	results, terminal, cmdRetire, cmdErr := c.runCursorCommandLocked(ctx, wire, cmd, check)
	retire = retire || cmdRetire
	if !retire {
		c.reconcileCursorOwnershipLocked()
	}
	if err := ctx.Err(); err != nil {
		return DblinkCursorOutcome{}, err
	}
	if cmdErr != nil && terminal == nil {
		return DblinkCursorOutcome{}, cmdErr
	}
	if err := c.check(wire); err != nil {
		return DblinkCursorOutcome{}, err
	}
	return DblinkCursorOutcome{Results: results, Terminal: terminal, Phase: DblinkCursorPhaseCommand}, nil
}

func (l DblinkQueryLink) CloseCursor(ctx context.Context, cursorName string, admit func() error) (DblinkCursorOutcome, error) {
	c := l.connection
	check := l.wrapAdmit(admit)
	if overlap, err := c.checkCursorAsyncOverlap(ctx, check); err != nil || overlap != nil {
		return DblinkCursorOutcome{Terminal: overlap, Phase: DblinkCursorPhaseCommand}, err
	}
	c.command.Lock()
	retire := false
	defer func() {
		c.command.Unlock()
		if retire {
			_ = c.closeWire(context.Background())
		}
	}()
	if overlap, err := c.checkCursorAsyncOverlap(ctx, check); err != nil || overlap != nil {
		return DblinkCursorOutcome{Terminal: overlap, Phase: DblinkCursorPhaseCommand}, err
	}
	wire, err := c.beginCursorLocked(ctx)
	if err != nil {
		return DblinkCursorOutcome{}, err
	}
	defer c.end()
	if err := check(); err != nil {
		return DblinkCursorOutcome{}, err
	}
	if err := ctx.Err(); err != nil {
		return DblinkCursorOutcome{}, err
	}
	if _, err := c.observeTransactionStatusLocked(); err != nil {
		return DblinkCursorOutcome{}, err
	}
	cmd := "CLOSE " + cursorName
	results, terminal, cmdRetire, cmdErr := c.runCursorCommandLocked(ctx, wire, cmd, check)
	retire = retire || cmdRetire
	if cmdErr != nil || terminal != nil {
		if !retire {
			c.reconcileCursorOwnershipLocked()
		}
		if err := ctx.Err(); err != nil {
			return DblinkCursorOutcome{}, err
		}
		if cmdErr != nil && terminal == nil {
			return DblinkCursorOutcome{}, cmdErr
		}
		if err := c.check(wire); err != nil {
			return DblinkCursorOutcome{}, err
		}
		return DblinkCursorOutcome{Results: results, Terminal: terminal, Phase: DblinkCursorPhaseCommand}, nil
	}
	shouldCommit := false
	if c.cursorOwned && c.cursorOpenCount > 0 {
		c.cursorOpenCount--
		if c.cursorOpenCount == 0 {
			if postStatus, sErr := c.observeTransactionStatusLocked(); sErr == nil && postStatus == 'T' {
				shouldCommit = true
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return DblinkCursorOutcome{}, err
	}
	if shouldCommit {
		_, commitTerminal, commitRetire, commitErr := c.runCursorCommandLocked(ctx, wire, "COMMIT", check)
		retire = retire || commitRetire
		if !retire {
			c.reconcileCursorOwnershipLocked()
		}
		if err := ctx.Err(); err != nil {
			return DblinkCursorOutcome{}, err
		}
		if commitTerminal != nil {
			return DblinkCursorOutcome{Terminal: commitTerminal, Phase: DblinkCursorPhaseCommit}, nil
		}
		if commitErr != nil {
			return DblinkCursorOutcome{}, commitErr
		}
	}
	if err := c.check(wire); err != nil {
		return DblinkCursorOutcome{}, err
	}
	return DblinkCursorOutcome{Results: results, Phase: DblinkCursorPhaseCommand}, nil
}
