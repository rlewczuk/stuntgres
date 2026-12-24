package reference_test

import "testing"

// ANALYZE evaluates the expressions of extended statistics as the owner of the
// analyzed table; for inherited statistics that is the parent's owner.
func TestReferenceMaintenanceOwnerAnalyze(t *testing.T) {
	setup := func(m maintenanceOwner) {
		m.function("mo_key", "")
		m.exec("SET ROLE mo_owner",
			"CREATE TABLE public.mo_own(a integer, b integer)", "INSERT INTO public.mo_own VALUES (1,1),(1,1),(2,2),(2,2)",
			"CREATE STATISTICS public.mo_s ON (public.mo_key(a)), b FROM public.mo_own",
			"CREATE TABLE public.mo_part(a integer, b integer) PARTITION BY LIST (b)",
			"CREATE TABLE public.mo_p1 PARTITION OF public.mo_part FOR VALUES IN (1)",
			"INSERT INTO public.mo_part VALUES (1,1),(1,1),(2,1)",
			"CREATE STATISTICS public.mo_sp ON (public.mo_key(a)), b FROM public.mo_part", "RESET ROLE",
			"ALTER TABLE public.mo_p1 OWNER TO mo_other")
	}
	statistics := func(m maintenanceOwner) string {
		return m.text("SELECT count(*) FROM pg_statistic_ext_data")
	}
	commands := []string{"ANALYZE public.mo_own", "VACUUM ANALYZE public.mo_own", "ANALYZE public.mo_part"}
	t.Run("refused", func(t *testing.T) {
		maintenanceScenario(t, func(m maintenanceOwner) {
			setup(m)
			m.body("mo_key", maintenanceEscape)
			for _, q := range commands {
				for _, prepared := range []bool{false, true} {
					m.wantRoute(q, prepared, maintenanceEnvironment, maintenanceRoleRefused, maintenanceContext("mo_key"))
				}
			}
			if got := statistics(m); got != "0" {
				m.Error("refused ANALYZE published", got)
			}
		})
	})
	t.Run("accepted", func(t *testing.T) {
		maintenanceScenario(t, func(m maintenanceOwner) {
			setup(m)
			m.body("mo_key", maintenanceReport+" SET work_mem='9MB'; PERFORM set_config('mo.leak','1',false);")
			for _, q := range commands {
				m.want(q, maintenanceEnvironment)
			}
			if got := statistics(m); got != "2" {
				m.Error("ANALYZE published", got)
			}
			m.exec("GRANT MAINTAIN ON public.mo_own TO mo_caller", "SET ROLE mo_caller")
			m.want("ANALYZE public.mo_own", maintenanceEnvironment)
			m.exec("RESET ROLE")
		})
	})
}
