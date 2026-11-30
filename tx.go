package stuntgres

import (
	"context"
	"database/sql/driver"
	"errors"
	"runtime"
	"stuntgres/internal/engine/ids"
	"sync/atomic"
)

// tx is incarnation-qualified, not the connection itself. End operations use a
// fresh context: database/sql cancels its BeginTx context before driver Commit.
type tx struct {
	conn *conn
	ref  ids.TxRef
	done atomic.Bool
}

func (t *tx) end(commit bool) error {
	defer runtime.KeepAlive(t.conn)
	if !t.done.CompareAndSwap(false, true) {
		return errors.New("stuntgres: transaction is done")
	}
	if err := t.conn.check(context.Background()); err != nil {
		return err
	}
	op, err := t.conn.session.AcquireActivity(context.Background())
	if err != nil {
		return t.conn.terminalError(err)
	}
	if !commit {
		defer func() {
			notices := op.DetachNotices()
			op.Done()
			if t.conn.noticeHandler != nil {
				for _, notice := range notices {
					t.conn.noticeHandler(notice)
				}
			}
		}()
		_, err = t.conn.engine.Rollback(op, t.ref)
		return t.conn.terminalError(op.CommandError(err))
	}
	defer op.Done()
	result, err := t.conn.engine.Commit(op, t.ref)
	if err != nil {
		return t.conn.terminalError(op.CommandError(err))
	}
	if !result.Committed {
		return errors.New("pq: could not complete operation in a failed transaction")
	}
	return nil
}

func (t *tx) Commit() error   { return t.end(true) }
func (t *tx) Rollback() error { return t.end(false) }

var _ driver.Tx = (*tx)(nil)
