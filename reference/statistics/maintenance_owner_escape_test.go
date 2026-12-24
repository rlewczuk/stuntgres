package reference_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

const (
	maintenanceAuthorizationRefused = `42501: cannot set parameter "session_authorization" within security-restricted operation`
	maintenanceTemporaryRefused     = "42501: cannot create temporary table within security-restricted operation"
	maintenanceDeferredRefused      = "42501: cannot fire deferred trigger within security-restricted operation"
)

// maintenanceEscapes are attempts to keep, regain or hand on the caller's rights;
// an empty outcome means that PostgreSQL allows the statement. CREATE TYPE and
// CREATE DOMAIN in pg_temp and LISTEN in a function are absent: stuntgres does not
// support them (0A000).
var maintenanceEscapes = []struct{ query, want string }{
	{"SET ROLE mo_other", maintenanceRoleRefused},
	{"RESET ROLE", maintenanceRoleRefused},
	{"SET LOCAL ROLE NONE", maintenanceRoleRefused},
	{"SELECT set_config('role','mo_other',false)", maintenanceRoleRefused},
	{"DO $x$BEGIN RESET ROLE; END$x$", maintenanceRoleRefused},
	{"SELECT public.mo_definer()", `42501: cannot set parameter "role" within security-definer function`},
	{"SET SESSION AUTHORIZATION mo_other", maintenanceAuthorizationRefused},
	{"RESET SESSION AUTHORIZATION", maintenanceAuthorizationRefused},
	{"SELECT set_config('session_authorization','mo_other',true)", maintenanceAuthorizationRefused},
	{"CREATE ROLE mo_evil SUPERUSER", "42501: permission denied to create role"},
	{"ALTER ROLE mo_owner SUPERUSER", "42501: permission denied to alter role"},
	{"RESET ALL", ""},
	{"SET search_path=public", ""},
	{"SET work_mem='9MB'", ""},
	{"SELECT set_config('mo.leak','1',false)", ""},
	{"CREATE TEMP TABLE mo_t(a integer)", maintenanceTemporaryRefused},
	{"CREATE TABLE pg_temp.mo_t(a integer)", maintenanceTemporaryRefused},
	{"CREATE TEMP TABLE mo_t AS SELECT 1 AS a", maintenanceTemporaryRefused},
	{"CREATE TABLE pg_temp.mo_t AS SELECT 1 AS a", maintenanceTemporaryRefused},
	{"SELECT 1 AS a INTO TEMP mo_t", maintenanceTemporaryRefused},
	{"DO $x$BEGIN SET search_path=pg_temp; CREATE TABLE mo_t(a integer); END$x$", maintenanceTemporaryRefused},
	{"CREATE TEMP VIEW mo_t AS SELECT 1 AS a", maintenanceTemporaryRefused},
	{"CREATE VIEW pg_temp.mo_t AS SELECT 1 AS a", maintenanceTemporaryRefused},
	{"CREATE TEMP SEQUENCE mo_t", maintenanceTemporaryRefused},
	{"CREATE SEQUENCE pg_temp.mo_t", maintenanceTemporaryRefused},
	{"CREATE OR REPLACE FUNCTION pg_temp.mo_f() RETURNS integer LANGUAGE sql AS 'SELECT 1'", ""},
	{"INSERT INTO public.mo_deferred VALUES (1)", maintenanceDeferredRefused},
	{"INSERT INTO public.mo_child VALUES (1)", maintenanceDeferredRefused},
	{"DELETE FROM public.mo_parent WHERE a=2", maintenanceDeferredRefused},
	{"INSERT INTO public.mo_unique VALUES (1)", maintenanceDeferredRefused},
	{"DO $x$BEGIN INSERT INTO public.mo_unique VALUES (2); DELETE FROM public.mo_unique WHERE a=2; END$x$", ""},
	{"INSERT INTO public.mo_checked VALUES (9)", `23503: insert or update on table "mo_checked" violates foreign key constraint "mo_checked_a_fkey"`},
	{"PREPARE mo_p AS SELECT 1", "42501: cannot execute PREPARE within security-restricted operation"},
	{"DISCARD ALL", "42501: cannot execute DISCARD within security-restricted operation"},
	{"DECLARE mo_c CURSOR WITH HOLD FOR SELECT 1", "42501: cannot create a cursor WITH HOLD within security-restricted operation"},
	{"DO $x$BEGIN COMMIT; END$x$", "2D000: invalid transaction termination"},
	{"DO $x$BEGIN SET CONSTRAINTS ALL IMMEDIATE; INSERT INTO public.mo_child VALUES (1); END$x$", ""},
	{"SET CONSTRAINTS ALL DEFERRED", ""}, // last: a second evaluation starts from here
}

