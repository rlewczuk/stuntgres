package reference_test

import (
	"stuntgres/reference/fixture"
	"testing"
)

// A function that creates the same stored definition again after DDL binds the
// names as written, not the output positions of its first call.

const (
	storedBindOrder    = "SELECT *, -day AS dd FROM posts ORDER BY dd LIMIT 1"
	storedBindOn       = "SELECT DISTINCT ON (dd) *, day/4 AS dd FROM posts ORDER BY dd, day"
	storedBindOnOnly   = "SELECT DISTINCT ON (dd) *, day/4 AS dd FROM posts"
	storedBindGroup    = "SELECT day/2 AS zz, count(*) FROM posts GROUP BY zz"
	storedBindFirstDay = "(SELECT q.day FROM (" + storedBindOrder + ") q)"
)

func storedBindSetup() []fixture.Step {
	return []fixture.Step{
		fixture.Exec("CREATE TABLE posts(userid text,createat bigint,day int)", 0),
		fixture.Exec("INSERT INTO posts VALUES('a',1,5),('b',2,6),('c',3,1)", 3),
		fixture.Exec("CREATE TABLE events(x int)", 0),
		fixture.Exec("CREATE TABLE log(userid text,day int,dd int)", 0),
		fixture.Exec("CREATE TABLE sums(zz int,n bigint)", 0),
	}
}

// storedBindFunction returns the error of its statement as text: PostgreSQL adds
// PL/pgSQL context fields to a raised diagnostic.
func storedBindFunction(create string) fixture.Step {
	return fixture.Exec("CREATE FUNCTION mk() RETURNS text LANGUAGE plpgsql AS $$ BEGIN "+create+
		"; RETURN 'created'; EXCEPTION WHEN OTHERS THEN RETURN SQLSTATE||': '||SQLERRM; END $$", 0)
}

func storedBindResult(result string) fixture.Step {
	return ruleRows("SELECT mk()", []string{"mk"}, []string{"TEXT"}, []any{result})
}

func storedBindCall() fixture.Step { return storedBindResult("created") }

// storedBindAlter adds a column that has the name of the grouped output column.
func storedBindAlter(drop string) []fixture.Step {
	return []fixture.Step{
		fixture.Exec(drop, 0),
		fixture.Exec("ALTER TABLE posts ADD COLUMN zz int", 0),
		fixture.Exec("UPDATE posts SET zz=day", 3),
	}
}

func storedBindGroupError() fixture.Step {
	return storedBindResult(`42803: column "posts.day" must appear in the GROUP BY clause or be used in an aggregate function`)
}

func storedBindDays(query string, rows ...[]any) fixture.Step {
	return ruleRows(query, []string{"userid", "day", "dd"}, []string{"TEXT", "INT4", "INT4"}, rows...)
}

func storedBindCount(query string, count int) fixture.Step {
	return ruleRows(query, []string{"count"}, []string{"INT8"}, []any{int64(count)})
}

var (
	storedBindOrderRow = []any{"b", int64(6), int64(-6)}
	storedBindOnRows   = [][]any{{"c", int64(1), int64(0)}, {"a", int64(5), int64(1)}}
	storedBindGroups   = [][]any{{int64(0), int64(1)}, {int64(2), int64(1)}, {int64(3), int64(1)}}
)

// storedBindScenario creates the definition, checks it with first, drops it,
// alters the table and runs again, which creates it a second time.
type storedBindScenario struct {
	name, create, drop string
	first, again       []fixture.Step
}

func storedBindRun(t *testing.T, cases []storedBindScenario) {
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ruleRoutes(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, held bool) {
				run := func(steps ...fixture.Step) { ruleRun(t, p, b, held, steps...) }
				run(storedBindSetup()...)
				run(storedBindFunction(c.create), storedBindCall())
				run(c.first...)
				run(storedBindAlter(c.drop)...)
				run(c.again...)
			})
		})
	}
}

