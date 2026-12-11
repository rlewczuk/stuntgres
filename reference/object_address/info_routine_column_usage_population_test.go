package reference_test

import (
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceInfoRoutineColumnUsagePopulation(t *testing.T) {
	rcuScenario(t, func(c *rcuCase) {
		// Definition-only foreign metadata needs no remote connection or handler.
		c.t.Cleanup(func() {
			for _, q := range []string{"DROP SERVER IF EXISTS rcu_pop_server CASCADE", "DROP FOREIGN DATA WRAPPER IF EXISTS rcu_pop_fdw CASCADE"} {
				if _, err := c.conn.ExecContext(c.p.Ctx, q); err != nil {
					t.Error(err)
				}
			}
		})
		c.exec("CREATE FOREIGN DATA WRAPPER rcu_pop_fdw", "CREATE SERVER rcu_pop_server FOREIGN DATA WRAPPER rcu_pop_fdw",
			"CREATE FOREIGN TABLE rcu_pop_foreign(a integer) SERVER rcu_pop_server",
			"CREATE FUNCTION rcu_pop_foreign_r() RETURNS integer BEGIN ATOMIC SELECT a FROM rcu_pop_foreign; END")
		c.exec(
			"CREATE TABLE rcu_pop_t(a integer,b integer,unused integer)",
			"CREATE FUNCTION rcu_pop_read() RETURNS integer BEGIN ATOMIC SELECT a FROM rcu_pop_t WHERE b>0; END",
			"CREATE FUNCTION rcu_pop_repeat() RETURNS integer BEGIN ATOMIC SELECT a FROM rcu_pop_t; SELECT a+a FROM rcu_pop_t WHERE b>0; END",
			"CREATE PROCEDURE rcu_pop_proc() BEGIN ATOMIC SELECT a FROM rcu_pop_t; END",
			"CREATE FUNCTION rcu_pop_read(integer) RETURNS integer BEGIN ATOMIC SELECT b FROM rcu_pop_t; END",
			"CREATE FUNCTION rcu_pop_quoted() RETURNS integer LANGUAGE SQL AS $$SELECT a FROM rcu_pop_t WHERE b>0$$",
			"CREATE FUNCTION rcu_pop_wrapper() RETURNS integer RETURN rcu_pop_read()",
			"CREATE FUNCTION rcu_pop_whole() RETURNS integer BEGIN ATOMIC SELECT 1 FROM rcu_pop_t; END",
			"CREATE FUNCTION rcu_pop_count() RETURNS bigint BEGIN ATOMIC SELECT count(*) FROM rcu_pop_t; END",
			"CREATE FUNCTION rcu_pop_null() RETURNS integer RETURN NULL::integer",
			"CREATE VIEW rcu_pop_v AS SELECT a FROM rcu_pop_t",
			"CREATE FUNCTION rcu_pop_view() RETURNS integer BEGIN ATOMIC SELECT a FROM rcu_pop_v; END",
			"CREATE TABLE rcu_pop_partition(a integer) PARTITION BY RANGE(a)",
			"CREATE TABLE rcu_pop_child PARTITION OF rcu_pop_partition FOR VALUES FROM (0) TO (10)",
			"CREATE FUNCTION rcu_pop_partitioned() RETURNS integer BEGIN ATOMIC SELECT a FROM rcu_pop_partition; END",
			"CREATE SEQUENCE rcu_pop_s",
			"CREATE FUNCTION rcu_pop_sequence() RETURNS bigint BEGIN ATOMIC SELECT last_value FROM rcu_pop_s; END",
			"CREATE MATERIALIZED VIEW rcu_pop_m AS SELECT a FROM rcu_pop_t",
			"CREATE FUNCTION rcu_pop_materialized() RETURNS integer BEGIN ATOMIC SELECT a FROM rcu_pop_m; END",
			"CREATE TYPE rcu_pop_composite AS (a integer)",
			"CREATE FUNCTION rcu_pop_composite_r() RETURNS integer RETURN (NULL::rcu_pop_composite).a",
			"CREATE FUNCTION rcu_pop_system() RETURNS oid BEGIN ATOMIC SELECT tableoid FROM rcu_pop_t; END",
			"CREATE FUNCTION rcu_pop_tuple_system() RETURNS tid BEGIN ATOMIC SELECT ctid FROM rcu_pop_t WHERE xmin IS NOT NULL AND xmax IS NOT NULL; END",
			`CREATE TABLE "rcu_pop_Mixé"("Colé" integer)`,
			`CREATE FUNCTION "rcu_pop_Ré"() RETURNS integer BEGIN ATOMIC SELECT "Colé" FROM "rcu_pop_Mixé"; END`,
		)
		var want [][]any
		add := func(name, inputs, table string, columns ...string) {
			for _, column := range columns {
				want = append(want, c.row("public", name, inputs, "public", table, column))
			}
		}
		add("rcu_pop_read", "", "rcu_pop_t", "a", "b")
		add("rcu_pop_read", "integer", "rcu_pop_t", "b")
		add("rcu_pop_repeat", "", "rcu_pop_t", "a", "b")
		add("rcu_pop_proc", "", "rcu_pop_t", "a")
		add("rcu_pop_view", "", "rcu_pop_v", "a")
		add("rcu_pop_partitioned", "", "rcu_pop_partition", "a")
		add("rcu_pop_system", "", "rcu_pop_t", "tableoid")
		add("rcu_pop_tuple_system", "", "rcu_pop_t", "ctid", "xmin", "xmax")
		add("rcu_pop_Ré", "", "rcu_pop_Mixé", "Colé")
		add("rcu_pop_foreign_r", "", "rcu_pop_foreign", "a")
		longNames := []string{strings.Repeat("a", 63), strings.Repeat("a", 61) + "é"}
		for _, name := range longNames {
			c.exec(`CREATE FUNCTION "` + name + `"() RETURNS integer BEGIN ATOMIC SELECT a FROM rcu_pop_t; END`)
			add(name, "", "rcu_pop_t", "a")
		}
		where := "routine_schema='public' AND (routine_name LIKE 'rcu_pop_%' OR routine_name IN ('" + longNames[0] + "','" + longNames[1] + "'))"
		c.check(where, want)
		c.run(fixture.Exec("INSERT INTO rcu_pop_t VALUES(NULL,NULL,NULL)", 1))
		for _, name := range []string{"rcu_pop_read", "rcu_pop_quoted", "rcu_pop_null"} {
			c.run(fixture.Select("SELECT "+name+"() AS v", []string{"v"}, []string{"INT4"}, [][]any{{nil}}))
		}
		c.check(where, want)
	})
}

func TestReferenceInfoRoutineColumnUsageDefaults(t *testing.T) {
	rcuScenario(t, func(c *rcuCase) {
		c.exec(
			"CREATE TABLE rcu_default_t(a integer,b integer)",
			"CREATE TYPE rcu_default_c AS (a integer)",
			"CREATE FUNCTION rcu_default_only(x integer DEFAULT (NULL::public.rcu_default_t).a) RETURNS integer LANGUAGE SQL AS $$SELECT x$$",
			"CREATE FUNCTION rcu_default_pl(x integer DEFAULT (NULL::public.rcu_default_t).a) RETURNS integer LANGUAGE plpgsql AS $$BEGIN RETURN (SELECT b FROM rcu_default_t WHERE x IS NULL); END$$",
			"CREATE FUNCTION rcu_default_same(x integer DEFAULT (NULL::public.rcu_default_t).a) RETURNS integer BEGIN ATOMIC SELECT a FROM rcu_default_t; END",
			"CREATE FUNCTION rcu_default_both(x integer DEFAULT (NULL::public.rcu_default_t).a) RETURNS integer BEGIN ATOMIC SELECT b FROM rcu_default_t; END",
			"CREATE FUNCTION rcu_default_composite(x integer DEFAULT (NULL::rcu_default_c).a) RETURNS integer LANGUAGE SQL AS $$SELECT x$$",
			"CREATE FUNCTION rcu_default_declared(x rcu_default_t) RETURNS rcu_default_t RETURN x",
		)
		want := func(column string) [][]any {
			return [][]any{
				c.row("public", "rcu_default_only", "integer", "public", "rcu_default_t", column),
				c.row("public", "rcu_default_pl", "integer", "public", "rcu_default_t", column),
				c.row("public", "rcu_default_same", "integer", "public", "rcu_default_t", column),
				c.row("public", "rcu_default_both", "integer", "public", "rcu_default_t", column),
				c.row("public", "rcu_default_both", "integer", "public", "rcu_default_t", "b"),
			}
		}
		where := "routine_name LIKE 'rcu_default_%'"
		c.check(where, want("a"))
		c.run(fixture.Select("SELECT rcu_default_only() AS v", []string{"v"}, []string{"INT4"}, [][]any{{nil}}))
		c.run(fixture.Exec("INSERT INTO rcu_default_t VALUES(NULL,7)", 1))
		plCall := fixture.Select("SELECT rcu_default_pl() AS v", []string{"v"}, []string{"INT4"}, [][]any{{int64(7)}})
		c.run(plCall)
		c.run(fixture.Prepared(plCall))
		c.check(where, want("a"))
		c.exec("ALTER TABLE rcu_default_t RENAME COLUMN a TO renamed_a")
		c.check(where, want("renamed_a"))
		// Isolate the default-only dependent for deterministic object descriptions.
		c.exec("DROP FUNCTION rcu_default_same(integer)", "DROP FUNCTION rcu_default_both(integer)", "DROP FUNCTION rcu_default_declared(rcu_default_t)", "DROP FUNCTION rcu_default_pl(integer)")
		c.run(fixture.ErrorDiagnostic("ALTER TABLE rcu_default_t DROP COLUMN renamed_a RESTRICT", rcuRestrict("rcu_default_t", "renamed_a", "rcu_default_only", "integer")))
		c.check(where, [][]any{c.row("public", "rcu_default_only", "integer", "public", "rcu_default_t", "renamed_a")})
		c.exec("ALTER TABLE rcu_default_t DROP COLUMN renamed_a CASCADE")
		c.check(where, nil)
		c.run(fixture.Select("SELECT proname FROM pg_catalog.pg_proc WHERE proname='rcu_default_only'", []string{"proname"}, []string{"NAME"}, nil))
	})
}

func TestReferenceInfoRoutineColumnUsageDefinitionReferences(t *testing.T) {
	rcuScenario(t, func(c *rcuCase) {
		c.exec(
			"CREATE TABLE rcu_capture_t(a integer,b integer)",
			"CREATE FUNCTION rcu_capture_default(x integer DEFAULT (NULL::rcu_capture_t).a) RETURNS integer RETURN x",
			"CREATE FUNCTION rcu_capture_inherited() RETURNS integer RETURN rcu_capture_default()",
			"CREATE FUNCTION rcu_capture_explicit() RETURNS integer RETURN rcu_capture_default((NULL::rcu_capture_t).a)",
			"CREATE FUNCTION rcu_capture_mixed() RETURNS integer RETURN COALESCE(rcu_capture_default(), (NULL::rcu_capture_t).a)",
			"CREATE FUNCTION rcu_capture_whole() RETURNS boolean BEGIN ATOMIC SELECT t IS NULL FROM rcu_capture_t AS t; END",
			"CREATE FUNCTION rcu_capture_field() RETURNS integer BEGIN ATOMIC SELECT t.a FROM rcu_capture_t AS t; END",
			"CREATE FUNCTION rcu_capture_row_and_field() RETURNS integer BEGIN ATOMIC SELECT CASE WHEN t IS NULL THEN 0 ELSE t.a END FROM rcu_capture_t AS t; END",
			"CREATE FUNCTION rcu_capture_expand() RETURNS TABLE(a integer,b integer) BEGIN ATOMIC SELECT t.* FROM rcu_capture_t AS t; END",
			"CREATE FUNCTION rcu_capture_pinned() RETURNS name BEGIN ATOMIC SELECT relname FROM pg_catalog.pg_class LIMIT 1; END",
			"CREATE FUNCTION rcu_capture_catalogview() RETURNS name BEGIN ATOMIC SELECT viewname FROM pg_catalog.pg_views LIMIT 1; END",
		)
		c.check("routine_schema='public' AND routine_name LIKE 'rcu_capture_%'", [][]any{
			c.row("public", "rcu_capture_default", "integer", "public", "rcu_capture_t", "a"),
			c.row("public", "rcu_capture_explicit", "", "public", "rcu_capture_t", "a"),
			c.row("public", "rcu_capture_field", "", "public", "rcu_capture_t", "a"),
			c.row("public", "rcu_capture_mixed", "", "public", "rcu_capture_t", "a"),
			c.row("public", "rcu_capture_row_and_field", "", "public", "rcu_capture_t", "a"),
			c.row("public", "rcu_capture_expand", "", "public", "rcu_capture_t", "a"),
			c.row("public", "rcu_capture_expand", "", "public", "rcu_capture_t", "b"),
			c.row("public", "rcu_capture_catalogview", "", "pg_catalog", "pg_views", "viewname"),
		})
		c.run(fixture.Select("SELECT rcu_capture_inherited() AS v", []string{"v"}, []string{"INT4"}, [][]any{{nil}}))
	})
}

func TestReferenceInfoRoutineColumnUsageWriteTargets(t *testing.T) {
	rcuScenario(t, func(c *rcuCase) {
		c.exec(
			"CREATE TABLE rcu_write_t(a integer PRIMARY KEY,pad integer,b integer,c integer DEFAULT 5)",
			"ALTER TABLE rcu_write_t DROP COLUMN pad",
			"CREATE PROCEDURE rcu_write_insert() BEGIN ATOMIC INSERT INTO rcu_write_t(a) VALUES (1); END",
			"CREATE PROCEDURE rcu_write_update() BEGIN ATOMIC UPDATE rcu_write_t SET b=2; END",
			"CREATE PROCEDURE rcu_write_implicit() BEGIN ATOMIC INSERT INTO rcu_write_t VALUES (1); END",
			"CREATE PROCEDURE rcu_write_defaultvalues() BEGIN ATOMIC INSERT INTO rcu_write_t DEFAULT VALUES; END",
			"CREATE PROCEDURE rcu_write_explicitdefault() BEGIN ATOMIC INSERT INTO rcu_write_t(b) VALUES (DEFAULT); END",
			"CREATE PROCEDURE rcu_write_conflict() BEGIN ATOMIC INSERT INTO rcu_write_t(a) VALUES (1) ON CONFLICT (a) DO UPDATE SET b=8; END",
		)
		var want [][]any
		add := func(routine string, columns ...string) {
			for _, col := range columns {
				want = append(want, c.row("public", "rcu_write_"+routine, "", "public", "rcu_write_t", col))
			}
		}
		add("insert", "a")
		add("update", "b")
		add("implicit", "a")
		add("explicitdefault", "b")
		add("conflict", "a", "b", "c")
		where := "routine_schema='public' AND routine_name LIKE 'rcu_write_%'"
		c.check(where, want)
		held := c.held(where)
		c.exec("ALTER TABLE rcu_write_t RENAME COLUMN b TO renamed_b")
		for _, row := range want {
			if row[9] == "b" {
				row[9] = "renamed_b"
			}
		}
		held(want)
	})
}

func TestReferenceInfoRoutineColumnUsageUnpinnedBaseTable(t *testing.T) {
	rcuScenario(t, func(c *rcuCase) {
		c.exec("CREATE FUNCTION rcu_info_base() RETURNS text BEGIN ATOMIC SELECT feature_id::text FROM information_schema.sql_features LIMIT 1; END")
		c.check("routine_schema='public' AND routine_name='rcu_info_base'", [][]any{
			c.row("public", "rcu_info_base", "", "information_schema", "sql_features", "feature_id"),
		})
	})
}

func TestReferenceInfoRoutineColumnUsageWholeRowDrop(t *testing.T) {
	rcuScenario(t, func(c *rcuCase) {
		c.exec(
			"CREATE TABLE rcu_row_drop_t(discarded integer, a integer)",
			"CREATE FUNCTION rcu_row_drop_all() RETURNS boolean BEGIN ATOMIC SELECT t IS NULL FROM rcu_row_drop_t AS t; END",
			"CREATE FUNCTION rcu_row_drop_member() RETURNS integer BEGIN ATOMIC SELECT CASE WHEN t IS NULL THEN 7 ELSE t.a END FROM rcu_row_drop_t AS t; END",
		)
		c.run(fixture.Exec("INSERT INTO rcu_row_drop_t VALUES (9, NULL)", 1))
		where := "routine_schema='public' AND routine_name LIKE 'rcu_row_drop_%'"
		want := [][]any{c.row("public", "rcu_row_drop_member", "", "public", "rcu_row_drop_t", "a")}
		c.check(where, want)
		call := func(all bool, member any) fixture.Step {
			return fixture.Select("SELECT rcu_row_drop_all() AS all_null, rcu_row_drop_member() AS member", []string{"all_null", "member"}, []string{"BOOL", "INT4"}, [][]any{{all, member}})
		}
		c.run(call(false, nil))
		c.exec("ALTER TABLE rcu_row_drop_t DROP COLUMN discarded RESTRICT")
		c.check(where, want)
		c.run(call(true, int64(7)))
		c.run(fixture.Prepared(call(true, int64(7))))
	})
}

func TestReferenceInfoRoutineColumnUsageCompositeRange(t *testing.T) {
	rcuScenario(t, func(c *rcuCase) {
		c.exec(
			"CREATE TABLE rcu_range_t(a integer, b integer)",
			"CREATE FUNCTION rcu_range_rows() RETURNS SETOF rcu_range_t LANGUAGE sql AS $$ SELECT 3, 4 $$",
			"CREATE FUNCTION rcu_range_field() RETURNS integer BEGIN ATOMIC SELECT r.exposed_a FROM rcu_range_rows() AS r(exposed_a, exposed_b); END",
			"CREATE FUNCTION rcu_range_projected() RETURNS integer BEGIN ATOMIC SELECT (r).exposed_b FROM ROWS FROM(rcu_range_rows(), generate_series(1, 1)) AS r(exposed_a, exposed_b, series_n); END",
			"CREATE FUNCTION rcu_range_constant() RETURNS integer BEGIN ATOMIC SELECT 1 FROM rcu_range_rows() AS r; END",
		)
		c.check("routine_schema='public' AND routine_name LIKE 'rcu_range_%'", [][]any{
			c.row("public", "rcu_range_field", "", "public", "rcu_range_t", "a"),
			c.row("public", "rcu_range_projected", "", "public", "rcu_range_t", "b"),
		})
	})
}

func TestReferenceInfoRoutineColumnUsageWholeRowMutationDrop(t *testing.T) {
	rcuScenario(t, func(c *rcuCase) {
		c.exec(
			"CREATE TABLE rcu_mutation_drop_t(discarded integer, a integer)",
			"CREATE PROCEDURE rcu_mutation_drop() BEGIN ATOMIC DELETE FROM rcu_mutation_drop_t AS t WHERE t IS NULL; END",
		)
		c.run(fixture.Exec("INSERT INTO rcu_mutation_drop_t VALUES (9, NULL), (8, 5)", 2))
		where := "routine_schema='public' AND routine_name='rcu_mutation_drop'"
		c.check(where, nil)
		c.exec("CALL rcu_mutation_drop()")
		c.run(fixture.Select("SELECT count(*) AS n FROM rcu_mutation_drop_t", []string{"n"}, []string{"INT8"}, [][]any{{int64(2)}}))
		c.exec("ALTER TABLE rcu_mutation_drop_t DROP COLUMN discarded RESTRICT")
		c.check(where, nil)
		c.run(fixture.Prepared(fixture.Exec("CALL rcu_mutation_drop()", 0)))
		c.run(fixture.Select("SELECT a FROM rcu_mutation_drop_t", []string{"a"}, []string{"INT4"}, [][]any{{int64(5)}}))
	})
}

func TestReferenceInfoRoutineColumnUsageCompositeWriteTargets(t *testing.T) {
	rcuScenario(t, func(c *rcuCase) {
		c.exec(
			"CREATE TABLE rcu_nested_payload(a integer, b integer)",
			"CREATE TABLE rcu_nested_holder(v rcu_nested_payload)",
			"CREATE PROCEDURE rcu_nested_write() BEGIN ATOMIC UPDATE rcu_nested_holder SET v.a=1; END",
		)
		c.check("routine_schema='public' AND routine_name='rcu_nested_write'", [][]any{
			c.row("public", "rcu_nested_write", "", "public", "rcu_nested_holder", "v"),
			c.row("public", "rcu_nested_write", "", "public", "rcu_nested_payload", "a"),
		})
	})
}

func TestReferenceInfoRoutineColumnUsageWholeRowGrow(t *testing.T) {
	rcuScenario(t, func(c *rcuCase) {
		c.exec(
			"CREATE TABLE rcu_row_grow_t(a integer)",
			"CREATE FUNCTION rcu_row_grow_read() RETURNS boolean BEGIN ATOMIC SELECT t IS NULL FROM rcu_row_grow_t AS t; END",
			"CREATE FUNCTION rcu_row_grow_count() RETURNS integer BEGIN ATOMIC SELECT num_nulls(t) FROM rcu_row_grow_t AS t; END",
			"CREATE PROCEDURE rcu_row_grow_delete() BEGIN ATOMIC DELETE FROM rcu_row_grow_t AS t WHERE t IS NULL; END",
		)
		c.run(fixture.Exec("INSERT INTO rcu_row_grow_t VALUES (NULL)", 1))
		where := "routine_schema='public' AND routine_name LIKE 'rcu_row_grow_%'"
		read := func(want bool) fixture.Step {
			return fixture.Select("SELECT rcu_row_grow_read() AS v, rcu_row_grow_count() AS n", []string{"v", "n"}, []string{"BOOL", "INT4"}, [][]any{{want, int64(0)}})
		}
		c.check(where, nil)
		c.run(read(true))
		c.exec("ALTER TABLE rcu_row_grow_t ADD COLUMN added integer")
		c.run(fixture.Exec("UPDATE rcu_row_grow_t SET added=9", 1))
		c.check(where, nil)
		c.run(read(false))
		c.run(fixture.Prepared(read(false)))
		c.exec("CALL rcu_row_grow_delete()")
		c.run(fixture.Select("SELECT a,added FROM rcu_row_grow_t", []string{"a", "added"}, []string{"INT4", "INT4"}, [][]any{{nil, int64(9)}}))
	})
}
