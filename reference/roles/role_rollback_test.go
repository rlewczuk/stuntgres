package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

type roleRollbackRoute struct {
	name string
	run  func(*roleRollbackScenario, roleRollbackChange)
}

var roleRollbackCaughtRoutes = []roleRollbackRoute{
	{"do", func(s *roleRollbackScenario, c roleRollbackChange) {
		s.exec(s.actor, roleRollbackDo(roleRollbackCaught(c.routine())))
	}},
	{"function", func(s *roleRollbackScenario, c roleRollbackChange) {
		s.function("plpgsql", "BEGIN "+roleRollbackCaught(c.routine())+"; RETURN 1; END")
		s.exec(s.actor, "SELECT rrb_f()")
	}},
	{"procedure", func(s *roleRollbackScenario, c roleRollbackChange) {
		s.exec(s.actor, "CREATE OR REPLACE PROCEDURE rrb_p() LANGUAGE plpgsql AS $p$BEGIN "+roleRollbackCaught(c.routine())+"; END$p$")
		s.exec(s.actor, "CALL rrb_p()")
	}},
	{"nested", func(s *roleRollbackScenario, c roleRollbackChange) {
		// The inner block completes; only its parent rolls back.
		inner := "BEGIN " + c.routine() + "; EXCEPTION WHEN unique_violation THEN NULL; END"
		s.exec(s.actor, roleRollbackDo(roleRollbackCaught(inner)))
	}},
	{"transaction", func(s *roleRollbackScenario, c roleRollbackChange) {
		s.exec(s.actor, "BEGIN")
		s.exec(s.actor, roleRollbackDo(roleRollbackCaught(c.routine())))
		s.actorSees(roleRollbackBase, roleRollbackIdentity)
		s.exec(s.actor, "COMMIT")
	}},
}

var roleRollbackSavepointRoutes = []roleRollbackRoute{
	{"command", func(s *roleRollbackScenario, c roleRollbackChange) {
		s.exec(s.actor, "BEGIN")
		s.exec(s.actor, "SAVEPOINT mark")
		s.exec(s.actor, c.sql)
		s.actorSees(c.state(), c.wantIdentity())
		s.exec(s.actor, "ROLLBACK TO mark")
		s.actorSees(roleRollbackBase, roleRollbackIdentity)
		s.exec(s.actor, "COMMIT")
	}},
	{"failed_do", func(s *roleRollbackScenario, c roleRollbackChange) {
		s.exec(s.actor, "BEGIN")
		s.exec(s.actor, "SAVEPOINT mark")
		s.fails(s.actor, roleRollbackDo(roleRollbackFailed(c.routine())), "22012")
		s.exec(s.actor, "ROLLBACK TO mark")
		s.actorSees(roleRollbackBase, roleRollbackIdentity)
		s.exec(s.actor, "COMMIT")
	}},
}

var roleRollbackFailedRoutes = []roleRollbackRoute{
	{"do", func(s *roleRollbackScenario, c roleRollbackChange) {
		s.fails(s.actor, roleRollbackDo(roleRollbackFailed(c.routine())), "22012")
	}},
	{"plpgsql_function", func(s *roleRollbackScenario, c roleRollbackChange) {
		s.function("plpgsql", "BEGIN "+c.routine()+"; RETURN 0; END")
		s.fails(s.actor, "SELECT 1/rrb_f()", "22012")
	}},
	{"sql_function", func(s *roleRollbackScenario, c roleRollbackChange) {
		s.function("sql", c.sql+"; SELECT 0")
		s.fails(s.actor, "SELECT 1/rrb_f()", "22012")
	}},
	{"prepared", func(s *roleRollbackScenario, c roleRollbackChange) {
		s.function("plpgsql", "BEGIN "+c.routine()+"; RETURN 0; END")
		stmt, err := s.actor.PrepareContext(s.p.Ctx, "SELECT 1/rrb_f()")
		if err != nil {
			s.t.Fatal(err)
		}
		defer stmt.Close()
		_, err = stmt.ExecContext(s.p.Ctx)
		fixture.State(s.t, err, "22012")
	}},
	{"query_string", func(s *roleRollbackScenario, c roleRollbackChange) {
		s.fails(s.actor, c.sql+"; SELECT 1/0", "22012")
	}},
	{"before_trigger", func(s *roleRollbackScenario, c roleRollbackChange) { s.failedTrigger("BEFORE", c) }},
	{"after_trigger", func(s *roleRollbackScenario, c roleRollbackChange) { s.failedTrigger("AFTER", c) }},
	{"transaction", func(s *roleRollbackScenario, c roleRollbackChange) {
		s.exec(s.actor, "BEGIN")
		s.exec(s.actor, c.sql)
		s.fails(s.actor, "SELECT 1/0", "22012")
		// COMMIT of a failed transaction rolls back; lib/pq reports that.
		s.actor.ExecContext(s.p.Ctx, "COMMIT")
	}},
}

