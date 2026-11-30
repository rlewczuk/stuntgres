package reference_test

import (
	"bytes"
	"database/sql"
	"reflect"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceInfoRoutineTableUsageNativeControls(t *testing.T) {
	rtuScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, database string) {
		rtuSetup(t, p, b, c,
			"CREATE ROLE rtu_owner", "CREATE ROLE rtu_reader",
			"CREATE TABLE rtu_ctl_t(a integer,b integer)", "CREATE TABLE rtu_ctl_q(a integer)",
			"CREATE FUNCTION rtu_ctl_body() RETURNS integer BEGIN ATOMIC SELECT a FROM rtu_ctl_t; SELECT b FROM rtu_ctl_t; END",
			"CREATE FUNCTION rtu_ctl_default(x regclass DEFAULT 'public.rtu_ctl_q'::regclass) RETURNS integer LANGUAGE SQL AS $$SELECT 1$$",
			"ALTER TABLE rtu_ctl_q OWNER TO rtu_owner")
		where := "routine_name IN ('rtu_ctl_body','rtu_ctl_default')"
		check := func(conn *sql.Conn, recorder *fixture.Recorder) [][]any {
			t.Helper()
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, conn, recorder, s) }
			var currentDatabase string
			if err := conn.QueryRowContext(p.Ctx, "SELECT current_database()").Scan(&currentDatabase); err != nil {
				t.Fatal(err)
			}
			body := rsuIdentity(t, p, conn, "public", "rtu_ctl_body", "")
			def := rsuIdentity(t, p, conn, "public", "rtu_ctl_default", "regclass")
			want := [][]any{rsuRow(currentDatabase, "public", "rtu_ctl_body", body, "public", "rtu_ctl_t"), rsuRow(currentDatabase, "public", "rtu_ctl_default", def, "public", "rtu_ctl_q")}
			s := rtuProjection(b.PG, where, want)
			run(s)
			run(fixture.Prepared(s))
			rsuHeld(t, p, conn, recorder, s.Query)(s)
			for _, role := range []string{"rtu_reader", "rtu_owner"} {
				run(fixture.Exec("SET SESSION AUTHORIZATION "+role, 0))
				var visible [][]any
				if role == "rtu_owner" {
					visible = [][]any{want[1]}
				}
				run(rtuProjection(b.PG, where, visible))
				run(fixture.Exec("RESET SESSION AUTHORIZATION", 0))
			}
			return want
		}
		original := check(c, b.Recorder)
		if b.PG {
			return
		} // Native controls have no server equivalent.
		rows, err := c.QueryContext(p.Ctx, rtuProjection(false, where, original).Query)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		columns, err := rows.ColumnTypes()
		if err != nil {
			t.Fatal(err)
		}
		var dump bytes.Buffer
		if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
			t.Fatal(err)
		}
		fixture.RunStep(t, p.Ctx, c, b.Recorder, rtuProjection(false, where, original))
		if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
			t.Fatal(err)
		}
		fixture.RunStep(t, p.Ctx, c, b.Recorder, rtuProjection(false, where, nil))
		if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(dump.Bytes())); err != nil {
			t.Fatal(err)
		}
		var retained [][]any
		for rows.Next() {
			values, dest := make([]any, 9), make([]any, 9)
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
				if reflect.DeepEqual(actual, expected) {
					count++
				}
			}
			if count != 1 {
				t.Fatalf("retained=%v missing/duplicate=%v", retained, expected)
			}
		}
		rtuMetadata(t, columns, false)
		check(c, b.Recorder)
		connector, err := stuntgres.NewDriver().OpenConnector("rtu-independent-controls")
		if err != nil {
			t.Fatal(err)
		}
		independent := sql.OpenDB(connector)
		defer independent.Close()
		// Logical dumps omit cluster roles; referenced destination owners must
		// already exist, independently of source-engine role allocator values.
		for _, role := range []string{"rtu_owner", "rtu_reader"} {
			if _, err := independent.ExecContext(p.Ctx, "CREATE ROLE "+role); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := independent.ExecContext(p.Ctx, "CREATE TABLE rtu_allocation_shift(a integer)"); err != nil {
			t.Fatal(err)
		}
		if err := stuntgres.Restore(p.Ctx, independent, bytes.NewReader(dump.Bytes())); err != nil {
			t.Fatal(err)
		}
		recorded, recorder := fixture.InsertSelectRecordedPool(t, connector)
		other, err := recorded.Conn(p.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer other.Close()
		check(other, recorder)
	})
}

