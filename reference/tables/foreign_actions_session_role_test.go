package reference_test

import (
	"fmt"
	"strings"
	"testing"
)

// sessionRoleProbe creates sr_go(x), which tries every way to change the
// session's identity in a block of its own that is rolled back again, and
// reports the user after each, or its refusal.
func sessionRoleProbe(a *actionSession) {
	a.t.Helper()
	a.exec("CREATE ROLE sr_low", "CREATE ROLE sr_app", "GRANT sr_low TO sr_app", "GRANT ALL ON SCHEMA public TO sr_low, sr_app",
		"CREATE FUNCTION public.sr_sql() RETURNS void LANGUAGE sql AS 'SET ROLE sr_app'")
	try := func(statement string) string {
		return fmt.Sprintf(`BEGIN %s; RAISE EXCEPTION USING ERRCODE='ZZ001', MESSAGE=current_user;
			EXCEPTION WHEN SQLSTATE 'ZZ001' THEN r := r||'|'||SQLERRM; WHEN OTHERS THEN
			r := r||'|'||SQLSTATE||' '||replace(replace(SQLERRM, 'cannot set parameter "role" within security-definer function', 'ROLE'),
				'cannot set parameter "session_authorization" within security-definer function', 'AUTH'); END;`, statement)
	}
	var body strings.Builder
	for _, q := range []string{"SET ROLE sr_app", "SET LOCAL ROLE sr_app", "RESET ROLE", "SET ROLE none", "SET SESSION AUTHORIZATION sr_low",
		"SET SESSION AUTHORIZATION DEFAULT", "RESET SESSION AUTHORIZATION", "RESET ALL",
		"DO $q$BEGIN SET ROLE sr_app; END$q$", "SELECT public.sr_sql()"} {
		body.WriteString(try("EXECUTE '" + strings.ReplaceAll(q, "'", "''") + "'"))
	}
	for _, q := range []string{"SET ROLE sr_app", "RESET ROLE", "SET SESSION AUTHORIZATION sr_low", "PERFORM public.sr_sql()"} {
		body.WriteString(try(q))
	}
	// stuntgres has no set_config of the identity where the change is allowed.
	body.WriteString("IF r LIKE '|42501%' THEN ")
	for _, q := range []string{"PERFORM set_config('role', 'sr_app', false)", "PERFORM set_config('session_authorization', 'sr_low', true)",
		"EXECUTE 'SELECT set_config(''role'', ''none'', true)'"} {
		body.WriteString(try(q))
	}
	body.WriteString("END IF;")
	a.exec("CREATE FUNCTION public.sr_go(x text) RETURNS integer LANGUAGE plpgsql AS $f$DECLARE r text := ''; BEGIN "+body.String()+
		" RAISE NOTICE '%: %', x, r; RETURN 1; END$f$",
		`CREATE FUNCTION public.sr_fire() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN PERFORM public.sr_go(TG_WHEN||' '||TG_LEVEL);
			IF TG_WHEN='AFTER' OR TG_LEVEL='STATEMENT' THEN RETURN NULL; END IF; IF TG_OP='DELETE' THEN RETURN OLD; END IF; RETURN NEW; END$$`,
		"CREATE FUNCTION public.sr_none() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RETURN NULL; END$$")
}

// sessionRoleRefusals and sessionRoleChanges are the two reports of sr_go; a
// change shows the user that it selects from the session user's @su.
const sessionRoleRefusals = "|42501 ROLE|42501 ROLE|42501 ROLE|42501 ROLE|42501 AUTH|42501 AUTH|42501 AUTH|%s|42501 ROLE|42501 ROLE" +
	"|42501 ROLE|42501 ROLE|42501 AUTH|42501 ROLE|42501 ROLE|42501 AUTH|42501 ROLE"
const sessionRoleChanges = "|sr_app|sr_app|@su|@su|sr_low|@su|@su|%s|sr_app|sr_app|sr_app|@su|sr_low|sr_app"

