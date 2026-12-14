package fixture

import (
	"context"
	"database/sql"
	"errors"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/lib/pq"
	"reflect"
	"slices"
	"strconv"
	"stuntgres"
	"testing"
	"time"
)

type Diagnostic struct {
	Severity            string
	SeverityUnlocalized string
	Code                string
	Message             string
	Detail              string
	Hint                string
	Position            string
	InternalPosition    string
	InternalQuery       string
	Context             string
	Schema              string
	Table               string
	Column              string
	DataType            string
	Constraint          string
}

func ExtractDiagnostic(t *testing.T, err error) Diagnostic {
	t.Helper()
	var native *stuntgres.Error
	if errors.As(err, &native) {
		got := Diagnostic{
			Severity: native.Severity, SeverityUnlocalized: native.SeverityUnlocalized,
			Code: native.Code, Message: native.Message, Detail: native.Detail, Hint: native.Hint,
			Position: native.Position, InternalPosition: native.InternalPosition,
			InternalQuery: native.InternalQuery, Context: native.Context, Schema: native.Schema,
			Table: native.Table, Column: native.Column, DataType: native.DataType,
			Constraint: native.Constraint,
		}
		if native.File != "" || native.Line != "" || native.Routine != "" {
			t.Fatalf("native source fields must not claim PostgreSQL C locations: %#v", native)
		}
		if len(got.Code) != 5 || got.InternalPosition != "" && got.InternalQuery == "" {
			t.Fatalf("invalid native diagnostic contract: %#v", got)
		}
		return got
	}
	var stream *pgconn.PgError
	if errors.As(err, &stream) {
		position := func(n int32) string {
			if n == 0 {
				return ""
			}
			return strconv.FormatInt(int64(n), 10)
		}
		got := Diagnostic{
			Severity: stream.Severity, SeverityUnlocalized: stream.SeverityUnlocalized,
			Code: stream.Code, Message: stream.Message, Detail: stream.Detail, Hint: stream.Hint,
			Position: position(stream.Position), InternalPosition: position(stream.InternalPosition),
			InternalQuery: stream.InternalQuery, Context: stream.Where, Schema: stream.SchemaName,
			Table: stream.TableName, Column: stream.ColumnName, DataType: stream.DataTypeName,
			Constraint: stream.ConstraintName,
		}
		if len(got.Code) != 5 || got.InternalPosition != "" && got.InternalQuery == "" {
			t.Fatalf("invalid PostgreSQL stream diagnostic contract: %#v", got)
		}
		return got
	}
	var postgres *pq.Error
	if errors.As(err, &postgres) {
		got := Diagnostic{
			Severity: postgres.Severity, SeverityUnlocalized: postgres.Severity,
			Code: string(postgres.Code), Message: postgres.Message, Detail: postgres.Detail, Hint: postgres.Hint,
			Position: postgres.Position, InternalPosition: postgres.InternalPosition,
			InternalQuery: postgres.InternalQuery, Context: postgres.Where, Schema: postgres.Schema,
			Table: postgres.Table, Column: postgres.Column, DataType: postgres.DataTypeName,
			Constraint: postgres.Constraint,
		}
		if len(got.Code) != 5 || got.InternalPosition != "" && got.InternalQuery == "" {
			t.Fatalf("invalid PostgreSQL diagnostic contract: %#v", got)
		}
		return got
	}
	t.Fatalf("unknown SQL diagnostic %T: %v", err, err)
	return Diagnostic{}
}

func AssertDiagnostic(t *testing.T, err error, want *Diagnostic) Diagnostic {
	t.Helper()
	if want == nil {
		t.Fatal("diagnostic expectation is required for structured-error fixtures")
	}
	got := ExtractDiagnostic(t, err)
	if !reflect.DeepEqual(got, *want) {
		t.Fatalf("diagnostic got %#v want %#v", got, *want)
	}
	return got
}

type Step struct {
	Query    string
	Args     []any
	Prepared bool
	// nonContext preserves original DB/Tx and statement consumer methods.
	// The recorded Context companion remains a separate execution.
	NonContext         bool
	SelectRows         bool
	Bag                bool
	Affected           int64
	State              string
	Diagnostic         *Diagnostic
	PostgresDiagnostic *Diagnostic
	ErrorStage         string
	Columns, Types     []string
	Rows               [][]any
	// rawTypes declares codec families separately from catalog names, for example
	// a user array whose lib/pq DatabaseTypeName is empty.
	RawTypes []string
	// checkMetadata inspects the actual cursor before iteration, including empty results.
	CheckMetadata func(t *testing.T, rows *sql.Rows)
	// checkRaw independently validates each any-scan and middleware-owned value
	// before normalization. Return true only for columns whose complete raw
	// contract the callback checks; false preserves generic validation.
	// SQL NULL is still checked by each stream's complete row comparison.
	CheckRaw func(t *testing.T, columnIndex, rowIndex int, value any) bool
	// checkScan rescans the current row into specialized destinations, never SQL.
	CheckScan func(t *testing.T, rows *sql.Rows, rowIndex int)
}

