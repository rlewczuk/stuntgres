package reference_test

import (
	"context"
	"database/sql"
	"reflect"
	"strconv"
	"testing"
	"time"

	"stuntgres/reference/fixture"
)

// A sysIndexCase owns one physical session per backend and reuses each held
// prepared statement across publications; statements close before the session.
type sysIndexCase struct {
	t        *testing.T
	p        *fixture.Pair
	b        fixture.Backend
	conn     *sql.Conn
	held     map[string]*sql.Stmt
	prepared bool
}

func sysIndexCases(t *testing.T, p *fixture.Pair, body func(*sysIndexCase)) {
	t.Helper()
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			conn, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			c := &sysIndexCase{t: t, p: p, b: b, conn: conn, held: make(map[string]*sql.Stmt)}
			defer c.close()
			body(c)
		})
	}
}

func (c *sysIndexCase) close() {
	for _, s := range c.held {
		if err := s.Close(); err != nil {
			c.t.Error(err)
		}
	}
	if err := c.conn.Close(); err != nil {
		c.t.Error(err)
	}
}

// run asserts one step; lib/pq returns OID cells as decimal text.
func (c *sysIndexCase) run(e fixture.Executor, s fixture.Step) {
	c.t.Helper()
	if s.SelectRows && c.b.PG {
		rows := make([][]any, len(s.Rows))
		for i, row := range s.Rows {
			rows[i] = append([]any(nil), row...)
			for j, v := range row {
				if s.Types[j] == "OID" && v != nil {
					rows[i][j] = strconv.FormatInt(v.(int64), 10)
				}
			}
		}
		s.Rows = rows
	}
	fixture.RunStep(c.t, c.p.Ctx, e, c.b.Recorder, s)
}

func (c *sysIndexCase) hold(q string) fixture.HeldStatement {
	c.t.Helper()
	s := c.held[q]
	if s == nil {
		var err error
		s, err = c.conn.PrepareContext(context.WithValue(c.p.Ctx, fixture.RecorderKey{}, c.b.Recorder), q)
		if err != nil {
			c.t.Fatal(err)
		}
		c.held[q] = s
	}
	return fixture.HeldStatement{Executor: c.conn, Statement: s, SQL: q}
}

// both runs a side-effect-free step directly and through the same held statement.
func (c *sysIndexCase) both(s fixture.Step) {
	c.t.Helper()
	c.run(c.conn, s)
	c.run(c.hold(s.Query), s)
}

// fail runs a refused statement directly and through a fresh preparation.
func (c *sysIndexCase) fail(q, code, message string) {
	c.t.Helper()
	s := fixture.ImplicitError(q, fixture.Diagnostic{Code: code, Message: message})
	c.run(c.conn, s)
	c.run(c.conn, fixture.Prepared(s))
}

func (c *sysIndexCase) duplicate(q, code, message string) {
	c.t.Helper()
	s := sysIndexFailure(q, code, message, "execute")
	c.run(c.conn, s)
	c.run(c.hold(q), s)
}

func (c *sysIndexCase) exec(queries ...string) {
	c.t.Helper()
	for _, q := range queries {
		c.mutate(fixture.Exec(q, 0))
	}
}

func (c *sysIndexCase) mutate(s fixture.Step) {
	c.t.Helper()
	var e fixture.Executor = c.conn
	if c.prepared {
		e = c.hold(s.Query)
	}
	c.run(e, s)
}

func (c *sysIndexCase) mutateNumber(q, column, typ string) int64 {
	c.t.Helper()
	var e fixture.Executor = c.conn
	if c.prepared {
		e = c.hold(q)
	}
	rows, err := e.QueryContext(c.p.Ctx, q)
	if err != nil {
		c.t.Fatal(q, err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			c.t.Error(err)
		}
	}()
	columns, err := rows.Columns()
	if err != nil {
		c.t.Fatal(err)
	}
	types, err := rows.ColumnTypes()
	if err != nil {
		c.t.Fatal(err)
	}
	if len(columns) != 1 || columns[0] != column || len(types) != 1 || types[0].DatabaseTypeName() != typ {
		c.t.Fatalf("%s: want one %s column named %s, got %v / %v", q, typ, column, columns, types)
	}
	if !rows.Next() {
		c.t.Fatalf("%s: missing generated identity: %v", q, rows.Err())
	}
	var n int64
	if err := rows.Scan(&n); err != nil {
		c.t.Fatal(q, err)
	}
	if rows.Next() {
		c.t.Fatal(q, "returned more than one generated identity")
	}
	if err := rows.Err(); err != nil {
		c.t.Fatal(err)
	}
	return n
}