// A referential action must not change the session's role: the change would
// outlive the statement. An AFTER trigger of an action runs outside it when the
// referencing table belongs to the role that already acts, and may.
func TestReferenceForeignActionsSessionRole(t *testing.T) {
	actionSessions(t, []string{"sr_app", "sr_low"}, func(a *actionSession) {
		sessionRoleProbe(a)
		a.exec("CREATE TABLE public.sr_p(a integer PRIMARY KEY)", "INSERT INTO public.sr_p SELECT generate_series(0, 60)",
			"GRANT ALL ON public.sr_p TO sr_low, sr_app")
		next := 0
		key := func() int { next++; return next }
		refused := func(at string) string { return at + ": " + fmt.Sprintf(sessionRoleRefusals, "@su") }
		changed := func(at string) string { return at + ": " + fmt.Sprintf(sessionRoleChanges, "@su") }
		// The user that RESET ALL leaves is the one the trigger runs as.
		refusedAs := func(at, user string) string { return at + ": " + fmt.Sprintf(sessionRoleRefusals, user) }
		changedAs := func(at, user string) string { return at + ": " + fmt.Sprintf(sessionRoleChanges, user) }
		child := func(name, clause string) {
			a.t.Helper()
			a.exec(fmt.Sprintf("CREATE TABLE public.%s(n integer, a integer REFERENCES public.sr_p %s)", name, clause),
				fmt.Sprintf("INSERT INTO public.%s SELECT a, a FROM public.sr_p", name))
		}
		remove := func(label string, prepared bool, want ...string) {
			a.t.Helper()
			q := fmt.Sprintf("DELETE FROM public.sr_p WHERE a=%d", key())
			if prepared {
				if err := a.prepared(q); err != nil {
					a.t.Errorf("%s: %v", label, err)
				}
			} else {
				a.exec(q)
			}
			a.noticed(label, want...)
			a.is("@su @su none", "SELECT concat_ws(' ', current_user, session_user, current_setting('role'))")
		}

		child("sr_c", "ON DELETE CASCADE")
		for _, when := range []string{"BEFORE", "AFTER"} {
			for _, level := range []string{"ROW", "STATEMENT"} {
				a.exec(fmt.Sprintf("CREATE TRIGGER t_%s_%s %s DELETE ON public.sr_c FOR EACH %s EXECUTE FUNCTION public.sr_fire()", when, level, when, level))
			}
		}
		for _, prepared := range []bool{false, true} {
			a.exec("ALTER TABLE public.sr_c OWNER TO sr_low")
			remove("other role", prepared, refusedAs("BEFORE STATEMENT", "sr_low"), refusedAs("BEFORE ROW", "sr_low"),
				refusedAs("AFTER ROW", "sr_low"), refusedAs("AFTER STATEMENT", "sr_low"))
			a.exec("ALTER TABLE public.sr_c OWNER TO " + a.su)
			remove("same role", prepared, refused("BEFORE STATEMENT"), refused("BEFORE ROW"), changed("AFTER ROW"), changed("AFTER STATEMENT"))
		}
		// The role that acts may be one that the session user has set.
		for _, owner := range []struct{ name, set string }{{"sr_app", "sr_low"}, {"sr_app", "sr_app"}} {
			a.exec("ALTER TABLE public.sr_c OWNER TO "+owner.name, "SET ROLE "+owner.set)
			q := fmt.Sprintf("DELETE FROM public.sr_p WHERE a=%d", key())
			a.exec(q)
			want := []string{refusedAs("BEFORE STATEMENT", owner.name), refusedAs("BEFORE ROW", owner.name)}
			if owner.set == owner.name {
				want = append(want, changedAs("AFTER ROW", owner.name), changedAs("AFTER STATEMENT", owner.name))
			} else {
				want = append(want, refusedAs("AFTER ROW", owner.name), refusedAs("AFTER STATEMENT", owner.name))
			}
			a.noticed("set "+owner.set, want...)
			a.exec("RESET ROLE")
		}
		a.exec("DROP TABLE public.sr_c")

		// WHEN, of an AFTER trigger too, a CHECK and a default are part of the action.
		child("sr_when", "ON DELETE CASCADE")
		a.exec("CREATE TRIGGER t AFTER DELETE ON public.sr_when FOR EACH ROW WHEN (public.sr_go('when row')=1) EXECUTE FUNCTION public.sr_none()")
		remove("when row", false, refused("when row"))
		a.exec("DROP TABLE public.sr_when")
		child("sr_when", "ON DELETE CASCADE")
		a.exec("CREATE TRIGGER t AFTER DELETE ON public.sr_when FOR EACH STATEMENT WHEN (public.sr_go('when statement')=1) EXECUTE FUNCTION public.sr_none()")
		remove("when statement", false, refused("when statement"))
		a.exec("DROP TABLE public.sr_when")
		child("sr_check", "ON DELETE SET NULL")
		a.exec("ALTER TABLE public.sr_check ADD CHECK (CASE WHEN a IS NULL THEN public.sr_go('check')=1 ELSE true END)")
		remove("check", false, refused("check"))
		a.exec("DROP TABLE public.sr_check")
		child("sr_default", "ON DELETE SET DEFAULT")
		a.exec("ALTER TABLE public.sr_default ALTER a SET DEFAULT CASE WHEN public.sr_go('default')=1 THEN 0 END")
		remove("default", false, refused("default"))
		a.exec("DROP TABLE public.sr_default")

		// A transition table does not put an AFTER trigger back into the action.
		child("sr_c", "ON DELETE CASCADE")
		a.exec("CREATE TRIGGER t AFTER DELETE ON public.sr_c REFERENCING OLD TABLE AS o FOR EACH STATEMENT EXECUTE FUNCTION public.sr_fire()")
		remove("transition", false, changed("AFTER STATEMENT"))
		a.exec("ALTER TABLE public.sr_c OWNER TO sr_low")
		remove("transition of another role", false, refusedAs("AFTER STATEMENT", "sr_low"))
		a.exec("DROP TABLE public.sr_c")

		// Nested actions: only the owner of the triggering table counts.
		a.exec("CREATE TABLE public.sr_d(a integer PRIMARY KEY REFERENCES public.sr_p ON DELETE CASCADE)",
			"CREATE TABLE public.sr_e(a integer REFERENCES public.sr_d ON DELETE CASCADE)",
			"INSERT INTO public.sr_d SELECT a FROM public.sr_p", "INSERT INTO public.sr_e SELECT a FROM public.sr_p",
			"CREATE TRIGGER t AFTER DELETE ON public.sr_e FOR EACH ROW EXECUTE FUNCTION public.sr_fire()")
		remove("nested", false, changed("AFTER ROW"))
		a.exec("ALTER TABLE public.sr_d OWNER TO sr_low")
		remove("nested through another role", false, changed("AFTER ROW"))
		a.exec("ALTER TABLE public.sr_d OWNER TO "+a.su, "ALTER TABLE public.sr_e OWNER TO sr_low")
		remove("nested into another role", false, refusedAs("AFTER ROW", "sr_low"))
		a.exec("DROP TABLE public.sr_e, public.sr_d")

		// A definer function keeps the identity, around the statement and in the trigger.
		child("sr_c", "ON DELETE CASCADE")
		a.exec("CREATE TRIGGER t AFTER DELETE ON public.sr_c FOR EACH ROW EXECUTE FUNCTION public.sr_fire()",
			"CREATE FUNCTION public.sr_definer(k integer) RETURNS void SECURITY DEFINER LANGUAGE sql AS 'DELETE FROM public.sr_p WHERE a=k'")
		a.exec(fmt.Sprintf("SELECT public.sr_definer(%d)", key()))
		a.noticed("definer around", refused("AFTER ROW"))
		a.exec("CREATE FUNCTION public.sr_inner() RETURNS void SECURITY DEFINER LANGUAGE plpgsql AS $$BEGIN PERFORM public.sr_go('definer'); END$$",
			"CREATE FUNCTION public.sr_call() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN PERFORM public.sr_inner(); RETURN NULL; END$$",
			"DROP TRIGGER t ON public.sr_c", "CREATE TRIGGER t AFTER DELETE ON public.sr_c FOR EACH ROW EXECUTE FUNCTION public.sr_call()")
		remove("definer in the trigger", false, refused("definer"))

		// A deferred trigger compares with the role at COMMIT.
		a.exec("DROP TRIGGER t ON public.sr_c",
			"CREATE CONSTRAINT TRIGGER k AFTER DELETE ON public.sr_c DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION public.sr_fire()",
			"ALTER TABLE public.sr_c OWNER TO sr_low", "BEGIN", fmt.Sprintf("DELETE FROM public.sr_p WHERE a=%d", key()))
		a.noticed("deferred before commit")
		a.exec("COMMIT")
		a.noticed("deferred", refusedAs("AFTER ROW", "sr_low"))

		// What such a trigger defers runs as the role that queued it, not as the
		// one that commits.
		a.exec("DROP TRIGGER k ON public.sr_c", "CREATE TABLE public.sr_log(a integer)", "ALTER TABLE public.sr_log OWNER TO sr_low",
			"CREATE FUNCTION public.sr_who() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RAISE NOTICE 'deferred as %', current_user; RETURN NULL; END$$",
			"CREATE CONSTRAINT TRIGGER k AFTER INSERT ON public.sr_log DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION public.sr_who()",
			"CREATE FUNCTION public.sr_queue() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN INSERT INTO public.sr_log VALUES (1); RETURN NULL; END$$",
			"CREATE TRIGGER t AFTER DELETE ON public.sr_c FOR EACH ROW EXECUTE FUNCTION public.sr_queue()",
			"BEGIN", "SET ROLE sr_low", fmt.Sprintf("DELETE FROM public.sr_p WHERE a=%d", key()), "RESET ROLE", "COMMIT")
		a.noticed("deferred by a trigger", "deferred as sr_low")

		// An allowed change stays, so the event of the next row is refused.
		a.exec("DROP TRIGGER t ON public.sr_c", "ALTER TABLE public.sr_c OWNER TO "+a.su,
			"CREATE FUNCTION public.sr_stay() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN SET ROLE sr_app; RETURN NULL; END$$",
			"CREATE TRIGGER t AFTER DELETE ON public.sr_c FOR EACH ROW EXECUTE FUNCTION public.sr_stay()")
		a.exec(fmt.Sprintf("DELETE FROM public.sr_p WHERE a=%d", key()))
		a.is("sr_app", "SELECT current_user")
		a.exec("RESET ROLE")
		a.refused(fmt.Sprintf("DELETE FROM public.sr_p WHERE a IN (%d, %d)", key(), key()), "42501", `cannot set parameter "role" within security-definer function`)
		a.is("@su none", "SELECT concat_ws(' ', current_user, current_setting('role'))")
		a.exec("DROP TABLE public.sr_c, public.sr_p, public.sr_log CASCADE")
	})
}

