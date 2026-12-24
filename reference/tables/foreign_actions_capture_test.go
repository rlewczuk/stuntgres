package reference_test

import (
	"fmt"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

// Each referential action evaluates its SET DEFAULT with the search path of the
// referencing table's owner. The action of one owner leaves neither its path nor
// its spellings to the next one; settings that its triggers change do stay.
func TestReferenceForeignActionsOwnerPath(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"fp_first", "fp_second"})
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
			row := func(relation string) string {
				t.Helper()
				var got string
				if err := c.QueryRowContext(p.Ctx, "SELECT concat_ws(' ', proc, prc, op, conf, class, day) FROM public."+relation).Scan(&got); err != nil {
					t.Fatalf("%s: %v", relation, err)
				}
				return got
			}
			exec("CREATE ROLE fp_first", "CREATE ROLE fp_second", "CREATE SCHEMA fp_first AUTHORIZATION fp_first",
				"GRANT ALL ON SCHEMA public TO fp_first, fp_second",
				"CREATE TABLE public.fp_top(k text PRIMARY KEY)", "GRANT REFERENCES ON public.fp_top TO fp_first, fp_second")
			for _, schema := range []string{"public", "fp_first"} {
				exec("CREATE FUNCTION "+schema+".fp() RETURNS integer LANGUAGE sql AS 'SELECT 1'",
					"CREATE OPERATOR "+schema+".=== (LEFTARG=integer, RIGHTARG=integer, FUNCTION=int4eq)",
					"CREATE TEXT SEARCH CONFIGURATION "+schema+".fp (COPY=pg_catalog.simple)",
					"CREATE TABLE "+schema+".fp(a integer)")
			}
			column := func(name, value string) string {
				return fmt.Sprintf("%s text DEFAULT %s REFERENCES public.fp_top ON DELETE SET DEFAULT", name, value)
			}
			for _, owner := range []string{"fp_first", "fp_second"} {
				exec("SET ROLE "+owner, "CREATE TABLE public."+owner+"("+strings.Join([]string{
					column("proc", "('public.fp'::regproc)::text"),
					column("prc", "('public.fp()'::regprocedure)::text"),
					column("op", "('public.===(integer,integer)'::regoperator)::text"),
					column("conf", "('public.fp'::regconfig)::text"),
					column("class", "('public.fp'::regclass)::text"),
					column("day", "to_char(lower('01/02/2024')::date, 'YYYY-MM-DD')"),
				}, ", ")+")", "RESET ROLE")
			}
			exec("CREATE FUNCTION public.fp_fire() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN SET LOCAL DateStyle = 'ISO, DMY'; RETURN NEW; END$$",
				"CREATE TRIGGER fp_before BEFORE UPDATE ON public.fp_first FOR EACH ROW EXECUTE FUNCTION public.fp_fire()",
				`INSERT INTO public.fp_top VALUES ('fp'), ('fp()'), ('===(integer,integer)'),
				('public.fp'), ('public.fp()'), ('public.===(integer,integer)'), ('2024-01-02'), ('2024-02-01')`,
				"SET DateStyle = 'ISO, MDY'")
			for i, isolation := range []string{"READ COMMITTED", "REPEATABLE READ", "SERIALIZABLE", "READ COMMITTED", "REPEATABLE READ", "SERIALIZABLE"} {
				// The trigger's SET also drops the spellings kept so far: run without it first.
				name, trigger, day := isolation, "DISABLE", "2024-01-02"
				if i >= 3 {
					name, trigger, day = isolation+" SET", "ENABLE", "2024-02-01"
				}
				t.Run(name, func(t *testing.T) {
					exec("ALTER TABLE public.fp_first "+trigger+" TRIGGER fp_before", "TRUNCATE public.fp_first, public.fp_second", "INSERT INTO public.fp_top VALUES ('gone')",
						"INSERT INTO public.fp_first VALUES ('gone','gone','gone','gone','gone','gone')",
						"INSERT INTO public.fp_second VALUES ('gone','gone','gone','gone','gone','gone')",
						"BEGIN ISOLATION LEVEL "+isolation, "DELETE FROM public.fp_top WHERE k='gone'", "COMMIT")
					if got := row("fp_first"); got != "public.fp public.fp() public.===(integer,integer) public.fp public.fp "+day {
						t.Errorf("first owner's row %s", got)
					}
					if got := row("fp_second"); got != "fp fp() ===(integer,integer) fp fp "+day {
						t.Errorf("second owner's row %s", got)
					}
				})
			}
			exec("DROP SCHEMA fp_first CASCADE")
		})
	}
}

