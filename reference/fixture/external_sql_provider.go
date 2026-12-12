package fixture

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	"github.com/jackc/pgx/v5/pgconn"

	"stuntgres"
)

const ExternalSQLFixtureVersion = "pgconn-fixture-1"

// Network, libpq-compatible parameter parsing and authentication are test-host
// responsibilities. No transport code below is part of the embedded engine.
type ExternalSQLProvider struct {
	mu        sync.Mutex
	opened    []*ExternalSQLWire
	faults    ExternalSQLFaults
	requests  []stuntgres.ExternalSQLConnectRequest
	openCalls atomic.Uint64
}

// OpenCalls observes entry even when real host parsing rejects before dialing.
func (p *ExternalSQLProvider) OpenCalls() uint64 { return p.openCalls.Load() }

type ExternalSQLWire struct {
	closeError                error
	beforeDrain               func(context.Context, *ExternalSQLWire) error
	mutateResult              func([]stuntgres.ExternalSQLResult)
	ignoreExecuteCancellation func(*ExternalSQLWire, string) bool
	conn                      *pgconn.PgConn
	socket                    syscall.RawConn
	info                      stuntgres.ExternalSQLConnectionInfo
	events                    []stuntgres.ExternalSQLNotification // Command serialization owns input.
	executions                atomic.Uint64
	cancellations             atomic.Uint64
	closes                    atomic.Uint64
	fetches                   atomic.Uint64
}

func (p *ExternalSQLProvider) Open(ctx context.Context, request stuntgres.ExternalSQLConnectRequest) (stuntgres.ExternalSQLConnection, error) {
	p.openCalls.Add(1)
	if request.ConninfoPresent && (request.ServerOptions != nil || request.MappingOptions != nil) {
		return nil, errors.New("fixture: conninfo and options are mutually exclusive")
	}
	if !request.ConninfoPresent && request.Conninfo != "" {
		return nil, errors.New("fixture: conninfo requires presence")
	}
	dsn := request.Conninfo
	if !request.ConninfoPresent {
		// Structured FDW requests explicitly use this host fixture's defaults.
		// Present empty conninfo instead reaches pgconn's actual environment.
		dsn = DSN
	}
	config, err := pgconn.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	if !request.ConninfoPresent {
		for _, options := range [][]stuntgres.ForeignOption{request.ServerOptions, request.MappingOptions} {
			for _, o := range options {
				switch o.Name {
				case "host":
					config.Host = o.Value
				case "port":
					port, e := strconv.ParseUint(o.Value, 10, 16)
					if e != nil {
						return nil, e
					}
					config.Port = uint16(port)
				case "dbname":
					config.Database = o.Value
				case "user":
					config.User = o.Value
				case "password":
					config.Password = o.Value
				case "application_name", "client_encoding", "options":
					config.RuntimeParams[o.Name] = o.Value
				case "fallback_application_name":
					if config.RuntimeParams["application_name"] == "" {
						config.RuntimeParams["application_name"] = o.Value
					}
				default:
					return nil, &stuntgres.ExternalSQLUnavailableError{Capability: "fixture option " + o.Name}
				}
			}
		}
	}
	config.Fallbacks = nil
	wire := &ExternalSQLWire{}
	config.OnNotification = func(_ *pgconn.PgConn, event *pgconn.Notification) {
		wire.events = append(wire.events, stuntgres.ExternalSQLNotification{Channel: event.Channel, BackendPID: int32(event.PID), Payload: event.Payload})
	}
	observation := &externalSQLAuthObservation{}
	config.AfterNetConnect = func(_ context.Context, _ *pgconn.Config, conn net.Conn) (net.Conn, error) {
		socket := conn
		if tlsConn, ok := conn.(*tls.Conn); ok {
			socket = tlsConn.NetConn() // pgconn applies TLS before this hook.
		}
		if raw, ok := socket.(syscall.Conn); ok {
			wire.socket, _ = raw.SyscallConn()
		}
		return &externalSQLAuthConn{Conn: conn, observation: observation}, nil
	}
	wire.conn, err = pgconn.ConnectConfig(ctx, config)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		if diagnostic := externalSQLDiagnostic(err); diagnostic != nil {
			return nil, diagnostic
		}
		return nil, &stuntgres.ExternalSQLConnectError{Err: err}
	}
	wire.info = stuntgres.ExternalSQLConnectionInfo{BackendPID: int32(wire.conn.PID()), ProviderVersion: ExternalSQLFixtureVersion, CredentialMechanism: observation.mechanism()}
	results, err := wire.Execute(ctx, "SELECT current_user,current_database()")
	if err != nil {
		return wire, err
	}
	if len(results) != 1 || results[0].RowCount != 1 || len(results[0].Cells) != 2 {
		return wire, errors.New("unexpected remote identity result")
	}
	wire.info.User, wire.info.Database = results[0].Cells[0].Text, results[0].Cells[1].Text
	p.mu.Lock()
	if p.faults.OmitCredentialEvidence {
		wire.info.CredentialMechanism = "unknown"
	}
	p.opened = append(p.opened, wire)
	hook := p.faults.AfterOpen
	wire.closeError, wire.mutateResult = p.faults.CloseError, p.faults.MutateResult
	wire.ignoreExecuteCancellation = p.faults.IgnoreExecuteCancellation
	wire.beforeDrain = p.faults.BeforeDrain
	nilSuccess := p.faults.NilSuccess
	request.Conninfo, request.ServerOptions, request.MappingOptions = "", nil, nil
	p.requests = append(p.requests, request)
	p.mu.Unlock()
	if hook != nil {
		return wire, hook(ctx, wire)
	}
	if nilSuccess {
		_ = wire.Close(context.WithoutCancel(ctx))
		return nil, nil
	}
	return wire, nil
}