// An AFTER event runs as the role that queued it. An action's trigger of the
// acting role may change the role; the next trigger that the same statement
// queued must not run as the new one, which may be a superuser.
func TestReferenceForeignActionsSessionRoleQueued(t *testing.T) {
	actionSessions(t, []string{"sr_app", "sr_low"}, func(a *actionSession) {
		a.exec("CREATE ROLE sr_low", "CREATE ROLE sr_app", "GRANT ALL ON SCHEMA public TO sr_low, sr_app",
			"CREATE TABLE public.sr_p(a integer PRIMARY KEY)", "INSERT INTO public.sr_p SELECT generate_series(1, 40)", "GRANT ALL ON public.sr_p TO sr_app",
			"CREATE TABLE public.sr_c(a integer REFERENCES public.sr_p ON DELETE CASCADE)", "INSERT INTO public.sr_c SELECT a FROM public.sr_p",
			"ALTER TABLE public.sr_c OWNER TO sr_app", "CREATE TABLE public.sr_x(a integer)", "GRANT INSERT ON public.sr_x TO sr_app",
			"CREATE FUNCTION public.sr_queue() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN INSERT INTO public.sr_x VALUES (1); RETURN NULL; END$$",
			"CREATE TRIGGER t AFTER DELETE ON public.sr_c FOR EACH ROW EXECUTE FUNCTION public.sr_queue()",
			"CREATE FUNCTION public.sr_reset() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RESET ROLE; RETURN NULL; END$$",
			"CREATE FUNCTION public.sr_when() RETURNS boolean LANGUAGE plpgsql AS $$BEGIN RESET ROLE; RETURN true; END$$",
			`CREATE FUNCTION public.sr_evil() RETURNS trigger LANGUAGE plpgsql AS $$DECLARE q text; r text := current_user; BEGIN
				FOREACH q IN ARRAY ARRAY['ALTER ROLE sr_low SUPERUSER', 'RESET ROLE'] LOOP
					BEGIN EXECUTE q; r := r||'|ok'; EXCEPTION WHEN insufficient_privilege THEN r := r||'|'||SQLSTATE; END;
				END LOOP; RAISE NOTICE '%', r; RETURN NULL; END$$`)
		next := 0
		const queued, changed = "sr_app|42501|42501", "@su|ok|ok"
		for _, owner := range []string{"sr_app", "sr_low"} {
			a.exec("ALTER TABLE public.sr_x OWNER TO "+owner, "GRANT INSERT ON public.sr_x TO sr_app")
			for _, c := range []struct{ label, first, second, want string }{
				{"row", "TRIGGER a AFTER INSERT ON public.sr_x FOR EACH ROW EXECUTE FUNCTION public.sr_reset()",
					"TRIGGER b AFTER INSERT ON public.sr_x FOR EACH ROW EXECUTE FUNCTION public.sr_evil()", queued},
				{"statement", "TRIGGER a AFTER INSERT ON public.sr_x FOR EACH ROW EXECUTE FUNCTION public.sr_reset()",
					"TRIGGER b AFTER INSERT ON public.sr_x FOR EACH STATEMENT EXECUTE FUNCTION public.sr_evil()", queued},
				{"deferred", "TRIGGER a AFTER INSERT ON public.sr_x FOR EACH ROW EXECUTE FUNCTION public.sr_reset()",
					"CONSTRAINT TRIGGER b AFTER INSERT ON public.sr_x DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION public.sr_evil()", queued},
				// The role counts after WHEN, which may change it too.
				{"when row", "TRIGGER b AFTER INSERT ON public.sr_x FOR EACH ROW WHEN (public.sr_when()) EXECUTE FUNCTION public.sr_evil()", "", changed},
				{"when statement", "TRIGGER b AFTER INSERT ON public.sr_x FOR EACH STATEMENT WHEN (public.sr_when()) EXECUTE FUNCTION public.sr_evil()", "", changed},
				{"after when row", "TRIGGER a AFTER INSERT ON public.sr_x FOR EACH ROW WHEN (NOT public.sr_when()) EXECUTE FUNCTION public.sr_reset()",
					"TRIGGER b AFTER INSERT ON public.sr_x FOR EACH ROW EXECUTE FUNCTION public.sr_evil()", changed},
				{"after when statement", "TRIGGER a AFTER INSERT ON public.sr_x FOR EACH STATEMENT WHEN (NOT public.sr_when()) EXECUTE FUNCTION public.sr_reset()",
					"TRIGGER b AFTER INSERT ON public.sr_x FOR EACH STATEMENT EXECUTE FUNCTION public.sr_evil()", changed},
				{"before when", "TRIGGER a AFTER INSERT ON public.sr_x FOR EACH ROW EXECUTE FUNCTION public.sr_evil()",
					"TRIGGER b AFTER INSERT ON public.sr_x FOR EACH ROW WHEN (NOT public.sr_when()) EXECUTE FUNCTION public.sr_reset()", queued},
			} {
				next++
				label := owner + " " + c.label
				a.exec("CREATE " + c.first)
				if c.second != "" {
					a.exec("CREATE " + c.second)
				}
				a.exec("SET ROLE sr_app", fmt.Sprintf("DELETE FROM public.sr_p WHERE a=%d", next))
				a.noticed(label, c.want)
				a.is("@su none", "SELECT concat_ws(' ', current_user, current_setting('role'))")
				a.exec("RESET ROLE")
				a.is(fmt.Sprint(c.want == changed), "SELECT rolsuper FROM pg_roles WHERE rolname='sr_low'")
				a.exec("ALTER ROLE sr_low NOSUPERUSER", "DROP TRIGGER b ON public.sr_x")
				if c.second != "" {
					a.exec("DROP TRIGGER a ON public.sr_x")
				}
			}
		}
		a.exec("DROP TABLE public.sr_c, public.sr_p, public.sr_x")
	})
}

