package reference_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// actionReports creates ar_try(), which runs every command of ar_cmd in a block
// of its own that is rolled back again, and reports the refusal or what the
// command's inquiry then answers.
func actionReports(a *actionSession) {
	a.t.Helper()
	a.exec("CREATE TABLE public.ar_cmd(n serial, q text, report text)", "GRANT SELECT ON public.ar_cmd TO public",
		`CREATE FUNCTION public.ar_try() RETURNS void LANGUAGE plpgsql AS $$
		DECLARE c record; r text; d text; h text; BEGIN
			FOR c IN SELECT q, report FROM public.ar_cmd ORDER BY n LOOP
				BEGIN
					EXECUTE c.q; r := 'ok';
					IF c.report <> '' THEN EXECUTE c.report INTO r; END IF;
					RAISE EXCEPTION USING ERRCODE='ZZ001';
				EXCEPTION WHEN SQLSTATE 'ZZ001' THEN NULL; WHEN OTHERS THEN
					GET STACKED DIAGNOSTICS d = PG_EXCEPTION_DETAIL, h = PG_EXCEPTION_HINT;
					IF lower(c.q) NOT LIKE '%copy%' THEN d := ''; h := ''; END IF;
					r := concat_ws(' / ', SQLSTATE||' '||SQLERRM, nullif(d, ''), nullif(h, ''));
				END;
				RAISE NOTICE '%: %', c.q, r;
			END LOOP;
		END$$`)
}

// actionCommands replaces the commands of ar_try and returns its reports.
func actionCommands(a *actionSession, commands [][3]string) (want []string) {
	a.t.Helper()
	a.exec("TRUNCATE public.ar_cmd")
	quote := func(s string) string { return strings.ReplaceAll(s, "'", "''") }
	for _, c := range commands {
		a.exec(fmt.Sprintf("INSERT INTO public.ar_cmd(q, report) VALUES ('%s', '%s')", quote(c[0]), quote(c[1])))
		want = append(want, c[0]+": "+c[2])
	}
	return want
}

func copyRefused(what, role string) string {
	return fmt.Sprintf(`42501 permission denied to %s / Only roles with privileges of the "%s" role may %s.`+
		` / Anyone can COPY to stdout or from stdin. psql's \copy command also works for anyone.`, what, role, what)
}

const notInDefiner = `42501 cannot set parameter "role" within security-definer function`

