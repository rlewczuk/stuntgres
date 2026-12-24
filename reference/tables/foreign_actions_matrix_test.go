package reference_test

import (
	"fmt"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

// A referential action evaluates every expression of the referencing table as
// that table's owner, whatever the statement on the referenced table has
// captured. The matrix crosses the actions, the places that hold an expression,
// catalog-dependent expressions, the isolation levels, the forms of the
// statement and its user: the owner, or a superuser for whom each expression
// has another value.
func TestReferenceForeignActionsMatrix(t *testing.T) {
	fixture.RoleReferenceCleanup(t, []string{"fm_own"})
	p := fixture.NewScenario(t)
	expressions := []struct{ name, sql, want string }{
		{"regclass", "(lower('FF')::regclass = 'fm_own.ff'::regclass)::text", "true"},
		{"regclass_text", "'fm_own.ff'::regclass::text", "ff"},
		{"regproc", "(lower('FN')::regproc::oid = 'fm_own.fn'::regproc::oid)::text", "true"},
		{"regtype", "(lower('TY')::regtype = 'fm_own.ty'::regtype)::text", "true"},
		{"format_type", "format_type('fm_own.ty'::regtype::oid, NULL)", "ty"},
		{"visible", "pg_table_is_visible('fm_own.ff'::regclass)::text", "true"},
		{"current_user", "current_user::text", "fm_own"},
	}
	actions := []struct{ name, clause, statement, key string }{
		{"delete_cascade", "ON DELETE CASCADE", "DELETE FROM public.fm_top WHERE k='%s'", "gone"},
		{"delete_null", "ON DELETE SET NULL", "DELETE FROM public.fm_top WHERE k='%s'", "NULL"},
		{"delete_default", "ON DELETE SET DEFAULT", "DELETE FROM public.fm_top WHERE k='%s'", "dflt"},
		{"update_cascade", "ON UPDATE CASCADE", "UPDATE public.fm_top SET k=k||'n' WHERE k='%s'", ""},
	}
	places := []string{"check", "when", "body", "default", "generated", "index", "predicate", "policy", "domain"}
	isolations := []string{"READ COMMITTED", "REPEATABLE READ", "SERIALIZABLE"}
	users := []struct{ name, enter string }{{"owner", "SET LOCAL ROLE fm_own"}, {"other", "SET LOCAL ROLE NONE"}}
	captured := `%s AND lower('FM_TOP')::regclass::text='fm_top' AND pg_table_is_visible(lower('FM_TOP')::regclass)
		AND lower('INT4')::regtype::text='integer' AND format_type(23, NULL)='integer'`
	forms := []struct{ name, format string }{
		{"plain", "%s"},
		{"captured", captured},
		{"block", "DO $$BEGIN %s; END$$"},
		{"captured_block", "DO $$BEGIN " + captured + "; END$$"},
	}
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
			exec("CREATE ROLE fm_own", "CREATE SCHEMA fm_own AUTHORIZATION fm_own", "GRANT ALL ON SCHEMA public TO fm_own",
				"CREATE TABLE public.fm_top(k text PRIMARY KEY)", "GRANT ALL ON public.fm_top TO fm_own",
				"INSERT INTO public.fm_top VALUES ('dflt'), ('true'), ('ff'), ('ty'), ('fm_own')",
				"CREATE TABLE public.fm_log(child text, id integer, v text)", "GRANT ALL ON public.fm_log TO fm_own")
			for _, schema := range []string{"public", "fm_own"} {
				exec("CREATE TABLE "+schema+".ff(a integer)", "CREATE FUNCTION "+schema+".fn() RETURNS integer LANGUAGE sql AS 'SELECT 1'",
					"CREATE TYPE "+schema+".ty AS (a integer)")
			}
			for _, x := range expressions {
				exec(fmt.Sprintf("CREATE FUNCTION public.fm_value_%s(text) RETURNS text IMMUTABLE LANGUAGE sql AS $$SELECT %s$$", x.name, x.sql),
					fmt.Sprintf(`CREATE FUNCTION public.fm_must_%s(text) RETURNS boolean IMMUTABLE LANGUAGE plpgsql AS $$
						DECLARE v text := %s; BEGIN IF v IS DISTINCT FROM '%s' THEN RAISE EXCEPTION 'value %%', v; END IF; RETURN true; END$$`, x.name, x.sql, x.want),
					fmt.Sprintf(`CREATE FUNCTION public.fm_body_%s() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN
						INSERT INTO public.fm_log VALUES (tg_table_name, OLD.id, tg_when||' '||%s);
						IF TG_OP = 'DELETE' THEN RETURN OLD; END IF; RETURN NEW; END$$`, x.name, x.sql))
			}
			exec(`CREATE FUNCTION public.fm_fired() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN
				INSERT INTO public.fm_log VALUES (tg_table_name, OLD.id, tg_when||' fired');
				IF TG_OP = 'DELETE' THEN RETURN OLD; END IF; RETURN NEW; END$$`)
			for _, action := range actions {
				for _, place := range places {
					if place == "default" && action.name != "delete_default" {
						continue
					}
					for _, x := range expressions {
						child := strings.Join([]string{"fm", action.name, place, x.name}, "_")
						typ, value, extra, want := "text", "'dflt'", "", ""
						switch place {
						case "default":
							value = x.sql
							if x.name == "visible" {
								// stuntgres refuses pg_table_is_visible directly in a default.
								value = "public.fm_value_visible('')"
							}
						case "generated":
							extra = fmt.Sprintf(", g text GENERATED ALWAYS AS (public.fm_value_%s(k)) STORED", x.name)
							want = " " + x.want
						case "domain":
							typ = "public.d_" + child
							exec("SET ROLE fm_own", "CREATE DOMAIN "+typ+" AS text", "RESET ROLE")
						}
						exec("SET ROLE fm_own", fmt.Sprintf("CREATE TABLE public.%s(id integer, k %s DEFAULT %s REFERENCES public.fm_top %s%s)", child, typ, value, action.clause, extra))
						switch place {
						case "index":
							exec(fmt.Sprintf("CREATE INDEX ON public.%s (public.fm_must_%s(k))", child, x.name))
						case "predicate":
							exec(fmt.Sprintf("CREATE INDEX ON public.%s (id) WHERE public.fm_must_%s(k)", child, x.name))
						}
						rows := fmt.Sprintf("'%s_'||i FROM generate_series(0, %d) i", child, len(isolations)*len(forms)*len(users)-1)
						exec("INSERT INTO public.fm_top SELECT "+rows, "INSERT INTO public."+child+"(id, k) SELECT i, "+rows)
						holds := fmt.Sprintf("%s = '%s'", x.sql, x.want)
						switch place {
						case "check":
							exec(fmt.Sprintf("ALTER TABLE public.%s ADD CHECK (%s) NOT VALID", child, holds))
						case "domain":
							exec(fmt.Sprintf("ALTER DOMAIN %s ADD CHECK (%s) NOT VALID", typ, holds))
						case "policy":
							exec("ALTER TABLE public."+child+" ENABLE ROW LEVEL SECURITY", "ALTER TABLE public."+child+" FORCE ROW LEVEL SECURITY",
								fmt.Sprintf("CREATE POLICY fm ON public.%s USING (NOT (%s)) WITH CHECK (NOT (%s))", child, holds, holds))
						case "when", "body":
							function, when := "fm_body_"+x.name, ""
							if place == "when" {
								function, when = "fm_fired", "WHEN ("+holds+")"
							}
							for _, timing := range []string{"BEFORE", "AFTER"} {
								exec(fmt.Sprintf("CREATE TRIGGER fm_%s %s UPDATE OR DELETE ON public.%s FOR EACH ROW %s EXECUTE FUNCTION public.%s()", timing, timing, child, when, function))
							}
							logged := x.want
							if place == "when" {
								logged = "fired"
							}
							want = " AFTER " + logged + " BEFORE " + logged
						}
						exec("RESET ROLE")
						id := -1
						for _, isolation := range isolations {
							for _, form := range forms {
								for _, user := range users {
									id++
									key := fmt.Sprintf("%s_%d", child, id)
									expected := action.key
									if place == "default" {
										expected = x.want
									} else if expected == "" {
										expected = key + "n"
									}
									if place != "generated" || expected != "gone" {
										expected += want
									}
									columns := "coalesce(k, 'NULL')"
									if place == "generated" {
										columns += "||' '||g"
									}
									var got string
									exec("BEGIN ISOLATION LEVEL "+isolation, user.enter)
									if _, err := c.ExecContext(p.Ctx, fmt.Sprintf(form.format, fmt.Sprintf(action.statement, key))); err != nil {
										got = err.Error()
										exec("ROLLBACK")
									} else {
										exec("COMMIT")
										query := fmt.Sprintf(`SELECT concat_ws(' ', coalesce((SELECT %s FROM public.%s WHERE id=%d), 'gone'),
											(SELECT string_agg(v, ' ' ORDER BY v) FROM public.fm_log WHERE child='%s' AND id=%d))`, columns, child, id, child, id)
										if err := c.QueryRowContext(p.Ctx, query).Scan(&got); err != nil {
											t.Fatalf("%s: %+v", query, fixture.ExtractDiagnostic(t, err))
										}
									}
									if got != expected {
										t.Errorf("CELL %s/%s/%s/%s/%s/%s: got %s, want %s", action.name, place, x.name, strings.ReplaceAll(isolation, " ", "_"), form.name, user.name, got, expected)
									}
								}
							}
						}
						exec("DROP TABLE public."+child, "TRUNCATE public.fm_log", "DELETE FROM public.fm_top WHERE k LIKE '"+child+"%'")
						if place == "domain" {
							exec("DROP DOMAIN " + typ)
						}
					}
				}
			}
			exec("DROP SCHEMA fm_own CASCADE")
		})
	}
}
