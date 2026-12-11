package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceInfoRoutineColumnUsageVisibility(t *testing.T) {
	rcuScenario(t, func(c *rcuCase) {
		for _, role := range rcuRoles {
			q := "CREATE ROLE " + role
			if role == "rcu_noinherit" {
				q += " NOINHERIT"
			}
			c.exec(q)
		}
		c.exec(
			"CREATE SCHEMA rcu_private", "CREATE TABLE rcu_private.t(a integer,b integer)",
			"CREATE FUNCTION rcu_private.r() RETURNS integer BEGIN ATOMIC SELECT a FROM rcu_private.t WHERE b>0; END",
			"REVOKE ALL ON SCHEMA rcu_private FROM PUBLIC", "REVOKE ALL ON FUNCTION rcu_private.r() FROM PUBLIC",
			"ALTER TABLE rcu_private.t OWNER TO rcu_owner", "ALTER FUNCTION rcu_private.r() OWNER TO rcu_routine_owner",
			"GRANT SELECT ON rcu_private.t TO rcu_reader", "GRANT SELECT(a) ON rcu_private.t TO rcu_set",
			"GRANT EXECUTE ON FUNCTION rcu_private.r() TO rcu_reader",
			"GRANT rcu_owner TO rcu_set WITH INHERIT FALSE, SET TRUE", "GRANT rcu_owner TO rcu_noinherit",
			"GRANT rcu_owner TO rcu_middle WITH INHERIT TRUE, SET TRUE", "GRANT rcu_middle TO rcu_leaf WITH INHERIT TRUE, SET TRUE",
			"GRANT rcu_middle TO rcu_broken WITH INHERIT FALSE, SET TRUE",
		)
		where := "routine_schema='rcu_private'"
		want := [][]any{c.row("rcu_private", "r", "", "rcu_private", "t", "a"), c.row("rcu_private", "r", "", "rcu_private", "t", "b")}
		var routineOID int64
		if err := c.conn.QueryRowContext(c.p.Ctx, "SELECT 'rcu_private.r()'::regprocedure::oid").Scan(&routineOID); err != nil || routineOID <= 0 {
			t.Fatalf("routine oid=%d error=%v", routineOID, err)
		}
		actor := func(role string, rows [][]any) {
			c.exec("SET SESSION AUTHORIZATION " + role)
			c.check(where, rows)
			c.exec("RESET SESSION AUTHORIZATION")
		}
		c.check(where, want)
		for _, role := range []string{"rcu_owner", "rcu_middle", "rcu_leaf"} {
			actor(role, want)
		}
		for _, role := range []string{"rcu_reader", "rcu_set", "rcu_noinherit", "rcu_broken", "rcu_routine_owner"} {
			actor(role, nil)
		}
		c.exec("SET SESSION AUTHORIZATION rcu_owner")
		c.run(fixture.Select("SELECT has_schema_privilege('rcu_private','USAGE') AS schema_usage,has_function_privilege($1::oid,'EXECUTE') AS routine_execute", []string{"schema_usage", "routine_execute"}, []string{"BOOL", "BOOL"}, [][]any{{false, false}}, routineOID))
		c.check(where, want) // Private routine identity is intentionally visible.
		c.exec("RESET SESSION AUTHORIZATION")
		admin, err := c.b.DB.Conn(c.p.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer admin.Close()
		adminExec := func(q string) { fixture.RunStep(t, c.p.Ctx, admin, c.b.Recorder, fixture.Exec(q, 0)) }
		c.exec("SET SESSION AUTHORIZATION rcu_reader")
		held := c.held(where)
		held(nil)
		adminExec("GRANT rcu_owner TO rcu_reader WITH INHERIT TRUE, SET TRUE")
		held(want)
		adminExec("REVOKE rcu_owner FROM rcu_reader")
		held(nil)
		adminExec("ALTER TABLE rcu_private.t OWNER TO rcu_reader")
		held(want)
		adminExec("ALTER TABLE rcu_private.t OWNER TO rcu_owner")
		held(nil)
		c.exec("RESET SESSION AUTHORIZATION", "SET SESSION AUTHORIZATION rcu_set")
		held(nil)
		c.exec("SET ROLE rcu_owner")
		held(want)
		c.exec("RESET ROLE")
		held(nil)
		c.exec("RESET SESSION AUTHORIZATION", "ALTER TABLE rcu_private.t OWNER TO rcu_noinherit")
		actor("rcu_noinherit", want)
		actor("rcu_owner", nil)
	})
}