// Each stream must independently match the expected occurrences. Bag results
// retain their observed values while canonicalizing order for backend parity.
func CompareRows(values, expected [][]any, bag bool) ([][]any, bool) {
	if expected == nil {
		expected = make([][]any, 0)
	}
	if !bag {
		return values, reflect.DeepEqual(values, expected)
	}
	if len(values) != len(expected) {
		return values, false
	}
	ordered := make([][]any, len(expected))
	used := make([]bool, len(expected))
	for _, row := range values {
		found := false
		for i, want := range expected {
			if !used[i] && reflect.DeepEqual(row, want) {
				used[i] = true
				ordered[i] = row
				found = true
				break
			}
		}
		if !found {
			return values, false
		}
	}
	return ordered, true
}

func RecordedRowsMatch(captured [][]any, step Step) bool {
	_, matched := CompareRows(captured, step.Rows, step.Bag)
	return matched
}

func Exec(query string, count int64, args ...any) Step {
	return Step{Query: query, Args: args, Affected: count}
}
func Error(query, state string, args ...any) Step {
	return Step{Query: query, Args: args, State: state}
}
func ErrorDiagnostic(query string, want Diagnostic, args ...any) Step {
	return Step{Query: query, Args: args, State: want.Code, Diagnostic: &want}
}
func ImplicitError(query string, want Diagnostic, args ...any) Step {
	want.Severity, want.SeverityUnlocalized = "ERROR", "ERROR"
	return ErrorDiagnostic(query, want, args...)
}

func Position(position int) string {
	if position == 0 {
		return ""
	}
	return strconv.Itoa(position)
}
func Select(query string, columns, types []string, rows [][]any, args ...any) Step {
	return Step{Query: query, Args: args, SelectRows: true, Columns: columns, Types: types, Rows: rows}
}
func Prepared(s Step) Step { s.Prepared = true; return s }

type Observed struct {
	state          string
	Diagnostic     *Diagnostic
	affected       int64
	Columns, types []string
	Rows           [][]any
	ErrorStage     string
}

func State(t *testing.T, err error, want string) string {
	t.Helper()
	if want == "" {
		if err != nil {
			var state interface{ SQLState() string }
			if errors.As(err, &state) {
				t.Fatalf("unexpected SQL error: %v; diagnostic: %#v", err, ExtractDiagnostic(t, err))
			}
			t.Fatalf("unexpected SQL error: %v", err)
		}
		return ""
	}
	if err == nil {
		t.Fatalf("expected SQLSTATE %s; got success", want)
	}
	var state interface{ SQLState() string }
	if !errors.As(err, &state) {
		t.Fatalf("expected SQLSTATE %s, got non-SQL error %T: %v", want, err, err)
	}
	if state.SQLState() != want {
		t.Fatalf("SQLSTATE got %s want %s: %v", state.SQLState(), want, err)
	}
	return state.SQLState()
}
func CheckDiagnostic(t *testing.T, err error, s Step, stage string) *Diagnostic {
	t.Helper()
	if s.Diagnostic == nil {
		return nil
	}
	want := s.Diagnostic
	var native *stuntgres.Error
	if s.PostgresDiagnostic != nil && !errors.As(err, &native) {
		want = s.PostgresDiagnostic
	}
	got := AssertDiagnostic(t, err, want)
	if s.ErrorStage != "" && stage != s.ErrorStage {
		t.Errorf("error stage got %q want %q", stage, s.ErrorStage)
	}
	// Assert the complete backend record first; normalize only the declared
	// position/context differences for the subsequent complete-record parity.
	if s.PostgresDiagnostic != nil {
		got.Position = s.Diagnostic.Position
		got.Context = s.Diagnostic.Context
	}
	return &got
}

func Normalize(v any) any {
	switch value := v.(type) {
	case time.Time:
		// pq and native may use different zero-offset Location pointers.
		// Preserve instant/civil precision while removing pointer identity.
		return value.Round(0).UTC()
	case []byte:
		return string(value)
	default:
		return v
	}
}

