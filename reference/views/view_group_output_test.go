package reference_test

import (
	"bytes"
	"fmt"
	"strings"
	"stuntgres"
	"stuntgres/reference/fixture"
	"testing"
	"time"
)

// GROUP BY items of stored queries that name an output column, by alias or by
// position.

const viewGroupOutputPosts = "INSERT INTO posts VALUES('a',86400000,5),('a',86400001,6),('b',1,5)"

func viewGroupOutputSetup() []fixture.Step {
	return []fixture.Step{
		fixture.Exec("CREATE TABLE posts(userid text,createat bigint,day int)", 0),
		fixture.Exec(viewGroupOutputPosts, 3),
	}
}

func viewGroupOutputDays(query string, rows ...[]any) fixture.Step {
	return ruleRows(query, []string{"d", "count"}, []string{"INT8", "INT8"}, rows...)
}

var viewGroupOutputByDay = [][]any{{int64(0), int64(1)}, {int64(86400), int64(2)}}

// viewGroupOutputObjects creates one stored query of every kind, and
// viewGroupOutputQueries reads each of them back.
func viewGroupOutputObjects() []fixture.Step {
	return []fixture.Step{
		fixture.Exec("CREATE VIEW v1 AS SELECT createat/1000 AS d,count(*) FROM posts GROUP BY d", 0),
		fixture.Exec("CREATE VIEW v2 AS SELECT createat/1000 AS d,count(*) FROM posts GROUP BY 1", 0),
		fixture.Exec("CREATE VIEW v3 AS SELECT createat/1000 AS d,userid AS u,count(*) FROM posts GROUP BY ROLLUP(d,u)", 0),
		fixture.Exec("CREATE VIEW v6(x,n) AS SELECT upper(userid) AS u,count(*) FROM posts GROUP BY u HAVING count(*)>0 ORDER BY u", 0),
		fixture.Exec("CREATE MATERIALIZED VIEW m1 AS SELECT userid,to_timestamp(createat/1000)::date AS dd,count(*) FROM posts GROUP BY userid,dd", 2),
		fixture.Exec("CREATE FUNCTION f1() RETURNS TABLE(d bigint,n bigint) LANGUAGE sql BEGIN ATOMIC SELECT createat/1000 AS d,count(*) FROM posts GROUP BY d; END", 0),
		fixture.Exec("CREATE TABLE r(d bigint,n bigint)", 0),
		fixture.Exec("CREATE TABLE deleted(userid text)", 0),
		fixture.Exec("INSERT INTO deleted VALUES('a')", 1),
		fixture.Exec("CREATE RULE pr AS ON DELETE TO deleted DO ALSO INSERT INTO r SELECT createat/1000 AS d,count(*) FROM posts GROUP BY d", 0),
	}
}

func viewGroupOutputQueries() []fixture.Step {
	day := func(n int) time.Time { return time.Date(1970, 1, n, 0, 0, 0, 0, time.UTC) }
	return []fixture.Step{
		viewGroupOutputDays("SELECT * FROM v1 ORDER BY d", viewGroupOutputByDay...),
		viewGroupOutputDays("SELECT * FROM v2 ORDER BY d", viewGroupOutputByDay...),
		ruleRows("SELECT * FROM v3 ORDER BY 1,2", []string{"d", "u", "count"}, []string{"INT8", "TEXT", "INT8"},
			[]any{int64(0), "b", int64(1)}, []any{int64(0), nil, int64(1)},
			[]any{int64(86400), "a", int64(2)}, []any{int64(86400), nil, int64(2)},
			[]any{nil, nil, int64(3)}),
		ruleRows("SELECT * FROM v6", []string{"x", "n"}, []string{"TEXT", "INT8"}, []any{"A", int64(2)}, []any{"B", int64(1)}),
		ruleRows("SELECT * FROM m1 ORDER BY 1,2", []string{"userid", "dd", "count"}, []string{"TEXT", "DATE", "INT8"},
			[]any{"a", day(2), int64(2)}, []any{"b", day(1), int64(1)}),
		ruleRows("SELECT * FROM f1() ORDER BY 1", []string{"d", "n"}, []string{"INT8", "INT8"}, viewGroupOutputByDay...),
		fixture.Exec("DELETE FROM deleted", 1),
		ruleRows("SELECT * FROM r ORDER BY d", []string{"d", "n"}, []string{"INT8", "INT8"}, viewGroupOutputByDay...),
	}
}