func TestReferenceInfoRoutineTableUsageFeatureSmoke(t *testing.T) {
	rtuScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, database string) {
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
		rtuSetup(t, p, b, c, "CREATE TABLE rtu_smoke_t(a integer,b integer)", "CREATE TABLE rtu_smoke_q(a integer)",
			"CREATE FUNCTION rtu_smoke_use() RETURNS integer BEGIN ATOMIC SELECT a FROM rtu_smoke_t; SELECT b FROM rtu_smoke_t; END",
			"CREATE FUNCTION rtu_smoke_default(x regclass DEFAULT 'public.rtu_smoke_q'::regclass) RETURNS integer LANGUAGE SQL AS $$SELECT 1$$")
		where := "routine_name IN ('rtu_smoke_use','rtu_smoke_default')"
		id := rsuIdentity(t, p, c, "public", "rtu_smoke_use", "")
		defaultRow := func() []any {
			return rsuRow(database, "public", "rtu_smoke_default", rsuIdentity(t, p, c, "public", "rtu_smoke_default", "regclass"), "public", "rtu_smoke_q")
		}
		step := func(target string) fixture.Step {
			return rtuProjection(b.PG, where, [][]any{rsuRow(database, "public", "rtu_smoke_use", id, "public", target), defaultRow()})
		}
		s := step("rtu_smoke_t")
		run(s)
		stmt, err := c.PrepareContext(p.Ctx, s.Query)
		if err != nil {
			t.Fatal(err)
		}
		heldExecutor := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: s.Query}
		defer func() { _ = heldExecutor.Statement.Close() }()
		held := func(step fixture.Step) { fixture.RunStep(t, p.Ctx, heldExecutor, b.Recorder, step) }
		held(s)
		rtuSetup(t, p, b, c, "ALTER TABLE rtu_smoke_t RENAME TO rtu_smoke_renamed")
		held(step("rtu_smoke_renamed"))
		d := fixture.ControlsReferenceDiagnostic("2BP01", "cannot drop table rtu_smoke_renamed because other objects depend on it")
		d.Detail = "function rtu_smoke_use() depends on table rtu_smoke_renamed"
		d.Hint = "Use DROP ... CASCADE to drop the dependent objects too."
		run(fixture.ErrorDiagnostic("DROP TABLE rtu_smoke_renamed RESTRICT", d))
		held(step("rtu_smoke_renamed"))
		rtuSetup(t, p, b, c, "DROP TABLE rtu_smoke_renamed CASCADE")
		held(rtuProjection(b.PG, where, [][]any{defaultRow()}))
		if b.PG {
			return
		}
		// Whole-catalog replacement changes logical domain authority, fencing
		// the old signature despite its unchanged external NAME metadata.
		reprepare := func() {
			stale := fixture.ErrorDiagnostic(s.Query, fixture.ControlsReferenceDiagnostic("0A000", "cached plan must not change result type"))
			stale.SelectRows, stale.ErrorStage = true, "execute"
			held(stale)
			if err := heldExecutor.Statement.Close(); err != nil {
				t.Fatal(err)
			}
			replacement, err := c.PrepareContext(p.Ctx, s.Query)
			if err != nil {
				t.Fatal(err)
			}
			heldExecutor.Statement = replacement
		}
		var dump bytes.Buffer
		if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
			t.Fatal(err)
		}
		if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
			t.Fatal(err)
		}
		reprepare()
		held(rtuProjection(false, where, nil))
		if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(dump.Bytes())); err != nil {
			t.Fatal(err)
		}
		reprepare()
		held(rtuProjection(false, where, [][]any{defaultRow()}))
	})
}