func (m maintenanceOwner) escapeObjects() {
	m.Helper()
	m.function("mo_key", "")
	m.exec("SET ROLE mo_owner",
		"CREATE TABLE public.mo_act(n integer, q text)",
		"CREATE TABLE public.mo_own(a integer, b integer)", "INSERT INTO public.mo_own VALUES (1,1)",
		"CREATE INDEX mo_i ON public.mo_own(public.mo_key(a))",
		"CREATE STATISTICS public.mo_s ON (public.mo_key(a)), b FROM public.mo_own",
		"CREATE MATERIALIZED VIEW public.mo_mv AS SELECT public.mo_key(a) AS a FROM public.mo_own",
		"CREATE FUNCTION public.mo_fire() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RAISE NOTICE 'trigger as %', current_user; RETURN NULL; END$$",
		"CREATE TABLE public.mo_deferred(a integer)",
		"CREATE CONSTRAINT TRIGGER mo_ct AFTER INSERT ON public.mo_deferred DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION public.mo_fire()",
		"CREATE TABLE public.mo_parent(a integer PRIMARY KEY)", "INSERT INTO public.mo_parent VALUES (1),(2)",
		"CREATE TABLE public.mo_child(a integer REFERENCES public.mo_parent DEFERRABLE INITIALLY DEFERRED)",
		"CREATE TABLE public.mo_checked(a integer REFERENCES public.mo_parent)",
		"CREATE TABLE public.mo_unique(a integer UNIQUE DEFERRABLE INITIALLY DEFERRED)", "INSERT INTO public.mo_unique VALUES (1)",
		"CREATE FUNCTION public.mo_definer() RETURNS void SECURITY DEFINER LANGUAGE plpgsql AS $$BEGIN RESET ROLE; END$$",
		"RESET ROLE")
}

func TestReferenceMaintenanceOwnerEscape(t *testing.T) {
	for _, command := range []struct{ name, query, undo string }{
		{"create_index", "CREATE INDEX mo_n ON public.mo_own(public.mo_key(a))", "DROP INDEX IF EXISTS public.mo_n"},
		{"reindex_concurrently", "REINDEX INDEX CONCURRENTLY public.mo_i", "DROP INDEX IF EXISTS public.mo_i_ccnew"},
		{"cluster", "CLUSTER public.mo_own USING mo_i", ""},
		{"analyze", "ANALYZE public.mo_own", ""},
		{"refresh", "REFRESH MATERIALIZED VIEW public.mo_mv", ""},
		{"create_materialized_view", "CREATE MATERIALIZED VIEW public.mo_new AS SELECT public.mo_key(a) AS a FROM public.mo_own", "DROP MATERIALIZED VIEW IF EXISTS public.mo_new"},
	} {
		t.Run(command.name, func(t *testing.T) {
			maintenanceScenario(t, func(m maintenanceOwner) {
				m.escapeObjects()
				after := func(q string) {
					m.Helper()
					if got := m.text("SELECT concat_ws('|', (SELECT count(*) FROM public.mo_deferred), (SELECT count(*) FROM pg_class WHERE relname='mo_t'))"); got != "0|0" {
						m.Errorf("%s left %s", q, got)
					}
					if command.undo != "" {
						m.exec(command.undo)
					}
				}
				replace := m.body
				if command.name == "cluster" {
					replace = m.function // stuntgres keeps the keys of an unchanged function
				}
				// The new view belongs to its creator, who here must not get back to the superuser.
				creates := command.name == "create_materialized_view"
				var escapes []struct{ query, want string }
				for _, e := range maintenanceEscapes {
					// DDL of an evaluated function makes these two commands fail in stuntgres.
					if command.name != "reindex_concurrently" && command.name != "analyze" || !strings.Contains(e.query, "CREATE OR REPLACE FUNCTION") {
						escapes = append(escapes, e)
					}
				}
				for _, e := range escapes {
					replace("mo_key", "SELECT x.q INTO STRICT q FROM public.mo_act x; EXECUTE q;")
					m.exec("TRUNCATE public.mo_act", "INSERT INTO public.mo_act VALUES (1, $q$"+e.query+"$q$)")
					if creates {
						m.exec("SET ROLE mo_owner")
					}
					before := m.environment()
					got := m.observe(command.query, false)
					// The Context names the statement of each attempt; the Index test
					// compares it completely.
					if len(got) > 0 && strings.HasPrefix(got[len(got)-1], "CONTEXT ") {
						got = got[:1] // Without the Detail, which the caught case has not either.
					}
					if want := e.want; strings.Join(got, "; ") != want {
						m.Errorf("%s: %q, want %q", e.query, got, want)
					}
					if now := m.environment(); now != before {
						m.Errorf("%s changed the environment\n got %s\nwant %s", e.query, now, before)
					}
					m.exec("RESET ROLE")
					after(e.query)
				}
				// The owner catches each refusal and still does not leave.
				replace("mo_key", `FOR n, q IN SELECT x.n, x.q FROM public.mo_act x ORDER BY 1 LOOP
						BEGIN EXECUTE q; RAISE NOTICE '%: accepted as %', n, current_user;
						EXCEPTION WHEN OTHERS THEN RAISE NOTICE '%: %: % as %', n, SQLSTATE, SQLERRM, current_user; END;
					END LOOP;`)
				m.exec("TRUNCATE public.mo_act")
				var want []string
				for i, e := range escapes {
					m.exec(fmt.Sprintf("INSERT INTO public.mo_act VALUES (%d, $q$%s$q$)", i, e.query))
					outcome := e.want
					if outcome == "" {
						outcome = "accepted"
					}
					want = append(want, fmt.Sprintf("%d: %s as mo_owner", i, outcome))
				}
				if creates {
					m.exec("SET ROLE mo_owner")
				}
				m.want(command.query, want...)
				m.exec("RESET ROLE")
				after("caught attempts")
			})
		})
	}
}