func TestReferenceViewGroupOutputResults(t *testing.T) {
	ruleRoutes(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, held bool) {
		run := func(steps ...fixture.Step) { ruleRun(t, p, b, held, steps...) }
		run(viewGroupOutputSetup()...)
		run(viewGroupOutputObjects()...)
		run(viewGroupOutputQueries()...)
		run(
			fixture.Exec("INSERT INTO posts VALUES('c',172800000,7)", 1),
			fixture.Exec("REFRESH MATERIALIZED VIEW m1", 0),
			ruleRows("SELECT userid,count FROM m1 ORDER BY 1", []string{"userid", "count"}, []string{"TEXT", "INT8"},
				[]any{"a", int64(2)}, []any{"b", int64(1)}, []any{"c", int64(1)}),
			fixture.Exec("DELETE FROM posts WHERE userid='c'", 1),

			// An alias of a plain column, through a join, a CTE and without FROM.
			fixture.Exec("CREATE VIEW plain AS SELECT userid AS u,count(*) FROM posts GROUP BY u", 0),
			ruleRows("SELECT * FROM plain ORDER BY u", []string{"u", "count"}, []string{"TEXT", "INT8"}, []any{"a", int64(2)}, []any{"b", int64(1)}),
			fixture.Exec("CREATE TABLE names(userid text,name text)", 0),
			fixture.Exec("INSERT INTO names VALUES('a','Ann'),('b','Bob')", 2),
			fixture.Exec("CREATE VIEW joined AS SELECT n.name AS who,count(*) FROM posts p JOIN names n ON p.userid=n.userid GROUP BY who", 0),
			ruleRows("SELECT * FROM joined ORDER BY who", []string{"who", "count"}, []string{"TEXT", "INT8"}, []any{"Ann", int64(2)}, []any{"Bob", int64(1)}),
			fixture.Exec("CREATE VIEW nested AS WITH c AS (SELECT createat/1000 AS d FROM posts) SELECT d+1 AS e,count(*) FROM c GROUP BY e", 0),
			ruleRows("SELECT * FROM nested ORDER BY e", []string{"e", "count"}, []string{"INT8", "INT8"}, []any{int64(1), int64(1)}, []any{int64(86401), int64(2)}),
			fixture.Exec("CREATE VIEW bare AS SELECT 1+1 AS k,count(*) GROUP BY k", 0),
			ruleRows("SELECT * FROM bare", []string{"k", "count"}, []string{"INT4", "INT8"}, []any{int64(2), int64(1)}),
			fixture.Exec("CREATE VIEW twice AS SELECT count(*) FROM (SELECT upper(userid) AS u,upper(userid) AS u FROM posts GROUP BY u) q", 0),
			ruleRows("SELECT * FROM twice", []string{"count"}, []string{"INT8"}, []any{int64(2)}),
		)
		duplicate := "CREATE VIEW v5 AS SELECT upper(userid) AS u,upper(userid) AS u,count(*) FROM posts GROUP BY u"
		ambiguous := "CREATE VIEW amb AS SELECT upper(userid) AS u,lower(userid) AS u,count(*) FROM posts GROUP BY u"
		run(
			fixture.ImplicitError(duplicate, fixture.Diagnostic{Code: "42701", Message: `column "u" specified more than once`}),
			fixture.ImplicitError(ambiguous, fixture.Diagnostic{Code: "42702", Message: `GROUP BY "u" is ambiguous`, Position: fixture.Position(strings.LastIndex(ambiguous, "u") + 1)}),
		)
	})
}

