package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

// CURRENT_USER and CURRENT_ROLE of CREATE and ALTER POLICY name the owner of a
// definer function, SESSION_USER the session's user.
func TestReferenceRLSPolicyDefinerRoles(t *testing.T) {
	fixture.RoleMembershipCases(t, []string{"policy_definer_owner"}, func(s *fixture.RoleMembershipScenario) {
		s.Exec("GRANT USAGE ON SCHEMA public TO policy_definer_owner")
		s.Exec("CREATE TABLE t(id INTEGER)")
		s.Exec("ALTER TABLE t OWNER TO policy_definer_owner")
		s.Exec("CREATE POLICY altered ON t USING (true)")
		s.Exec(`CREATE FUNCTION define_policies() RETURNS void SECURITY DEFINER LANGUAGE plpgsql AS $$BEGIN
			CREATE POLICY created ON public.t TO CURRENT_USER USING (true);
			ALTER POLICY altered ON public.t TO SESSION_USER, CURRENT_ROLE; END$$`)
		s.Exec("ALTER FUNCTION define_policies() OWNER TO policy_definer_owner")
		s.Run(fixture.Select("SELECT define_policies()::text AS done", []string{"done"}, []string{"TEXT"}, [][]any{{""}}))
		policyOrderedRoles(s, "created", "{policy_definer_owner}")
		policyOrderedRoles(s, "altered", "{"+s.Bootstrap+",policy_definer_owner}")
		s.Exec("DROP FUNCTION define_policies()")
		s.Exec("DROP TABLE t")
	})
}
