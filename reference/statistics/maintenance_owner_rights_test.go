package reference_test

import (
	"fmt"
	"reflect"
	"testing"
)

// maintenanceRights are commands that a trigger of mo_other must not run with
// the rights of the maintained table's owner or of the maintenance command.
var maintenanceRights = []struct{ query, want string }{
	{"CREATE ROLE mo_evil SUPERUSER", "42501 permission denied to create role"},
	{"ALTER ROLE mo_other SUPERUSER", "42501 permission denied to alter role"},
	{"GRANT ALL ON public.mo_secret TO mo_other", "42501 permission denied for table mo_secret"},
	{"COMMENT ON TABLE public.mo_secret IS 'x'", "42501 must be owner of table mo_secret"},
	{"DROP TABLE public.mo_secret", "42501 must be owner of table mo_secret"},
}

// Utility commands in a trigger that a referential action fires inside the
// environment are admitted as the owner of the referencing table. mo_caller may
// only maintain the table, so the maintenance command gives nobody more rights.
func TestReferenceMaintenanceOwnerCascadeRights(t *testing.T) {
	for _, command := range []struct {
		name, query string
		schemaOwner bool // Else mo_caller has MAINTAIN.
	}{
		{"reindex_schema", "REINDEX SCHEMA mo_s", true},
		{"reindex_schema_concurrently", "REINDEX SCHEMA CONCURRENTLY mo_s", true},
		{"reindex_index", "REINDEX INDEX mo_s.mo_i", false},
		{"reindex_index_concurrently", "REINDEX INDEX CONCURRENTLY mo_s.mo_i", false},
		{"reindex_table", "REINDEX TABLE mo_s.mo_own", false},
		{"reindex_table_concurrently", "REINDEX TABLE CONCURRENTLY mo_s.mo_own", false},
		{"analyze", "ANALYZE mo_s.mo_own", false},
		{"cluster", "CLUSTER mo_s.mo_own USING mo_i", false},
		{"vacuum_full", "VACUUM FULL mo_s.mo_own", false},
		{"refresh", "REFRESH MATERIALIZED VIEW mo_s.mo_mv", false},
	} {
		for _, owner := range []string{"superuser", "mo_owner"} {
			t.Run(command.name+"/"+owner, func(t *testing.T) {
				maintenanceScenario(t, func(m maintenanceOwner) {
					session, schemaOwner := m.text("SELECT session_user"), "CURRENT_USER"
					if command.schemaOwner {
						schemaOwner = "mo_caller"
					}
					as := "RESET ROLE"
					if owner == "mo_owner" {
						as = "SET ROLE mo_owner"
					}
					defer func() { // The scenario cleans only public.
						for _, q := range []string{"SET SESSION AUTHORIZATION " + session, "RESET ROLE", "DROP SCHEMA IF EXISTS mo_s CASCADE"} {
							m.c.ExecContext(m.p.Ctx, q)
						}
					}()
					m.exec("CREATE SCHEMA mo_s AUTHORIZATION "+schemaOwner, "GRANT ALL ON SCHEMA mo_s TO mo_owner", "GRANT USAGE ON SCHEMA mo_s TO mo_other, mo_caller", as,
						"CREATE TABLE public.mo_secret(a integer)",
						"CREATE TABLE public.mo_top(a integer PRIMARY KEY)", "INSERT INTO public.mo_top VALUES (1)", "GRANT REFERENCES ON public.mo_top TO mo_other",
						"CREATE FUNCTION public.mo_key_body(v integer) RETURNS integer LANGUAGE plpgsql AS $$BEGIN RETURN v; END$$",
						"CREATE FUNCTION public.mo_key(v integer) RETURNS integer IMMUTABLE LANGUAGE plpgsql AS $$BEGIN RETURN public.mo_key_body(v); END$$",
						"CREATE TABLE mo_s.mo_own(a integer, b integer)", "INSERT INTO mo_s.mo_own VALUES (1,1),(2,2)",
						"CREATE INDEX mo_i ON mo_s.mo_own(public.mo_key(a))",
						"CREATE STATISTICS mo_s.mo_st ON (public.mo_key(a)), b FROM mo_s.mo_own",
						"CREATE MATERIALIZED VIEW mo_s.mo_mv AS SELECT public.mo_key(a) AS a FROM mo_s.mo_own")
					if !command.schemaOwner {
						m.exec("GRANT MAINTAIN ON mo_s.mo_own, mo_s.mo_mv TO mo_caller")
					}
					m.exec("CREATE OR REPLACE FUNCTION public.mo_key_body(v integer) RETURNS integer LANGUAGE plpgsql AS $$BEGIN DELETE FROM public.mo_top WHERE a=1; RETURN v; END$$")
					if command.name == "cluster" || command.name == "vacuum_full" {
						// stuntgres keeps the keys of an unchanged function.
						m.exec("CREATE OR REPLACE FUNCTION public.mo_key(v integer) RETURNS integer IMMUTABLE LANGUAGE plpgsql AS $$BEGIN PERFORM public.mo_key_body(v); RETURN v; END$$")
					}
					body, want := "RAISE NOTICE 'as %', current_user;", []string{"as mo_other"}
					for _, right := range maintenanceRights {
						body += fmt.Sprintf(" BEGIN %s; RAISE NOTICE 'done: %%', $q$%[1]s$q$; EXCEPTION WHEN OTHERS THEN RAISE NOTICE '%% %%', SQLSTATE, SQLERRM; END;", right.query)
						if right.want != want[len(want)-1] { // observe drops repeated notices
							want = append(want, right.want)
						}
					}
					m.exec("RESET ROLE", "SET ROLE mo_other",
						"CREATE TABLE public.mo_leaf(a integer REFERENCES public.mo_top ON DELETE CASCADE)",
						"CREATE FUNCTION public.mo_leaf_fire() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN "+body+" RETURN NULL; END$$",
						"CREATE TRIGGER mo_after AFTER DELETE ON public.mo_leaf FOR EACH ROW EXECUTE FUNCTION public.mo_leaf_fire()",
						"RESET ROLE", "INSERT INTO public.mo_leaf VALUES (1)", "SET SESSION AUTHORIZATION mo_caller")
					if got := m.observe(command.query, false); !reflect.DeepEqual(got, want) {
						m.Errorf("%s\n got %q\nwant %q", command.query, got, want)
					}
					if got := m.text("SELECT concat_ws('|', current_user, session_user)"); got != "mo_caller|mo_caller" {
						m.Errorf("%s left the session as %s", command.query, got)
					}
					m.exec("SET SESSION AUTHORIZATION " + session)
					if got := m.text(`SELECT concat_ws('|', (SELECT count(*) FROM pg_roles WHERE rolname='mo_evil' OR rolname='mo_other' AND rolsuper),
						has_table_privilege('mo_other', 'public.mo_secret', 'SELECT'), obj_description('public.mo_secret'::regclass))`); got != "0|f" {
						m.Errorf("%s left rights %s", command.query, got)
					}
				})
			})
		}
	}
}
