package fixture

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"github.com/lib/pq"
	"github.com/ngrok/sqlmw"
	"net/url"
	"reflect"
	"runtime"
	"stuntgres"
	"testing"
	"time"
)

type NoticeReferenceDriver struct{ Connector driver.Connector }

func (d NoticeReferenceDriver) OpenConnector(string) (driver.Connector, error) {
	return d.Connector, nil
}
func (d NoticeReferenceDriver) Open(string) (driver.Conn, error) {
	return d.Connector.Connect(context.Background())
}

// The command owner supplies joined only for bounded callback workers. It is
// evaluated by test cleanup, never by the failure-cleanup goroutine.
type NoticeReferenceOption struct {
	Handler func(Diagnostic)
	Joined  func() bool
	// AuthenticatedRole selects a fresh login using the role-attributes fixture
	// password on PostgreSQL and OpenConnectorAs on the owning native engine.
	// Empty preserves the ordinary bootstrap notice connection.
	AuthenticatedRole string
}

func NoticeReferencePool(t *testing.T, p *Pair, postgres bool, records *[]Diagnostic, options ...NoticeReferenceOption) (*sql.DB, *sql.Conn, *Recorder) {
	t.Helper()
	role := ""
	for _, option := range options {
		if option.AuthenticatedRole != "" {
			role = option.AuthenticatedRole
		}
	}
	deliver := func(diagnostic Diagnostic) {
		*records = append(*records, diagnostic)
		for _, option := range options {
			if option.Handler != nil {
				option.Handler(diagnostic)
			}
		}
	}
	var connector driver.Connector
	if postgres {
		dsn := DSN
		if role != "" {
			u, err := url.Parse(dsn)
			if err != nil {
				t.Fatal(err)
			}
			u.User = url.UserPassword(role, "role-attributes-fixture")
			dsn = u.String()
		}
		base, err := pq.NewConnector(dsn)
		if err != nil {
			t.Fatal(err)
		}
		connector = pq.ConnectorWithNoticeHandler(base, func(n *pq.Error) { deliver(ExtractDiagnostic(t, n)) })
	} else {
		base := p.NativeConnector
		if base == nil {
			t.Fatal("notice pool has no owning native connector")
		}
		if p.MemoryRecord.RawBackend == RawLegacy || role != "" {
			dsn := p.NativeDSN
			if p.MemoryRecord.RawBackend == RawLegacy {
				dsn = "reference/" + t.Name()
			}
			if role == "" {
				role = "postgres"
			}
			legacy, err := base.Driver().(*stuntgres.Driver).OpenConnectorAs(dsn, role)
			if err != nil {
				t.Fatal(err)
			}
			base = legacy.(*stuntgres.Connector)
		}
		connector = base.WithNoticeHandler(func(n stuntgres.Error) { deliver(ExtractDiagnostic(t, &n)) })
	}
	wrapped := sqlmw.Driver(NoticeReferenceDriver{connector}, Interceptor{})
	// sqlmw's DriverContext connector preserves direct and prepared recorder hooks.
	configured, err := wrapped.(driver.DriverContext).OpenConnector("")
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(configured)
	var c *sql.Conn
	t.Cleanup(func() {
		for _, option := range options {
			if option.Joined != nil && !option.Joined() {
				// Conn.Close waits for active operations. A suspected callback/
				// lease deadlock must not defeat the worker's bounded diagnostic.
				go func() {
					if c != nil {
						c.Close()
					}
					db.Close()
				}()
				return
			}
		}
		if c != nil {
			// A lifecycle witness may already have returned this borrower;
			// ErrConnDone confirms its ownership ended, not a close failure.
			if err := c.Close(); err != nil && err != sql.ErrConnDone {
				t.Error("notice connection close", err)
			}
		}
		if err := db.Close(); err != nil {
			t.Error("notice pool close", err)
		}
	})
	c, err = db.Conn(p.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	recorder := &Recorder{RawBackend: p.MemoryRecord.RawBackend}
	if postgres {
		recorder.RawBackend = p.PostgresRecord.RawBackend
	}
	return db, c, recorder
}

func RoleReferenceCleanup(t *testing.T, names []string) {
	t.Helper()
	// Registered before pair cleanup: physical handles and schema are gone first.
	t.Cleanup(func() {
		// Some legacy callers register this before constructing their pair.
		if !Started {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		for _, name := range names {
			if _, err := Admin.ExecContext(ctx, "DROP ROLE IF EXISTS "+pq.QuoteIdentifier(name)); err != nil {
				t.Errorf("role cleanup %s: %v", name, err)
			}
		}
	})
}

func SequenceRows(t *testing.T, rows *sql.Rows, label string, want int64) {
	t.Helper()
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil || !reflect.DeepEqual(columns, []string{label}) {
		t.Fatal("sequence columns", columns, err)
	}
	types, err := rows.ColumnTypes()
	if err != nil || len(types) != 1 || types[0].DatabaseTypeName() != "INT8" {
		t.Fatal("sequence metadata", types, err)
	}
	TransactionRowValues(t, rows, want)
}

// Use the independently captured local OID, never a shared table/name fixture:
// rename/drop changes names while an already executing operation keeps its OID.
func SequenceWaitBehind(t *testing.T, ctx context.Context, waiter, holder int, oid int64) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, Liveness)
	defer cancel()
	for {
		var waiting bool
		err := Admin.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pg_locks WHERE pid=$1 AND locktype='relation' AND relation=$3::oid AND mode='RowExclusiveLock' AND NOT granted) AND $2 = ANY(pg_blocking_pids($1))`, waiter, holder, oid).Scan(&waiting)
		if err != nil {
			t.Fatal(err)
		}
		if waiting {
			return
		}
		runtime.Gosched()
	}
}

func TransactionRows(prepared bool, q string, values ...int64) Step {
	rows := make([][]any, len(values))
	for i, v := range values {
		rows[i] = []any{v}
	}
	return Step{Query: q, Prepared: prepared, SelectRows: true, Columns: []string{"v"}, Types: []string{"INT4"}, Rows: rows}
}
func TransactionError(prepared bool, q string, want Diagnostic) Step {
	return Step{Query: q, Prepared: prepared, State: want.Code, Diagnostic: &want}
}
func TransactionAborted() Diagnostic {
	return Diagnostic{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "25P02", Message: "current transaction is aborted, commands ignored until end of transaction block"}
}
func TransactionNull() Diagnostic {
	return Diagnostic{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "23502", Message: `null value in column "v" of relation "t" violates not-null constraint`, Detail: "Failing row contains (null).", Schema: "public", Table: "t", Column: "v"}
}
func TransactionValues(t *testing.T, rows *sql.Rows, want ...int64) {
	t.Helper()
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil || !reflect.DeepEqual(columns, []string{"v"}) {
		t.Fatal(columns, err)
	}
	types, err := rows.ColumnTypes()
	if err != nil || len(types) != 1 || types[0].DatabaseTypeName() != "INT4" {
		t.Fatal("metadata", types, err)
	}
	// As in RunStep, assert SQL types and actual returned values;
	// ScanType is adapter metadata, not a shared PostgreSQL type contract.
	TransactionRowValues(t, rows, want...)
}

func TransactionRowValues(t *testing.T, rows *sql.Rows, want ...int64) {
	t.Helper()
	got := make([]int64, 0)
	for rows.Next() {
		var v any
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		n, ok := v.(int64)
		if !ok {
			t.Fatalf("value type %T", v)
		}
		got = append(got, n)
	}
	if rows.Err() != nil {
		t.Fatal(rows.Err())
	}
	if len(got) != len(want) {
		t.Fatalf("rows %v want %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("rows %v want %v", got, want)
		}
	}
}

// A constraint witness must prepare successfully before execution fails.
func TransactionConstraintExec(t *testing.T, ctx context.Context, x Executor, q string, prepared bool) error {
	t.Helper()
	if !prepared {
		_, err := x.ExecContext(ctx, q)
		return err
	}
	stmt, err := x.PrepareContext(ctx, q)
	if err != nil {
		t.Fatalf("constraint INSERT must prepare successfully: %v", err)
	}
	defer stmt.Close()
	_, err = stmt.ExecContext(ctx)
	return err
}

// Close rows before their retained prepared statement, including on failure.
func TransactionQuery(ctx context.Context, x Executor, q string, prepared bool) (*sql.Rows, func() error, error) {
	if !prepared {
		rows, err := x.QueryContext(ctx, q)
		if err != nil {
			return nil, nil, err
		}
		return rows, rows.Close, nil
	}
	stmt, err := x.PrepareContext(ctx, q)
	if err != nil {
		return nil, nil, err
	}
	rows, err := stmt.QueryContext(ctx)
	if err != nil {
		stmt.Close()
		return nil, nil, err
	}
	return rows, func() error { return errors.Join(rows.Close(), stmt.Close()) }, nil
}

func TransactionOrdinary(t *testing.T, err error, message string) {
	t.Helper()
	if err == nil || err.Error() != message {
		t.Fatalf("ordinary error %v want %q", err, message)
	}
	var state interface{ SQLState() string }
	if errors.As(err, &state) {
		t.Fatal("fabricated SQLSTATE", err)
	}
}

func RoleReferenceError(query, code, message, detail string, prepared bool, stage string) Step {
	s := ErrorDiagnostic(query, Diagnostic{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: code, Message: message, Detail: detail})
	s.Prepared = prepared
	s.ErrorStage = "execute"
	if prepared {
		s.ErrorStage = stage
	}
	return s
}

type ControlsReferenceFixture struct {
	Pair     *Pair
	DB       *sql.DB
	A, B     *sql.Conn
	Notices  *[]Diagnostic
	Recorder *Recorder
}

func NewControlsReferenceFixture(t *testing.T, pair *Pair, postgres bool) ControlsReferenceFixture {
	t.Helper()
	notices := new([]Diagnostic)
	db, a, recorder := NoticeReferencePool(t, pair, postgres, notices)
	// The peer comes from this exact notice connector/DSN, not the parent
	// pair: subtest names otherwise select a different embedded engine.
	b, err := db.Conn(pair.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		a.ExecContext(ctx, "ROLLBACK")
		b.ExecContext(ctx, "ROLLBACK")
		b.Close()
	})
	return ControlsReferenceFixture{Pair: pair, DB: db, A: a, B: b, Notices: notices, Recorder: recorder}
}

func ControlsReferenceDiagnostic(code, message string) Diagnostic {
	return Diagnostic{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: code, Message: message}
}

func (f ControlsReferenceFixture) NoticesWant(t *testing.T, code, message string) {
	t.Helper()
	var want []Diagnostic
	if code != "" {
		n := ControlsReferenceDiagnostic(code, message)
		n.Severity, n.SeverityUnlocalized = "WARNING", "WARNING"
		want = []Diagnostic{n}
	}
	if len(*f.Notices) != len(want) || (len(want) > 0 && !reflect.DeepEqual(*f.Notices, want)) {
		t.Fatalf("notices got %#v want %#v", *f.Notices, want)
	}
	*f.Notices = nil
}

func (f ControlsReferenceFixture) Exec(t *testing.T, x Executor, query string, prepared bool, count int64) {
	t.Helper()
	RunStep(t, f.Pair.Ctx, x, f.Recorder, Step{Query: query, Prepared: prepared, Affected: count})
}
func (f ControlsReferenceFixture) Rows(t *testing.T, x Executor, values ...int64) {
	t.Helper()
	RunStep(t, f.Pair.Ctx, x, f.Recorder, TransactionRows(false, "SELECT v FROM t ORDER BY v", values...))
}
func IsolationReferenceConnections(t *testing.T, pair *Pair, postgres bool) (*sql.DB, *sql.Conn, *sql.Conn) {
	t.Helper()
	db := pair.Memory
	if postgres {
		db = pair.Postgres
	}
	a, err := db.Conn(pair.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	b, err := db.Conn(pair.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		a.ExecContext(ctx, "ROLLBACK")
		b.ExecContext(ctx, "ROLLBACK")
		a.Close()
		b.Close()
	})
	return db, a, b
}
func IsolationReferenceAffected(t *testing.T, ctx context.Context, x Executor, query string, prepared bool, want int64) {
	t.Helper()
	RunStep(t, ctx, x, &Recorder{}, Step{Query: query, Prepared: prepared, Affected: want})
}
func IsolationReferenceSelect(t *testing.T, ctx context.Context, x Executor, postgres bool, query string, prepared bool, want ...int64) {
	t.Helper()
	rawBackend := RawNative
	if postgres {
		rawBackend = RawPostgres
	}
	RunStep(t, ctx, x, &Recorder{RawBackend: rawBackend}, TransactionRows(prepared, query, want...))
}
func IsolationReferenceWant(code, message string) Diagnostic {
	return Diagnostic{Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: code, Message: message}
}
func IsolationReferenceDiagnostic(t *testing.T, err error, want Diagnostic) {
	t.Helper()
	AssertDiagnostic(t, err, &want)
	State(t, err, want.Code)
}

// Every outstanding operation is canceled and joined before transaction/connection
// cleanup and the shared fixture's schema reset, including on assertion failure.
func LockOperation(t *testing.T, ctx context.Context, call func(context.Context) RelationOutcome, limit ...time.Duration) func() RelationOutcome {
	t.Helper()
	timeout := Liveness
	if len(limit) != 0 {
		timeout = limit[0]
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	done := make(chan RelationOutcome, 1)
	joined := false
	t.Cleanup(func() {
		cancel()
		if !joined {
			o := LockResult(t, done, timeout+2*time.Second)
			if o.Rows != nil {
				o.Rows.Close()
			}
			if o.Stmt != nil {
				o.Stmt.Close()
			}
		}
	})
	go func() {
		defer TrackNativeWorker(t)()
		done <- call(ctx)
	}()
	return func() RelationOutcome {
		t.Helper()
		o := LockResult(t, done, timeout+2*time.Second)
		joined = true
		return o
	}
}

// PostgreSQL statement cancellation preserves its session. lib/pq cancellation
// through a Go context can instead close the transport, and a fast SET can win
// that race even with a pre-canceled context. Use server-side cancellation after
// an observed admission barrier, not a timing assumption about either driver.
func SessionCancel(t *testing.T, parent context.Context, conn *sql.Conn, prepared bool, queryMode ...bool) {
	t.Helper()
	query := "SELECT pg_sleep(600)"
	queryCursor := len(queryMode) != 0 && queryMode[0]
	SessionCancelQuery(t, parent, conn, prepared, query, queryCursor)
}

// SessionCancelQuery observes admission of the supplied SQL itself.
// Existing callers retain their pg_sleep barrier through SessionCancel.
func SessionCancelQuery(t *testing.T, parent context.Context, conn *sql.Conn, prepared bool, query string, queryCursor bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(parent, Liveness)
	defer cancel()
	var pid int
	if err := conn.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
		t.Fatal(err)
	}
	joined := true
	result := make(chan error, 1)
	defer func() {
		cancel()
		if !joined {
			select {
			case <-result:
			case <-time.After(Liveness):
				t.Error("cancellation worker failed to join")
			}
		}
	}()
	var stmt *sql.Stmt
	if prepared {
		var err error
		stmt, err = conn.PrepareContext(ctx, query)
		if err != nil {
			t.Fatal(err)
		}
		defer stmt.Close()
	}
	// result is buffered so teardown can always release the worker.
	var exposedCursor bool
	joined = false
	go func() {
		var err error
		if queryCursor {
			var rows *sql.Rows
			if stmt != nil {
				rows, err = stmt.QueryContext(ctx)
			} else {
				rows, err = conn.QueryContext(ctx, query)
			}
			if rows != nil {
				exposedCursor = true
				rows.Close()
			}
		} else if stmt != nil {
			_, err = stmt.ExecContext(ctx)
		} else {
			_, err = conn.ExecContext(ctx, query)
		}
		result <- err
	}()
	join := func() error {
		select {
		case err := <-result:
			joined = true
			return err
		case <-ctx.Done():
			cancel()
			select {
			case err := <-result:
				joined = true
				return err
			case <-time.After(Liveness):
				t.Fatal("cancellation worker failed to join after deadline")
				return ctx.Err()
			}
		}
	}
	for {
		var active bool
		err := Admin.QueryRowContext(ctx,
			"SELECT COALESCE((SELECT state = 'active' AND query = $2 FROM pg_stat_activity WHERE pid = $1), FALSE)",
			pid, query).Scan(&active)
		if err != nil {
			cancel()
			statementErr := join()
			t.Fatalf("cancellation admission barrier: %v; statement: %v", err, statementErr)
		}
		if active {
			break
		}
		select {
		case err := <-result:
			joined = true
			t.Fatalf("statement completed before cancellation admission: %v", err)
		default:
		}
	}
	var signaled bool
	if err := Admin.QueryRowContext(ctx, "SELECT pg_cancel_backend($1)", pid).Scan(&signaled); err != nil || !signaled {
		cancel()
		statementErr := join()
		t.Fatalf("cancel backend: signaled=%t error=%v; statement: %v", signaled, err, statementErr)
	}
	err := join()
	if exposedCursor {
		t.Fatal("canceled admitted Query exposed a cursor")
	}
	AssertDiagnostic(t, err, &Diagnostic{
		Severity: "ERROR", SeverityUnlocalized: "ERROR", Code: "57014",
		Message: "canceling statement due to user request",
	})
}