func (w *ExternalSQLWire) Execute(ctx context.Context, q string) ([]stuntgres.ExternalSQLResult, error) {
	w.executions.Add(1)
	if w.ignoreExecuteCancellation != nil && w.ignoreExecuteCancellation(w, q) {
		ctx = context.WithoutCancel(ctx)
	}
	reader := w.conn.Exec(ctx, q)
	var out []stuntgres.ExternalSQLResult
	for reader.NextResult() {
		result, diagnostic, err := w.readResult(reader.ResultReader())
		if err != nil {
			_ = reader.Close()
			if diagnostic != nil {
				// A RowDescription by itself is not a single-row result.
				if result.RowCount > 0 {
					out = append(out, result)
				}
				return out, diagnostic
			}
			return nil, err
		}
		out = append(out, result)
	}
	if err := reader.Close(); err != nil {
		if diagnostic := externalSQLDiagnostic(err); diagnostic != nil {
			return out, diagnostic
		}
		return nil, err
	}
	if w.mutateResult != nil {
		w.mutateResult(out)
	}
	return out, nil
}

func (w *ExternalSQLWire) ExecuteParams(ctx context.Context, q string, params []stuntgres.ExternalSQLCell) ([]stuntgres.ExternalSQLResult, error) {
	w.executions.Add(1)
	if w.ignoreExecuteCancellation != nil && w.ignoreExecuteCancellation(w, q) {
		ctx = context.WithoutCancel(ctx)
	}
	var values [][]byte
	if len(params) != 0 {
		values = make([][]byte, len(params))
		for i, cell := range params {
			if !cell.Null {
				values[i] = []byte(cell.Text)
			}
		}
	}
	result, diagnostic, err := w.readResult(w.conn.ExecParams(ctx, q, values, nil, nil, nil))
	if err != nil {
		if diagnostic != nil {
			return nil, diagnostic
		}
		return nil, err
	}
	out := []stuntgres.ExternalSQLResult{result}
	if w.mutateResult != nil {
		w.mutateResult(out)
	}
	return out, nil
}

func (w *ExternalSQLWire) readResult(rows *pgconn.ResultReader) (stuntgres.ExternalSQLResult, *stuntgres.Error, error) {
	fields := rows.FieldDescriptions()
	result := stuntgres.ExternalSQLResult{Tuple: fields != nil}
	// pgconn ReadAll copies descriptors only on the first row, losing
	// empty-tuple metadata. Copy the live RowDescription before advancing
	// or closing its reader; both descriptors and row buffers are borrowed.
	result.Columns = make([]stuntgres.ExternalSQLColumn, len(fields))
	for i, field := range fields {
		result.Columns[i] = stuntgres.ExternalSQLColumn{Name: field.Name, TypeOID: field.DataTypeOID, TypeModifier: field.TypeModifier, Format: field.Format}
	}
	for rows.NextRow() {
		if result.RowCount == 0 {
			result.DateStyle = w.conn.ParameterStatus("DateStyle")
			result.IntervalStyle = w.conn.ParameterStatus("IntervalStyle")
		}
		for _, cell := range rows.Values() {
			result.Cells = append(result.Cells, stuntgres.ExternalSQLCell{Text: string(cell), Null: cell == nil})
		}
		result.RowCount++
	}
	tag, err := rows.Close()
	if err != nil {
		if diagnostic := externalSQLDiagnostic(err); diagnostic != nil {
			return result, diagnostic, err
		}
		return stuntgres.ExternalSQLResult{}, nil, err
	}
	result.CommandTag, result.RowsAffected = tag.String(), tag.RowsAffected()
	fetch := strings.HasPrefix(result.CommandTag, "FETCH ")
	if fetch {
		w.fetches.Add(1)
	}
	result.Tuple = result.Tuple || tag.Select() || fetch
	return result, nil, nil
}