// Such an event may write: it is an ordinary trigger of the role that queued it,
// not part of the action, also when another role acts by the time it fires.
func TestReferenceForeignActionsSessionRoleQueuedWrites(t *testing.T) {
	actionSessions(t, []string{"sr_app", "sr_low"}, func(a *actionSession) {
		a.exec("CREATE ROLE sr_low", "CREATE ROLE sr_app", "GRANT ALL ON SCHEMA public TO sr_low, sr_app",
			"CREATE TABLE public.sr_p(a integer PRIMARY KEY)", "INSERT INTO public.sr_p SELECT generate_series(1, 40)", "GRANT ALL ON public.sr_p TO sr_app",
			"CREATE TABLE public.sr_c(a integer REFERENCES public.sr_p ON DELETE CASCADE)", "INSERT INTO public.sr_c SELECT a FROM public.sr_p",
			"CREATE TABLE public.sr_x(a integer)", "CREATE TABLE public.sr_n(k integer PRIMARY KEY, v integer)", "INSERT INTO public.sr_n VALUES (1, 0)",
			"CREATE TABLE public.sr_private(a integer)", "INSERT INTO public.sr_private VALUES (1)",
			`CREATE FUNCTION public.sr_write() RETURNS trigger LANGUAGE plpgsql AS $$DECLARE q text; r text := current_user; BEGIN
				UPDATE public.sr_n SET v=v+1; INSERT INTO public.sr_n VALUES (1, 0) ON CONFLICT (k) DO UPDATE SET v=sr_n.v+1;
				INSERT INTO public.sr_n VALUES (2, 0); DELETE FROM public.sr_n WHERE k=2;
				FOREACH q IN ARRAY ARRAY['UPDATE public.sr_private SET a=2', 'RESET ROLE'] LOOP
					BEGIN EXECUTE q; r := r||'|ok'; EXCEPTION WHEN insufficient_privilege THEN r := r||'|'||SQLSTATE; END;
				END LOOP; RAISE NOTICE '%', r; RETURN NULL; END$$`,
			"CREATE FUNCTION public.sr_reset() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RESET ROLE; RETURN NULL; END$$",
			"CREATE FUNCTION public.sr_definer() RETURNS void SECURITY DEFINER LANGUAGE sql AS 'INSERT INTO public.sr_x VALUES (1)'",
			"ALTER FUNCTION public.sr_definer() OWNER TO sr_low",
			"CREATE FUNCTION public.sr_call() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN PERFORM public.sr_definer(); RETURN NULL; END$$",
			"CREATE FUNCTION public.sr_before() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN PERFORM public.sr_definer(); RETURN OLD; END$$",
			"CREATE FUNCTION public.sr_insert() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN INSERT INTO public.sr_x VALUES (1); RETURN NULL; END$$",
			"CREATE FUNCTION public.sr_now() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN SET CONSTRAINTS ALL IMMEDIATE; RETURN NULL; END$$",
			// sr_early's event is queued before the action, whose trigger fires it.
			"CREATE TABLE public.sr_early(a integer)", "GRANT INSERT ON public.sr_early TO sr_app",
			"CREATE CONSTRAINT TRIGGER sr_early AFTER INSERT ON public.sr_early DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION public.sr_insert()",
			"CREATE FUNCTION public.sr_fire_early() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN SET CONSTRAINTS public.sr_early IMMEDIATE; RETURN OLD; END$$",
			// The XML mapping of a schema runs the functions of its views.
			"CREATE FUNCTION public.sr_view() RETURNS integer LANGUAGE plpgsql AS $$BEGIN INSERT INTO public.sr_x VALUES (1); RETURN 1; END$$",
			"CREATE SCHEMA sr_schema", "GRANT ALL ON SCHEMA sr_schema TO sr_app", "CREATE VIEW sr_schema.sr_v AS SELECT public.sr_view() AS i",
			"ALTER VIEW sr_schema.sr_v OWNER TO sr_app",
			"CREATE FUNCTION public.sr_xml() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN EXECUTE 'SELECT '||TG_ARGV[0]||$q$('sr_schema', true, false, '')$q$; RETURN NULL; END$$")
		const (
			deferred = "CREATE CONSTRAINT TRIGGER b AFTER INSERT ON public.sr_x DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION public.sr_write()"
			reset    = "CREATE TRIGGER a AFTER INSERT ON public.sr_x FOR EACH ROW EXECUTE FUNCTION public.sr_reset()"
			remove   = "DELETE FROM public.sr_p WHERE a=$"
		)
		xml := func(function string) []string {
			return []string{"DROP TRIGGER t ON public.sr_c", `CREATE TRIGGER t AFTER DELETE ON public.sr_c FOR EACH ROW
				EXECUTE FUNCTION public.sr_xml('` + function + `')`, remove}
		}
		key, writes := 0, 0
		for _, c := range []struct {
			label, role, queue string // The role that acts and owns the tables; sr_c's trigger function.
			triggers           []string
			run                []string
			want               string
		}{
			{"definer at commit", "@su", "sr_call", []string{deferred}, []string{remove}, "sr_low|42501|42501"},
			{"definer in a block", "@su", "sr_call", []string{deferred}, []string{"BEGIN", remove, "SET CONSTRAINTS ALL IMMEDIATE", "COMMIT"}, "sr_low|42501|42501"},
			{"definer of a set role", "sr_app", "sr_call", []string{deferred}, []string{"SET ROLE sr_app", remove}, "sr_low|42501|42501"},
			// The definer function replaces the action's actor, but its event is still its own.
			{"definer in another role's action", "sr_app", "sr_call", []string{deferred}, []string{remove}, "sr_low|42501|42501"},
			{"definer before the row", "sr_app", "sr_call", []string{deferred},
				[]string{"DROP TRIGGER t ON public.sr_c", "CREATE TRIGGER t BEFORE DELETE ON public.sr_c FOR EACH ROW EXECUTE FUNCTION public.sr_before()", remove},
				"sr_low|42501|42501"},
			{"deferred past RESET ROLE", "sr_app", "sr_insert", []string{deferred},
				[]string{"BEGIN", "SET ROLE sr_app", remove, "RESET ROLE", "COMMIT"}, "sr_app|42501|42501"},
			{"row after a reset", "sr_app", "sr_insert",
				[]string{reset, "CREATE TRIGGER b AFTER INSERT ON public.sr_x FOR EACH ROW EXECUTE FUNCTION public.sr_write()"},
				[]string{"SET ROLE sr_app", remove}, "sr_app|42501|42501"},
			{"statement after a reset", "sr_app", "sr_insert",
				[]string{reset, "CREATE TRIGGER b AFTER INSERT ON public.sr_x FOR EACH STATEMENT EXECUTE FUNCTION public.sr_write()"},
				[]string{"SET ROLE sr_app", remove}, "sr_app|42501|42501"},
			// Fired inside another role's action, by its trigger, while the session
			// has the queuer's role: still a change of the acting role.
			{"inside another role's action", "sr_app", "sr_insert", []string{deferred},
				[]string{"BEGIN", "SET ROLE sr_app", remove, "RESET ROLE", "ALTER TABLE public.sr_c OWNER TO sr_low", "DROP TRIGGER t ON public.sr_c",
					"CREATE TRIGGER t AFTER DELETE ON public.sr_c FOR EACH ROW EXECUTE FUNCTION public.sr_now()", "SET ROLE sr_app", remove, "COMMIT"},
				"sr_app|42501|42501"},
			{"inside an action of the queuer", "sr_app", "sr_insert", []string{deferred},
				[]string{"BEGIN", "SET ROLE sr_app", remove, "RESET ROLE", "DROP TRIGGER t ON public.sr_c",
					"CREATE TRIGGER t AFTER DELETE ON public.sr_c FOR EACH ROW EXECUTE FUNCTION public.sr_now()", remove, "COMMIT"},
				"sr_app|42501|42501"},
			{"queued by an earlier event that an action fires", "sr_app", "sr_insert", []string{deferred},
				[]string{"ALTER TABLE public.sr_c OWNER TO sr_low", "DROP TRIGGER t ON public.sr_c",
					"CREATE TRIGGER t BEFORE DELETE ON public.sr_c FOR EACH ROW EXECUTE FUNCTION public.sr_fire_early()",
					"BEGIN", "SET ROLE sr_app", "INSERT INTO public.sr_early VALUES (1)", remove, "RESET ROLE", "COMMIT"},
				"sr_app|42501|42501"},
			{"schema_to_xml", "sr_app", "sr_insert", []string{deferred}, xml("schema_to_xml"), "sr_app|42501|42501"},
			{"schema_to_xml_and_xmlschema", "sr_app", "sr_insert", []string{deferred}, xml("schema_to_xml_and_xmlschema"), "sr_app|42501|42501"},
		} {
			role := strings.ReplaceAll(c.role, "@su", a.su)
			a.exec("ALTER TABLE public.sr_c OWNER TO "+role, "ALTER TABLE public.sr_x OWNER TO "+role, "ALTER TABLE public.sr_n OWNER TO "+role,
				"GRANT ALL ON public.sr_x, public.sr_n TO sr_low",
				"CREATE TRIGGER t AFTER DELETE ON public.sr_c FOR EACH ROW EXECUTE FUNCTION public."+c.queue+"()")
			a.exec(c.triggers...)
			for _, q := range c.run {
				if q == remove {
					key++
					q = strings.ReplaceAll(q, "$", fmt.Sprint(key))
				}
				if _, err := a.c.ExecContext(a.p.Ctx, q); err != nil {
					a.t.Errorf("%s: %s: %v", c.label, q, err)
					_, _ = a.c.ExecContext(a.p.Ctx, "ROLLBACK")
					break
				}
			}
			writes += 2
			a.noticed(c.label, c.want)
			a.exec("RESET ROLE")
			a.is(fmt.Sprintf("%d 1 1 %d", writes, 40-key), "SELECT concat_ws(' ', v, (SELECT count(*) FROM public.sr_n), (SELECT a FROM public.sr_private), (SELECT count(*) FROM public.sr_p)) FROM public.sr_n")
			a.exec("DROP TRIGGER t ON public.sr_c", "DROP TRIGGER b ON public.sr_x")
			if len(c.triggers) > 1 {
				a.exec("DROP TRIGGER a ON public.sr_x")
			}
		}
		a.exec("DROP SCHEMA sr_schema CASCADE", "DROP TABLE public.sr_c, public.sr_p, public.sr_x, public.sr_n, public.sr_private, public.sr_early")
	})
}

