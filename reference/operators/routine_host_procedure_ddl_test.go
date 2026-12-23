package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

// A host-language procedure must record its own command in
// pg_event_trigger_ddl_commands(), not CREATE FUNCTION.
func TestReferenceRoutineHostProcedureDDLCommand(t *testing.T) {
	transformsScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, _ *transformRuntime) {
		hostExec(t, p, b, c, "CREATE TABLE host_proc_audit(command_tag text, object_type text)")
		hostExec(t, p, b, c, "CREATE FUNCTION host_proc_record() RETURNS event_trigger LANGUAGE plpgsql AS $$BEGIN INSERT INTO host_proc_audit SELECT command_tag, object_type FROM pg_event_trigger_ddl_commands(); END$$")
		hostExec(t, p, b, c, "CREATE EVENT TRIGGER host_proc_end ON ddl_command_end EXECUTE FUNCTION host_proc_record()")
		python := "if v is None:\n    return (None,)\nassert isinstance(v,dict)\nv['a']=str(int(v['a'])+1)\nreturn (v,)"
		body := transformsLiteral(transformsSource(b, "procedure-v1", python))
		want := [][]any{{"CREATE PROCEDURE", "procedure"}}
		hostExec(t, p, b, c, "CREATE PROCEDURE host_proc(INOUT v hstore) LANGUAGE "+hostRuntimeLanguage(b)+" TRANSFORM FOR TYPE hstore AS "+body)
		hostRows(t, p, b, c, "SELECT command_tag, object_type FROM host_proc_audit", []string{"command_tag", "object_type"}, []string{"TEXT", "TEXT"}, want)
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("DELETE FROM host_proc_audit", 1))
		hostExec(t, p, b, c, "CREATE OR REPLACE PROCEDURE host_proc(INOUT v hstore) LANGUAGE "+hostRuntimeLanguage(b)+" TRANSFORM FOR TYPE hstore AS "+body)
		hostRows(t, p, b, c, "SELECT command_tag, object_type FROM host_proc_audit", []string{"command_tag", "object_type"}, []string{"TEXT", "TEXT"}, want)
		hostExec(t, p, b, c, "DROP EVENT TRIGGER host_proc_end")
	})
}
