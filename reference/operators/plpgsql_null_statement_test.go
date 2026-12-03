package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferencePLpgSQLNullStatement(t *testing.T) {
	plpgsqlScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		t.Run("duplicate_object", func(t *testing.T) {
			plpgsqlExceptionSetup(t, p, b, c)
			userOperatorExec(t, p, b, c, "CREATE TYPE pl_null_statement_pair AS (field integer)")
			const prefix = `DO $$DECLARE x integer; BEGIN
  x := ex_put(1);
  BEGIN
    x := ex_put(2);
    CREATE TYPE pl_null_statement_pair AS (replacement text);
    x := ex_put(99);
  EXCEPTION WHEN duplicate_object THEN `
			const suffix = `
  END;
  x := ex_put(3);
END$$`
			for _, handler := range []string{"", "NULL;"} {
				s := fixture.Exec(prefix+handler+suffix, 0)
				for _, step := range []fixture.Step{s, fixture.Prepared(s)} {
					fixture.RunStep(t, p.Ctx, c, b.Recorder, step)
					plpgsqlExceptionRows(t, p, b, c, 1, 3)
					plpgsqlValue(t, p, b, c, "SELECT (ROW(7)::pl_null_statement_pair).field AS v", "INT4", int64(7))
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("DELETE FROM ex_log", 2))
				}
			}
		})

		t.Run("standalone", func(t *testing.T) {
			s := fixture.Exec("DO $$BEGIN NULL; END$$", 0)
			fixture.RunStep(t, p.Ctx, c, b.Recorder, s)
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Prepared(s))
		})

		t.Run("status", func(t *testing.T) {
			plpgsqlExceptionDefine(t, p, b, c, "pl_null_statement_status", "text", `
DECLARE
  n bigint;
  "null" text := NULL;
BEGIN
  PERFORM 1 FROM (VALUES (1), (2), (3)) AS q(i);
  BEGIN
    nUlL;
    null;
  END;
  GET DIAGNOSTICS n = ROW_COUNT;
  "null" := n::text || ':' || found::text || ';';

  PERFORM 1 WHERE false;
  NULL;
  GET DIAGNOSTICS n = ROW_COUNT;
  "null" := "null" || n::text || ':' || found::text || ';';

  CASE WHEN false THEN
    RETURN 'unexpected CASE branch';
  ELSE
    NULL;
  END CASE;
  RETURN "null";
END`)
			plpgsqlValue(t, p, b, c, "SELECT pl_null_statement_status() AS v", "TEXT", "3:true;0:false;")
		})

		t.Run("syntax", func(t *testing.T) {
			for _, tc := range []struct {
				query, message string
				position       int
			}{
				{"DO $$BEGIN NULL trailing; END$$", `syntax error at or near "trailing"`, 17},
				{"DO $$BEGIN NULL END$$", `syntax error at or near "END"`, 17},
				{"DO $$\n-- café\nBEGIN NULL; nonsense END$$", "unexpected end of function definition at end of input", 39},
			} {
				want := fixture.ControlsReferenceDiagnostic("42601", tc.message)
				want.Position = fixture.Position(tc.position)
				plpgsqlError(t, p, c, tc.query, false, want)
			}
		})
	})
}
