package reference_test

import (
	"testing"
)

const roleRollbackObjectsSQL = `SELECT item FROM (
	SELECT 'role '||rolname||' createdb='||rolcreatedb::text AS item FROM pg_roles WHERE rolname LIKE 'rrb\_new%'
	UNION ALL SELECT 'member '||r.rolname||' '||m.rolname
		FROM pg_auth_members a JOIN pg_roles r ON r.oid=a.roleid JOIN pg_roles m ON m.oid=a.member WHERE r.rolname LIKE 'rrb\_new%'
	UNION ALL SELECT 'schema '||n.nspname||' '||CASE WHEN r.rolname LIKE 'rrb\_%' THEN r.rolname::text ELSE 'bootstrap' END
		FROM pg_namespace n JOIN pg_roles r ON r.oid=n.nspowner WHERE n.nspname LIKE 'rrb\_%'
	UNION ALL SELECT 'table '||c.relname||' '||CASE WHEN r.rolname LIKE 'rrb\_%' THEN r.rolname::text ELSE 'bootstrap' END
		FROM pg_class c JOIN pg_roles r ON r.oid=c.relowner WHERE c.relkind='r' AND c.relname LIKE 'rrb\_%'
	UNION ALL SELECT 'table grant '||c.relname||' '||r.rolname||' '||x.privilege_type
		FROM pg_class c CROSS JOIN LATERAL aclexplode(c.relacl) x JOIN pg_roles r ON r.oid=x.grantee
		WHERE c.relkind='r' AND c.relname LIKE 'rrb\_%' AND r.rolname LIKE 'rrb\_%' AND r.oid<>c.relowner
	UNION ALL SELECT 'policy '||policyname||' '||roles::text FROM pg_policies WHERE policyname LIKE 'rrb\_%'
	UNION ALL SELECT 'default grant '||r.rolname||' '||x.privilege_type
		FROM pg_default_acl d CROSS JOIN LATERAL aclexplode(d.defaclacl) x JOIN pg_roles r ON r.oid=x.grantee WHERE r.rolname LIKE 'rrb\_%'
	UNION ALL SELECT 'data '||i::text FROM rrb_t0
) items`

func (s *roleRollbackScenario) objects(want []string) {
	s.t.Helper()
	s.compare("acting session", s.items(s.actor, roleRollbackObjectsSQL), want)
	s.compare("second session", s.items(s.peer, roleRollbackObjectsSQL), want)
}

func (s *roleRollbackScenario) resetObjects() {
	s.t.Helper()
	s.exec(s.actor, "ROLLBACK")
	s.exec(s.actor, `DO $$DECLARE r name; BEGIN FOR r IN SELECT rolname FROM pg_roles WHERE rolname LIKE 'rrb\_%' LOOP EXECUTE format('DROP OWNED BY %I CASCADE', r); END LOOP; END$$`)
	for _, q := range []string{"DROP SCHEMA IF EXISTS rrb_s, rrb_s2 CASCADE", "DROP TABLE IF EXISTS rrb_t, rrb_t0"} {
		s.exec(s.actor, q)
	}
}

