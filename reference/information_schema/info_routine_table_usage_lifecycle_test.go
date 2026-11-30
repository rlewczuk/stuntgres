package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceInfoRoutineTableUsageLifecycle(t *testing.T) {
	rtuScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, database string) {
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
		rtuSetup(t, p, b, c,
			"CREATE SCHEMA rtu_moved",
			"CREATE TABLE rtu_life_t(a integer,b integer)",
			"CREATE TABLE rtu_life_q(a integer)",
			"CREATE TABLE rtu_life_unrelated(a integer)",
			"CREATE FUNCTION rtu_life_use() RETURNS integer BEGIN ATOMIC SELECT a FROM rtu_life_t; END",
			"CREATE FUNCTION rtu_life_keep() RETURNS integer BEGIN ATOMIC SELECT a FROM rtu_life_q; END",
			"CREATE FUNCTION rtu_life_quoted() RETURNS integer LANGUAGE SQL AS $$SELECT a FROM rtu_life_t$$")
		id := rsuIdentity(t, p, c, "public", "rtu_life_use", "")
		keepID := rsuIdentity(t, p, c, "public", "rtu_life_keep", "")
		keep := rsuRow(database, "public", "rtu_life_keep", keepID, "public", "rtu_life_q")
		where := "routine_name LIKE 'rtu_life_%'"
		step := func(schema, name, identity, tableSchema, table string) fixture.Step {
			return rtuProjection(b.PG, where, [][]any{rsuRow(database, schema, name, identity, tableSchema, table), keep})
		}
		held := rsuHeld(t, p, c, b.Recorder, step("public", "rtu_life_use", id, "public", "rtu_life_t").Query)
		held(step("public", "rtu_life_use", id, "public", "rtu_life_t"))
		rtuSetup(t, p, b, c, "ALTER TABLE rtu_life_t DROP COLUMN b", "ALTER TABLE rtu_life_t RENAME COLUMN a TO renamed")
		held(step("public", "rtu_life_use", id, "public", "rtu_life_t"))
		rtuSetup(t, p, b, c, "ALTER TABLE rtu_life_t RENAME TO rtu_life_renamed", "ALTER TABLE rtu_life_renamed SET SCHEMA rtu_moved")
		held(step("public", "rtu_life_use", id, "rtu_moved", "rtu_life_renamed"))
		rtuSetup(t, p, b, c, "ALTER FUNCTION rtu_life_use() RENAME TO rtu_life_new", "ALTER FUNCTION rtu_life_new() SET SCHEMA rtu_moved")
		newID := rsuIdentity(t, p, c, "rtu_moved", "rtu_life_new", "")
		// Same identity suffix, new live prefix; independently re-resolve it.
		if newID[len("rtu_life_new"):] != id[len("rtu_life_use"):] {
			t.Fatalf("renamed identity %s -> %s", id, newID)
		}
		held(step("rtu_moved", "rtu_life_new", newID, "rtu_moved", "rtu_life_renamed"))
		rtuSetup(t, p, b, c, "DROP TABLE rtu_life_unrelated")
		held(step("rtu_moved", "rtu_life_new", newID, "rtu_moved", "rtu_life_renamed"))
		// RESTRICT on a used column must reject the same real dependent.
		d := fixture.ControlsReferenceDiagnostic("2BP01", "cannot drop column renamed of table rtu_moved.rtu_life_renamed because other objects depend on it")
		d.Detail = "function rtu_moved.rtu_life_new() depends on column renamed of table rtu_moved.rtu_life_renamed"
		d.Hint = "Use DROP ... CASCADE to drop the dependent objects too."
		run(fixture.ErrorDiagnostic("ALTER TABLE rtu_moved.rtu_life_renamed DROP COLUMN renamed RESTRICT", d))
		held(step("rtu_moved", "rtu_life_new", newID, "rtu_moved", "rtu_life_renamed"))
		rtuSetup(t, p, b, c, "DROP FUNCTION rtu_moved.rtu_life_new()", "CREATE FUNCTION rtu_life_use() RETURNS integer BEGIN ATOMIC SELECT a FROM rtu_life_q; END")
		recreated := rsuIdentity(t, p, c, "public", "rtu_life_use", "")
		if recreated == id {
			t.Fatal("dropped routine identity reused")
		}
		held(step("public", "rtu_life_use", recreated, "public", "rtu_life_q"))
		rtuSetup(t, p, b, c, "DROP TABLE rtu_moved.rtu_life_renamed")
		held(step("public", "rtu_life_use", recreated, "public", "rtu_life_q"))
		rtuSetup(t, p, b, c, "DROP FUNCTION rtu_life_use()")
		held(rtuProjection(b.PG, where, [][]any{keep}))
		rtuSetup(t, p, b, c, "ALTER TABLE rtu_life_q DROP COLUMN a CASCADE")
		held(rtuProjection(b.PG, where, nil))
		run(fixture.Select("SELECT proname FROM pg_catalog.pg_proc WHERE proname IN ('rtu_life_use','rtu_life_keep','rtu_life_quoted') ORDER BY proname", []string{"proname"}, []string{"NAME"}, [][]any{{"rtu_life_quoted"}}))
	})
}