// Check public any-scan representations before the existing value normalization.
// These codec contracts are independent of ColumnType.ScanType descriptors.
func AssertRawValue(t *testing.T, postgres bool, sqlType string, value any) {
	t.Helper()
	if value == nil {
		return // The complete row comparison independently requires SQL NULL.
	}
	var want reflect.Type
	switch sqlType {
	case "INT2", "INT4", "INT8":
		want = reflect.TypeFor[int64]()
	case "OID":
		want = reflect.TypeFor[int64]()
		if postgres {
			want = reflect.TypeFor[[]byte]()
		}
	case "FLOAT4", "FLOAT8":
		want = reflect.TypeFor[float64]()
	case "BOOL":
		want = reflect.TypeFor[bool]()
	case "TEXT", "CHAR", "BPCHAR", "VARCHAR":
		// pq textDecode returns BPCHAR as string despite its any ScanType.
		want = reflect.TypeFor[string]()
	case "REGDICTIONARY", "_REGDICTIONARY":
		want = reflect.TypeFor[string]()
		if postgres {
			want = reflect.TypeFor[[]byte]()
		}
	case "INT2VECTOR", "OIDVECTOR", "MACADDR8", "MACADDR", "TID", "PG_LSN", "INET", "CIDR", "INT4RANGE", "INT4MULTIRANGE", "BIT", "VARBIT", "NUMERIC", "MONEY", "UUID", "NAME", "INTERVAL", "REFCURSOR", "REGCLASS", "REGPROC", "REGROLE", "REGOPER", "REGOPERATOR", "REGCOLLATION", "REGNAMESPACE", "REGCONFIG", "VOID", "CSTRING", "_NAME", "PG_NODE_TREE", "JSONPATH", "XML", "ACLITEM", "RECORD", "TSVECTOR", "TSQUERY", "VECTOR", "HALFVEC", "SPARSEVEC":
		want = reflect.TypeFor[string]()
		if postgres {
			want = reflect.TypeFor[[]byte]()
		}
	case "TIME", "TIMETZ":
		want = reflect.TypeFor[string]()
		if postgres {
			want = reflect.TypeFor[time.Time]()
		}
	case "DATE", "TIMESTAMP", "TIMESTAMPTZ":
		want = reflect.TypeFor[time.Time]()
		if encoded, ok := value.([]byte); ok {
			switch string(encoded) {
			case "infinity", "-infinity":
				want = reflect.TypeFor[[]byte]()
			}
		}
	case "BYTEA", "XID", "JSON", "JSONB":
		want = reflect.TypeFor[[]byte]()
	case "_BOOL", "_BYTEA", "_CHAR", "_INT2", "_INT2VECTOR", "_INT4", "_INT8", "_TEXT", "_OID", "_OIDVECTOR", "_TID", "_XID", "_BPCHAR", "_VARCHAR", "_FLOAT4", "_FLOAT8", "_NUMERIC", "_DATE", "_TIME", "_TIMETZ", "_TIMESTAMP", "_TIMESTAMPTZ", "_INTERVAL", "_UUID", "_MACADDR", "_REGCLASS", "_REGROLE", "_REGTYPE", "_JSON", "_JSONB", "_JSONPATH", "_XML", "_ENUM", "_ACLITEM", "_RECORD",
		"_POINT", "_BOX", "_CIRCLE", "_LINE", "_LSEG", "_PATH", "_POLYGON", "_REFCURSOR", "_VECTOR", "_HALFVEC", "_SPARSEVEC":
		want = reflect.TypeFor[string]()
		if postgres {
			want = reflect.TypeFor[[]byte]()
		}
	default:
		t.Fatalf("unspecified raw representation for SQL type %s", sqlType)
	}
	if reflect.TypeOf(value) != want {
		t.Fatalf("raw %s postgres=%v got %T %#v want %v", sqlType, postgres, value, value, want)
	}
	if bytes, ok := value.([]byte); ok && bytes == nil {
		t.Fatalf("raw %s got typed nil bytes rather than SQL NULL or a nonnil payload", sqlType)
	}
}

// Use the same raw contract for the actual scan and the independently owned
// middleware stream. Neither path may validate only normalized representations.
func referenceAssertStepRawValue(t *testing.T, recorder *Recorder, s Step, column, row int, value any) {
	t.Helper()
	if s.CheckRaw != nil && s.CheckRaw(t, column, row, value) {
		return
	}
	if recorder.RawBackend != RawLegacy {
		sqlType := s.Types[column]
		if s.RawTypes != nil {
			sqlType = s.RawTypes[column]
		}
		AssertRawValue(t, recorder.RawBackend == RawPostgres, sqlType, value)
	}
}