func (c *sysIndexCase) number(q string, args ...any) int64 {
	c.t.Helper()
	var n int64
	if err := c.conn.QueryRowContext(c.p.Ctx, q, args...).Scan(&n); err != nil {
		c.t.Fatal(q, err)
	}
	return n
}

func (c *sysIndexCase) oid(q string, args ...any) int64 {
	c.t.Helper()
	n := c.number(q, args...)
	if n <= 0 || n > 4294967295 {
		c.t.Fatalf("invalid generated OID %d: %s", n, q)
	}
	return n
}

func (c *sysIndexCase) count(q string, n int64, args ...any) {
	c.t.Helper()
	c.both(fixture.Select(q, []string{"n"}, []string{"INT8"}, [][]any{{n}}, args...))
}

func sysIndexOID(n int64) string { return strconv.FormatInt(n, 10) }

func sysIndexFailure(q, code, message, stage string) fixture.Step {
	s := fixture.ImplicitError(q, fixture.Diagnostic{Code: code, Message: message})
	s.ErrorStage = stage
	return s
}

func sysIndexRoutes(t *testing.T, body func(*testing.T, bool)) {
	t.Helper()
	for _, prepared := range []bool{false, true} {
		name := "direct"
		if prepared {
			name = "held"
		}
		t.Run(name, func(t *testing.T) { body(t, prepared) })
	}
}