// storedBindRelations covers one relation kind, VIEW or MATERIALIZED VIEW.
func storedBindRelations(t *testing.T, kind string) {
	create := func(query string) string { return "CREATE " + kind + " ho AS " + query }
	drop := "DROP " + kind + " ho"
	again := func(checks ...fixture.Step) []fixture.Step {
		return append([]fixture.Step{storedBindCall()}, checks...)
	}
	order := []fixture.Step{storedBindDays("SELECT userid,day,dd FROM ho", storedBindOrderRow)}
	on := []fixture.Step{storedBindDays("SELECT userid,day,dd FROM ho ORDER BY dd", storedBindOnRows...)}
	onOnly := []fixture.Step{storedBindCount("SELECT count(*) FROM ho", 2)}
	group := []fixture.Step{ruleRows("SELECT * FROM ho ORDER BY zz", []string{"zz", "count"}, []string{"INT4", "INT8"}, storedBindGroups...)}
	storedBindRun(t, []storedBindScenario{
		{"order", create(storedBindOrder), drop, order, again(order...)},
		{"distinct on", create(storedBindOn), drop, on, again(on...)},
		{"distinct on without order", create(storedBindOnOnly), drop, onOnly, again(onOnly...)},
		{"group", create(storedBindGroup), drop, group, []fixture.Step{storedBindGroupError()}},
	})
}

func TestReferenceStoredBindRepeatView(t *testing.T) { storedBindRelations(t, "VIEW") }

func TestReferenceStoredBindRepeatMaterializedView(t *testing.T) {
	storedBindRelations(t, "MATERIALIZED VIEW")
}

// The application may hold the CREATE statement itself.
func TestReferenceStoredBindRepeatHeld(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			run := func(steps ...fixture.Step) { ruleRun(t, p, b, false, steps...) }
			run(storedBindSetup()...)
			create, err := b.DB.PrepareContext(p.Ctx, "CREATE VIEW ho AS "+storedBindOrder)
			if err != nil {
				t.Fatal(err)
			}
			defer create.Close()
			check := storedBindDays("SELECT userid,day,dd FROM ho", storedBindOrderRow)
			if _, err := create.ExecContext(p.Ctx); err != nil {
				t.Fatal(err)
			}
			run(check)
			run(storedBindAlter("DROP VIEW ho")...)
			if _, err := create.ExecContext(p.Ctx); err != nil {
				t.Fatal(err)
			}
			run(check)
		})
	}
}

func TestReferenceStoredBindRepeatRule(t *testing.T) {
	rule := func(action string) string { return "CREATE RULE pr AS ON INSERT TO events DO ALSO " + action }
	drop := "DROP RULE pr ON events"
	copies := func(query string) string { return rule("INSERT INTO log SELECT userid,day,dd FROM (" + query + ") q") }
	fire := func(check fixture.Step) []fixture.Step {
		return []fixture.Step{fixture.Exec("INSERT INTO events VALUES(1)", 1), check}
	}
	rows := func(rows ...[]any) fixture.Step { return storedBindDays("SELECT * FROM log ORDER BY dd", rows...) }
	// The log is emptied before the second definition writes to it.
	first := func(check fixture.Step, count int64) []fixture.Step {
		return append(fire(check), fixture.Exec("DELETE FROM log", count))
	}
	again := func(check fixture.Step) []fixture.Step {
		return append([]fixture.Step{storedBindCall()}, fire(check)...)
	}
	sums := ruleRows("SELECT * FROM sums ORDER BY zz", []string{"zz", "n"}, []string{"INT4", "INT8"}, storedBindGroups...)
	storedBindRun(t, []storedBindScenario{
		{"order", copies(storedBindOrder), drop, first(rows(storedBindOrderRow), 1), again(rows(storedBindOrderRow))},
		{"distinct on", copies(storedBindOn), drop, first(rows(storedBindOnRows...), 2), again(rows(storedBindOnRows...))},
		{"distinct on without order", copies(storedBindOnOnly), drop, first(storedBindCount("SELECT count(*) FROM log", 2), 2), again(storedBindCount("SELECT count(*) FROM log", 2))},
		{"group", rule("INSERT INTO sums " + storedBindGroup), drop, fire(sums), []fixture.Step{storedBindGroupError()}},
	})
}

