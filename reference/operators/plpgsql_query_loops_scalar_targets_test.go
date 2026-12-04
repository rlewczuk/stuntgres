package reference_test

import (
	"bytes"
	"database/sql"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferencePLpgSQLQueryLoopsScalarFeatureSmoke(t *testing.T) {
	plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		create := fixture.Exec(`CREATE FUNCTION ql_scalar_smoke() RETURNS integer LANGUAGE plpgsql AS $$
DECLARE n integer; acc integer := 0;
BEGIN
  FOR n IN SELECT x FROM (VALUES (3),(4)) AS v(x) LOOP
    acc := acc + n;
  END LOOP;
  RETURN acc;
END $$`, 0)
		for _, step := range []fixture.Step{create, fixture.Prepared(create)} {
			fixture.RunStep(t, p.Ctx, c, b.Recorder, step)
			plpgsqlValue(t, p, b, c, "SELECT ql_scalar_smoke() AS v", "INT4", int64(7))
			userOperatorExec(t, p, b, c, "DROP FUNCTION ql_scalar_smoke()")
		}
	})
}

const scalarQueryLoopShortageDDL = `CREATE FUNCTION ql_scalar_short(take_row boolean) RETURNS text LANGUAGE plpgsql AS $$
DECLARE n integer := 90; label text := 'old';
BEGIN
  FOUND := true;
  FOR n,label IN SELECT '7'::text WHERE take_row LOOP
    IF NOT take_row THEN RETURN 'unexpected loop entry'; END IF;
  END LOOP;
  RETURN coalesce(n::text,'NULL') || ':' || coalesce(label,'NULL') || ':' || FOUND;
END $$`

type scalarQueryLoopCall struct {
	input bool
	want  string
}

func checkScalarQueryLoopCalls(t *testing.T, p *fixture.Pair, b fixture.Backend, held fixture.HeldStatement, calls []scalarQueryLoopCall) {
	t.Helper()
	for _, call := range calls {
		step := fixture.Select(held.SQL, []string{"v"}, []string{"TEXT"}, [][]any{{call.want}}, call.input)
		fixture.RunStep(t, p.Ctx, held.Executor, b.Recorder, step)
		fixture.RunStep(t, p.Ctx, held.Executor, b.Recorder, fixture.Prepared(step))
		fixture.RunStep(t, p.Ctx, held, b.Recorder, step)
	}
}