// Register before NewScenario: all scenario handles close before global cleanup.
func sysIndexReferenceCleanup(t *testing.T, queries ...string) {
	t.Helper()
	t.Cleanup(func() {
		if !fixture.Started {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		for _, q := range queries {
			if _, err := fixture.Admin.ExecContext(ctx, q); err != nil {
				t.Error("cleanup", q, err)
			}
		}
	})
}

func sysIndexPeer(c *sysIndexCase, name string) (*sysIndexCase, *sql.DB) {
	c.t.Helper()
	c.exec("CREATE DATABASE " + name)
	pool, raw, rec := fixture.DatabaseScenarioPool(c.t, c.p, c.b.PG, name, "")
	conn, err := pool.Conn(c.p.Ctx)
	if err != nil {
		c.t.Fatal(err)
	}
	b := c.b
	b.DB, b.Recorder = pool, rec
	return &sysIndexCase{t: c.t, p: c.p, b: b, conn: conn, held: make(map[string]*sql.Stmt), prepared: c.prepared}, raw
}

func sysIndexSharedCase(t *testing.T, database string, roles []string, body func(*sysIndexCase, *sysIndexCase, *sql.DB)) {
	t.Helper()
	sysIndexRoutes(t, func(t *testing.T, prepared bool) {
		fixture.RoleReferenceCleanup(t, roles)
		dbs := []string{database}
		fixture.DatabaseReferenceCleanup(t, &dbs)
		p := fixture.NewScenario(t)
		sysIndexCases(t, p, func(c *sysIndexCase) {
			c.prepared = prepared
			peer, raw := sysIndexPeer(c, database)
			defer peer.close()
			databaseOID := c.oid("SELECT oid FROM pg_database WHERE datname=$1", database)
			sysIndexBothAttachments(c, peer, fixture.Select("SELECT oid,datname FROM pg_database WHERE datname=$1",
				[]string{"oid", "datname"}, []string{"OID", "NAME"}, [][]any{{databaseOID, database}}, database))
			peer.exec("CREATE TABLE sir_peer_rows(a int)")
			peer.run(peer.conn, fixture.Exec("INSERT INTO sir_peer_rows VALUES(9)", 1))
			body(c, peer, raw)
			sysIndexPeerRows(peer)
		})
	})
}

func sysIndexBothAttachments(a, b *sysIndexCase, s fixture.Step) { a.both(s); b.both(s) }

func sysIndexRoleRows(role int64, name string, login bool) fixture.Step {
	return fixture.Select("SELECT oid,rolname,rolcanlogin FROM pg_authid WHERE oid=$1::oid",
		[]string{"oid", "rolname", "rolcanlogin"}, []string{"OID", "NAME", "BOOL"}, [][]any{{role, name, login}}, role)
}

func sysIndexPeerRows(c *sysIndexCase) {
	c.both(fixture.Select("SELECT a FROM sir_peer_rows", []string{"a"}, []string{"INT4"}, [][]any{{int64(9)}}))
}

type sysIndexRetained struct {
	rows         *sql.Rows
	columns      []*sql.ColumnType
	names, types []string
	facts        [][]any
}

func sysIndexRetain(c *sysIndexCase, q string, names, types []string, args ...any) *sysIndexRetained {
	c.t.Helper()
	rows, err := c.b.DB.QueryContext(context.WithValue(c.p.Ctx, fixture.RecorderKey{}, c.b.Recorder), q, args...)
	if err != nil {
		c.t.Fatal(err)
	}
	c.t.Cleanup(func() { rows.Close() })
	columns, err := rows.ColumnTypes()
	if err != nil {
		rows.Close()
		c.t.Fatal(err)
	}
	r := &sysIndexRetained{rows: rows, columns: columns, names: append([]string(nil), names...), types: append([]string(nil), types...)}
	for i, column := range columns {
		var scan reflect.Type
		switch types[i] {
		case "OID":
			scan = reflect.TypeFor[int64]()
			if c.b.PG {
				scan = reflect.TypeFor[any]()
			}
		case "NAME":
			scan = reflect.TypeFor[string]()
			if c.b.PG {
				scan = reflect.TypeFor[any]()
			}
		case "INT4":
			scan = reflect.TypeFor[int64]()
			if c.b.PG {
				scan = reflect.TypeFor[int32]()
			}
		case "TEXT":
			scan = reflect.TypeFor[string]()
		default:
			c.t.Fatal("unspecified retained descriptor type", types[i])
		}
		if column.ScanType() != scan {
			c.t.Fatal("retained ScanType", column.ScanType(), scan)
		}
		r.facts = append(r.facts, sysIndexColumnFacts(column))
	}
	r.metadata(c.t)
	return r
}

func (r *sysIndexRetained) metadata(t *testing.T) {
	t.Helper()
	if len(r.columns) != len(r.names) {
		t.Fatal("retained descriptor width", len(r.columns), len(r.names))
	}
	for i, column := range r.columns {
		if column.Name() != r.names[i] || column.DatabaseTypeName() != r.types[i] {
			t.Fatal("retained descriptor changed", i, column.Name(), column.DatabaseTypeName())
		}
		if !reflect.DeepEqual(sysIndexColumnFacts(column), r.facts[i]) {
			t.Fatal("retained descriptor properties changed", i)
		}
	}
}

func (r *sysIndexRetained) consume(c *sysIndexCase, want [][]any) {
	c.t.Helper()
	var got [][]any
	for r.rows.Next() {
		row, dest := make([]any, len(r.types)), make([]any, len(r.types))
		for i := range dest {
			dest[i] = &row[i]
		}
		if err := r.rows.Scan(dest...); err != nil {
			c.t.Fatal(err)
		}
		for i, value := range row {
			fixture.AssertRawValue(c.t, c.b.PG, r.types[i], value)
			row[i] = fixture.Normalize(value)
			if c.b.PG && r.types[i] == "OID" {
				n, err := strconv.ParseInt(row[i].(string), 10, 64)
				if err != nil {
					c.t.Fatal(err)
				}
				row[i] = n
			}
		}
		got = append(got, row)
	}
	if err := r.rows.Err(); err != nil {
		c.t.Fatal(err)
	}
	if err := r.rows.Close(); err != nil {
		c.t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		c.t.Fatalf("retained captured rows got %#v want %#v", got, want)
	}
	r.metadata(c.t)
}

func sysIndexColumnFacts(column *sql.ColumnType) []any {
	nullable, nullableKnown := column.Nullable()
	length, lengthKnown := column.Length()
	precision, scale, decimalKnown := column.DecimalSize()
	return []any{column.Name(), column.DatabaseTypeName(), column.ScanType(), nullable, nullableKnown, length, lengthKnown, precision, scale, decimalKnown}
}
