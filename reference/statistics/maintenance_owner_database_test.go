package reference_test

import (
	"reflect"
	"strings"
	"testing"
)

// REINDEX DATABASE and SCHEMA in every spelling, direct and prepared.
func TestReferenceMaintenanceOwnerDatabase(t *testing.T) {
	for _, form := range []string{
		"REINDEX SCHEMA public", "REINDEX SCHEMA CONCURRENTLY public", "REINDEX (CONCURRENTLY) SCHEMA public",
		"REINDEX DATABASE", "REINDEX DATABASE CONCURRENTLY", "REINDEX (CONCURRENTLY) DATABASE",
		"REINDEX DATABASE @db", "REINDEX DATABASE CONCURRENTLY @db", "REINDEX (CONCURRENTLY) DATABASE @db",
	} {
		t.Run(strings.NewReplacer(" ", "_", "@", "").Replace(form), func(t *testing.T) {
			maintenanceScenario(t, func(m maintenanceOwner) {
				q := strings.Replace(form, "@db", `"`+m.text("SELECT current_database()")+`"`, 1)
				left, kind := "mo_i:true", "DATABASE"
				if strings.Contains(q, "CONCURRENTLY") {
					left, kind = "mo_i:true mo_i_ccnew:false", "CONCURRENTLY"
				} else if strings.Contains(q, "SCHEMA") {
					kind = "SCHEMA"
				}
				m.function("mo_key", "")
				m.exec("SET ROLE mo_owner", "CREATE TABLE public.mo_own(a integer)", "INSERT INTO public.mo_own VALUES (1)",
					"CREATE INDEX mo_i ON public.mo_own(public.mo_key(a))", "RESET ROLE")
				m.function("mo_key", maintenanceEscape)
				for _, prepared := range []bool{false, true} {
					m.wantRoute(q, prepared, maintenanceEnvironment, maintenanceRoleRefused, maintenanceContext("mo_key"))
					if got := m.text(maintenanceIndexes); got != left {
						m.Errorf("%s left %s, want %s", q, got, left)
					}
					m.exec("DROP INDEX IF EXISTS public.mo_i_ccnew")
				}
				m.exec("BEGIN")
				if got, want := m.observe(q, false), []string{"25001: REINDEX " + kind + " cannot run inside a transaction block"}; !reflect.DeepEqual(got, want) {
					m.Errorf("in a block: %q, want %q", got, want)
				}
				m.exec("ROLLBACK")
				m.function("mo_key", maintenanceReport)
				m.want(q, maintenanceEnvironment)
				if got := m.text(maintenanceIndexes); got != "mo_i:true" {
					m.Errorf("%s left %s", q, got)
				}
			})
		})
	}
}
