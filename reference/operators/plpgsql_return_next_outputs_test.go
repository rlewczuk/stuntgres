package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferencePLpgSQLReturnNextOutputs(t *testing.T) {
	t.Run("reduced", func(t *testing.T) {
		plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			userOperatorExec(t, p, b, c, `CREATE FUNCTION f(OUT x int) RETURNS SETOF int LANGUAGE plpgsql
AS $$ BEGIN x := 17; RETURN NEXT; END $$;`)
			sqlExecutionBoth(t, p, b, c, "SELECT * FROM f()", []string{"x"}, []string{"INT4"}, [][]any{{int64(17)}})
		})
	})
	t.Run("hatchet_array_slices", func(t *testing.T) {
		plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			userOperatorExec(t, p, b, c, `CREATE OR REPLACE FUNCTION unnest_nd_1d(a anyarray, OUT a_1d anyarray)
  RETURNS SETOF anyarray
  LANGUAGE plpgsql IMMUTABLE PARALLEL SAFE STRICT AS
$func$
BEGIN                -- null is covered by STRICT
   IF a = '{}' THEN  -- empty
      a_1d = '{}';
      RETURN NEXT;
   ELSE              --  all other cases
      FOREACH a_1d SLICE 1 IN ARRAY a LOOP
         RETURN NEXT;
      END LOOP;
   END IF;
END
$func$;`)
			const query = "SELECT a_1d::text AS slice FROM unnest_nd_1d("
			const ordered = ") WITH ORDINALITY AS s(a_1d, n) ORDER BY n"
			sqlExecutionBoth(t, p, b, c, query+"ARRAY[[3,4],[1,2]]::integer[]"+ordered,
				[]string{"slice"}, []string{"TEXT"}, [][]any{{"{3,4}"}, {"{1,2}"}})
			sqlExecutionBoth(t, p, b, c, query+"'{}'::integer[]"+ordered,
				[]string{"slice"}, []string{"TEXT"}, [][]any{{"{}"}})
		})
	})
	t.Run("output_snapshots", func(t *testing.T) {
		plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			userOperatorExec(t, p, b, c,
				`CREATE FUNCTION rn_scalar(INOUT current_value integer) RETURNS SETOF integer LANGUAGE plpgsql AS $$
BEGIN
    RETURN NEXT;
    current_value := NULL;
    RETURN NEXT;
    current_value := 24;
    DECLARE current_value integer := 99;
    BEGIN
        RETURN NEXT;
    END;
END $$;`,
				`CREATE FUNCTION rn_multiple(OUT id integer, IN seed integer, OUT label text) RETURNS SETOF record
LANGUAGE plpgsql AS $$
BEGIN
    id := seed;
    RETURN NEXT;
    id := id + 1;
    label := 'next';
    RETURN NEXT;
END $$;`)
			sqlExecutionBoth(t, p, b, c,
				"SELECT current_value FROM rn_scalar(12) WITH ORDINALITY AS r(current_value, n) ORDER BY n",
				[]string{"current_value"}, []string{"INT4"}, [][]any{{int64(12)}, {nil}, {int64(24)}})
			sqlExecutionBoth(t, p, b, c,
				"SELECT id, label FROM rn_multiple(7) WITH ORDINALITY AS r(id, label, n) ORDER BY n",
				[]string{"id", "label"}, []string{"INT4", "TEXT"}, [][]any{{int64(7), nil}, {int64(8), "next"}})
		})
	})
	t.Run("admission", func(t *testing.T) {
		plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			for _, tc := range []struct {
				signature, next, code, message string
				offset                         int
			}{
				{"rn_nonset(OUT x int) RETURNS int", "RETURN NEXT;", "42804", "cannot use RETURN NEXT in a non-SETOF function", 0},
				{"rn_no_output() RETURNS SETOF int", "RETURN /* a */ NEXT /* b */ ;", "42601", `missing expression at or near ";"`, len("RETURN /* a */ NEXT /* b */ ")},
				{"rn_explicit_output(OUT x int) RETURNS SETOF int", "RETURN NEXT x;", "42804", "RETURN NEXT cannot have a parameter in function with OUT parameters", len("RETURN NEXT ")},
			} {
				prefix := "CREATE FUNCTION " + tc.signature + " LANGUAGE plpgsql AS $$ BEGIN "
				d := fixture.ControlsReferenceDiagnostic(tc.code, tc.message)
				d.Position = fixture.Position(len(prefix) + tc.offset + 1)
				plpgsqlError(t, p, c, prefix+tc.next+" END $$", false, d)
			}
		})
	})
}

func TestReferencePLpgSQLReturnNextOutputRecord(t *testing.T) {
	const declaration = `CREATE FUNCTION rn_record(OUT v record) RETURNS SETOF record LANGUAGE plpgsql
AS $$ BEGIN SELECT 1 AS n INTO v; RETURN NEXT; END $$;`
	t.Run("matching", func(t *testing.T) {
		plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			userOperatorExec(t, p, b, c, declaration)
			sqlExecutionBoth(t, p, b, c, "SELECT * FROM rn_record() AS t(n int)",
				[]string{"n"}, []string{"INT4"}, [][]any{{int64(1)}})
			sqlExecutionBoth(t, p, b, c, "SELECT * FROM rn_record() AS t(label int)",
				[]string{"label"}, []string{"INT4"}, [][]any{{int64(1)}})
		})
	})
	t.Run("mismatched", func(t *testing.T) {
		plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			userOperatorExec(t, p, b, c, declaration)
			d := plpgsqlRuntimeDiagnostic("42804", "wrong record type supplied in RETURN NEXT", "rn_record()", "RETURN NEXT")
			d.Detail = `Returned type integer does not match expected type text in column "n" (position 1).`
			plpgsqlError(t, p, c, "SELECT * FROM rn_record() AS t(n text)", true, d)
		})
	})
	t.Run("unassigned", func(t *testing.T) {
		plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			userOperatorExec(t, p, b, c, `CREATE FUNCTION rn_unassigned(OUT v record) RETURNS SETOF record LANGUAGE plpgsql
AS $$ BEGIN RETURN NEXT; END $$;`)
			d := plpgsqlRuntimeDiagnostic("55000", `record "v" is not assigned yet`, "rn_unassigned()", "RETURN NEXT")
			d.Detail = "The tuple structure of a not-yet-assigned record is indeterminate."
			plpgsqlError(t, p, c, "SELECT * FROM rn_unassigned() AS t(n int)", true, d)
		})
	})
}
