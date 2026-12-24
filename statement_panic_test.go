package stuntgres

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"strings"
	"testing"
	"time"

	"stuntgres/internal/util"
)

// A panic while a commit is published reaches the caller of the driver, stores
// nothing and leaves the connection usable. Only an internal checkpoint can
// panic there; panics in callbacks are covered in reference/.
func TestStatementPanicPublication(t *testing.T) {
	const insert = "INSERT INTO t VALUES(1,'{1}')"
	exec := func(query string) func(context.Context, *sql.Conn) error {
		return func(ctx context.Context, c *sql.Conn) error {
			_, err := c.ExecContext(ctx, query)
			return err
		}
	}
	for _, test := range []struct {
		name   string
		before []string
		call   func(context.Context, *sql.Conn) error
	}{
		{name: "autocommit", call: exec(insert)},
		{name: "query", call: func(ctx context.Context, c *sql.Conn) (err error) {
			// database/sql keeps the connection of a query whose driver panics,
			// so this calls the driver and lets the panic go on outside Raw.
			var value any
			err = c.Raw(func(raw any) error {
				defer func() { value = recover() }()
				rows, err := raw.(driver.QueryerContext).QueryContext(ctx, insert+" RETURNING a", nil)
				if err == nil {
					err = rows.Close()
				}
				return err
			})
			if value != nil {
				panic(value)
			}
			return err
		}},
		{name: "batch", call: exec(insert + "; SELECT 1")},
		{name: "commit", before: []string{"BEGIN", insert}, call: exec("COMMIT")},
		{name: "commit_chain", before: []string{"BEGIN", insert}, call: exec("COMMIT AND CHAIN")},
		{name: "procedure_commit", before: []string{"CREATE PROCEDURE p() LANGUAGE plpgsql AS $$BEGIN INSERT INTO t VALUES(1,'{1}'); COMMIT; END$$"}, call: exec("CALL p()")},
		{name: "held_cursor", before: []string{"BEGIN", insert, "DECLARE c CURSOR WITH HOLD FOR SELECT a FROM t"}, call: exec("COMMIT")},
		{name: "copy", call: func(ctx context.Context, c *sql.Conn) error {
			_, err := CopyFrom(ctx, c, "COPY t FROM STDIN", strings.NewReader("1\t{1}\n"))
			return err
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			connector, err := NewDriver().OpenConnector("")
			if err != nil {
				t.Fatal(err)
			}
			db := sql.OpenDB(connector)
			defer db.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			var sessions [2]*sql.Conn
			for i := range sessions {
				if sessions[i], err = db.Conn(ctx); err != nil {
					t.Fatal(err)
				}
				defer sessions[i].Close()
			}
			c, other := sessions[0], sessions[1]
			run := func(c *sql.Conn, queries ...string) {
				t.Helper()
				for _, query := range queries {
					if _, err := c.ExecContext(ctx, query); err != nil {
						t.Fatalf("%s: %v", query, err)
					}
				}
			}
			run(c, "CREATE TABLE t(a integer,v integer[])", "CREATE INDEX ON t USING gin(v)")
			run(c, test.before...)
			marker := &struct{ name string }{test.name}
			var value any
			func() {
				defer func() { value = recover() }()
				err = test.call(util.WithExecutionPause(ctx, util.NewExecutionPanic("gin.publication.prepared", marker)), c)
			}()
			if value != marker {
				t.Fatalf("panic = %v, error = %v", value, err)
			}
			var left int
			if err := other.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM pg_locks WHERE pid<>pg_backend_pid())+(SELECT count(*) FROM t)").Scan(&left); err != nil || left != 0 {
				t.Fatalf("locks and rows left: %d, %v", left, err)
			}
			run(c, "ALTER TABLE t ADD b integer", "INSERT INTO t VALUES(2,'{2}')")
			run(other, "ALTER TABLE t ADD c integer", "INSERT INTO t VALUES(3,'{3}')")
			for _, reader := range sessions {
				var rows string
				if err := reader.QueryRowContext(ctx, "SELECT (SELECT string_agg(a::text,',' ORDER BY a) FROM t)||'/'||(SELECT count(*) FROM pg_cursors)").Scan(&rows); err != nil || rows != "2,3/0" {
					t.Fatalf("rows and cursors %q, %v", rows, err)
				}
			}
		})
	}
}