// Rule conditions, policies, SQL-standard bodies and queries below the top of a
// view are stored definitions too.
func TestReferenceStoredBindRepeatOther(t *testing.T) {
	view := func(query string) string { return "CREATE VIEW ho AS " + query }
	drop := "DROP VIEW ho"
	again := func(checks ...fixture.Step) []fixture.Step {
		return append([]fixture.Step{storedBindCall()}, checks...)
	}
	cte := []fixture.Step{storedBindDays("SELECT userid,day,dd FROM ho", storedBindOrderRow)}
	scalar := []fixture.Step{ruleRows("SELECT day FROM ho", []string{"day"}, []string{"INT4"}, []any{int64(6)})}
	union := []fixture.Step{storedBindDays("SELECT userid,day,dd FROM ho", storedBindOrderRow, storedBindOrderRow)}
	fired := []fixture.Step{
		fixture.Exec("INSERT INTO events VALUES(1)", 1),
		storedBindCount("SELECT count(*) FROM log", 1),
		fixture.Exec("DELETE FROM log", 1),
	}
	policy := []fixture.Step{ruleRows(
		"SELECT qual LIKE '%ORDER BY (- posts.day)%' AS frozen FROM pg_policies WHERE policyname='pp'",
		[]string{"frozen"}, []string{"BOOL"}, []any{true},
	)}
	atom := []fixture.Step{ruleRows("SELECT atom()", []string{"atom"}, []string{"INT4"}, []any{int64(6)})}
	storedBindRun(t, []storedBindScenario{
		{"cte", view("WITH c AS (" + storedBindOrder + ") SELECT userid,day,dd FROM c"), drop, cte, again(cte...)},
		{"scalar subquery", view("SELECT " + storedBindFirstDay + " AS day"), drop, scalar, again(scalar...)},
		{"union", view("(" + storedBindOrder + ") UNION ALL (" + storedBindOrder + ")"), drop, union, again(union...)},
		{
			"rule condition",
			"CREATE RULE pr AS ON INSERT TO events WHERE " + storedBindFirstDay + "=6 DO ALSO INSERT INTO log VALUES('fired',0,0)",
			"DROP RULE pr ON events", fired, again(fired...),
		},
		{"policy", "CREATE POLICY pp ON events USING (x = " + storedBindFirstDay + ")", "DROP POLICY pp ON events", policy, again(policy...)},
		{
			"return body",
			"CREATE FUNCTION atom() RETURNS int LANGUAGE sql RETURN " + storedBindFirstDay,
			"DROP FUNCTION atom()", atom, again(atom...),
		},
	})
}

// A SQL-standard BEGIN ATOMIC body needs statement separators, which a PL/pgSQL
// body cannot carry, so the holding function is a SQL one.
func TestReferenceStoredBindRepeatAtomic(t *testing.T) {
	ruleRoutes(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, held bool) {
		run := func(steps ...fixture.Step) { ruleRun(t, p, b, held, steps...) }
		run(storedBindSetup()...)
		call := ruleRows("SELECT mk()", []string{"mk"}, []string{"INT4"}, []any{int64(1)})
		atom := ruleRows("SELECT atom()", []string{"atom"}, []string{"INT4"}, []any{int64(6)})
		run(
			fixture.Exec("CREATE FUNCTION mk() RETURNS int LANGUAGE sql AS $f$ CREATE FUNCTION atom() RETURNS int LANGUAGE sql "+
				"BEGIN ATOMIC SELECT q.day FROM ("+storedBindOrder+") q; END; SELECT 1 $f$", 0),
			call,
			atom,
		)
		run(storedBindAlter("DROP FUNCTION atom()")...)
		run(call, atom)
	})
}

// The second definition must not reach the syntax of the first one.
func TestReferenceStoredBindShared(t *testing.T) {
	ruleRoutes(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, held bool) {
		b.DB.SetMaxOpenConns(1)
		run := func(steps ...fixture.Step) { ruleRun(t, p, b, held, steps...) }
		run(storedBindSetup()...)
		run(
			fixture.Exec("CREATE SCHEMA s1", 0),
			fixture.Exec("CREATE SCHEMA s2", 0),
			storedBindFunction("CREATE VIEW ho AS SELECT *, -day AS dd FROM public.posts ORDER BY dd LIMIT 1"),
			fixture.Exec("SET search_path TO s1,public", 0),
			storedBindCall(),
		)
		observe := func() (definition string, row [3]string) {
			if err := b.DB.QueryRowContext(p.Ctx, "SELECT pg_get_viewdef('s1.ho')").Scan(&definition); err != nil {
				t.Fatal(err)
			}
			if err := b.DB.QueryRowContext(p.Ctx, "SELECT userid,day,dd FROM s1.ho").Scan(&row[0], &row[1], &row[2]); err != nil {
				t.Fatal(err)
			}
			return definition, row
		}
		definition, row := observe()
		run(
			fixture.Exec("ALTER TABLE posts ADD COLUMN zz int", 0),
			fixture.Exec("UPDATE posts SET zz=day", 3),
			fixture.Exec("SET search_path TO s2,public", 0),
			storedBindCall(),
			storedBindDays("SELECT userid,day,dd FROM s2.ho", storedBindOrderRow),
		)
		if againDefinition, againRow := observe(); againDefinition != definition || againRow != row {
			t.Fatalf("s1.ho changed: %q %v, was %q %v", againDefinition, againRow, definition, row)
		}
		run(fixture.Exec("DROP SCHEMA s1,s2 CASCADE", 0))
	})
}