func (s *roleRollbackScenario) failedTrigger(when string, c roleRollbackChange) {
	s.t.Helper()
	s.exec(s.actor, "CREATE TABLE IF NOT EXISTS rrb_fired(i int)")
	s.exec(s.actor, "CREATE OR REPLACE FUNCTION rrb_trigger() RETURNS trigger LANGUAGE plpgsql AS $f$BEGIN "+roleRollbackFailed(c.routine())+"; RETURN NEW; END$f$")
	s.exec(s.actor, "CREATE OR REPLACE TRIGGER rrb_fire "+when+" INSERT ON rrb_fired FOR EACH ROW EXECUTE FUNCTION rrb_trigger()")
	s.fails(s.actor, "INSERT INTO rrb_fired VALUES(1)", "22012")
}

func roleRollbackMatrix(t *testing.T, routes []roleRollbackRoute, changes func(route string) []roleRollbackChange) {
	t.Helper()
	for _, route := range routes {
		t.Run(route.name, func(t *testing.T) {
			roleRollbackCases(t, func(s *roleRollbackScenario) {
				for _, c := range changes(route.name) {
					s.run(c.name, func() {
						route.run(s, c)
						s.unchanged()
					})
				}
			})
		})
	}
}

func TestReferenceRoleRollbackExceptionBlock(t *testing.T) {
	roleRollbackMatrix(t, roleRollbackCaughtRoutes, func(string) []roleRollbackChange { return roleRollbackChanges })
	// The same commands stay when their block completes.
	t.Run("completed", func(t *testing.T) {
		roleRollbackCases(t, func(s *roleRollbackScenario) {
			for _, c := range roleRollbackChanges {
				s.run(c.name, func() {
					s.exec(s.actor, roleRollbackDo("BEGIN "+c.routine()+"; EXCEPTION WHEN division_by_zero THEN NULL; END"))
					s.actorSees(c.state(), c.wantIdentity())
					s.peerSees(c.state())
				})
			}
		})
	})
}

func TestReferenceRoleRollbackSavepoint(t *testing.T) {
	roleRollbackMatrix(t, roleRollbackSavepointRoutes, func(route string) []roleRollbackChange {
		if route == "command" {
			return append([]roleRollbackChange{roleRollbackLocalRole}, roleRollbackChanges...)
		}
		return roleRollbackChanges
	})
}

func TestReferenceRoleRollbackFailedStatement(t *testing.T) {
	roleRollbackMatrix(t, roleRollbackFailedRoutes, func(route string) []roleRollbackChange {
		if route == "transaction" {
			return append([]roleRollbackChange{roleRollbackLocalRole}, roleRollbackChanges...)
		}
		return roleRollbackChanges
	})
}

func TestReferenceRoleRollbackSharedSettings(t *testing.T) {
	base := "database owner=bootstrap limit=-1"
	routes := []roleRollbackRoute{
		{"exception_block", roleRollbackCaughtRoutes[0].run},
		{"savepoint", roleRollbackSavepointRoutes[0].run},
		{"failed_statement", roleRollbackFailedRoutes[0].run},
		{"failed_transaction", roleRollbackFailedRoutes[len(roleRollbackFailedRoutes)-1].run},
	}
	for _, route := range routes {
		t.Run(route.name, func(t *testing.T) {
			roleRollbackCases(t, func(s *roleRollbackScenario) {
				for _, c := range []roleRollbackChange{
					{name: "database_setting", sql: "ALTER DATABASE " + s.database + " SET statement_timeout='99s'", adds: []string{"setting DATABASE {statement_timeout=99s}"}},
					{name: "database_owner", sql: "ALTER DATABASE " + s.database + " OWNER TO rrb_b", drops: []string{base},
						adds: []string{"database owner=rrb_b limit=-1"}},
					{name: "database_limit", sql: "ALTER DATABASE " + s.database + " CONNECTION LIMIT 50", drops: []string{base},
						adds: []string{"database owner=bootstrap limit=50"}},
					{name: "database_grant", sql: "GRANT CREATE ON DATABASE " + s.database + " TO rrb_b", adds: []string{"database grant rrb_b CREATE"}},
					{name: "parameter_grant", sql: "GRANT SET ON PARAMETER log_statement TO rrb_b", adds: []string{"parameter grant log_statement rrb_b SET"}},
				} {
					s.run(c.name, func() {
						route.run(s, c)
						s.unchanged()
					})
				}
			})
		})
	}
}