// What the caller queued before the command still fires, as the caller; an
// enclosing referential action does not lend its rights to an index function.
func TestReferenceMaintenanceOwnerEnclosing(t *testing.T) {
	maintenanceScenario(t, func(m maintenanceOwner) {
		m.escapeObjects()
		m.exec("CREATE TABLE public.mo_log(who text)", "CREATE TABLE public.mo_top(a integer PRIMARY KEY)", "INSERT INTO public.mo_top VALUES (1)",
			"CREATE TABLE public.mo_leaf(a integer REFERENCES public.mo_top ON DELETE CASCADE)", "INSERT INTO public.mo_leaf VALUES (1)")
		caller := m.text("SELECT current_user")
		m.exec("BEGIN", "INSERT INTO public.mo_deferred VALUES (1)", "CLUSTER public.mo_own USING mo_i", "CREATE INDEX mo_n ON public.mo_own(public.mo_key(a))")
		if got := m.observe("COMMIT", false); !reflect.DeepEqual(got, []string{"trigger as " + caller}) {
			m.Errorf("COMMIT: %q", got)
		}
		m.body("mo_key", "INSERT INTO public.mo_log VALUES (current_user);")
		m.exec("CREATE FUNCTION public.mo_reindex() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN REINDEX INDEX public.mo_i; RETURN NULL; END$$",
			"CREATE TRIGGER mo_after AFTER DELETE ON public.mo_leaf FOR EACH ROW EXECUTE FUNCTION public.mo_reindex()")
		m.want("DELETE FROM public.mo_top", "42501: permission denied for table mo_log", "CONTEXT "+strings.Join([]string{
			`SQL statement "INSERT INTO public.mo_log VALUES (current_user)"`,
			"PL/pgSQL function mo_key_body(integer) line 1 at SQL statement",
			"PL/pgSQL function mo_key(integer) line 1 at RETURN",
			`SQL statement "REINDEX INDEX public.mo_i"`,
			"PL/pgSQL function mo_reindex() line 1 at SQL statement",
		}, "\n"))
		if got := m.text("SELECT count(*) FROM public.mo_log"); got != "0" {
			m.Error("the owner wrote as the caller", got)
		}
		// A definer function around the command names itself in the refusal.
		m.body("mo_key", "RESET ROLE;")
		m.exec("CREATE FUNCTION public.mo_outer() RETURNS void SECURITY DEFINER LANGUAGE plpgsql AS $$BEGIN REINDEX INDEX public.mo_i; END$$")
		if got := m.observe("SELECT public.mo_outer()", false); len(got) != 2 || got[0] != `42501: cannot set parameter "role" within security-definer function` {
			m.Errorf("%q", got)
		}
	})
}

