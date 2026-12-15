package fixture

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func PartitionDetachScenario(t *testing.T, body func(*Pair, Backend)) {
	t.Helper()
	p := NewScenario(t)
	for _, b := range p.Backends() {
		body(p, b)
	}
}

func PartitionDetachSetup(run func(Step)) {
	for _, q := range []string{
		"CREATE TABLE dc_parent(k INT,payload TEXT,CONSTRAINT dc_positive CHECK(k>0)) PARTITION BY RANGE(k)",
		"CREATE TABLE dc_keep PARTITION OF dc_parent FOR VALUES FROM(1) TO(2)",
		"CREATE TABLE dc_leave PARTITION OF dc_parent FOR VALUES FROM(2) TO(4)",
		"CREATE UNIQUE INDEX dc_key ON dc_parent(k)",
		"CREATE UNIQUE INDEX dc_payload ON dc_parent(k,payload)",
	} {
		run(Exec(q, 0))
	}
	run(Exec("INSERT INTO dc_parent VALUES(1,'keep'),(2,'leave')", 2))
}

func PartitionDetachRows(table string, values ...int64) Step {
	rows := make([][]any, 0, len(values))
	for _, v := range values {
		rows = append(rows, []any{v})
	}
	return Select("SELECT k FROM "+table+" ORDER BY k", []string{"k"}, []string{"INT4"}, rows)
}

func PartitionDetachGraph(parent, child string, attached, pending bool) Step {
	rows := [][]any(nil)
	if attached {
		rows = [][]any{{pending}}
	}
	return Select("SELECT inhdetachpending FROM pg_inherits WHERE inhparent='"+parent+"'::regclass AND inhrelid='"+child+"'::regclass", []string{"inhdetachpending"}, []string{"BOOL"}, rows)
}

func PartitionDetachConn(t *testing.T, p *Pair, b Backend) *sql.Conn {
	t.Helper()
	c, err := b.DB.Conn(p.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func PartitionDetachPID(t *testing.T, p *Pair, b Backend, c *sql.Conn) int {
	t.Helper()
	if !b.PG {
		return 0
	}
	return LockPID(t, p.Ctx, c)
}

type PartitionDetachWorker struct {
	conn     *sql.Conn
	PID      int
	Finished <-chan struct{}
	cancel   context.CancelFunc
	join     func() RelationOutcome
}

func StartPartitionDetachWorker(t *testing.T, p *Pair, b Backend, q string, held bool) *PartitionDetachWorker {
	t.Helper()
	c := PartitionDetachConn(t, p, b)
	finished := make(chan struct{})
	w := &PartitionDetachWorker{conn: c, PID: PartitionDetachPID(t, p, b, c), Finished: finished}
	var stmt *sql.Stmt
	if held {
		var err error
		stmt, err = c.PrepareContext(p.Ctx, q)
		if err != nil {
			t.Fatal("held utility prepare", err)
		}
		t.Cleanup(func() { stmt.Close() })
	}
	ctx, cancel := context.WithCancel(p.Ctx)
	w.cancel = cancel
	t.Cleanup(cancel)
	w.join = LockOperation(t, ctx, func(ctx context.Context) RelationOutcome {
		defer close(finished)
		var r sql.Result
		var err error
		if stmt != nil {
			r, err = stmt.ExecContext(ctx)
		} else {
			r, err = c.ExecContext(ctx, q)
		}
		return RelationOutcome{Result: r, Err: err}
	})
	return w
}

// Join waits for the utility command to return.
func (w *PartitionDetachWorker) Join() RelationOutcome {
	return w.join()
}

func CancelPartitionDetachWorker(t *testing.T, p *Pair, b Backend, w *PartitionDetachWorker) {
	t.Helper()
	if b.PG {
		var ok bool
		if err := Admin.QueryRowContext(p.Ctx, "SELECT pg_cancel_backend($1)", w.PID).Scan(&ok); err != nil || !ok {
			t.Fatal("server cancellation", ok, err)
		}
	} else {
		w.cancel()
	}
	o := w.join()
	if o.Result != nil || o.Err == nil {
		t.Fatal("canceled utility returned success", o)
	}
	if b.PG {
		AssertDiagnostic(t, o.Err, &Diagnostic{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "57014", Message: "canceling statement due to user request"})
	} else if !errors.Is(o.Err, context.Canceled) {
		t.Fatal("native caller cancellation", o.Err)
	}
	RunStep(t, p.Ctx, w.conn, b.Recorder, Select("SELECT 1 AS healthy", []string{"healthy"}, []string{"INT4"}, [][]any{{int64(1)}}))
}

func AssertPartitionDetachSuccess(t *testing.T, o RelationOutcome) {
	t.Helper()
	if o.Err != nil || o.Result == nil {
		t.Fatal("utility completion", o.Err)
	}
	n, err := o.Result.RowsAffected()
	if err != nil || n != 0 {
		t.Fatal("DDL affected count", n, err)
	}
	if _, err = o.Result.LastInsertId(); err == nil {
		t.Fatal("DDL supports LastInsertId")
	}
}

func LeavePartitionDetachPending(t *testing.T, p *Pair, b Backend, held bool) {
	t.Helper()
	LeavePartitionDetachRelationsPending(t, p, b, "dc_parent", "dc_leave", held)
}

func LeavePartitionDetachRelationsPending(t *testing.T, p *Pair, b Backend, parent, child string, held bool) {
	t.Helper()
	c := PartitionDetachConn(t, p, b)
	pid := PartitionDetachPID(t, p, b, c)
	tx, err := c.BeginTx(p.Ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tx.Rollback() })
	RunStep(t, p.Ctx, tx, b.Recorder, PartitionDetachRows(parent, 1, 2))
	w := StartPartitionDetachWorker(t, p, b, "ALTER TABLE "+parent+" DETACH PARTITION "+child+" CONCURRENTLY", held)
	PartitionDetachPending(t, p, b, parent, child, w.PID, pid, w.Finished)
	CancelPartitionDetachWorker(t, p, b, w)
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
}

func PartitionDetachExecute(t *testing.T, p *Pair, b Backend, e Executor, q string, held bool) {
	t.Helper()
	if !held {
		RunStep(t, p.Ctx, e, b.Recorder, Exec(q, 0))
		return
	}
	stmt, err := e.PrepareContext(p.Ctx, q)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close()
	RunStep(t, p.Ctx, HeldStatement{Executor: e, Statement: stmt, SQL: q}, b.Recorder, Exec(q, 0))
}
