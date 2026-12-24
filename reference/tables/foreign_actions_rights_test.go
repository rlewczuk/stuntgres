package reference_test

import (
	"fmt"
	"reflect"
	"slices"
	"testing"

	"stuntgres/reference/fixture"
)

// Utility commands in a trigger that a referential action fires are admitted as
// the owner of the referencing table, not as the role of the statement. That
// refuses the deleting superuser's rights and allows all of the owner's own.
func TestReferenceForeignActionsTriggerRights(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"ft_other", "ft_third", "ft_reader", "ft_evil"})
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			var notices []fixture.Diagnostic
			_, c, _ := fixture.NoticeReferencePool(t, p, b.PG, &notices)
			exec := func(queries ...string) {
				t.Helper()
				for _, q := range queries {
					if _, err := c.ExecContext(p.Ctx, q); err != nil {
						t.Fatalf("%s: %+v", q, fixture.ExtractDiagnostic(t, err))
					}
				}
			}
			text := func(q string) string {
				t.Helper()
				var got string
				if err := c.QueryRowContext(p.Ctx, q).Scan(&got); err != nil {
					t.Fatalf("%s: %v", q, err)
				}
				return got
			}
			// body runs every command in a block of its own and reports its result.
			body := func(name string, queries ...string) string {
				q := "CREATE FUNCTION public." + name + "() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RAISE NOTICE '" + name + " as %', current_user;"
				for _, command := range queries {
					q += fmt.Sprintf(" BEGIN %s; RAISE NOTICE 'ok'; EXCEPTION WHEN OTHERS THEN RAISE NOTICE '%% %%', SQLSTATE, SQLERRM; END;", command)
				}
				return q + " RETURN NULL; END$$"
			}
			exec("CREATE ROLE ft_other", "CREATE ROLE ft_third", "CREATE ROLE ft_reader", "GRANT ALL ON SCHEMA public TO ft_other, ft_third",
				"CREATE TABLE public.ft_top(a integer PRIMARY KEY)", "INSERT INTO public.ft_top VALUES (1),(2)", "GRANT REFERENCES ON public.ft_top TO ft_other",
				"CREATE TABLE public.ft_secret(a integer)",
				// Rows that only a policy for ft_other shows.
				"CREATE TABLE public.ft_rows(a integer)", "INSERT INTO public.ft_rows VALUES (1),(2),(3)", "GRANT SELECT ON public.ft_rows TO ft_other",
				"ALTER TABLE public.ft_rows ENABLE ROW LEVEL SECURITY", "CREATE POLICY ft_policy ON public.ft_rows TO ft_other USING (a < 3)",
				// The definer function has its owner's rights, also in the action.
				"CREATE FUNCTION public.ft_definer() RETURNS void SECURITY DEFINER LANGUAGE plpgsql AS $$BEGIN RAISE NOTICE 'definer'; GRANT SELECT ON public.ft_secret TO ft_reader; CREATE TABLE public.ft_defined(a integer); END$$",
				"SET ROLE ft_other", "ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO ft_reader",
				"CREATE TABLE public.ft_mid(a integer PRIMARY KEY REFERENCES public.ft_top ON DELETE CASCADE)", "GRANT REFERENCES ON public.ft_mid TO ft_third",
				"CREATE TABLE public.ft_own(a integer)",
				body("ft_mid_fire",
					"CREATE ROLE ft_evil SUPERUSER", "ALTER ROLE ft_other SUPERUSER", "GRANT ALL ON public.ft_secret TO ft_other", "DROP TABLE public.ft_secret",
					"PERFORM public.ft_definer()", "CREATE TABLE public.ft_made(a integer)", "ALTER TABLE public.ft_own ADD COLUMN b integer",
					"GRANT SELECT ON public.ft_own TO ft_third", "RAISE NOTICE 'rows %', (SELECT count(*) FROM public.ft_rows)"),
				"CREATE TRIGGER ft_after AFTER DELETE ON public.ft_mid FOR EACH ROW WHEN (OLD.a=1) EXECUTE FUNCTION public.ft_mid_fire()",
				"RESET ROLE", "SET ROLE ft_third",
				"CREATE TABLE public.ft_leaf(a integer REFERENCES public.ft_mid ON DELETE SET NULL)",
				body("ft_leaf_fire", "DROP TABLE public.ft_own", "DROP TABLE public.ft_secret", "CREATE TABLE public.ft_leaf_made(a integer)"),
				"CREATE TRIGGER ft_after AFTER UPDATE ON public.ft_leaf FOR EACH ROW EXECUTE FUNCTION public.ft_leaf_fire()",
				"RESET ROLE",
				// The statement's own trigger, after the action, acts for the superuser again.
				"CREATE FUNCTION public.ft_top_fire() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN CREATE ROLE ft_evil; DROP ROLE ft_evil; COMMENT ON TABLE public.ft_secret IS 'own'; RETURN NULL; END$$",
				"CREATE TRIGGER zz_after AFTER DELETE ON public.ft_top FOR EACH ROW EXECUTE FUNCTION public.ft_top_fire()",
				"INSERT INTO public.ft_mid VALUES (1),(2)", "INSERT INTO public.ft_leaf VALUES (1)")
			notices = nil
			exec("DELETE FROM public.ft_top WHERE a=1")
			var got []string
			for _, n := range notices {
				got = append(got, n.Message)
			}
			mid := []string{
				"ft_mid_fire as ft_other", "42501 permission denied to create role", "42501 permission denied to alter role",
				"42501 permission denied for table ft_secret", "42501 must be owner of table ft_secret",
				"definer", "ok", "ok", "ok", "ok", "rows 2", "ok",
			}
			leaf := []string{"ft_leaf_fire as ft_third", "42501 must be owner of table ft_own", "42501 must be owner of table ft_secret", "ok"}
			if !reflect.DeepEqual(got, slices.Concat(mid, leaf)) && !reflect.DeepEqual(got, slices.Concat(leaf, mid)) {
				t.Errorf("trigger notices\n got %q\nwant %q\n and %q", got, mid, leaf)
			}
			if got := text("SELECT string_agg(relname||':'||pg_get_userbyid(relowner), ' ' ORDER BY relname) FROM pg_class WHERE relname IN ('ft_made','ft_leaf_made')"); got != "ft_leaf_made:ft_third ft_made:ft_other" {
				t.Errorf("owners %s", got)
			}
			if got := text(`SELECT concat_ws('|', (SELECT count(*) FROM pg_roles WHERE rolname='ft_evil' OR rolname LIKE 'ft\_%' AND rolsuper),
				(SELECT relowner=(SELECT oid FROM pg_roles WHERE rolname=current_user) FROM pg_class WHERE relname='ft_defined'),
				has_table_privilege('ft_other', 'public.ft_secret', 'SELECT'), has_table_privilege('ft_reader', 'public.ft_secret', 'SELECT'),
				has_table_privilege('ft_reader', 'public.ft_made', 'SELECT'), has_table_privilege('ft_reader', 'public.ft_leaf_made', 'SELECT'),
				has_table_privilege('ft_third', 'public.ft_own', 'SELECT'), (SELECT count(*) FROM public.ft_leaf WHERE a IS NULL), obj_description('public.ft_secret'::regclass))`); got != "0|t|f|t|t|f|t|1|own" {
				t.Errorf("rights %s", got)
			}
			// The session acts for itself again.
			exec("CREATE ROLE ft_evil", "DROP TABLE public.ft_secret, public.ft_own",
				"ALTER DEFAULT PRIVILEGES FOR ROLE ft_other REVOKE SELECT ON TABLES FROM ft_reader")
		})
	}
}
