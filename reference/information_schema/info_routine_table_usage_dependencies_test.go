package reference_test

import (
	"database/sql"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceInfoRoutineTableUsageDependencies(t *testing.T) {
	t.Run("foreign", func(t *testing.T) {
		icConfiguredScenario(t, icConfigureForeign, func(c *icCase) {
			if c.b.PG {
				c.exec("CREATE EXTENSION postgres_fdw", "CREATE SERVER ic_live FOREIGN DATA WRAPPER postgres_fdw OPTIONS(host '127.0.0.1',port '5432',dbname 'stuntgres_reference')", "CREATE USER MAPPING FOR CURRENT_USER SERVER ic_live OPTIONS(user 'stuntgres',password 'stuntgres')")
			} else {
				c.exec("CREATE FOREIGN DATA WRAPPER ic_fdw HANDLER public.ic_both", "CREATE SERVER ic_live FOREIGN DATA WRAPPER ic_fdw", "CREATE USER MAPPING FOR CURRENT_USER SERVER ic_live")
			}
			c.exec("CREATE FOREIGN TABLE ic_scope.rtu_foreign(a integer) SERVER ic_live OPTIONS(schema_name 'public',table_name 'absent_remote')",
				"CREATE FUNCTION public.rtu_dep_foreign() RETURNS integer BEGIN ATOMIC SELECT a FROM ic_scope.rtu_foreign; END")
			id := rsuIdentity(c.t, c.p, c.conn, "public", "rtu_dep_foreign", "")
			s := rtuProjection(c.b.PG, "routine_name='rtu_dep_foreign'", [][]any{rsuRow(c.database, "public", "rtu_dep_foreign", id, "ic_scope", "rtu_foreign")})
			c.run(c.conn, s)
			c.run(c.conn, fixture.Prepared(s))
		})
	})
	for _, family := range []string{"direct", "defaults", "kinds", "identities", "logical_edges"} {
		t.Run(family, func(t *testing.T) {
			rtuScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, database string) {
				run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
				rtuSetup(t, p, b, c, "CREATE TABLE rtu_dep_t(a integer,b integer)", "CREATE TABLE rtu_dep_q(a integer)")
				var want [][]any
				add := func(name, inputs string, targets ...string) {
					id := rsuIdentity(t, p, c, "public", name, inputs)
					for _, target := range targets {
						want = append(want, rsuRow(database, "public", name, id, "public", target))
					}
				}
				where := "routine_schema='public' AND routine_name LIKE 'rtu_dep_%'"
				switch family {
				case "logical_edges":
					rtuSetup(t, p, b, c,
						"CREATE FUNCTION rtu_dep_tableoid() RETURNS oid BEGIN ATOMIC SELECT tableoid FROM rtu_dep_t; END",
						"CREATE FUNCTION rtu_dep_body_default(x regclass DEFAULT 'public.rtu_dep_t'::regclass) RETURNS regclass RETURN 'public.rtu_dep_t'::regclass",
						"CREATE FUNCTION rtu_dep_columns() RETURNS integer BEGIN ATOMIC SELECT a FROM rtu_dep_t; SELECT b FROM rtu_dep_t; SELECT a FROM rtu_dep_t; END")
					var targetOID int64
					if err := c.QueryRowContext(p.Ctx, "SELECT $1::regclass::oid", "public.rtu_dep_t").Scan(&targetOID); err != nil || targetOID <= 0 {
						t.Fatalf("target oid=%d error=%v", targetOID, err)
					}
					for _, source := range []struct {
						name, inputs string
						attributes   []int64
					}{
						{"rtu_dep_tableoid", "", []int64{-6}},
						{"rtu_dep_body_default", "regclass", []int64{0, 0}},
						{"rtu_dep_columns", "", []int64{1, 2}},
					} {
						// Resolve identities independently of both metadata projections.
						var sourceOID int64
						signature := "public." + source.name + "(" + source.inputs + ")"
						if err := c.QueryRowContext(p.Ctx, "SELECT $1::regprocedure::oid", signature).Scan(&sourceOID); err != nil || sourceOID <= 0 {
							t.Fatalf("source %s oid=%d error=%v", signature, sourceOID, err)
						}
						var edges [][]any
						for _, attribute := range source.attributes {
							edges = append(edges, []any{int64(1255), sourceOID, int64(0), int64(1259), targetOID, attribute, "n"})
						}
						// Assert every relation edge of this source, without restricting
						// target, attribute, dependency flavor or source subobject.
						// Body/default recording passes retain duplicate physical rows;
						// repeated column references do not invent a whole-table edge.
						edgeStep := fixture.Select(
							"SELECT classid::bigint,objid::bigint,objsubid,refclassid::bigint,refobjid::bigint,refobjsubid,deptype FROM pg_catalog.pg_depend WHERE classid=1255 AND objid=$1 AND refclassid=1259",
							[]string{"classid", "objid", "objsubid", "refclassid", "refobjid", "refobjsubid", "deptype"},
							[]string{"INT8", "INT8", "INT4", "INT8", "INT8", "INT4", "CHAR"}, edges, sourceOID)
						edgeStep.Bag = true
						run(edgeStep)
						run(fixture.Prepared(edgeStep))
						add(source.name, source.inputs, "rtu_dep_t")
					}
				case "direct":
					rtuSetup(t, p, b, c,
						"CREATE VIEW rtu_dep_v AS SELECT a FROM rtu_dep_t",
						"CREATE FUNCTION rtu_dep_reader() RETURNS integer BEGIN ATOMIC SELECT a FROM rtu_dep_t; END",
						"CREATE FUNCTION rtu_dep_repeat() RETURNS integer BEGIN ATOMIC SELECT a FROM rtu_dep_t; SELECT b FROM rtu_dep_t; END",
						"CREATE FUNCTION rtu_dep_two() RETURNS integer BEGIN ATOMIC SELECT a FROM rtu_dep_t; SELECT a FROM rtu_dep_q; END",
						"CREATE PROCEDURE rtu_dep_proc() BEGIN ATOMIC SELECT a FROM rtu_dep_t; END",
						"CREATE FUNCTION rtu_dep_scalar() RETURNS integer RETURN (SELECT a FROM rtu_dep_t)",
						"CREATE FUNCTION rtu_dep_dml() RETURNS void BEGIN ATOMIC UPDATE rtu_dep_t SET a=1; END",
						"CREATE FUNCTION rtu_dep_view() RETURNS integer BEGIN ATOMIC SELECT a FROM rtu_dep_v; END",
						"CREATE FUNCTION rtu_dep_wrapper() RETURNS integer RETURN rtu_dep_reader()",
						"CREATE FUNCTION rtu_dep_quoted() RETURNS integer LANGUAGE SQL AS $$SELECT a FROM rtu_dep_t$$",
						"CREATE FUNCTION rtu_dep_pl() RETURNS integer LANGUAGE plpgsql AS $$BEGIN RETURN (SELECT a FROM rtu_dep_t); END$$")
					for _, name := range []string{"reader", "repeat", "proc", "scalar", "dml"} {
						add("rtu_dep_"+name, "", "rtu_dep_t")
					}
					add("rtu_dep_two", "", "rtu_dep_t", "rtu_dep_q")
					add("rtu_dep_view", "", "rtu_dep_v")
					run(fixture.Select("SELECT rtu_dep_reader() AS v,rtu_dep_quoted() AS q,rtu_dep_pl() AS p", []string{"v", "q", "p"}, []string{"INT4", "INT4", "INT4"}, [][]any{{nil, nil, nil}}))
				case "defaults":
					rtuSetup(t, p, b, c,
						"CREATE FUNCTION rtu_dep_regclass() RETURNS regclass RETURN 'public.rtu_dep_t'::regclass",
						"CREATE FUNCTION rtu_dep_text() RETURNS text RETURN 'public.rtu_dep_t'",
						"CREATE FUNCTION rtu_dep_null() RETURNS regclass RETURN NULL::regclass",
						"CREATE FUNCTION rtu_dep_constant() RETURNS integer RETURN 1",
						"CREATE FUNCTION rtu_dep_reader() RETURNS integer BEGIN ATOMIC SELECT a FROM rtu_dep_t; END",
						"CREATE FUNCTION rtu_dep_quoted(x regclass DEFAULT 'public.rtu_dep_t'::regclass) RETURNS integer LANGUAGE SQL AS $$SELECT 1$$",
						"CREATE FUNCTION rtu_dep_pl(x regclass DEFAULT 'public.rtu_dep_t'::regclass) RETURNS integer LANGUAGE plpgsql AS $$BEGIN RETURN 1; END$$",
						"CREATE FUNCTION rtu_dep_union(x regclass DEFAULT 'public.rtu_dep_q'::regclass) RETURNS integer BEGIN ATOMIC SELECT a FROM rtu_dep_t; END",
						"CREATE FUNCTION rtu_dep_same(x regclass DEFAULT 'public.rtu_dep_t'::regclass) RETURNS integer BEGIN ATOMIC SELECT a FROM rtu_dep_t; END",
						"CREATE FUNCTION rtu_dep_null_default(x regclass DEFAULT NULL::regclass) RETURNS integer RETURN 1",
						"CREATE FUNCTION rtu_dep_call_default(x integer DEFAULT rtu_dep_reader()) RETURNS integer RETURN x")
					add("rtu_dep_regclass", "", "rtu_dep_t")
					add("rtu_dep_reader", "", "rtu_dep_t")
					add("rtu_dep_quoted", "regclass", "rtu_dep_t")
					add("rtu_dep_pl", "regclass", "rtu_dep_t")
					add("rtu_dep_union", "regclass", "rtu_dep_t", "rtu_dep_q")
					add("rtu_dep_same", "regclass", "rtu_dep_t")
				case "kinds":
					rtuSetup(t, p, b, c,
						"CREATE SEQUENCE rtu_dep_s",
						"CREATE MATERIALIZED VIEW rtu_dep_m AS SELECT a FROM rtu_dep_t",
						"CREATE TABLE rtu_dep_parent(a integer) PARTITION BY RANGE(a)",
						"CREATE TABLE rtu_dep_child PARTITION OF rtu_dep_parent FOR VALUES FROM(0) TO(10)",
						"CREATE FUNCTION rtu_dep_parent_reader() RETURNS integer BEGIN ATOMIC SELECT a FROM rtu_dep_parent; END",
						"CREATE FUNCTION rtu_dep_mat() RETURNS regclass RETURN 'public.rtu_dep_m'::regclass",
						"CREATE FUNCTION rtu_dep_seq() RETURNS regclass RETURN 'public.rtu_dep_s'::regclass",
						"CREATE FUNCTION rtu_dep_pinned() RETURNS oid BEGIN ATOMIC SELECT oid FROM pg_catalog.pg_class; END",
						"CREATE FUNCTION rtu_dep_info_table() RETURNS varchar BEGIN ATOMIC SELECT feature_id::varchar FROM information_schema.sql_features; END",
						"CREATE FUNCTION rtu_dep_virtual() RETURNS name BEGIN ATOMIC SELECT table_name FROM information_schema.tables; END")
					add("rtu_dep_parent_reader", "", "rtu_dep_parent")
					id := rsuIdentity(t, p, c, "public", "rtu_dep_virtual", "")
					want = append(want, rsuRow(database, "public", "rtu_dep_virtual", id, "information_schema", "tables"))
					id = rsuIdentity(t, p, c, "public", "rtu_dep_info_table", "")
					want = append(want, rsuRow(database, "public", "rtu_dep_info_table", id, "information_schema", "sql_features"))
					// Unlike bootstrap pg_class, sql_features is created after pinning stops.
					// Assert all relation edges for both readers, not just the expected target.
					edges := fixture.Select(`SELECT d.objid='public.rtu_dep_info_table()'::regprocedure::oid AS info_reader,
						d.refobjid='information_schema.sql_features'::regclass::oid AS info_table,d.objsubid,d.refobjsubid,d.deptype
						FROM pg_catalog.pg_depend d WHERE d.classid=1255 AND d.refclassid=1259
						AND d.objid IN ('public.rtu_dep_info_table()'::regprocedure::oid,'public.rtu_dep_pinned()'::regprocedure::oid)`,
						[]string{"info_reader", "info_table", "objsubid", "refobjsubid", "deptype"},
						[]string{"BOOL", "BOOL", "INT4", "INT4", "CHAR"}, [][]any{{true, true, int64(0), int64(1), "n"}})
					run(edges)
					run(fixture.Prepared(edges))
				case "identities":
					rtuSetup(t, p, b, c,
						"CREATE FUNCTION rtu_dep_over(integer) RETURNS regclass RETURN 'public.rtu_dep_t'::regclass",
						"CREATE FUNCTION rtu_dep_over(bigint) RETURNS regclass RETURN 'public.rtu_dep_q'::regclass")
					add("rtu_dep_over", "integer", "rtu_dep_t")
					add("rtu_dep_over", "bigint", "rtu_dep_q")
					name := strings.Repeat("a", 61) + "é"
					rtuSetup(t, p, b, c, `CREATE FUNCTION "`+name+`"() RETURNS regclass RETURN 'public.rtu_dep_t'::regclass`)
					add(name, "", "rtu_dep_t")
					where = "routine_schema='public' AND (routine_name LIKE 'rtu_dep_%' OR routine_name='" + name + "')"
				}
				s := rtuProjection(b.PG, where, want)
				run(s)
				run(fixture.Prepared(s))
				rsuHeld(t, p, c, b.Recorder, s.Query)(s)
			})
		})
	}
}
