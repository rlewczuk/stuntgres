package reference_test

import (
	"database/sql"
	"fmt"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferencePLpgSQLOperatorInputCapture(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"opcap_reader"})
	fixture.SchemaReferenceCleanup(t, "opcap_a", "opcap_b")
	plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		t.Run("arithmetic", func(t *testing.T) { operatorCaptureArithmetic(t, p, b, c) })
		t.Run("visibility", func(t *testing.T) { operatorCaptureVisibility(t, p, b, c) })
		t.Run("generation", func(t *testing.T) { operatorCaptureGeneration(t, p, b, c) })
	})
}

func operatorCaptureHeld(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, q string) fixture.HeldStatement {
	t.Helper()
	stmt, err := c.PrepareContext(fixture.RegOperatorContext(p, b), q)
	if err != nil {
		t.Fatalf("prepare %q: %v", q, err)
	}
	t.Cleanup(func() {
		if err := stmt.Close(); err != nil {
			t.Errorf("close held statement: %v", err)
		}
	})
	return fixture.HeldStatement{Executor: c, Statement: stmt, SQL: q}
}

func operatorCaptureArithmetic(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	userOperatorExec(t, p, b, c, `CREATE FUNCTION sum_in_loop(n integer) RETURNS integer LANGUAGE plpgsql AS $$
DECLARE accumulator integer := 0;
BEGIN
    FOR i IN 1..n LOOP
        accumulator := accumulator + i;
    END LOOP;
    RETURN accumulator;
END $$`)
	const q = "SELECT sum_in_loop($1::integer) AS v"
	held := operatorCaptureHeld(t, p, b, c, q)
	for _, tc := range []struct {
		n    int
		want int64
	}{{0, 0}, {64, 2080}, {1200, 720600}, {2, 3}} {
		step := fixture.Select(q, []string{"v"}, []string{"INT4"}, [][]any{{tc.want}}, tc.n)
		fixture.RunStep(t, p.Ctx, c, b.Recorder, step)
		fixture.RunStep(t, p.Ctx, held, b.Recorder, step)
	}
}

func operatorCaptureVisibility(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	userOperatorExec(t, p, b, c,
		"CREATE SCHEMA opcap_a",
		"CREATE SCHEMA opcap_b",
		"CREATE ROLE opcap_reader",
		"GRANT USAGE ON SCHEMA public, opcap_b TO opcap_reader",
		"CREATE OPERATOR opcap_a.#~# (LEFTARG=integer, RIGHTARG=integer, FUNCTION=pg_catalog.int4eq)",
		"CREATE OPERATOR opcap_b.#~# (LEFTARG=integer, RIGHTARG=integer, FUNCTION=pg_catalog.int4eq)",
		`CREATE FUNCTION public.opcap_lookup(text) RETURNS oid LANGUAGE plpgsql AS $$
BEGIN
    RETURN $1::regoperator::oid;
END $$`,
		"SET search_path TO opcap_a,opcap_b,public")
	t.Cleanup(func() { userOperatorExec(t, p, b, c, "RESET ROLE", "RESET search_path") })
	a := operatorCaptureOID(t, p, b, c, "opcap_a", "#~#")
	bOID := operatorCaptureOID(t, p, b, c, "opcap_b", "#~#")
	if a == bOID {
		t.Fatalf("operators in distinct schemas share OID %d", a)
	}
	const q = "SELECT public.opcap_lookup($1::text)::bigint AS v"
	const bare = "#~#(integer,integer)"
	const qualified = "opcap_a.#~#(integer,integer)"
	held := operatorCaptureHeld(t, p, b, c, q)
	check := func(step fixture.Step) {
		t.Helper()
		fixture.RunStep(t, p.Ctx, c, b.Recorder, step)
		fixture.RunStep(t, p.Ctx, held, b.Recorder, step)
	}
	value := func(input string, want int64) {
		t.Helper()
		check(fixture.Select(q, []string{"v"}, []string{"INT8"}, [][]any{{want}}, input))
	}
	failure := func(input, code, message string) {
		t.Helper()
		step := fixture.RegOperatorError(q, code, message, "", "", "PL/pgSQL function opcap_lookup(text) line 3 at RETURN", input)
		step.ErrorStage = "execute"
		check(step)
	}

	value(bare, a)
	userOperatorExec(t, p, b, c, "SET search_path TO opcap_b,opcap_a,public")
	value(bare, bOID)
	value(qualified, a)
	userOperatorExec(t, p, b, c, "SET search_path TO opcap_a,opcap_b,public")
	value(qualified, a)
	userOperatorExec(t, p, b, c, "SET ROLE opcap_reader")
	value(bare, bOID)
	failure(qualified, "42501", "permission denied for schema opcap_a")
	value(bare, bOID)
	userOperatorExec(t, p, b, c, "RESET ROLE")
	failure("opcap_a.#?#(integer,integer)", "42883", "operator does not exist: opcap_a.#?#(integer,integer)")
	value(qualified, a)
}