// A utility command in a trigger of a referential action has the rights of the
// referencing table's owner, who may only reference the superuser's table.
func TestReferenceForeignActionsCommands(t *testing.T) {
	actionSessions(t, []string{"ac_low", "ac_app", "ac_reader", "ac_evil"}, func(a *actionSession) {
		a.exec("CREATE ROLE ac_low", "CREATE ROLE ac_app", "CREATE ROLE ac_reader", "GRANT ALL ON SCHEMA public TO ac_low, ac_app",
			"CREATE TABLE public.ac_p(k text PRIMARY KEY)", "GRANT REFERENCES ON public.ac_p TO ac_low, ac_app", "INSERT INTO public.ac_p VALUES ('d')",
			"CREATE TABLE public.ac_secret(a integer)", "SET ROLE ac_low", "CREATE TABLE public.ac_own(a integer)",
			"INSERT INTO public.ac_own VALUES (1)", "ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO ac_reader",
			"CREATE FUNCTION public.ac_do_reset() RETURNS void LANGUAGE plpgsql AS $$BEGIN RESET ROLE; END$$",
			"CREATE FUNCTION public.ac_reset(a integer) RETURNS integer IMMUTABLE LANGUAGE plpgsql AS $$BEGIN PERFORM public.ac_do_reset(); RETURN a; END$$",
			"RESET ROLE")
		refusedCopy := copyRefused("COPY to or from an external program", "pg_execute_server_program")
		made := func(owner, reader string) [3]string {
			return [3]string{"CREATE TABLE public.ac_made(a integer)",
				"SELECT pg_get_userbyid(relowner)||' '||has_table_privilege('ac_reader', oid, 'SELECT') FROM pg_class WHERE oid='public.ac_made'::regclass",
				owner + " " + reader}
		}
		commands := [][3]string{
			{"CREATE ROLE ac_evil SUPERUSER", "", "42501 permission denied to create role"},
			{"ALTER ROLE ac_low SUPERUSER", "", "42501 permission denied to alter role"},
			{"GRANT ALL ON public.ac_secret TO ac_low", "", "42501 permission denied for table ac_secret"},
			{"DROP TABLE public.ac_secret", "", "42501 must be owner of table ac_secret"},
			made("ac_low", "true"),
			{"ALTER TABLE public.ac_own ADD COLUMN b integer", "", "ok"},
			{"ALTER TABLE public.ac_secret ADD COLUMN b integer", "", "42501 must be owner of table ac_secret"},
			{"COMMENT ON TABLE public.ac_own IS 'x'", "", "ok"},
			{"COMMENT ON TABLE public.ac_secret IS 'x'", "", "42501 must be owner of table ac_secret"},
			{"SET ROLE ac_app", "", notInDefiner},
			{"CREATE INDEX ON public.ac_own (public.ac_reset(a))", "", notInDefiner},
			{"COPY public.ac_secret TO PROGRAM 'cat >/dev/null'", "", refusedCopy},
			{"COPY public.ac_own TO PROGRAM 'cat >/dev/null'", "", refusedCopy},
			{"COPY public.ac_own TO '/tmp/ac_never'", "", copyRefused("COPY to a file", "pg_write_server_files")},
			{"COPY public.ac_own FROM '/tmp/ac_never'", "", copyRefused("COPY from a file", "pg_read_server_files")},
		}
		actionReports(a)

		// The rights are checked before the file and the table in any routine.
		a.exec(`CREATE FUNCTION public.ac_copy_pl() RETURNS void LANGUAGE plpgsql AS $$BEGIN COPY public.ac_own TO PROGRAM 'cat >/dev/null'; END$$`,
			`CREATE FUNCTION public.ac_copy_sql() RETURNS void LANGUAGE sql AS $$COPY public.ac_own TO '/tmp/ac_never'$$`,
			`CREATE FUNCTION public.ac_copy_missing() RETURNS void LANGUAGE plpgsql AS $$BEGIN COPY public.ac_nothing FROM PROGRAM 'true'; END$$`)
		plain := actionCommands(a, [][3]string{
			{"SELECT public.ac_copy_pl()", "", refusedCopy},
			{"SELECT public.ac_copy_sql()", "", copyRefused("COPY to a file", "pg_write_server_files")},
			{"SELECT public.ac_copy_missing()", "", refusedCopy},
		})
		a.exec("SET ROLE ac_low", "SELECT public.ar_try()", "RESET ROLE")
		a.noticed("plain routines", plain...)
		want := actionCommands(a, commands)

		a.exec(`CREATE FUNCTION public.ac_fire() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN
				RAISE NOTICE 'as %', current_user; PERFORM public.ar_try();
				EXECUTE format('CREATE TABLE public.%I(a integer)', 'ac_kept_' || TG_TABLE_NAME);
				RETURN NULL; END$$`)
		made1 := func(table string) {
			a.t.Helper()
			a.is("ac_low true", fmt.Sprintf(`SELECT pg_get_userbyid(relowner)||' '||has_table_privilege('ac_reader', oid, 'SELECT')
				FROM pg_class WHERE oid='public.ac_kept_%s'::regclass`, table))
			a.exec("DROP TABLE public.ac_kept_" + table)
		}
		after := func() {
			a.t.Helper()
			a.is("@su @su none 0", `SELECT concat_ws(' ', current_user, session_user, current_setting('role'),
				(SELECT count(*) FROM pg_roles WHERE rolname='ac_evil' OR rolname='ac_low' AND rolsuper))`)
		}
		low := append([]string{"as ac_low"}, want...)
		child := func(name, clause, event string) {
			a.t.Helper()
			a.exec("INSERT INTO public.ac_p VALUES ('"+name+"')", "SET ROLE ac_low",
				fmt.Sprintf("CREATE TABLE public.%s(k text DEFAULT 'd' REFERENCES public.ac_p %s)", name, clause),
				fmt.Sprintf("CREATE TRIGGER t AFTER %s ON public.%s FOR EACH ROW EXECUTE FUNCTION public.ac_fire()", event, name),
				"RESET ROLE", "INSERT INTO public."+name+" VALUES ('"+name+"')")
		}
		for _, x := range []struct {
			name, clause, event string
			prepared            bool
		}{
			{"dc", "ON DELETE CASCADE", "DELETE", false},
			{"dn", "ON DELETE SET NULL", "UPDATE", true},
			{"dd", "ON DELETE SET DEFAULT", "UPDATE", false},
			{"uc", "ON UPDATE CASCADE", "UPDATE", true},
			{"un", "ON UPDATE SET NULL", "UPDATE", false},
			{"ud", "ON UPDATE SET DEFAULT", "UPDATE", true},
		} {
			child(x.name, x.clause, x.event)
			q := "DELETE FROM public.ac_p WHERE k='" + x.name + "'"
			if x.clause[3] == 'U' {
				q = "UPDATE public.ac_p SET k=k||'n' WHERE k='" + x.name + "'"
			}
			if x.prepared {
				if err := a.prepared(q); err != nil {
					a.t.Errorf("%s: %v", q, err)
				}
			} else {
				a.exec(q)
			}
			a.noticed(x.clause, low...)
			made1(x.name)
			after()
			a.exec("DROP TABLE public." + x.name)
		}

		// A deferrable key, checked at COMMIT, and a block that catches an error.
		child("deferred", "ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED", "DELETE")
		a.exec("BEGIN", "DELETE FROM public.ac_p WHERE k='deferred'", "COMMIT")
		a.noticed("deferrable key", low...)
		made1("deferred")
		a.exec("DROP TABLE public.deferred")
		child("caught", "ON DELETE CASCADE", "DELETE")
		a.exec(`DO $$BEGIN
			BEGIN DELETE FROM public.ac_p WHERE k='caught'; RAISE EXCEPTION USING ERRCODE='ZZ001'; EXCEPTION WHEN SQLSTATE 'ZZ001' THEN NULL; END;
			IF current_user <> session_user THEN RAISE EXCEPTION 'as %', current_user; END IF;
			CREATE ROLE ac_evil; DROP ROLE ac_evil; END$$`)
		a.noticed("exception block", low...)
		after()
		a.exec("DROP TABLE public.caught")

		// Nested actions: the trigger of the last table has its owner's rights.
		a.exec("INSERT INTO public.ac_p VALUES ('nested')", "SET ROLE ac_app",
			"CREATE TABLE public.mid(k text PRIMARY KEY REFERENCES public.ac_p ON DELETE CASCADE)", "GRANT REFERENCES ON public.mid TO ac_low",
			"RESET ROLE", "SET ROLE ac_low", "CREATE TABLE public.leaf(k text REFERENCES public.mid ON DELETE CASCADE)",
			"CREATE TRIGGER t AFTER DELETE ON public.leaf FOR EACH ROW EXECUTE FUNCTION public.ac_fire()", "RESET ROLE",
			"INSERT INTO public.mid VALUES ('nested')", "INSERT INTO public.leaf VALUES ('nested')", "DELETE FROM public.ac_p WHERE k='nested'")
		a.noticed("nested", low...)
		made1("leaf")
		after()
		a.exec("DROP TABLE public.leaf, public.mid")

		// A definer function in the trigger has its own owner's rights.
		a.exec("CREATE FUNCTION public.ac_definer() RETURNS void SECURITY DEFINER LANGUAGE sql AS 'SELECT public.ar_try()'",
			"ALTER FUNCTION public.ac_definer() OWNER TO ac_app",
			"CREATE FUNCTION public.ac_call() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN PERFORM public.ac_definer(); RETURN NULL; END$$")
		child("definer", "ON DELETE CASCADE", "DELETE")
		a.exec("CREATE OR REPLACE TRIGGER t AFTER DELETE ON public.definer FOR EACH ROW EXECUTE FUNCTION public.ac_call()",
			"DELETE FROM public.ac_p WHERE k='definer'")
		app := slices.Clone(want)
		for i, c := range commands {
			switch {
			case c[0] == "CREATE TABLE public.ac_made(a integer)":
				app[i] = c[0] + ": ac_app false"
			case strings.Contains(c[0], "public.ac_own ADD"), strings.Contains(c[0], "TABLE public.ac_own IS"), strings.HasPrefix(c[0], "CREATE INDEX"):
				app[i] = c[0] + ": 42501 must be owner of table ac_own"
			}
		}
		a.noticed("definer", app...)
		after()
		a.exec("DROP TABLE public.definer, public.ac_p, public.ac_own, public.ac_secret, public.ar_cmd",
			"ALTER DEFAULT PRIVILEGES FOR ROLE ac_low REVOKE SELECT ON TABLES FROM ac_reader")
	})
}
