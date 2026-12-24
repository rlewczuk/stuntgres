package reference_test

import (
	"fmt"
	"testing"
)

// Privilege inquiries and the commands that name the current user answer for the
// referencing table's owner inside a referential action.
func TestReferenceForeignActionsInquiries(t *testing.T) {
	actionSessions(t, []string{"ai_low", "ai_app"}, func(a *actionSession) {
		a.exec("CREATE ROLE ai_low", "CREATE ROLE ai_app", "GRANT ALL ON SCHEMA public TO ai_low, ai_app",
			"CREATE TABLE public.ai_p(a integer PRIMARY KEY)", "GRANT REFERENCES ON public.ai_p TO ai_low",
			"INSERT INTO public.ai_p VALUES (1),(2),(3),(4)", "CREATE SCHEMA ai_priv", "CREATE SEQUENCE public.ai_seq",
			"CREATE TABLE public.ai_secret(a integer)", "CREATE TABLE public.ai_rls(a integer)", "GRANT SELECT ON public.ai_rls TO ai_low",
			"ALTER TABLE public.ai_rls ENABLE ROW LEVEL SECURITY",
			"CREATE FUNCTION public.ai_fn() RETURNS integer LANGUAGE sql AS 'SELECT 1'", "REVOKE ALL ON FUNCTION public.ai_fn() FROM public",
			"CREATE FOREIGN DATA WRAPPER ai_fdw", "CREATE SERVER ai_server FOREIGN DATA WRAPPER ai_fdw",
			"GRANT USAGE ON FOREIGN SERVER ai_server TO ai_low", "SET ROLE ai_low", "CREATE TABLE public.ai_own(a integer)",
			"CREATE POLICY ai_policy ON public.ai_own USING (true)",
			"CREATE TABLE public.ai_c(a integer REFERENCES public.ai_p ON DELETE CASCADE)", "RESET ROLE",
			"INSERT INTO public.ai_c SELECT a FROM public.ai_p")
		asks := func(query, answer string) [3]string {
			return [3]string{"SELECT 1", "SELECT (" + query + ")::text", answer}
		}
		policy := func(name, command, roles string) [3]string {
			return [3]string{command, "SELECT polroles::regrole[]::text FROM pg_policy WHERE polname='" + name + "'", roles}
		}
		commands := [][3]string{
			asks("has_table_privilege('public.ai_secret', 'SELECT')", "false"),
			asks("has_table_privilege('public.ai_own', 'SELECT')", "true"),
			asks("has_any_column_privilege('public.ai_secret', 'SELECT')", "false"),
			asks("has_column_privilege('public.ai_secret', 'a', 'SELECT')", "false"),
			asks("has_schema_privilege('ai_priv', 'USAGE')", "false"),
			asks("has_sequence_privilege('public.ai_seq', 'USAGE')", "false"),
			asks("has_function_privilege('public.ai_fn()', 'EXECUTE')", "false"),
			asks("has_server_privilege('ai_server', 'USAGE')", "true"),
			asks("has_foreign_data_wrapper_privilege('ai_fdw', 'USAGE')", "false"),
			asks("has_database_privilege(current_database(), 'CREATE')", "false"),
			asks("pg_has_role('ai_app', 'MEMBER')", "false"),
			asks("pg_has_role('pg_read_all_data', 'USAGE')", "false"),
			asks("row_security_active('public.ai_rls')", "true"),
			{"CREATE USER MAPPING FOR CURRENT_USER SERVER ai_server",
				"SELECT usename::text FROM pg_user_mappings WHERE srvname='ai_server'", "ai_low"},
			{"ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO ai_app",
				"SELECT string_agg(pg_get_userbyid(defaclrole), ',') FROM pg_default_acl", "ai_low"},
			{"ALTER DEFAULT PRIVILEGES FOR ROLE CURRENT_USER GRANT SELECT ON TABLES TO ai_app",
				"SELECT string_agg(pg_get_userbyid(defaclrole), ',') FROM pg_default_acl", "ai_low"},
			{fmt.Sprintf("ALTER DEFAULT PRIVILEGES FOR ROLE %s GRANT SELECT ON TABLES TO ai_low", a.su), "",
				"42501 permission denied to change default privileges"},
			policy("ai_new", "CREATE POLICY ai_new ON public.ai_own TO CURRENT_USER USING (true)", "{ai_low}"),
			policy("ai_new", "CREATE POLICY ai_new ON public.ai_own TO CURRENT_ROLE, SESSION_USER USING (true)", "{ai_low,"+a.su+"}"),
			policy("ai_policy", "ALTER POLICY ai_policy ON public.ai_own TO CURRENT_USER", "{ai_low}"),
			policy("ai_policy", "ALTER POLICY ai_policy ON public.ai_own TO CURRENT_ROLE", "{ai_low}"),
		}
		actionReports(a)
		want := actionCommands(a, commands)
		a.exec("CREATE FUNCTION public.ai_fire() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN PERFORM public.ar_try(); RETURN OLD; END$$",
			"CREATE TRIGGER t_before BEFORE DELETE ON public.ai_c FOR EACH ROW WHEN (OLD.a=1) EXECUTE FUNCTION public.ai_fire()",
			"CREATE TRIGGER t_after AFTER DELETE ON public.ai_c FOR EACH ROW WHEN (OLD.a=2) EXECUTE FUNCTION public.ai_fire()",
			"DELETE FROM public.ai_p WHERE a=1")
		a.noticed("before", want...)
		a.exec("DELETE FROM public.ai_p WHERE a=2")
		a.noticed("after", want...)
		// An AFTER trigger of the acting role is outside the action and answers the same.
		a.exec("CREATE OR REPLACE TRIGGER t_after AFTER DELETE ON public.ai_c FOR EACH ROW EXECUTE FUNCTION public.ai_fire()",
			"GRANT DELETE, SELECT ON public.ai_p TO ai_low", "SET ROLE ai_low", "DELETE FROM public.ai_p WHERE a=4", "RESET ROLE")
		a.noticed("same role", want...)
		a.exec("CREATE FUNCTION public.ai_around() RETURNS void SECURITY DEFINER LANGUAGE sql AS 'DELETE FROM public.ai_p WHERE a=3'",
			"ALTER FUNCTION public.ai_around() OWNER TO ai_low", "SELECT public.ai_around()")
		a.noticed("definer around", want...)
		a.exec("DROP TABLE public.ai_c, public.ai_own, public.ai_p, public.ai_rls, public.ai_secret, public.ar_cmd",
			"DROP SERVER ai_server", "DROP FOREIGN DATA WRAPPER ai_fdw", "DROP SCHEMA ai_priv", "DROP SEQUENCE public.ai_seq")
	})
}