// The action resolves the run-time casts of its defaults as the referencing
// table's owner, also when the statement itself has resolved such casts, and the
// statement keeps its own resolution.
func TestReferenceForeignActionsRuntimeCasts(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"fc_first", "fc_second"})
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
			exec("CREATE ROLE fc_first", "CREATE ROLE fc_second", "CREATE SCHEMA fc_first AUTHORIZATION fc_first",
				"GRANT ALL ON SCHEMA public TO fc_first, fc_second", "GRANT USAGE ON SCHEMA fc_first TO fc_second",
				"CREATE TABLE public.fc_top(k text PRIMARY KEY)", "GRANT REFERENCES ON public.fc_top TO fc_first, fc_second",
				"INSERT INTO public.fc_top VALUES ('fc'), ('fc()'), ('public.fc'), ('public.fc()'), ('true'), ('false')")
			for _, schema := range []string{"public", "fc_first"} {
				exec("CREATE TABLE "+schema+".fc(a integer)", "CREATE FUNCTION "+schema+".fc() RETURNS integer LANGUAGE sql AS 'SELECT 1'")
			}
			for _, owner := range []string{"fc_first", "fc_second"} {
				exec("SET ROLE " + owner)
				column := func(name, value string) string {
					return fmt.Sprintf("%s text DEFAULT %s REFERENCES public.fc_top ON DELETE SET DEFAULT", name, value)
				}
				exec("CREATE TABLE public."+owner+"("+strings.Join([]string{
					column("class", "lower('FC')::regclass::text"),
					column("proc", "lower('FC')::regproc::text"),
					column("prc", "lower('FC()')::regprocedure::text"),
					column("own", "(lower('FC')::regclass = 'fc_first.fc'::regclass)::text"),
				}, ", ")+")", "RESET ROLE")
			}
			for _, isolation := range []string{"READ COMMITTED", "REPEATABLE READ", "SERIALIZABLE"} {
				t.Run(isolation, func(t *testing.T) {
					exec("TRUNCATE public.fc_first, public.fc_second", "INSERT INTO public.fc_top VALUES ('gone')",
						"INSERT INTO public.fc_first VALUES ('gone','gone','gone','gone')",
						"INSERT INTO public.fc_second VALUES ('gone','gone','gone','gone')",
						"BEGIN ISOLATION LEVEL "+isolation)
					scan := func(want, query string) {
						t.Helper()
						var got string
						if err := c.QueryRowContext(p.Ctx, query).Scan(&got); err != nil {
							t.Fatalf("%s: %+v", query, fixture.ExtractDiagnostic(t, err))
						}
						if got != want {
							t.Errorf("%s\n got %q\nwant %q", query, got, want)
						}
					}
					scan("fc true", `DELETE FROM public.fc_top WHERE k='gone' AND lower('FC_TOP')::regclass IS NOT NULL
						AND lower('FC')::regproc IS NOT NULL AND lower('FC()')::regprocedure IS NOT NULL
						RETURNING concat_ws(' ', lower('FC')::regclass::text, (lower('FC')::regclass = 'public.fc'::regclass)::text)`)
					exec("COMMIT")
					scan("fc fc fc() true", "SELECT concat_ws(' ', class, proc, prc, own) FROM public.fc_first")
					scan("fc fc fc() false", "SELECT concat_ws(' ', class, proc, prc, own) FROM public.fc_second")
				})
			}
			exec("DROP SCHEMA fc_first CASCADE")
		})
	}
}

