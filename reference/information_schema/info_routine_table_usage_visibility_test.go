package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceInfoRoutineTableUsageVisibility(t *testing.T) {
	rtuScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, database string) {
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
		for _, role := range rtuRoles {
			q := "CREATE ROLE " + role
			if role == "rtu_noinherit" {
				q += " NOINHERIT"
			}
			rtuSetup(t, p, b, c, q)
		}
		rtuSetup(t, p, b, c,
			"CREATE SCHEMA rtu_private",
			"CREATE TABLE public.rtu_vis_t(a integer)",
			"CREATE FUNCTION rtu_private.r() RETURNS integer BEGIN ATOMIC SELECT a FROM public.rtu_vis_t; END",
			"ALTER FUNCTION rtu_private.r() OWNER TO rtu_source",
			"ALTER TABLE rtu_vis_t OWNER TO rtu_owner",
			"REVOKE ALL ON SCHEMA rtu_private FROM PUBLIC",
			"REVOKE ALL ON FUNCTION rtu_private.r() FROM PUBLIC",
			"GRANT USAGE ON SCHEMA rtu_private TO rtu_source,rtu_reader",
			"GRANT EXECUTE ON FUNCTION rtu_private.r() TO rtu_reader",
			"GRANT SELECT ON rtu_vis_t TO rtu_source,rtu_reader",
			"GRANT SELECT(a) ON rtu_vis_t TO rtu_set",
			"GRANT rtu_owner TO rtu_set WITH INHERIT FALSE, SET TRUE",
			"GRANT rtu_owner TO rtu_noinherit",
			"GRANT rtu_owner TO rtu_middle WITH INHERIT TRUE, SET TRUE",
			"GRANT rtu_middle TO rtu_leaf WITH INHERIT TRUE, SET TRUE")
		id := rsuIdentity(t, p, c, "rtu_private", "r", "")
		visible := rtuProjection(b.PG, "routine_schema='rtu_private'", [][]any{rsuRow(database, "rtu_private", "r", id, "public", "rtu_vis_t")})
		hidden := rtuProjection(b.PG, "routine_schema='rtu_private'", nil)
		run(visible)
		actor := func(role string, expected fixture.Step) {
			rtuSetup(t, p, b, c, "SET SESSION AUTHORIZATION "+role)
			run(expected)
			run(fixture.Prepared(expected))
			rtuSetup(t, p, b, c, "RESET SESSION AUTHORIZATION")
		}
		for _, role := range []string{"rtu_owner", "rtu_middle", "rtu_leaf"} {
			actor(role, visible)
		}
		for _, role := range []string{"rtu_source", "rtu_reader", "rtu_set", "rtu_noinherit"} {
			actor(role, hidden)
		}
		admin, err := b.DB.Conn(p.Ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer admin.Close()
		adminRun := func(q string) { fixture.RunStep(t, p.Ctx, admin, b.Recorder, fixture.Exec(q, 0)) }
		rtuSetup(t, p, b, c, "SET SESSION AUTHORIZATION rtu_reader")
		held := rsuHeld(t, p, c, b.Recorder, hidden.Query)
		held(hidden)
		adminRun("REVOKE USAGE ON SCHEMA rtu_private FROM rtu_reader")
		adminRun("REVOKE EXECUTE ON FUNCTION rtu_private.r() FROM rtu_reader")
		adminRun("GRANT rtu_owner TO rtu_reader WITH INHERIT TRUE, SET TRUE")
		held(visible) // Hidden caller is still fully disclosed by target ownership.
		adminRun("REVOKE rtu_owner FROM rtu_reader")
		held(hidden)
		rtuSetup(t, p, b, c, "RESET SESSION AUTHORIZATION", "SET SESSION AUTHORIZATION rtu_set")
		held(hidden)
		rtuSetup(t, p, b, c, "SET ROLE rtu_owner")
		held(visible)
		rtuSetup(t, p, b, c, "RESET ROLE")
		held(hidden)
		rtuSetup(t, p, b, c, "RESET SESSION AUTHORIZATION", "ALTER TABLE rtu_vis_t OWNER TO rtu_noinherit")
		actor("rtu_noinherit", visible)
		actor("rtu_owner", hidden)
	})
}