type Executor interface {
	PrepareContext(context.Context, string) (*sql.Stmt, error)
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// referenceNonContextExecutor is satisfied by sql.DB and sql.Tx, not sql.Conn.
type NonContextExecutor interface {
	Prepare(string) (*sql.Stmt, error)
	Exec(string, ...any) (sql.Result, error)
	Query(string, ...any) (*sql.Rows, error)
}

// HeldStatement routes fixture execution through an already prepared
// statement while retaining the shared metadata, values and middleware checks.
type HeldStatement struct {
	Executor
	Statement *sql.Stmt
	SQL       string
}

func (s HeldStatement) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if query != s.SQL {
		return s.Executor.ExecContext(ctx, query, args...)
	}
	return s.Statement.ExecContext(ctx, args...)
}

func (s HeldStatement) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if query != s.SQL {
		return s.Executor.QueryContext(ctx, query, args...)
	}
	return s.Statement.QueryContext(ctx, args...)
}

func RunStep(t *testing.T, ctx context.Context, db Executor, recorder *Recorder, s Step) Observed {
	t.Helper()
	var source NonContextExecutor
	if s.NonContext {
		var ok bool
		source, ok = db.(NonContextExecutor)
		if !ok {
			t.Fatalf("non-Context source route requires DB or Tx methods, got %T", db)
		}
	} else {
		ctx = context.WithValue(ctx, RecorderKey{}, recorder)
	}
	var stmt *sql.Stmt
	var err error
	if s.Prepared {
		if s.NonContext {
			stmt, err = source.Prepare(s.Query)
		} else {
			stmt, err = db.PrepareContext(ctx, s.Query)
		}
		if err != nil {
			if stmt != nil {
				stmt.Close()
				t.Fatal("failed Prepare exposed a statement")
			}
			stage := "prepare"
			diag := CheckDiagnostic(t, err, s, stage)
			return Observed{state: State(t, err, s.State), Diagnostic: diag, ErrorStage: stage}
		}
		defer func() {
			if err := stmt.Close(); err != nil {
				t.Errorf("statement close: %v", err)
			}
		}()
	}
	if !s.SelectRows {
		var result sql.Result
		if stmt != nil {
			if s.NonContext {
				result, err = stmt.Exec(s.Args...)
			} else {
				result, err = stmt.ExecContext(ctx, s.Args...)
			}
		} else if s.NonContext {
			result, err = source.Exec(s.Query, s.Args...)
		} else {
			result, err = db.ExecContext(ctx, s.Query, s.Args...)
		}
		state := State(t, err, s.State)
		if err != nil {
			if result != nil {
				t.Fatal("failed Exec exposed a result")
			}
			stage := "execute"
			diag := CheckDiagnostic(t, err, s, stage)
			return Observed{state: state, Diagnostic: diag, ErrorStage: stage}
		}
		count, err := result.RowsAffected()
		if err != nil {
			t.Fatal(err)
		}
		if count != s.Affected {
			t.Fatalf("RowsAffected got %d want %d", count, s.Affected)
		}
		if _, err := result.LastInsertId(); err == nil {
			t.Fatal("LastInsertId unexpectedly supported")
		}
		return Observed{affected: count}
	}
	var rows *sql.Rows
	if stmt != nil {
		if s.NonContext {
			rows, err = stmt.Query(s.Args...)
		} else {
			rows, err = stmt.QueryContext(ctx, s.Args...)
		}
	} else if s.NonContext {
		rows, err = source.Query(s.Query, s.Args...)
	} else {
		rows, err = db.QueryContext(ctx, s.Query, s.Args...)
	}
	if rows != nil {
		// State/diagnostic assertions may Fatal even when Query succeeds.
		// Register cursor cleanup first; it must precede statement cleanup.
		defer rows.Close()
	}
	stage := "execute"
	state := State(t, err, s.State)
	if err != nil {
		if rows != nil {
			t.Fatal("failed Query exposed a cursor")
		}
		diag := CheckDiagnostic(t, err, s, stage)
		return Observed{state: state, Diagnostic: diag, ErrorStage: stage}
	}
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	columnTypes, err := rows.ColumnTypes()
	if err != nil {
		t.Fatal(err)
	}
	types := make([]string, len(columnTypes))
	for i, typ := range columnTypes {
		types[i] = typ.DatabaseTypeName()
		if recorder.RawBackend != RawLegacy {
			var scan reflect.Type
			switch types[i] {
			case "INT4":
				scan = reflect.TypeFor[int64]()
				if recorder.RawBackend == RawPostgres {
					scan = reflect.TypeFor[int32]()
				}
			case "INT8":
				scan = reflect.TypeFor[int64]()
			case "OID":
				scan = reflect.TypeFor[int64]()
				if recorder.RawBackend == RawPostgres {
					scan = reflect.TypeFor[any]()
					length, lengthKnown := typ.Length()
					nullable, nullableKnown := typ.Nullable()
					if length != 0 || lengthKnown || nullable || nullableKnown {
						t.Fatalf("pq OID length/nullable descriptor: %d/%t %t/%t", length, lengthKnown, nullable, nullableKnown)
					}
				}
			}
			if scan != nil && typ.ScanType() != scan {
				t.Fatalf("%s ScanType %v, want %v", types[i], typ.ScanType(), scan)
			}
		}
	}
	if !slices.Equal(columns, s.Columns) {
		t.Fatalf("columns got %#v want %#v", columns, s.Columns)
	}
	if !slices.Equal(types, s.Types) {
		t.Fatalf("types got %#v want %#v", types, s.Types)
	}
	if s.CheckMetadata != nil {
		s.CheckMetadata(t, rows)
	}
	if s.RawTypes != nil && len(s.RawTypes) != len(s.Types) {
		t.Fatal("raw codec family count differs from column count")
	}
	values := make([][]any, 0)
	for rows.Next() {
		row := make([]any, len(columns))
		dest := make([]any, len(columns))
		for i := range row {
			dest[i] = &row[i]
		}
		if err := rows.Scan(dest...); err != nil {
			t.Fatal(err)
		}
		for i, v := range row {
			referenceAssertStepRawValue(t, recorder, s, i, len(values), v)
		}
		if s.CheckScan != nil {
			s.CheckScan(t, rows, len(values))
		}
		for i, v := range row {
			row[i] = Normalize(v)
		}
		values = append(values, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	compared, matched := CompareRows(values, s.Rows, s.Bag)
	if !matched {
		t.Fatalf("rows bag=%v got %#v want %#v", s.Bag, values, s.Rows)
	}
	values = compared
	if s.NonContext {
		// Plain methods cannot carry the Context recorder key. All actual
		// cursor assertions above still apply; the companion covers recording.
		return Observed{Columns: columns, types: types, Rows: values}
	}
	// Compare recorded consumed values, not middleware call counts or fast-path choices.
	recorder.Mu.Lock()
	var recorded *Operation
	for i := len(recorder.Operations) - 1; i >= 0; i-- {
		op := recorder.Operations[i]
		if op.SQL == s.Query && op.Err == nil && op.Columns != nil {
			recorded = op
			break
		}
	}
	if recorded == nil {
		recorder.Mu.Unlock()
		t.Fatal("successful query has no recorded result")
	}
	// Recorded rows own immutable cells; retain their slice header under the lock.
	recordedRows := recorded.Rows
	capturedColumns := make([]string, len(recorded.Columns))
	copy(capturedColumns, recorded.Columns)
	closed, closeErr := recorded.Closed, recorded.CloseErr
	recorder.Mu.Unlock()
	captured := make([][]any, 0, len(recordedRows))
	for rowIndex, row := range recordedRows {
		converted := make([]any, len(row))
		for i, v := range row {
			referenceAssertStepRawValue(t, recorder, s, i, rowIndex, v)
			converted[i] = Normalize(v)
		}
		captured = append(captured, converted)
	}
	if !RecordedRowsMatch(captured, s) || !slices.Equal(capturedColumns, s.Columns) {
		t.Fatalf("recorded query data columns=%#v rows=%#v", capturedColumns, captured)
	}
	if !closed || closeErr != nil {
		t.Fatalf("recorded cursor close: closed=%v error=%v", closed, closeErr)
	}
	return Observed{Columns: capturedColumns, types: types, Rows: values}
}

func (p *Pair) Step(t *testing.T, s Step) {
	t.Helper()
	var memory, postgres Observed
	t.Run("memory", func(t *testing.T) { memory = RunStep(t, p.Ctx, p.Memory, p.MemoryRecord, s) })
	if p.Postgres == nil {
		return
	}
	t.Run("postgres", func(t *testing.T) { postgres = RunStep(t, p.Ctx, p.Postgres, p.PostgresRecord, s) })
	if !t.Failed() && !reflect.DeepEqual(memory, postgres) {
		t.Fatalf("parity memory=%#v postgres=%#v", memory, postgres)
	}
}