// Neither a default nor a CHECK of the referencing table gets the rights of the
// statement's user, and after the error is caught or rolled back the statement
// and the transaction resolve names as before.
func TestReferenceForeignActionsOwnerRights(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"fr_own"})
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			var notices []fixture.Diagnostic
			_, c, _ := fixture.NoticeReferencePool(t, p, b.PG, &notices)
			exec := func(queries ...string) {
				t.Helper()
				for _, q := range queries {
					if _, err := c.ExecContext(p.Ctx, q); err != nil {
						t.Fatalf("%s: %+v", q, err)
					}
				}
			}
			scan := func(want, query string) {
				t.Helper()
				var got string
				if err := c.QueryRowContext(p.Ctx, query).Scan(&got); err != nil {
					t.Fatalf("%s: %+v", query, err)
				}
				if got != want {
					t.Errorf("%s\n got %q\nwant %q", query, got, want)
				}
			}
			exec("CREATE ROLE fr_own", "CREATE SCHEMA fr_own AUTHORIZATION fr_own", "GRANT ALL ON SCHEMA public TO fr_own",
				"CREATE SCHEMA fr_secret", "CREATE TABLE fr_secret.t(a integer)", "CREATE TABLE public.fr(a integer)", "CREATE TABLE fr_own.fr(a integer)",
				"CREATE TABLE public.fr_top(k text PRIMARY KEY)", "GRANT ALL ON public.fr_top TO fr_own",
				"INSERT INTO public.fr_top VALUES ('default'), ('check'), ('good'), ('fr_secret.t')", "SET ROLE fr_own",
				"CREATE TABLE public.fr_default(k text DEFAULT lower('FR_SECRET.T')::regclass::text REFERENCES public.fr_top ON DELETE SET DEFAULT)",
				"CREATE TABLE public.fr_check(k text REFERENCES public.fr_top ON DELETE SET NULL, t text, CHECK (lower(t)::regclass IS NOT NULL))",
				"RESET ROLE", "INSERT INTO public.fr_default VALUES ('default')", "INSERT INTO public.fr_check VALUES ('check', 'FR_SECRET.T'), ('good', 'FR')")
			for _, isolation := range []string{"READ COMMITTED", "REPEATABLE READ", "SERIALIZABLE"} {
				t.Run(isolation, func(t *testing.T) {
					exec("BEGIN ISOLATION LEVEL " + isolation)
					for _, key := range []string{"default", "check"} {
						statement := "DELETE FROM public.fr_top WHERE k='" + key + "' AND lower('FR')::regclass::text='fr' AND pg_table_is_visible(lower('FR')::regclass)"
						exec("SAVEPOINT a")
						_, err := c.ExecContext(p.Ctx, statement)
						if err == nil {
							t.Fatalf("%s succeeded", statement)
						}
						if d := fixture.ExtractDiagnostic(t, err); d.Code != "42501" || d.Message != "permission denied for schema fr_secret" {
							t.Errorf("%s: %+v", statement, d)
						}
						exec("ROLLBACK TO a", `DO $$BEGIN
							BEGIN `+statement+`; RAISE EXCEPTION 'succeeded'; EXCEPTION WHEN insufficient_privilege THEN NULL; END;
							IF lower('FR')::regclass <> 'public.fr'::regclass OR 'public.fr'::regclass::text <> 'fr' OR NOT pg_table_is_visible('public.fr'::regclass)
								OR lower('FR_SECRET.T')::regclass::text <> 'fr_secret.t' THEN RAISE EXCEPTION 'names after the caught error'; END IF; END$$`)
						scan("true fr true", "SELECT concat_ws(' ', (lower('FR')::regclass = 'public.fr'::regclass)::text, 'public.fr'::regclass::text, pg_table_is_visible('public.fr'::regclass)::text)")
					}
					scan("fr true true", `DELETE FROM public.fr_top WHERE k='good' AND lower('FR_SECRET.T')::regclass IS NOT NULL
						RETURNING concat_ws(' ', lower('PUBLIC.FR')::regclass::text, pg_table_is_visible('public.fr'::regclass)::text, (current_user = session_user)::text)`)
					scan("default", "SELECT k FROM public.fr_default")
					scan("check NULL", "SELECT string_agg(coalesce(k, 'NULL'), ' ' ORDER BY k) FROM public.fr_check")
					exec("ROLLBACK")
				})
			}
			exec("DROP SCHEMA fr_own CASCADE", "DROP SCHEMA fr_secret CASCADE")
		})
	}
}