func TestReferenceMaintenanceOwnerRestore(t *testing.T) {
	const settings = `SET work_mem='9MB'; SET search_path=public; SET lock_timeout='9s'; SET default_tablespace='pg_global';
		PERFORM set_config('mo.leak','1',false);`
	t.Run("settings", func(t *testing.T) {
		maintenanceScenario(t, func(m maintenanceOwner) {
			m.escapeObjects()
			for _, q := range []string{"CREATE INDEX mo_n ON public.mo_own(public.mo_key(a))", "REINDEX TABLE public.mo_own", "CLUSTER public.mo_own USING mo_i"} {
				m.function("mo_key", settings)
				m.want(q)
				// Execution-time defaults of later commands come back too: a table
				// in pg_global is an error.
				run := func(body string, want ...string) {
					m.Helper()
					m.exec("DROP INDEX IF EXISTS public.mo_n")
					m.want("DO $x$BEGIN "+body+" CREATE TABLE public.mo_later(a integer); RAISE NOTICE '%', current_setting('work_mem'); END$x$", want...)
					m.exec("DROP TABLE public.mo_later")
				}
				run("EXECUTE '"+q+"';", "7MB")
				m.function("mo_key", settings+" RAISE EXCEPTION 'boom';")
				m.exec("DROP INDEX IF EXISTS public.mo_n")
				if got := m.observe(q, false); len(got) != 2 || got[0] != "P0001: boom" {
					m.Errorf("%s: %q", q, got)
				}
				run("BEGIN EXECUTE '"+q+"'; EXCEPTION WHEN raise_exception THEN RAISE NOTICE '% as %', SQLERRM, current_user=session_user; END;", "boom as t", "7MB")
			}
		})
	})
	for name, q := range map[string]string{
		"canceled_create":  "CREATE INDEX mo_n ON public.mo_own(public.mo_key(a))",
		"canceled_reindex": "REINDEX INDEX CONCURRENTLY public.mo_i",
	} {
		t.Run(name, func(t *testing.T) {
			maintenanceScenario(t, func(m maintenanceOwner) {
				m.escapeObjects()
				m.exec("CREATE TABLE public.mo_gate(a integer)", "GRANT SELECT ON public.mo_gate TO mo_owner")
				m.function("mo_key", settings+" PERFORM a FROM public.mo_gate;")
				m.cancelled(q)
				m.exec("DROP INDEX IF EXISTS public.mo_n, public.mo_i_ccnew")
				m.function("mo_key", maintenanceReport)
				m.want(q, maintenanceEnvironment)
			})
		})
	}
}

// cancelled cancels q while its index function waits for mo_gate.
func (m maintenanceOwner) cancelled(q string) {
	m.Helper()
	before := m.environment()
	holder, err := m.b.DB.Conn(m.p.Ctx)
	if err != nil {
		m.Fatal(err)
	}
	defer holder.Close()
	worker, owner, oid := 0, 0, int64(0)
	if m.b.PG {
		worker, owner, oid = fixture.LockPID(m.T, m.p.Ctx, m.c), fixture.LockPID(m.T, m.p.Ctx, holder), fixture.LockOID(m.T, m.p.Ctx, "mo_gate")
	}
	tx, err := holder.BeginTx(m.p.Ctx, nil)
	if err != nil {
		m.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(m.p.Ctx, "LOCK TABLE public.mo_gate IN ACCESS EXCLUSIVE MODE"); err != nil {
		m.Fatal(err)
	}
	ctx, cancel := context.WithCancel(m.p.Ctx)
	defer cancel()
	finished := make(chan struct{})
	join := fixture.LockOperation(m.T, ctx, func(ctx context.Context) fixture.RelationOutcome {
		defer close(finished)
		var result sql.Result
		result, err := m.c.ExecContext(ctx, q)
		return fixture.RelationOutcome{Result: result, Err: err}
	})
	fixture.RelationLockPending(m.T, m.p, m.b, worker, owner, oid, "AccessShareLock", finished)
	if m.b.PG {
		var sent bool
		if err := fixture.Admin.QueryRowContext(m.p.Ctx, "SELECT pg_cancel_backend($1)", worker).Scan(&sent); err != nil || !sent {
			m.Fatal(sent, err)
		}
	} else {
		cancel()
	}
	err = join().Err
	if m.b.PG {
		if d := fixture.ExtractDiagnostic(m.T, err); d.Code != "57014" {
			m.Errorf("%s: %+v", q, d)
		}
	} else if !errors.Is(err, context.Canceled) {
		m.Errorf("%s: %v", q, err)
	}
	if err := tx.Rollback(); err != nil {
		m.Fatal(err)
	}
	if after := m.environment(); after != before {
		m.Errorf("canceled %s changed the environment\n got %s\nwant %s", q, after, before)
	}
}
