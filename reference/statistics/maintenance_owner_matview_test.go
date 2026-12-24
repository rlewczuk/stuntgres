package reference_test

import (
	"strings"
	"testing"
)

// Population runs as the view's owner in a security-restricted operation. For
// CREATE the owner is the caller, whose own rights the query then cannot change.
func TestReferenceMaintenanceOwnerMaterializedView(t *testing.T) {
	setup := func(m maintenanceOwner) string {
		m.function("mo_q", "")
		m.function("mo_key", "")
		m.exec("SET ROLE mo_owner", "CREATE TABLE public.mo_own(a integer)", "INSERT INTO public.mo_own VALUES (1)",
			"CREATE MATERIALIZED VIEW public.mo_mv AS SELECT public.mo_q(a) AS a FROM public.mo_own",
			"CREATE UNIQUE INDEX mo_mi ON public.mo_mv(a)", "CREATE INDEX mo_mk ON public.mo_mv(public.mo_key(a))", "RESET ROLE")
		return "as " + m.text("SELECT current_user") + " path pg_catalog, pg_temp"
	}
	const (
		create     = "CREATE MATERIALIZED VIEW public.mo_new AS SELECT public.mo_q(a) AS a FROM public.mo_own"
		refresh    = "REFRESH MATERIALIZED VIEW public.mo_mv"
		concurrent = "REFRESH MATERIALIZED VIEW CONCURRENTLY public.mo_mv"
		state      = `SELECT concat_ws('|', (SELECT relispopulated FROM pg_class WHERE oid='public.mo_mv'::regclass),
			(SELECT count(*) FROM pg_class WHERE relname IN ('mo_new','mo_t')))`
	)
	t.Run("role", func(t *testing.T) {
		maintenanceScenario(t, func(m maintenanceOwner) {
			caller := setup(m)
			m.body("mo_q", maintenanceEscape)
			for _, prepared := range []bool{false, true} {
				m.wantRoute(create, prepared, caller, maintenanceRoleRefused, maintenanceContext("mo_q"))
				m.wantRoute(refresh, prepared, maintenanceEnvironment, maintenanceRoleRefused, maintenanceContext("mo_q"))
				m.wantRoute(concurrent, prepared, maintenanceEnvironment, maintenanceRoleRefused, maintenanceContext("mo_q"))
			}
			for _, q := range []string{create, refresh, concurrent} {
				environment := maintenanceEnvironment
				if q == create {
					environment = caller
				}
				m.want("DO $x$BEGIN "+q+"; END$x$", environment, maintenanceRoleRefused,
					maintenanceContext("mo_q", `SQL statement "`+q+`"`, "PL/pgSQL function inline_code_block line 1 at SQL statement"))
			}
			if got := m.text(state); got != "t|0" {
				m.Error("refused commands left", got)
			}
			m.want(create+" WITH NO DATA", []string(nil)...)
			m.want(refresh+" WITH NO DATA", []string(nil)...)
			// CREATE TABLE AS is no maintenance: its query keeps the caller's environment.
			m.body("mo_q", maintenanceReport)
			m.want("CREATE TABLE public.mo_table AS SELECT public.mo_q(a) AS a FROM public.mo_own",
				strings.Replace(caller, "pg_catalog, pg_temp", `"$user", public`, 1))
		})
	})
	t.Run("temporary", func(t *testing.T) {
		maintenanceScenario(t, func(m maintenanceOwner) {
			setup(m)
			for _, object := range []string{"CREATE TEMP TABLE mo_t(a integer)", "CREATE TABLE pg_temp.mo_t AS SELECT 1 AS a", "CREATE TEMP VIEW mo_t AS SELECT 1 AS a", "CREATE TEMP SEQUENCE mo_t"} {
				m.body("mo_q", object+";")
				for _, q := range []string{create, refresh, concurrent} {
					if got := m.observe(q, false); len(got) != 2 || got[0] != maintenanceTemporaryRefused {
						m.Errorf("%s in %s: %q", object, q, got)
					}
				}
				if got := m.text(state); got != "t|0" {
					m.Errorf("%s left %s", object, got)
				}
			}
		})
	})
	t.Run("index", func(t *testing.T) {
		maintenanceScenario(t, func(m maintenanceOwner) {
			setup(m)
			m.body("mo_key", maintenanceEscape)
			m.want(refresh, maintenanceEnvironment, maintenanceRoleRefused, maintenanceContext("mo_key"))
			// Settings of the query do not outlive it.
			m.body("mo_q", "SET work_mem='9MB'; PERFORM set_config('mo.leak','1',false);")
			m.body("mo_key", "")
			for _, q := range []string{refresh, concurrent, create} {
				m.want(q)
			}
		})
	})
	t.Run("grantee", func(t *testing.T) {
		maintenanceScenario(t, func(m maintenanceOwner) {
			setup(m)
			m.body("mo_q", maintenanceReport)
			m.exec("GRANT MAINTAIN ON public.mo_mv TO mo_caller", "SET ROLE mo_caller")
			m.want(refresh, maintenanceEnvironment)
			m.want(concurrent, maintenanceEnvironment)
			m.exec("RESET ROLE", "REVOKE MAINTAIN ON public.mo_mv FROM mo_caller", "SET ROLE mo_caller")
			m.want(refresh, "42501: permission denied for materialized view mo_mv")
			m.exec("RESET ROLE")
		})
	})
}