func (w *ExternalSQLWire) Cancel(ctx context.Context) error {
	w.cancellations.Add(1)
	return w.conn.CancelRequest(ctx)
}
func (w *ExternalSQLWire) Info() stuntgres.ExternalSQLConnectionInfo { return w.info }

// TransactionStatus observes pgconn's last genuine ReadyForQuery indicator
// ('I', 'T', or 'E') without transport I/O or mutation.
func (w *ExternalSQLWire) TransactionStatus() (byte, bool) {
	if w == nil || w.conn == nil || w.conn.IsClosed() {
		return 0, false
	}
	switch s := w.conn.TxStatus(); s {
	case 'I', 'T', 'E':
		return s, true
	default:
		return 0, false
	}
}
func (w *ExternalSQLWire) Close(ctx context.Context) error {
	w.closes.Add(1)
	err := w.conn.Close(ctx)
	<-w.CleanupDone()
	if err != nil {
		return err
	}
	return w.closeError
}

// CleanupDone closes when pgconn finishes cleaning up its transport.
func (w *ExternalSQLWire) CleanupDone() <-chan struct{} { return w.conn.CleanupDone() }

func (w *ExternalSQLWire) DrainNotifications(ctx context.Context) ([]stuntgres.ExternalSQLNotification, error) {
	if w.beforeDrain != nil {
		if err := w.beforeDrain(ctx, w); err != nil {
			return nil, err
		}
	}
	if _, err := w.Execute(ctx, "SELECT 1"); err != nil {
		return nil, err
	}
	out := w.events
	w.events = nil
	return out, nil
}

func externalSQLDiagnostic(err error) *stuntgres.Error {
	var p *pgconn.PgError
	if !errors.As(err, &p) {
		return nil
	}
	position := func(n int32) string {
		if n == 0 {
			return ""
		}
		return strconv.FormatInt(int64(n), 10)
	}
	return &stuntgres.Error{Severity: p.Severity, SeverityUnlocalized: p.SeverityUnlocalized, Code: p.Code, Message: p.Message, Detail: p.Detail, Hint: p.Hint, Position: position(p.Position), InternalPosition: position(p.InternalPosition), InternalQuery: p.InternalQuery, Context: p.Where, Schema: p.SchemaName, Table: p.TableName, Column: p.ColumnName, DataType: p.DataTypeName, Constraint: p.ConstraintName}
}

func (p *ExternalSQLProvider) Snapshot() []*ExternalSQLWire {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]*ExternalSQLWire(nil), p.opened...)
}

// ExternalSQLFaults changes outcomes only after a genuine connection was opened.
// ConfigureFaults serializes changes with Open; callbacks must return errors,
// never call testing.Fatal or Goexit while an engine operation owns them.
type ExternalSQLFaults struct {
	AfterOpen    func(context.Context, *ExternalSQLWire) error
	BeforeDrain  func(context.Context, *ExternalSQLWire) error
	NilSuccess   bool
	CloseError   error
	MutateResult func([]stuntgres.ExternalSQLResult)
	// IgnoreExecuteCancellation opts a selected command out of context
	// cancellation, while leaving the concurrent wire Cancel available.
	IgnoreExecuteCancellation func(*ExternalSQLWire, string) bool
	// Withhold attestation, never invent an authentication success/mechanism.
	OmitCredentialEvidence bool
}

func (p *ExternalSQLProvider) ConfigureFaults(update func(*ExternalSQLFaults)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	update(&p.faults)
}

// LastRequestIdentity exposes authority observations, never conninfo or secrets.
func (p *ExternalSQLProvider) LastRequestIdentity() stuntgres.ExternalSQLConnectRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.requests) == 0 {
		return stuntgres.ExternalSQLConnectRequest{}
	}
	r := p.requests[len(p.requests)-1]
	r.Conninfo, r.ServerOptions, r.MappingOptions = "", nil, nil
	return r
}

// ExternalSQLActivity counts calls on the actual returned transport. Together
// with retained Execute errors and independent PID exit it exposes unexpected
// replay/control I/O without replacing the physical connection witness.
// Fetches counts completed FETCH command tags, including empty batches.
type ExternalSQLActivity struct{ Executions, Cancellations, Closes, Fetches uint64 }

func (w *ExternalSQLWire) Activity() ExternalSQLActivity {
	return ExternalSQLActivity{
		Executions:    w.executions.Load(),
		Cancellations: w.cancellations.Load(),
		Closes:        w.closes.Load(),
		Fetches:       w.fetches.Load(),
	}
}
