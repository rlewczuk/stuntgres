package reference_test

import (
	"fmt"
	"reflect"
	"testing"

	"stuntgres/reference/fixture"
)

// The owner of a referencing table may give a schema to a role that it can SET
// ROLE to, in a trigger of a superuser's cascade as well as directly.
func TestReferenceForeignActionsRoleCommands(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"fr_owner", "fr_group", "fr_noset", "fr_other"})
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
			commands := []struct{ query, want string }{
				{"CREATE SCHEMA fr_given AUTHORIZATION fr_group CREATE TABLE part(a integer)", "ok"},
				{"CREATE SCHEMA fr_refused AUTHORIZATION fr_noset", `42501 must be able to SET ROLE "fr_noset" `},
				{"CREATE SCHEMA fr_refused AUTHORIZATION fr_other", `42501 must be able to SET ROLE "fr_other" `},
			}
			body, want := "RAISE NOTICE '%', current_user;", []string{"fr_owner"}
			for _, command := range commands {
				body += fmt.Sprintf(" BEGIN %s; RAISE NOTICE 'ok'; EXCEPTION WHEN OTHERS THEN GET STACKED DIAGNOSTICS d = PG_EXCEPTION_DETAIL; RAISE NOTICE '%% %% %%', SQLSTATE, SQLERRM, d; END;", command.query)
				want = append(want, command.want)
			}
			var database string
			if err := c.QueryRowContext(p.Ctx, "SELECT quote_ident(current_database())").Scan(&database); err != nil {
				t.Fatal(err)
			}
			exec("CREATE ROLE fr_owner", "CREATE ROLE fr_group", "CREATE ROLE fr_noset", "CREATE ROLE fr_other",
				"GRANT fr_group TO fr_owner WITH INHERIT FALSE", "GRANT fr_noset TO fr_owner WITH SET FALSE",
				"GRANT CREATE ON DATABASE "+database+" TO fr_owner", "GRANT ALL ON SCHEMA public TO fr_owner",
				"CREATE TABLE public.fr_top(a integer PRIMARY KEY)", "INSERT INTO public.fr_top VALUES (1)", "GRANT REFERENCES ON public.fr_top TO fr_owner",
				"SET ROLE fr_owner", "CREATE TABLE public.fr_leaf(a integer REFERENCES public.fr_top ON DELETE CASCADE)", "INSERT INTO public.fr_leaf VALUES (1)",
				"CREATE FUNCTION public.fr_fire() RETURNS trigger LANGUAGE plpgsql AS $$DECLARE d text; BEGIN "+body+" RETURN NULL; END$$",
				"CREATE TRIGGER fr_after AFTER DELETE ON public.fr_leaf FOR EACH ROW EXECUTE FUNCTION public.fr_fire()", "RESET ROLE")
			check := func(name string, queries ...string) {
				t.Helper()
				notices = nil
				exec(queries...)
				var got []string
				for _, n := range notices {
					got = append(got, n.Message)
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("%s\n got %q\nwant %q", name, got, want)
				}
				var owners string
				if err := c.QueryRowContext(p.Ctx, `SELECT concat_ws(' ', pg_get_userbyid(nspowner), (SELECT pg_get_userbyid(relowner) FROM pg_class WHERE relnamespace=n.oid AND relname='part')) FROM pg_namespace n WHERE nspname='fr_given'`).Scan(&owners); err != nil || owners != "fr_group fr_group" {
					t.Errorf("%s: owners %q, %v", name, owners, err)
				}
				exec("DROP SCHEMA fr_given CASCADE")
			}
			check("cascade", "DELETE FROM public.fr_top")
			check("direct", "SET ROLE fr_owner", "DO $$DECLARE d text; BEGIN "+body+" END$$", "RESET ROLE")
			exec("REVOKE CREATE ON DATABASE " + database + " FROM fr_owner")
		})
	}
}
