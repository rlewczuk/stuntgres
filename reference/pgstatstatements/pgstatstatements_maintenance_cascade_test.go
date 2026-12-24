package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

// The statements of a referential action's trigger inside maintenance work are
// counted for the owner of the referencing table.
func TestReferencePgStatStatementsMaintenanceCascadeUser(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"pm_owner", "pm_other"})
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			for _, q := range []string{
				"CREATE EXTENSION IF NOT EXISTS pg_stat_statements", "SET pg_stat_statements.track='all'",
				"CREATE ROLE pm_owner", "CREATE ROLE pm_other", "GRANT ALL ON SCHEMA public TO pm_owner, pm_other",
				"SET ROLE pm_owner",
				"CREATE TABLE public.pm_top(a integer PRIMARY KEY)", "INSERT INTO public.pm_top VALUES (1)",
				"GRANT REFERENCES ON public.pm_top TO pm_other",
				"CREATE TABLE public.pm_mark(a integer)", "GRANT SELECT ON public.pm_mark TO pm_other",
				"CREATE TABLE public.pm_own(a integer)", "INSERT INTO public.pm_own VALUES (1)",
				"CREATE FUNCTION public.pm_body(v integer) RETURNS integer LANGUAGE plpgsql AS $$BEGIN RETURN v; END$$",
				"CREATE FUNCTION public.pm_key(v integer) RETURNS integer IMMUTABLE LANGUAGE plpgsql AS $$BEGIN RETURN public.pm_body(v); END$$",
				"CREATE INDEX pm_i ON public.pm_own(public.pm_key(a))",
				"CREATE OR REPLACE FUNCTION public.pm_body(v integer) RETURNS integer LANGUAGE plpgsql AS $$BEGIN DELETE FROM public.pm_top WHERE a=1; RETURN v; END$$",
				"RESET ROLE", "SET ROLE pm_other",
				"CREATE TABLE public.pm_leaf(a integer REFERENCES public.pm_top ON DELETE CASCADE)",
				"CREATE FUNCTION public.pm_fire() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN PERFORM a AS pm_in_trigger FROM public.pm_mark; RETURN NULL; END$$",
				"CREATE TRIGGER pm_after AFTER DELETE ON public.pm_leaf FOR EACH ROW EXECUTE FUNCTION public.pm_fire()",
				"RESET ROLE", "INSERT INTO public.pm_leaf VALUES (1)",
				"BEGIN", "REINDEX INDEX public.pm_i", "COMMIT",
			} {
				if _, err := c.ExecContext(p.Ctx, q); err != nil {
					t.Fatalf("%s: %+v", q, fixture.ExtractDiagnostic(t, err))
				}
			}
			var got string
			q := `SELECT coalesce(string_agg(DISTINCT r.rolname::text, ','), '') FROM pg_stat_statements s JOIN pg_roles r ON r.oid=s.userid
				WHERE s.query LIKE 'SELECT a AS pm_in_trigger%' AND s.dbid=(SELECT oid FROM pg_database WHERE datname=current_database())`
			if err := c.QueryRowContext(p.Ctx, q).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != "pm_other" {
				t.Errorf("trigger statement counted for %q, want pm_other", got)
			}
		})
	}
}