// Role and object commands of one statement form one unit: each sees the ones
// before it, and they stay or go together.
func TestReferenceRoleRollbackMixedObjects(t *testing.T) {
	base := []string{"table rrb_t0 bootstrap"}
	const newRole, newRole2 = "role rrb_new createdb=false", "role rrb_new2 createdb=false"
	routes := []struct {
		name string
		kept bool
		run  func(s *roleRollbackScenario, body string)
	}{
		{"completed", true, func(s *roleRollbackScenario, body string) { s.exec(s.actor, roleRollbackDo(body)) }},
		{"transaction", true, func(s *roleRollbackScenario, body string) {
			s.exec(s.actor, "BEGIN")
			s.exec(s.actor, roleRollbackDo(body))
			s.exec(s.actor, "COMMIT")
		}},
		{"caught", false, func(s *roleRollbackScenario, body string) {
			s.exec(s.actor, roleRollbackDo(roleRollbackCaught(body)))
		}},
		{"failed", false, func(s *roleRollbackScenario, body string) {
			s.fails(s.actor, roleRollbackDo(roleRollbackFailed(body)), "22012")
		}},
	}
	for _, route := range routes {
		t.Run(route.name, func(t *testing.T) {
			roleRollbackCases(t, func(s *roleRollbackScenario) {
				for _, c := range []struct {
					name, body string
					want       []string
				}{
					{"schema_owner", "CREATE ROLE rrb_new; CREATE SCHEMA rrb_s AUTHORIZATION rrb_new",
						[]string{newRole, "schema rrb_s rrb_new"}},
					{"schema_before_and_after", "CREATE SCHEMA rrb_s; CREATE ROLE rrb_new; CREATE SCHEMA rrb_s2 AUTHORIZATION rrb_new",
						[]string{newRole, "schema rrb_s bootstrap", "schema rrb_s2 rrb_new"}},
					{"table_owners", "CREATE ROLE rrb_new; CREATE TABLE rrb_t(i int); ALTER TABLE rrb_t OWNER TO rrb_new; CREATE ROLE rrb_new2; ALTER TABLE rrb_t OWNER TO rrb_new2",
						[]string{newRole, newRole2, "table rrb_t rrb_new2"}},
					{"grantees", "CREATE ROLE rrb_new; GRANT SELECT ON rrb_t0 TO rrb_new; CREATE ROLE rrb_new2; GRANT INSERT ON rrb_t0 TO rrb_new2",
						[]string{newRole, newRole2, "table grant rrb_t0 rrb_new SELECT", "table grant rrb_t0 rrb_new2 INSERT"}},
					{"grant_then_alter", "CREATE ROLE rrb_new; GRANT SELECT ON rrb_t0 TO rrb_new; ALTER ROLE rrb_new CREATEDB",
						[]string{"role rrb_new createdb=true", "table grant rrb_t0 rrb_new SELECT"}},
					{"members", "CREATE ROLE rrb_new; CREATE SCHEMA rrb_s; CREATE ROLE rrb_new2; GRANT rrb_new TO rrb_new2",
						[]string{newRole, newRole2, "member rrb_new rrb_new2", "schema rrb_s bootstrap"}},
					{"policy_role", "CREATE ROLE rrb_new; CREATE POLICY rrb_policy ON rrb_t0 TO rrb_new",
						[]string{newRole, "policy rrb_policy {rrb_new}"}},
					{"default_privileges", "CREATE ROLE rrb_new; ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO rrb_new",
						[]string{newRole, "default grant rrb_new SELECT"}},
					{"inserts", "INSERT INTO rrb_t0 VALUES(1); CREATE ROLE rrb_new; INSERT INTO rrb_t0 VALUES(2); GRANT SELECT ON rrb_t0 TO rrb_new; INSERT INTO rrb_t0 VALUES(3)",
						[]string{newRole, "table grant rrb_t0 rrb_new SELECT", "data 1", "data 2", "data 3"}},
					{"drop_after_revoke", "CREATE ROLE rrb_new; GRANT SELECT ON rrb_t0 TO rrb_new; REVOKE SELECT ON rrb_t0 FROM rrb_new; DROP ROLE rrb_new; CREATE ROLE rrb_new2",
						[]string{newRole2}},
					{"act_as_new_role", "CREATE ROLE rrb_new; CREATE SCHEMA rrb_s AUTHORIZATION rrb_new; SET ROLE rrb_new; CREATE TABLE rrb_s.rrb_t(i int); RESET ROLE",
						[]string{newRole, "schema rrb_s rrb_new", "table rrb_t rrb_new"}},
					// All three kinds of command, a rolled back block with all three, and all three again.
					{"around_rollback", "CREATE TABLE rrb_t(i int); CREATE ROLE rrb_new; GRANT SELECT ON rrb_t TO rrb_new; " +
						roleRollbackCaught("CREATE SCHEMA rrb_s; CREATE ROLE rrb_new2; GRANT INSERT ON rrb_t TO rrb_new2; ALTER TABLE rrb_t OWNER TO rrb_new2") +
						"; CREATE SCHEMA rrb_s2 AUTHORIZATION rrb_new; ALTER ROLE rrb_new CREATEDB; GRANT UPDATE ON rrb_t TO rrb_new",
						[]string{"role rrb_new createdb=true", "schema rrb_s2 rrb_new", "table rrb_t bootstrap", "table grant rrb_t rrb_new SELECT", "table grant rrb_t rrb_new UPDATE"}},
					{"same_names_around_rollback", "CREATE ROLE rrb_new; GRANT SELECT ON rrb_t0 TO rrb_new; CREATE SCHEMA rrb_s2; " +
						roleRollbackCaught("CREATE ROLE rrb_new2 CREATEDB; GRANT INSERT ON rrb_t0 TO rrb_new2; CREATE SCHEMA rrb_s AUTHORIZATION rrb_new2; CREATE TABLE rrb_t(i int)") +
						"; CREATE ROLE rrb_new2; GRANT UPDATE ON rrb_t0 TO rrb_new2; CREATE SCHEMA rrb_s AUTHORIZATION rrb_new; CREATE TABLE rrb_t(i int); ALTER TABLE rrb_t OWNER TO rrb_new2",
						[]string{newRole, newRole2, "schema rrb_s rrb_new", "schema rrb_s2 bootstrap", "table rrb_t rrb_new2", "table grant rrb_t0 rrb_new SELECT", "table grant rrb_t0 rrb_new2 UPDATE"}},
					{"rollback_first", roleRollbackCaught("GRANT SELECT ON rrb_t0 TO rrb_b; CREATE SCHEMA rrb_s; CREATE ROLE rrb_new2") +
						"; GRANT INSERT ON rrb_t0 TO rrb_b; CREATE SCHEMA rrb_s AUTHORIZATION rrb_b; CREATE ROLE rrb_new",
						[]string{newRole, "schema rrb_s rrb_b", "table grant rrb_t0 rrb_b INSERT"}},
					{"rolled_back_removal", "GRANT SELECT ON rrb_t0 TO rrb_c; CREATE ROLE rrb_new; CREATE TABLE rrb_t(i int); INSERT INTO rrb_t0 VALUES(1); " +
						roleRollbackCaught("REVOKE SELECT ON rrb_t0 FROM rrb_c; DROP ROLE rrb_new; DROP TABLE rrb_t; ALTER TABLE rrb_t0 ADD COLUMN j int; INSERT INTO rrb_t0 VALUES(2)") +
						"; GRANT INSERT ON rrb_t0 TO rrb_new; ALTER TABLE rrb_t OWNER TO rrb_new; CREATE ROLE rrb_new2; INSERT INTO rrb_t0 VALUES(3)",
						[]string{newRole, newRole2, "table rrb_t rrb_new", "table grant rrb_t0 rrb_c SELECT", "table grant rrb_t0 rrb_new INSERT", "data 1", "data 3"}},
				} {
					s.run(c.name, func() {
						s.resetObjects()
						// The next case drops the roles this one's objects depend on.
						defer s.resetObjects()
						s.exec(s.actor, "CREATE TABLE rrb_t0(i int)")
						route.run(s, c.body)
						want := base
						if route.kept {
							want = append([]string{base[0]}, c.want...)
						}
						s.objects(want)
					})
				}
			})
		})
	}
}
