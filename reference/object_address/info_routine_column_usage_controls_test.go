package reference_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"reflect"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceInfoRoutineColumnUsageControls(t *testing.T) {
	rcuScenario(t, func(c *rcuCase) {
		c.exec("CREATE ROLE rcu_owner", "CREATE ROLE rcu_reader", "CREATE TABLE rcu_control_t(a integer,b integer)",
			"CREATE FUNCTION rcu_control_body() RETURNS integer BEGIN ATOMIC SELECT a FROM rcu_control_t; END",
			"CREATE FUNCTION rcu_control_default(x integer DEFAULT (NULL::rcu_control_t).a) RETURNS integer LANGUAGE SQL AS $$SELECT x$$",
			"CREATE FUNCTION rcu_control_both(x integer DEFAULT (NULL::rcu_control_t).a) RETURNS integer BEGIN ATOMIC SELECT b FROM rcu_control_t; END",
			"ALTER TABLE rcu_control_t OWNER TO rcu_owner")
		where := "routine_name LIKE 'rcu_control_%'"
		want := func() [][]any {
			return [][]any{c.row("public", "rcu_control_body", "", "public", "rcu_control_t", "a"), c.row("public", "rcu_control_default", "integer", "public", "rcu_control_t", "a"), c.row("public", "rcu_control_both", "integer", "public", "rcu_control_t", "a"), c.row("public", "rcu_control_both", "integer", "public", "rcu_control_t", "b")}
		}
		check := func() {
			rows := want()
			c.check(where, rows)
			c.exec("SET SESSION AUTHORIZATION rcu_reader")
			c.check(where, nil)
			c.exec("RESET SESSION AUTHORIZATION", "SET SESSION AUTHORIZATION rcu_owner")
			c.check(where, rows)
			c.exec("RESET SESSION AUTHORIZATION")
		}
		check()
		if c.b.PG {
			return
		} // These public controls have no PostgreSQL counterpart.
		query := rcuProjection(false, where, nil).Query
		stmt, err := c.conn.PrepareContext(c.p.Ctx, query)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(c.p.Ctx)
		cancel()
		for _, prepared := range []bool{false, true} {
			var rows *sql.Rows
			var err error
			if prepared {
				rows, err = stmt.QueryContext(ctx)
			} else {
				rows, err = c.conn.QueryContext(ctx, query)
			}
			if rows != nil {
				rows.Close()
				t.Fatal("canceled query returned rows")
			}
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled query error=%v", err)
			}
		}
		if err := stmt.Close(); err != nil {
			t.Fatal(err)
		}
		check()
		original := want()
		rows, err := c.conn.QueryContext(c.p.Ctx, rcuProjection(false, where, original).Query)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		columns, err := rows.ColumnTypes()
		if err != nil {
			t.Fatal(err)
		}
		var dump bytes.Buffer
		if err := stuntgres.Dump(c.p.Ctx, c.p.Native, &dump); err != nil {
			t.Fatal(err)
		}
		if dump.Len() == 0 {
			t.Fatal("empty dump")
		}
		if err := stuntgres.Reset(c.p.Ctx, c.p.Native); err != nil {
			t.Fatal(err)
		}
		c.check(where, nil)
		if err := stuntgres.Restore(c.p.Ctx, c.p.Native, bytes.NewReader(dump.Bytes())); err != nil {
			t.Fatal(err)
		}
		var retained [][]any
		for rows.Next() {
			values, dest := make([]any, 10), make([]any, 10)
			for i := range values {
				dest[i] = &values[i]
			}
			if err := rows.Scan(dest...); err != nil {
				t.Fatal(err)
			}
			retained = append(retained, values)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
		if len(retained) != len(original) {
			t.Fatalf("retained=%v want=%v", retained, original)
		}
		for _, expected := range original {
			count := 0
			for _, actual := range retained {
				if reflect.DeepEqual(expected, actual) {
					count++
				}
			}
			if count != 1 {
				t.Fatalf("retained=%v missing/duplicate=%v", retained, expected)
			}
		}
		rcuMetadata(t, columns, false)
		check()
		connector, err := stuntgres.NewDriver().OpenConnector(t.Name() + "/restored")
		if err != nil {
			t.Fatal(err)
		}
		clone := sql.OpenDB(connector)
		defer clone.Close()
		for _, query := range []string{"CREATE ROLE rcu_owner", "CREATE ROLE rcu_reader"} {
			if _, err := clone.ExecContext(c.p.Ctx, query); err != nil {
				t.Fatal(err)
			}
		}
		if err := stuntgres.Restore(c.p.Ctx, clone, bytes.NewReader(dump.Bytes())); err != nil {
			t.Fatal(err)
		}
		recorded, recorder := fixture.RecordedNativePool(t, connector)
		conn, err := recorded.Conn(c.p.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		source, database, sourceRecorder := c.conn, c.database, c.recorder
		c.conn, c.recorder = conn, recorder
		defer func() { c.conn, c.database, c.recorder = source, database, sourceRecorder }()
		if err := conn.QueryRowContext(c.p.Ctx, "SELECT current_database()").Scan(&c.database); err != nil {
			t.Fatal(err)
		}
		check() // Reacquire database and allocator identities on the fresh Driver.
	})
}

func TestReferenceInfoRoutineColumnUsageMutationAliasReplay(t *testing.T) {
	rcuScenario(t, func(c *rcuCase) {
		c.exec(
			"CREATE TABLE rcu_alias_t(a integer)",
			"CREATE TABLE rcu_alias_permit(ok boolean)",
			"CREATE PROCEDURE rcu_alias_delete() BEGIN ATOMIC DELETE FROM rcu_alias_t AS _rule_source_0 USING rcu_alias_permit AS permit WHERE _rule_source_0 IS NULL AND NOT (permit IS NULL) AND permit.ok; END",
		)
		c.run(fixture.Exec("INSERT INTO rcu_alias_t VALUES (NULL), (5)", 2))
		c.run(fixture.Exec("INSERT INTO rcu_alias_permit VALUES (true)", 1))
		where := "routine_schema='public' AND routine_name='rcu_alias_delete'"
		check := func() {
			c.check(where, [][]any{c.row("public", "rcu_alias_delete", "", "public", "rcu_alias_permit", "ok")})
		}
		check()
		c.exec("ALTER TABLE rcu_alias_permit ADD COLUMN added integer")
		c.run(fixture.Exec("UPDATE rcu_alias_permit SET added=9", 1))
		check()
		if !c.b.PG {
			var dump bytes.Buffer
			if err := stuntgres.Dump(c.p.Ctx, c.p.Native, &dump); err != nil {
				c.t.Fatal(err)
			}
			if err := stuntgres.Reset(c.p.Ctx, c.p.Native); err != nil {
				c.t.Fatal(err)
			}
			c.check(where, nil)
			if err := stuntgres.Restore(c.p.Ctx, c.p.Native, bytes.NewReader(dump.Bytes())); err != nil {
				c.t.Fatal(err)
			}
			check()
		}
		c.run(fixture.Prepared(fixture.Exec("CALL rcu_alias_delete()", 0)))
		c.run(fixture.Select("SELECT a FROM rcu_alias_t", []string{"a"}, []string{"INT4"}, [][]any{{int64(5)}}))
	})
}
