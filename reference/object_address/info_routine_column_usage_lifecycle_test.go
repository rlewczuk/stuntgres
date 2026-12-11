package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceInfoRoutineColumnUsageLifecycle(t *testing.T) {
	rcuScenario(t, func(c *rcuCase) {
		c.exec("CREATE SCHEMA rcu_moved", "CREATE TABLE rcu_life_t(a integer,b integer,unused integer)",
			"CREATE TABLE rcu_life_keep_t(a integer)",
			"CREATE FUNCTION rcu_life_r() RETURNS integer BEGIN ATOMIC SELECT a FROM rcu_life_t; END",
			"CREATE FUNCTION rcu_life_keep() RETURNS integer BEGIN ATOMIC SELECT a FROM rcu_life_keep_t; END")
		where := "routine_name IN ('rcu_life_r','rcu_life_renamed','rcu_life_keep')"
		keep := c.row("public", "rcu_life_keep", "", "public", "rcu_life_keep_t", "a")
		id := rcuIdentity(t, c.p, c.conn, "public", "rcu_life_r", "")
		held := c.held(where)
		check := func(schema, routine, tableSchema, table, column string) {
			want := [][]any{c.row(schema, routine, "", tableSchema, table, column), keep}
			c.check(where, want)
			held(want)
		}
		check("public", "rcu_life_r", "public", "rcu_life_t", "a")
		c.exec("ALTER TABLE rcu_life_t RENAME COLUMN a TO renamed_a", "ALTER TABLE rcu_life_t DROP COLUMN unused")
		check("public", "rcu_life_r", "public", "rcu_life_t", "renamed_a")
		c.exec("ALTER TABLE rcu_life_t RENAME TO rcu_life_renamed_t", "ALTER TABLE rcu_life_renamed_t SET SCHEMA rcu_moved")
		check("public", "rcu_life_r", "rcu_moved", "rcu_life_renamed_t", "renamed_a")
		c.exec("ALTER FUNCTION rcu_life_r() RENAME TO rcu_life_renamed", "ALTER FUNCTION rcu_life_renamed() SET SCHEMA rcu_moved")
		renamedID := rcuIdentity(t, c.p, c.conn, "rcu_moved", "rcu_life_renamed", "")
		if renamedID != "rcu_life_renamed"+id[len("rcu_life_r"):] {
			t.Fatalf("rename identity=%s old=%s", renamedID, id)
		}
		check("rcu_moved", "rcu_life_renamed", "rcu_moved", "rcu_life_renamed_t", "renamed_a")
		c.exec("CREATE OR REPLACE FUNCTION rcu_moved.rcu_life_renamed() RETURNS integer BEGIN ATOMIC SELECT b FROM rcu_moved.rcu_life_renamed_t; END")
		if got := rcuIdentity(t, c.p, c.conn, "rcu_moved", "rcu_life_renamed", ""); got != renamedID {
			t.Fatalf("replace identity=%s want=%s", got, renamedID)
		}
		check("rcu_moved", "rcu_life_renamed", "rcu_moved", "rcu_life_renamed_t", "b")
		c.exec("ALTER TABLE rcu_moved.rcu_life_renamed_t DROP COLUMN renamed_a", "DROP FUNCTION rcu_moved.rcu_life_renamed()")
		held([][]any{keep})
		c.exec("CREATE FUNCTION rcu_moved.rcu_life_renamed() RETURNS integer BEGIN ATOMIC SELECT b FROM rcu_moved.rcu_life_renamed_t; END")
		if got := rcuIdentity(t, c.p, c.conn, "rcu_moved", "rcu_life_renamed", ""); got == renamedID {
			t.Fatal("recreated routine retained dropped identity")
		}
		check("rcu_moved", "rcu_life_renamed", "rcu_moved", "rcu_life_renamed_t", "b")
		c.exec("DROP TABLE rcu_moved.rcu_life_renamed_t CASCADE")
		held([][]any{keep})
		c.check(where, [][]any{keep})
		c.run(fixture.Select("SELECT proname FROM pg_catalog.pg_proc WHERE proname='rcu_life_renamed'", []string{"proname"}, []string{"NAME"}, nil))
	})
}

func TestReferenceInfoRoutineColumnUsageFeatureSmoke(t *testing.T) {
	rcuScenario(t, func(c *rcuCase) {
		c.exec("CREATE TABLE rcu_smoke_t(a integer,b integer)",
			"CREATE FUNCTION rcu_smoke_body() RETURNS integer BEGIN ATOMIC SELECT a FROM rcu_smoke_t WHERE b>0; END",
			"CREATE FUNCTION rcu_smoke_default(x integer DEFAULT (NULL::rcu_smoke_t).a) RETURNS integer LANGUAGE SQL AS $$SELECT x$$",
			"CREATE FUNCTION rcu_smoke_quoted() RETURNS integer LANGUAGE SQL AS $$SELECT a FROM rcu_smoke_t$$")
		where := "routine_name LIKE 'rcu_smoke_%'"
		held := c.held(where)
		check := func(column string) {
			want := [][]any{c.row("public", "rcu_smoke_body", "", "public", "rcu_smoke_t", column), c.row("public", "rcu_smoke_body", "", "public", "rcu_smoke_t", "b"), c.row("public", "rcu_smoke_default", "integer", "public", "rcu_smoke_t", column)}
			c.check(where, want)
			held(want)
		}
		check("a")
		c.exec("ALTER TABLE rcu_smoke_t RENAME COLUMN a TO renamed_a")
		check("renamed_a")
		d := fixture.ControlsReferenceDiagnostic("2BP01", "cannot drop column renamed_a of table rcu_smoke_t because other objects depend on it")
		d.Detail = "function rcu_smoke_body() depends on column renamed_a of table rcu_smoke_t\nfunction rcu_smoke_default(integer) depends on column renamed_a of table rcu_smoke_t"
		d.Hint = "Use DROP ... CASCADE to drop the dependent objects too."
		c.run(fixture.ErrorDiagnostic("ALTER TABLE rcu_smoke_t DROP COLUMN renamed_a RESTRICT", d))
		check("renamed_a")
		c.exec("ALTER TABLE rcu_smoke_t DROP COLUMN renamed_a CASCADE")
		c.check(where, nil)
		held(nil)
		c.run(fixture.Select("SELECT proname FROM pg_catalog.pg_proc WHERE proname LIKE 'rcu_smoke_%'", []string{"proname"}, []string{"NAME"}, [][]any{{"rcu_smoke_quoted"}}))
	})
}
