package fixture

import (
	"context"
	"database/sql/driver"
	"github.com/ngrok/sqlmw"
	"io"
	"sync"
)

type RecorderKey struct{}
type referenceRowsKey struct{}

type Operation struct {
	SQL      string
	Args     []driver.NamedValue
	Affected int64
	Err      error
	Columns  []string
	Rows     [][]driver.Value
	Closed   bool
	CloseErr error
}

type referenceRawBackend uint8

const (
	RawLegacy referenceRawBackend = iota
	RawNative
	RawPostgres
)

type Recorder struct {
	Mu         sync.Mutex
	Operations []*Operation
	// Immutable fixture provenance; legacy scenarios retain their comparisons.
	RawBackend referenceRawBackend
}

func referenceCopyValue(v driver.Value) driver.Value {
	if b, ok := v.([]byte); ok {
		if b == nil {
			return []byte(nil)
		}
		owned := make([]byte, len(b))
		copy(owned, b)
		return owned
	}
	return v
}

func (r *Recorder) begin(query string, args []driver.NamedValue) *Operation {
	op := &Operation{SQL: query, Args: make([]driver.NamedValue, len(args))}
	for i, arg := range args {
		op.Args[i] = arg
		op.Args[i].Value = referenceCopyValue(arg.Value)
	}
	r.Mu.Lock()
	r.Operations = append(r.Operations, op)
	r.Mu.Unlock()
	return op
}

func referenceBegin(ctx context.Context, query string, args []driver.NamedValue) (*Recorder, *Operation) {
	r, _ := ctx.Value(RecorderKey{}).(*Recorder)
	if r == nil {
		return nil, nil
	}
	return r, r.begin(query, args)
}

func referenceRecordExec(r *Recorder, op *Operation, result driver.Result, err error) {
	if r == nil {
		return
	}
	r.Mu.Lock()
	defer r.Mu.Unlock()
	op.Err = err
	if err == nil && result != nil {
		op.Affected, op.Err = result.RowsAffected()
	}
}

func referenceRecordQuery(ctx context.Context, r *Recorder, op *Operation, rows driver.Rows, err error) context.Context {
	if r == nil {
		return ctx
	}
	r.Mu.Lock()
	op.Err = err
	if err == nil && rows != nil {
		// A successful zero-column cursor is distinct from no query result.
		columns := rows.Columns()
		op.Columns = make([]string, len(columns))
		copy(op.Columns, columns)
	}
	r.Mu.Unlock()
	if err != nil {
		return ctx
	}
	return context.WithValue(ctx, referenceRowsKey{}, op)
}

type Interceptor struct{ sqlmw.NullInterceptor }

func (Interceptor) ConnExecContext(ctx context.Context, conn driver.ExecerContext, query string, args []driver.NamedValue) (driver.Result, error) {
	r, op := referenceBegin(ctx, query, args)
	result, err := conn.ExecContext(ctx, query, args)
	referenceRecordExec(r, op, result, err)
	return result, err
}
func (Interceptor) StmtExecContext(ctx context.Context, stmt driver.StmtExecContext, query string, args []driver.NamedValue) (driver.Result, error) {
	r, op := referenceBegin(ctx, query, args)
	result, err := stmt.ExecContext(ctx, args)
	referenceRecordExec(r, op, result, err)
	return result, err
}
func (Interceptor) ConnQueryContext(ctx context.Context, conn driver.QueryerContext, query string, args []driver.NamedValue) (context.Context, driver.Rows, error) {
	r, op := referenceBegin(ctx, query, args)
	rows, err := conn.QueryContext(ctx, query, args)
	return referenceRecordQuery(ctx, r, op, rows, err), rows, err
}
func (Interceptor) StmtQueryContext(ctx context.Context, stmt driver.StmtQueryContext, query string, args []driver.NamedValue) (context.Context, driver.Rows, error) {
	r, op := referenceBegin(ctx, query, args)
	rows, err := stmt.QueryContext(ctx, args)
	return referenceRecordQuery(ctx, r, op, rows, err), rows, err
}
func (Interceptor) RowsNext(ctx context.Context, rows driver.Rows, dest []driver.Value) error {
	err := rows.Next(dest)
	r, _ := ctx.Value(RecorderKey{}).(*Recorder)
	op, _ := ctx.Value(referenceRowsKey{}).(*Operation)
	if r != nil && op != nil {
		r.Mu.Lock()
		if err == nil {
			values := make([]driver.Value, len(dest))
			for i, v := range dest {
				values[i] = referenceCopyValue(v)
			}
			op.Rows = append(op.Rows, values)
		} else if err != io.EOF {
			op.Err = err
		}
		r.Mu.Unlock()
	}
	return err
}
func (Interceptor) RowsClose(ctx context.Context, rows driver.Rows) error {
	err := rows.Close()
	r, _ := ctx.Value(RecorderKey{}).(*Recorder)
	op, _ := ctx.Value(referenceRowsKey{}).(*Operation)
	if r != nil && op != nil {
		r.Mu.Lock()
		op.Closed = true
		op.CloseErr = err
		r.Mu.Unlock()
	}
	return err
}