func TestReferenceRoleRollbackProcedureTransaction(t *testing.T) {
	alter := roleRollbackChanges[1]
	for _, c := range []struct {
		name, body, state string
		want              roleRollbackChange
	}{
		{"commit_then_error", "ALTER ROLE rrb_b CREATEDB LOGIN CONNECTION LIMIT 7; COMMIT; CREATE ROLE rrb_new; GRANT rrb_a TO rrb_c; RAISE division_by_zero", "22012", alter},
		{"rollback_between", "DROP ROLE rrb_b; CREATE ROLE rrb_new; GRANT rrb_a TO rrb_c; ROLLBACK; ALTER ROLE rrb_b CREATEDB LOGIN CONNECTION LIMIT 7", "", alter},
		{"rollback_then_error", "CREATE ROLE rrb_new; COMMENT ON ROLE rrb_b IS 'lost'; ROLLBACK; ALTER ROLE rrb_b CREATEDB LOGIN CONNECTION LIMIT 7; COMMIT; DROP ROLE rrb_b; RAISE division_by_zero", "22012", alter},
		{"identity_rollback", "SET SESSION AUTHORIZATION rrb_b; ROLLBACK", "", roleRollbackChange{}},
		{"identity_commit_then_error", "SET SESSION AUTHORIZATION rrb_b; COMMIT; SET SESSION AUTHORIZATION rrb_c; RAISE division_by_zero", "22012", roleRollbackChange{identity: "rrb_b/rrb_b/none"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			roleRollbackCases(t, func(s *roleRollbackScenario) {
				s.exec(s.actor, "CREATE PROCEDURE rrb_p() LANGUAGE plpgsql AS $p$BEGIN "+c.body+"; END$p$")
				for _, call := range []struct{ name, sql string }{{"do", roleRollbackDo(c.body)}, {"call", "CALL rrb_p()"}} {
					s.run(call.name, func() {
						s.fails(s.actor, call.sql, c.state)
						s.actorSees(c.want.state(), c.want.wantIdentity())
						s.peerSees(c.want.state())
					})
				}
			})
		})
	}
}

func TestReferenceRoleRollbackKeepsOuterChanges(t *testing.T) {
	create := roleRollbackChanges[0]
	roleRollbackCases(t, func(s *roleRollbackScenario) {
		for _, c := range []struct {
			name, body string
			want       roleRollbackChange
		}{
			{"before_inside_after", "CREATE ROLE rrb_new; " +
				roleRollbackCaught("ALTER ROLE rrb_new CREATEDB; DROP ROLE rrb_b; GRANT rrb_a TO rrb_new; COMMENT ON ROLE rrb_c IS 'lost'") +
				"; GRANT rrb_a TO rrb_c", roleRollbackChange{adds: append([]string{"grant rrb_a to rrb_c admin=false"}, create.adds...)}},
			{"same_name_inside", "CREATE ROLE rrb_new; " + roleRollbackCaught("DROP ROLE rrb_new; CREATE ROLE rrb_new CREATEDB LOGIN"), create},
			{"same_name_after", roleRollbackCaught("CREATE ROLE rrb_new CREATEDB LOGIN") + "; CREATE ROLE rrb_new", create},
			{"dropped_name_inside", roleRollbackCaught("DROP ROLE rrb_b; CREATE ROLE rrb_b CREATEDB"), roleRollbackChange{}},
			{"duplicate_object", "BEGIN GRANT rrb_a TO rrb_c; CREATE ROLE rrb_b; EXCEPTION WHEN duplicate_object THEN NULL; END; CREATE ROLE rrb_new", create},
			{"undefined_object", "BEGIN REVOKE rrb_a FROM rrb_b; DROP ROLE rrb_missing; EXCEPTION WHEN undefined_object THEN NULL; END; CREATE ROLE rrb_new", create},
		} {
			s.run(c.name, func() {
				const identities = `SELECT rolname||' '||oid::text FROM pg_roles WHERE rolname IN ('rrb_a','rrb_b','rrb_c')`
				before := s.items(s.peer, identities)
				s.exec(s.actor, roleRollbackDo(c.body))
				s.actorSees(c.want.state(), roleRollbackIdentity)
				s.peerSees(c.want.state())
				s.compare("role OIDs: second session", s.items(s.peer, identities), before)
			})
		}
	})
}