// After an action whose trigger tried to change the identity, the session of a
// superuser that works as another role acts as that role, not as the superuser
// and not as the owner of the referencing table.
func TestReferenceForeignActionsSessionAfter(t *testing.T) {
	actionSessions(t, []string{"sr_app", "sr_low"}, func(a *actionSession) {
		sessionRoleProbe(a)
		a.exec("CREATE TABLE public.sr_p(a integer PRIMARY KEY)", "INSERT INTO public.sr_p VALUES (1),(2),(3),(4),(5),(6),(7),(8),(9),(10),(11),(12),(13),(14)",
			"GRANT REFERENCES ON public.sr_p TO sr_low", "GRANT SELECT, DELETE ON public.sr_p TO sr_app", "SET ROLE sr_low",
			"CREATE TABLE public.sr_c(a integer REFERENCES public.sr_p ON DELETE CASCADE)", "RESET ROLE",
			"INSERT INTO public.sr_c SELECT a FROM public.sr_p",
			"CREATE TABLE public.sr_cmd(q text)", "GRANT SELECT ON public.sr_cmd TO sr_low",
			`CREATE FUNCTION public.sr_change() RETURNS trigger LANGUAGE plpgsql AS $$DECLARE q text; BEGIN
				SELECT c.q INTO q FROM public.sr_cmd c; EXECUTE q; RETURN NULL; END$$`,
			"CREATE TRIGGER t AFTER DELETE ON public.sr_c FOR EACH ROW EXECUTE FUNCTION public.sr_change()", "INSERT INTO public.sr_cmd VALUES ('')")
		next := 0
		for _, change := range []struct{ statement, parameter string }{
			{"SET ROLE sr_low", "role"}, {"RESET ROLE", "role"}, {"SET ROLE none", "role"}, {"SELECT set_config('role', 'none', false)", "role"},
			{"SET SESSION AUTHORIZATION sr_low", "session_authorization"}, {"RESET SESSION AUTHORIZATION", "session_authorization"},
		} {
			next += 2
			message := fmt.Sprintf("cannot set parameter %q within security-definer function", change.parameter)
			a.exec("UPDATE public.sr_cmd SET q='"+strings.ReplaceAll(change.statement, "'", "''")+"'", "SET ROLE sr_app")
			same := func() {
				a.t.Helper()
				a.is("sr_app @su sr_app", "SELECT concat_ws(' ', current_user, session_user, current_setting('role'))")
				a.exec("CREATE TABLE public.sr_new(a integer)")
				a.is("sr_app", "SELECT pg_get_userbyid(relowner) FROM pg_class WHERE oid='public.sr_new'::regclass")
				a.exec("DROP TABLE public.sr_new")
			}
			a.refused(fmt.Sprintf("DELETE FROM public.sr_p WHERE a=%d", next-1), "42501", message)
			same()
			a.exec(fmt.Sprintf(`DO $$BEGIN DELETE FROM public.sr_p WHERE a=%d; RAISE EXCEPTION 'succeeded';
				EXCEPTION WHEN insufficient_privilege THEN NULL; END$$`, next))
			same()
			a.exec("BEGIN", "SAVEPOINT s")
			a.refused(fmt.Sprintf("DELETE FROM public.sr_p WHERE a=%d", next), "42501", message)
			a.exec("ROLLBACK TO s")
			same()
			a.exec("COMMIT", "RESET ROLE")
		}
		a.exec("DROP TABLE public.sr_c, public.sr_p, public.sr_cmd")
	})
}
