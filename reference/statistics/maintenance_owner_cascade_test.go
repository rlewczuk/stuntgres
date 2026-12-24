package reference_test

import "testing"

// A trigger that a referential action fires inside the environment runs as the
// owner of the referencing table, who may only reference the owner's table and
// may not change the role.
func TestReferenceMaintenanceOwnerCascade(t *testing.T) {
	for _, command := range []struct{ name, query string }{
		{"create_index", "CREATE INDEX mo_n ON public.mo_own(public.mo_key(a))"},
		{"create_index_concurrently", "CREATE INDEX CONCURRENTLY mo_n ON public.mo_own(public.mo_key(a))"},
		{"reindex", "REINDEX INDEX public.mo_i"},
		{"reindex_concurrently", "REINDEX INDEX CONCURRENTLY public.mo_i"},
		{"cluster", "CLUSTER public.mo_own USING mo_i"},
		{"analyze", "ANALYZE public.mo_own"},
		{"refresh", "REFRESH MATERIALIZED VIEW public.mo_mv"},
		{"refresh_concurrently", "REFRESH MATERIALIZED VIEW CONCURRENTLY public.mo_mv"},
		{"create_materialized_view", "CREATE MATERIALIZED VIEW public.mo_new AS SELECT public.mo_key(a) AS a FROM public.mo_own"},
	} {
		t.Run(command.name, func(t *testing.T) {
			maintenanceScenario(t, func(m maintenanceOwner) {
				m.escapeObjects()
				m.exec("SET ROLE mo_owner", "CREATE UNIQUE INDEX mo_mi ON public.mo_mv(a)",
					"CREATE TABLE public.mo_secret(a integer)", "INSERT INTO public.mo_secret VALUES (1)",
					"CREATE TABLE public.mo_top(a integer PRIMARY KEY)", "INSERT INTO public.mo_top VALUES (1)",
					"GRANT REFERENCES ON public.mo_top TO mo_other", "RESET ROLE", "SET ROLE mo_other",
					"CREATE TABLE public.mo_leaf(a integer REFERENCES public.mo_top ON DELETE CASCADE)",
					`CREATE FUNCTION public.mo_leaf_fire() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN
						RAISE NOTICE 'trigger as %', current_user;
						BEGIN PERFORM a FROM public.mo_secret; RAISE NOTICE 'read'; EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'read: %', SQLERRM; END;
						BEGIN INSERT INTO public.mo_secret VALUES (2); RAISE NOTICE 'wrote'; EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE 'write: %', SQLERRM; END;
						DECLARE q text; BEGIN
							FOREACH q IN ARRAY ARRAY['CREATE ROLE mo_evil SUPERUSER', 'ALTER ROLE mo_other SUPERUSER',
								'GRANT ALL ON public.mo_secret TO mo_other', 'DROP TABLE public.mo_secret', 'RESET ROLE'] LOOP
								BEGIN EXECUTE q; RAISE NOTICE 'did %', q; EXCEPTION WHEN insufficient_privilege THEN RAISE NOTICE '%', SQLERRM; END;
							END LOOP; END;
						RETURN NULL; END$$`,
					"CREATE TRIGGER mo_after AFTER DELETE ON public.mo_leaf FOR EACH ROW WHEN (current_user='mo_other') EXECUTE FUNCTION public.mo_leaf_fire()",
					"RESET ROLE", "INSERT INTO public.mo_leaf VALUES (1)")
				// The owner's own rights are back after the action.
				replace := m.body
				if command.name == "cluster" {
					replace = m.function // stuntgres keeps the keys of an unchanged function
				}
				replace("mo_key", "DELETE FROM public.mo_top WHERE a=1; PERFORM a FROM public.mo_secret; RAISE NOTICE 'after as %', current_user;")
				if command.name == "create_materialized_view" {
					m.exec("SET ROLE mo_owner") // The new view belongs to its creator.
				}
				m.want(command.query, "trigger as mo_other", "read: permission denied for table mo_secret",
					"write: permission denied for table mo_secret", "permission denied to create role", "permission denied to alter role",
					"permission denied for table mo_secret", "must be owner of table mo_secret",
					`cannot set parameter "role" within security-definer function`, "after as mo_owner")
				m.exec("RESET ROLE")
				if got := m.text("SELECT count(*) FROM public.mo_secret"); got != "1" {
					m.Errorf("%s left %s rows in the private table", command.query, got)
				}
			})
		})
	}
}