func operatorCaptureGeneration(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
	userOperatorExec(t, p, b, c,
		"CREATE OPERATOR public.#?# (LEFTARG=integer, RIGHTARG=integer, FUNCTION=pg_catalog.int4eq)",
		`CREATE FUNCTION public.opcap_rotate(s text) RETURNS oid[] LANGUAGE plpgsql VOLATILE AS $$
DECLARE ids oid[] := '{}';
BEGIN
    FOR phase IN 1..3 LOOP
        IF phase = 2 THEN
            DROP OPERATOR public.#?# (integer, integer);
        ELSIF phase = 3 THEN
            CREATE OPERATOR public.#?# (LEFTARG=integer, RIGHTARG=integer, FUNCTION=pg_catalog.int4eq);
        END IF;
        ids := array_append(ids, to_regoperator(s)::oid);
    END LOOP;
    RETURN ids;
END $$`)
	const q = "SELECT public.opcap_rotate($1::text)::text AS v"
	held := operatorCaptureHeld(t, p, b, c, q)
	readOID := func() int64 { return operatorCaptureOID(t, p, b, c, "public", "#?#") }
	previous := readOID()
	seen := map[int64]bool{previous: true}
	for _, executor := range []fixture.Executor{c, held, held} {
		before := readOID()
		if before != previous {
			t.Fatalf("next invocation starts at operator OID %d, want %d", before, previous)
		}
		got := operatorCaptureRows(t, p, b, executor, q, "TEXT", "public.#?#(int,int)")
		after := readOID()
		if seen[after] {
			t.Fatalf("operator OID %d reused after rotating OID %d", after, before)
		}
		want := [][]any{{fmt.Sprintf("{%d,NULL,%d}", before, after)}}
		if _, ok := fixture.CompareRows(got, want, false); !ok {
			t.Fatalf("rotation rows = %v, want %v", got, want)
		}
		seen[after] = true
		previous = after
	}
}

func operatorCaptureOID(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, schema, name string) int64 {
	t.Helper()
	const q = `SELECT o.oid::bigint AS v FROM pg_catalog.pg_operator o
JOIN pg_catalog.pg_namespace n ON n.oid=o.oprnamespace
WHERE n.nspname=$1 AND o.oprname=$2 AND o.oprleft=23 AND o.oprright=23`
	rows := operatorCaptureRows(t, p, b, c, q, "INT8", schema, name)
	if len(rows) == 1 {
		if oid, ok := rows[0][0].(int64); ok && oid > 0 {
			return oid
		}
	}
	t.Fatalf("catalog OID for %s.%s(integer,integer): want one positive identity, got %v", schema, name, rows)
	return 0
}

func operatorCaptureRows(t *testing.T, p *fixture.Pair, b fixture.Backend, executor fixture.Executor, q, typ string, args ...any) [][]any {
	t.Helper()
	rows, err := executor.QueryContext(fixture.RegOperatorContext(p, b), q, args...)
	if err != nil {
		t.Fatalf("query %q: %v", q, err)
	}
	return fixture.AnyValueConsume(t, rows, b.Recorder, q, []string{"v"}, []string{typ})
}
