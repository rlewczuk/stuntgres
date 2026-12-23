package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

const txrProcedureCount = "SELECT count(*) AS v FROM pg_proc WHERE pronamespace='public'::regnamespace AND proname='txr_p' AND prokind='p'"

func TestReferenceTransactionalRoutinesProcedures(t *testing.T) {
	t.Run("lifecycle", func(t *testing.T) {
		transactionalRoutineRoutes(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c, peer *sql.Conn, e fixture.Executor, exec func(string), value func(string, string, int64), finish func(), explicit, commit bool) {
			exec("CREATE PROCEDURE public.txr_p(INOUT v integer) LANGUAGE plpgsql AS $$BEGIN v := v + 1; END$$")
			value("CALL public.txr_p(4)", "INT4", 5)
			exec("CREATE OR REPLACE PROCEDURE public.txr_p(INOUT v integer) LANGUAGE plpgsql AS $$BEGIN v := v + 2; END$$")
			value("CALL public.txr_p(4)", "INT4", 6)
			wantVisible := int64(1)
			if explicit {
				wantVisible = 0
			}
			transactionalRoutineCount(t, p, b, peer, txrProcedureCount, wantVisible)
			if explicit {
				d := fixture.ControlsReferenceDiagnostic("42883", "procedure public.txr_p(integer) does not exist")
				d.Position, d.Hint = "6", "No procedure matches the given name and argument types. You might need to add explicit type casts."
				s := fixture.ErrorDiagnostic("CALL public.txr_p(4)", d)
				s.SelectRows = true
				fixture.RunStep(t, p.Ctx, peer, b.Recorder, s)
			}
			finish()
			wantFinal := int64(0)
			if commit {
				wantFinal = 1
			}
			transactionalRoutineCount(t, p, b, peer, txrProcedureCount, wantFinal)
			if commit {
				routineValue(t, p, b, peer, "CALL public.txr_p(4)", "v", "INT4", int64(6))
			}
		})
	})
	t.Run("savepoint", func(t *testing.T) {
		routineScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			routineExec(t, p, b, c, "CREATE PROCEDURE txr_sp(INOUT v integer) LANGUAGE plpgsql AS $$BEGIN v := v + 1; END$$", "BEGIN")
			defer c.ExecContext(p.Ctx, "ROLLBACK")
			stmt, err := c.PrepareContext(p.Ctx, "CALL txr_sp(4)")
			if err != nil {
				t.Fatal("prepare CALL", err)
			}
			defer stmt.Close()
			held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: "CALL txr_sp(4)"}
			fixture.RunStep(t, p.Ctx, held, b.Recorder, routineSelect(b, "CALL txr_sp(4)", "v", "INT4", int64(5)))
			routineExec(t, p, b, c, "SAVEPOINT s")
			routineExec(t, p, b, c, "CREATE OR REPLACE PROCEDURE txr_sp(INOUT v integer) LANGUAGE plpgsql AS $$BEGIN v := v + 10; END$$", "CREATE PROCEDURE txr_late(INOUT v integer) LANGUAGE plpgsql AS $$BEGIN v := v + 100; END$$")
			routineValue(t, p, b, c, "CALL txr_sp(4)", "v", "INT4", int64(14))
			fixture.RunStep(t, p.Ctx, held, b.Recorder, routineSelect(b, "CALL txr_sp(4)", "v", "INT4", int64(14)))
			routineExec(t, p, b, c, "ROLLBACK TO s")
			routineValue(t, p, b, c, "CALL txr_sp(4)", "v", "INT4", int64(5))
			fixture.RunStep(t, p.Ctx, held, b.Recorder, routineSelect(b, "CALL txr_sp(4)", "v", "INT4", int64(5)))
			transactionalRoutineCount(t, p, b, c, "SELECT count(*) AS v FROM pg_proc WHERE pronamespace='public'::regnamespace AND proname='txr_late'", 0)
			routineExec(t, p, b, c, "ROLLBACK")
			routineValue(t, p, b, c, "CALL txr_sp(4)", "v", "INT4", int64(5))
		})
	})
	t.Run("simple-query", func(t *testing.T) {
		routineScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			body := "CREATE PROCEDURE txr_multi(INOUT v integer) LANGUAGE plpgsql AS $$BEGIN v := v * 3; END$$; CALL txr_multi(4); DROP PROCEDURE txr_multi(integer)"
			for _, q := range []string{body, "BEGIN; " + body + "; COMMIT"} {
				rows, err := c.QueryContext(p.Ctx, q)
				if err != nil {
					t.Fatal(err)
				}
				fixture.BatchSets(t, rows, fixture.BatchSet{Columns: []string{"v"}, Types: []string{routineTypeName(b, "INT4")}, Rows: [][]any{{int64(12)}}})
				transactionalRoutineCount(t, p, b, c, "SELECT count(*) AS v FROM pg_proc WHERE pronamespace='public'::regnamespace AND proname='txr_multi'", 0)
			}
			fail := "CREATE PROCEDURE txr_fail(INOUT v integer) LANGUAGE plpgsql AS $$BEGIN v := v + 1; END$$; SELECT 1/0"
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.ErrorDiagnostic(fail, fixture.ControlsReferenceDiagnostic("22012", "division by zero")))
			transactionalRoutineCount(t, p, b, c, "SELECT count(*) AS v FROM pg_proc WHERE pronamespace='public'::regnamespace AND proname='txr_fail'", 0)
		})
	})
	t.Run("event-triggers", func(t *testing.T) {
		routineScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			routineExec(t, p, b, c,
				"CREATE TABLE txr_ev_audit(id serial, tag text, phase text)",
				"CREATE FUNCTION txr_ev_fire() RETURNS event_trigger LANGUAGE plpgsql AS $$BEGIN INSERT INTO txr_ev_audit(tag, phase) VALUES (TG_TAG, TG_EVENT); END$$",
				"CREATE FUNCTION txr_ev_deny() RETURNS event_trigger LANGUAGE plpgsql AS $$BEGIN RAISE EXCEPTION 'denied by event trigger'; END$$",
				"CREATE EVENT TRIGGER txr_ev_start ON ddl_command_start EXECUTE FUNCTION txr_ev_fire()",
				"CREATE EVENT TRIGGER txr_ev_end ON ddl_command_end EXECUTE FUNCTION txr_ev_fire()",
				"TRUNCATE txr_ev_audit",
				"BEGIN")
			defer c.ExecContext(p.Ctx, "ROLLBACK")
			audit := "SELECT coalesce(string_agg(tag||' '||phase, ',' ORDER BY id), '') AS v FROM txr_ev_audit"
			routineExec(t, p, b, c, "SAVEPOINT s1", "CREATE PROCEDURE txr_ev(INOUT v integer) LANGUAGE plpgsql AS $$BEGIN v := v + 1; END$$", "ROLLBACK TO s1")
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select(audit, []string{"v"}, []string{"TEXT"}, [][]any{{""}}))
			transactionalRoutineCount(t, p, b, c, "SELECT count(*) AS v FROM pg_proc WHERE proname='txr_ev'", 0)
			routineExec(t, p, b, c, "CREATE PROCEDURE txr_ev(INOUT v integer) LANGUAGE plpgsql AS $$BEGIN v := v + 1; END$$", "CREATE OR REPLACE PROCEDURE txr_ev(INOUT v integer) LANGUAGE plpgsql AS $$BEGIN v := v + 2; END$$")
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select(audit, []string{"v"}, []string{"TEXT"}, [][]any{{"CREATE PROCEDURE ddl_command_start,CREATE PROCEDURE ddl_command_end,CREATE PROCEDURE ddl_command_start,CREATE PROCEDURE ddl_command_end"}}))
			routineExec(t, p, b, c, "TRUNCATE txr_ev_audit", "SAVEPOINT s2", "CREATE EVENT TRIGGER txr_ev_deny_start ON ddl_command_start WHEN TAG IN ('CREATE PROCEDURE') EXECUTE FUNCTION txr_ev_deny()")
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Error("CREATE PROCEDURE txr_ev_blocked(INOUT v integer) LANGUAGE plpgsql AS $$BEGIN v := v + 1; END$$", "P0001"))
			routineExec(t, p, b, c, "ROLLBACK TO s2")
			transactionalRoutineCount(t, p, b, c, "SELECT count(*) AS v FROM pg_proc WHERE proname='txr_ev_blocked'", 0)
			routineValue(t, p, b, c, "SELECT 1 AS v", "v", "INT4", int64(1))
			routineExec(t, p, b, c, "ROLLBACK")
			transactionalRoutineCount(t, p, b, c, "SELECT count(*) AS v FROM pg_proc WHERE proname='txr_ev'", 0)
		})
	})
}