// GROUP BY prefers an input column over an output column of the same name, and a
// position still means the output column.
func TestReferenceViewGroupOutputInputColumn(t *testing.T) {
	ruleRoutes(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, held bool) {
		run := func(steps ...fixture.Step) { ruleRun(t, p, b, held, steps...) }
		run(viewGroupOutputSetup()...)
		rows := func(view string, want ...[]any) fixture.Step {
			return ruleRows("SELECT * FROM "+view+" ORDER BY 1,2", []string{"day", "count"}, []string{"INT4", "INT8"}, want...)
		}
		run(
			fixture.Exec("CREATE VIEW input AS SELECT day/2 AS day,count(*) FROM posts GROUP BY day", 0),
			rows("input", []any{int64(2), int64(2)}, []any{int64(3), int64(1)}),
			fixture.Exec("CREATE VIEW output AS SELECT day/2 AS day,count(*) FROM posts GROUP BY 1", 0),
			rows("output", []any{int64(2), int64(2)}, []any{int64(3), int64(1)}),
		)
	})
}

func TestReferenceViewGroupOutputDefinitions(t *testing.T) {
	ruleRoutes(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, held bool) {
		run := func(steps ...fixture.Step) { ruleRun(t, p, b, held, steps...) }
		run(viewGroupOutputSetup()...)
		definition := func(want, query string) {
			run(ruleRows(query, []string{"definition"}, []string{"TEXT"}, []any{want}))
		}
		view := func(name, body string) {
			run(fixture.Exec("CREATE VIEW "+name+" AS "+body, 0))
		}
		// whole compares the plain and the pretty definition.
		whole := func(name, body, plain, pretty string) {
			view(name, body)
			definition(plain, "SELECT pg_get_viewdef('"+name+"') AS definition")
			definition(pretty, "SELECT pg_get_viewdef('"+name+"',true) AS definition")
		}
		same := func(name, body, want string) { whole(name, body, want, want) }
		// grouping compares the text from GROUP BY on, where other parts of
		// the definition differ for reasons of their own.
		grouping := func(name, body, plain, pretty string) {
			view(name, body)
			definition(plain, "SELECT split_part(pg_get_viewdef('"+name+"'),'GROUP BY ',2) AS definition")
			definition(pretty, "SELECT split_part(pg_get_viewdef('"+name+"',true),'GROUP BY ',2) AS definition")
		}
		days := " SELECT (createat / 1000) AS d,\n    count(*) AS count\n   FROM posts\n  GROUP BY (createat / 1000);"
		bare := strings.Replace(days, "SELECT (createat / 1000)", "SELECT createat / 1000", 1)
		whole("by_alias", "SELECT createat/1000 AS d,count(*) FROM posts GROUP BY d", days, bare)
		whole("by_position", "SELECT createat/1000 AS d,count(*) FROM posts GROUP BY 1", days, bare)
		distinct := func(text string) string { return strings.Replace(text, "SELECT ", "SELECT DISTINCT ", 1) }
		whole("by_distinct", "SELECT DISTINCT createat/1000 AS d,count(*) FROM posts GROUP BY d", distinct(days), distinct(bare))
		same("by_column", "SELECT userid AS u,count(*) FROM posts GROUP BY u",
			" SELECT userid AS u,\n    count(*) AS count\n   FROM posts\n  GROUP BY userid;")
		same("by_function", "SELECT concat(userid,day) AS c,count(*) FROM posts GROUP BY c ORDER BY c",
			" SELECT concat(userid, day) AS c,\n    count(*) AS count\n   FROM posts\n  GROUP BY (concat(userid, day))\n  ORDER BY (concat(userid, day));")
		same("by_aggregate", "SELECT userid AS u,count(*) AS n FROM posts GROUP BY u ORDER BY n,u",
			" SELECT userid AS u,\n    count(*) AS n\n   FROM posts\n  GROUP BY userid\n  ORDER BY (count(*)), userid;")
		grouping("by_constant", "SELECT 7 AS i,'k' AS s,true AS t,count(*) FROM posts GROUP BY i,s,t",
			"7::integer, 'k'::text, true::boolean;", "7::integer, 'k'::text, true::boolean;")
		constants := "'-1'::integer, 1.5::numeric, NULL::text, 'x'::text, '2020-01-01'::date;"
		grouping("by_other_constant", "SELECT -1 AS m,1.5 AS n,NULL::text AS z,'x'::text AS x,date '2020-01-01' AS dt,count(*) FROM posts GROUP BY 1,2,3,4,5",
			constants, constants)
		same("by_constant_order", "SELECT 7 AS i,userid FROM posts ORDER BY i,userid",
			" SELECT 7 AS i,\n    userid\n   FROM posts\n  ORDER BY 7::integer, userid;")
		sets := "SELECT createat/1000 AS d,userid AS u,count(*) FROM posts GROUP BY "
		grouping("by_rollup", sets+"ROLLUP(d,u)", "ROLLUP((createat / 1000), userid);", "ROLLUP((createat / 1000), userid);")
		grouping("by_cube", sets+"CUBE(1,2)", "CUBE((createat / 1000), userid);", "CUBE((createat / 1000), userid);")
		grouping("by_sets", sets+"GROUPING SETS((d,u),())",
			"GROUPING SETS (((createat / 1000), userid), ());", "GROUPING SETS (((createat / 1000), userid), ());")

		run(
			fixture.Exec("CREATE TABLE r(d bigint,n bigint)", 0),
			fixture.Exec("CREATE RULE by_alias AS ON DELETE TO posts DO ALSO INSERT INTO r SELECT createat/1000 AS d,count(*) FROM posts GROUP BY d", 0),
			fixture.Exec("CREATE RULE by_position AS ON UPDATE TO posts DO ALSO INSERT INTO r SELECT createat/1000 AS d,count(*) FROM posts GROUP BY 1", 0),
		)
		for _, name := range []string{"by_alias", "by_position"} {
			for _, pretty := range []bool{false, true} {
				definition("(posts.createat / 1000);", fmt.Sprintf("SELECT split_part(pg_get_ruledef(oid,%t),'GROUP BY ',2) AS definition FROM pg_catalog.pg_rewrite WHERE rulename='%s'", pretty, name))
			}
		}
	})
}

// A native dump keeps the meaning of the stored queries, also when a column that
// takes an output's name was added to the table after they were created.
func TestReferenceViewGroupOutputReplay(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			run := func(steps ...fixture.Step) {
				for _, step := range steps {
					fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, step)
				}
			}
			run(viewGroupOutputSetup()...)
			run(viewGroupOutputObjects()...)
			run(
				fixture.Exec("CREATE VIEW shadowed AS SELECT day/2 AS day,count(*) FROM posts GROUP BY 1", 0),
				fixture.Exec("ALTER TABLE posts ADD COLUMN d bigint", 0),
				fixture.Exec("ALTER TABLE posts ADD COLUMN u text", 0),
			)
			queries := append(viewGroupOutputQueries(),
				ruleRows("SELECT * FROM shadowed ORDER BY 1", []string{"day", "count"}, []string{"INT4", "INT8"},
					[]any{int64(2), int64(2)}, []any{int64(3), int64(1)}))
			if !b.PG {
				var dump bytes.Buffer
				if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
					t.Fatal(err)
				}
				if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
					t.Fatal(err)
				}
				if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(dump.Bytes())); err != nil {
					t.Fatal(err, dump.String())
				}
			}
			run(queries...)
		})
	}
}