func TestReferencePLpgSQLQueryLoopsScalarTargets(t *testing.T) {
	shortage := []scalarQueryLoopCall{{true, "7:NULL:true"}, {false, "NULL:NULL:false"}, {true, "7:NULL:true"}}
	t.Run("width_and_empty", func(t *testing.T) {
		plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			userOperatorExec(t, p, b, c, scalarQueryLoopShortageDDL,
				`CREATE FUNCTION ql_scalar_excess(take_row boolean) RETURNS text LANGUAGE plpgsql AS $$
DECLARE n integer := 90;
BEGIN
  FOUND := true;
  FOR n IN SELECT '7'::text,'extra'::text WHERE take_row LOOP
    IF NOT take_row THEN RETURN 'unexpected loop entry'; END IF;
  END LOOP;
  RETURN coalesce(n::text,'NULL') || ':' || FOUND;
END $$`,
				`CREATE FUNCTION ql_scalar_null() RETURNS text LANGUAGE plpgsql AS $$
DECLARE n integer := 90; entries integer := 0;
BEGIN
  FOUND := true;
  FOR n IN SELECT NULL::integer LOOP
    IF n IS NOT NULL THEN RETURN 'unexpected nonnull value'; END IF;
    entries := entries+1;
  END LOOP;
  RETURN coalesce(n::text,'NULL') || ':' || FOUND || '|' || entries;
END $$`)
			for _, tc := range []struct {
				query string
				calls []scalarQueryLoopCall
			}{
				{"SELECT ql_scalar_excess($1) AS v", []scalarQueryLoopCall{{true, "7:true"}, {false, "NULL:false"}, {true, "7:true"}}},
				{"SELECT ql_scalar_short($1) AS v", shortage},
			} {
				stmt, err := c.PrepareContext(p.Ctx, tc.query)
				if err != nil {
					t.Fatal(err)
				}
				defer stmt.Close()
				checkScalarQueryLoopCalls(t, p, b, fixture.HeldStatement{Executor: c, Statement: stmt, SQL: tc.query}, tc.calls)
			}
			plpgsqlValue(t, p, b, c, "SELECT ql_scalar_null() AS v", "TEXT", "NULL:true|1")
		})
	})
	t.Run("typed_null_and_missing", func(t *testing.T) {
		plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			// The non-strict casts expose which source type each NULL carries.
			userOperatorExec(t, p, b, c,
				`CREATE TYPE ql_cast_state AS ENUM ('old','casted')`,
				`CREATE FUNCTION ql_bool_to_enum(boolean) RETURNS ql_cast_state LANGUAGE sql AS $$SELECT 'casted'::ql_cast_state$$`,
				`CREATE FUNCTION ql_enum_to_int(ql_cast_state) RETURNS integer LANGUAGE sql AS $$SELECT 87$$`,
				`CREATE CAST (boolean AS ql_cast_state) WITH FUNCTION ql_bool_to_enum(boolean) AS ASSIGNMENT`,
				`CREATE CAST (ql_cast_state AS integer) WITH FUNCTION ql_enum_to_int(ql_cast_state) AS ASSIGNMENT`,
				`CREATE FUNCTION ql_null_cast(mode integer) RETURNS text LANGUAGE plpgsql AS $$
DECLARE r record; x integer := 42;
BEGIN
  SELECT 'old'::ql_cast_state AS cell INTO r;
  IF mode=1 THEN
    FOR x,r.cell IN SELECT NULL::ql_cast_state,NULL::boolean LOOP END LOOP;
  ELSE
    FOR x,r.cell IN SELECT 7 WHERE mode=2 LOOP END LOOP;
  END IF;
  RETURN coalesce(x::text,'NULL') || ':' || coalesce(r.cell::text,'NULL') || ':' || FOUND;
END $$`)
			q := "SELECT ql_null_cast($1) AS v"
			stmt, err := c.PrepareContext(p.Ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			defer stmt.Close()
			held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: q}
			for _, tc := range []struct {
				mode int
				want string
			}{{1, "87:casted:true"}, {2, "7:NULL:true"}, {3, "NULL:NULL:false"}, {1, "87:casted:true"}} {
				step := fixture.Select(q, []string{"v"}, []string{"TEXT"}, [][]any{{tc.want}}, tc.mode)
				fixture.RunStep(t, p.Ctx, c, b.Recorder, step)
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Prepared(step))
				fixture.RunStep(t, p.Ctx, held, b.Recorder, step)
			}
			userOperatorExec(t, p, b, c,
				"DROP CAST (boolean AS ql_cast_state)",
				"DROP CAST (ql_cast_state AS integer)")
		})
	})
	t.Run("ordered_control", func(t *testing.T) {
		plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			userOperatorExec(t, p, b, c, `CREATE FUNCTION ql_scalar_ordered() RETURNS text LANGUAGE plpgsql AS $$
DECLARE n integer; label text; trace text := ''; tail text := '';
BEGIN
  FOUND := true;
  FOR n,label IN
    SELECT source_n,source_label FROM (VALUES (4,'d'),(3,'c'),(2,'b'),(1,'a'),(2,'b')) AS s(source_n,source_label)
    ORDER BY source_n,source_label
  LOOP
    trace := trace || n || ':' || label || ':' || FOUND || ';';
    FOUND := false;
    CONTINUE WHEN n=2;
    EXIT WHEN n=3;
    tail := tail || n || ':' || label || ';';
  END LOOP;
  RETURN trace || '|' || tail || '|' || n || ':' || label || '|' || FOUND;
END $$`)
			plpgsqlValue(t, p, b, c, "SELECT ql_scalar_ordered() AS v", "TEXT", "1:a:true;2:b:false;2:b:false;3:c:false;|1:a;|3:c|true")
		})
	})
	t.Run("lexical_and_fields", func(t *testing.T) {
		plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			userOperatorExec(t, p, b, c,
				`CREATE FUNCTION ql_scalar_lexical() RETURNS text LANGUAGE plpgsql AS $$
<<outer_block>>
DECLARE n integer := 42; a ALIAS FOR n; r record; seen text := '';
BEGIN
  SELECT 1 AS i, 'keep'::text AS spare INTO r;
  BEGIN
    FOR outer_block.a,r.i IN SELECT '7'::text,8 LOOP
      seen := n || ':' || r.i || ':' || r.spare;
    END LOOP;
  END;
  RETURN seen || '|' || n || ':' || r.i || ':' || r.spare;
END outer_block $$`,
				`CREATE FUNCTION ql_scalar_formal(integer) RETURNS integer LANGUAGE plpgsql AS $$
BEGIN
  FOR $1 IN SELECT 7 LOOP END LOOP;
  RETURN $1;
END $$`,
				`CREATE FUNCTION ql_scalar_repeated() RETURNS text LANGUAGE plpgsql AS $$
DECLARE r record; n integer := 90;
BEGIN
  SELECT 1 AS i, 'old'::text AS spare INTO r;
  FOR r.i,r.spare IN SELECT 7,'new'::text LOOP END LOOP;
  FOR n,n IN SELECT 3,4 LOOP END LOOP;
  RETURN r.i || ':' || r.spare || ':' || n;
END $$`,
				`CREATE FUNCTION ql_scalar_shadow() RETURNS text LANGUAGE plpgsql AS $$
<<outer_block>>
DECLARE i integer := 42; seen integer;
BEGIN
  DECLARE outer_block record;
  inner_row ALIAS FOR outer_block;
  BEGIN
    SELECT 1 AS i INTO outer_block;
    FOR outer_block.i IN SELECT 7 LOOP END LOOP;
    seen := inner_row.i;
  END;
  RETURN seen || ':' || i;
END outer_block $$`)
			plpgsqlValue(t, p, b, c, "SELECT ql_scalar_lexical() AS v", "TEXT", "7:8:keep|7:8:keep")
			parametersValue(t, p, b, c, "SELECT ql_scalar_formal($1) AS v", "v", "INT4", int64(7), 42)
			plpgsqlValue(t, p, b, c, "SELECT ql_scalar_repeated() AS v", "TEXT", "7:new:4")
			plpgsqlValue(t, p, b, c, "SELECT ql_scalar_shadow() AS v", "TEXT", "7:42")
		})
	})
	t.Run("field_component_boundary", func(t *testing.T) {
		plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			userOperatorExec(t, p, b, c, `CREATE FUNCTION ql_scalar_components() RETURNS text LANGUAGE plpgsql AS $$
<<bb>>
DECLARE r record; after_unqualified integer;
BEGIN
  SELECT 1 AS i INTO r;
  FOR r.i.j IN SELECT 2 LOOP END LOOP;
  after_unqualified := r.i;
  FOR bb.r.i IN SELECT 3 LOOP END LOOP;
  RETURN after_unqualified || ':' || r.i;
END bb $$`)
			plpgsqlValue(t, p, b, c, "SELECT ql_scalar_components() AS v", "TEXT", "2:3")
		})
	})
	t.Run("quoted_field_component", func(t *testing.T) {
		plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			userOperatorExec(t, p, b, c, `CREATE FUNCTION ql_scalar_quoted_field() RETURNS integer LANGUAGE plpgsql AS $$
DECLARE r record;
BEGIN
  SELECT 1 AS "null" INTO r;
  FOR r."null" IN SELECT 2 LOOP END LOOP;
  RETURN r."null";
END $$`)
			plpgsqlValue(t, p, b, c, "SELECT ql_scalar_quoted_field() AS v", "INT4", int64(2))
		})
	})
	t.Run("stream_and_replay", func(t *testing.T) {
		plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			// Only the outer projection of source row 100 fails. Early EXIT must
			// not demand it, without assuming an order for this query's rows.
			userOperatorExec(t, p, b, c, scalarQueryLoopShortageDDL,
				`CREATE FUNCTION ql_scalar_demand(stop_early boolean) RETURNS integer LANGUAGE plpgsql AS $$`+
					`DECLARE n integer; entries integer := 0; BEGIN `+
					`FOR n IN WITH q AS (SELECT g AS i FROM generate_series(1,100) AS g) SELECT 100/(100-i) AS v FROM q `+
					`LOOP entries := entries+1; EXIT WHEN stop_early; END LOOP; RETURN entries; END $$`)
			plpgsqlValue(t, p, b, c, "SELECT ql_scalar_demand(true) AS v", "INT4", int64(1))
			plpgsqlError(t, p, c, "SELECT ql_scalar_demand(false) AS v", true,
				plpgsqlRuntimeDiagnostic("22012", "division by zero", "ql_scalar_demand(boolean)", "FOR over SELECT rows"))

			// Keep the DB-owned original statement, not a pinned connection,
			// across the native database replacement.
			if err := c.Close(); err != nil {
				t.Fatal(err)
			}
			q := "SELECT ql_scalar_short($1) AS v"
			stmt, err := b.DB.PrepareContext(p.Ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			defer stmt.Close()
			held := fixture.HeldStatement{Executor: b.DB, Statement: stmt, SQL: q}
			checkScalarQueryLoopCalls(t, p, b, held, shortage)
			if !b.PG {
				var dump bytes.Buffer
				if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
					t.Fatal(err)
				}
				if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
					t.Fatal(err)
				}
				if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(dump.Bytes())); err != nil {
					t.Fatal(err)
				}
			}
			checkScalarQueryLoopCalls(t, p, b, held, shortage)
		})
	})
}
