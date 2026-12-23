package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferencePartialIndexConcurrentTargets(t *testing.T) {
	targets := []struct {
		name   string
		setup  []string
		table  string
		temp   bool
		unique bool // also build the computed and unique forms
	}{
		{
			name:   "unlogged",
			setup:  []string{"CREATE UNLOGGED TABLE t (id INT, a INT)"},
			table:  "t",
			unique: true,
		},
		{
			name: "logged-leaf",
			setup: []string{
				"CREATE TABLE p (id INT, a INT) PARTITION BY RANGE (id)",
				"CREATE TABLE leaf PARTITION OF p FOR VALUES FROM (0) TO (100)",
			},
			table:  "leaf",
			unique: true,
		},
		{
			name: "unlogged-leaf",
			setup: []string{
				"CREATE TABLE p (id INT, a INT) PARTITION BY RANGE (id)",
				"CREATE UNLOGGED TABLE leaf PARTITION OF p FOR VALUES FROM (0) TO (100)",
			},
			table: "leaf",
		},
		{
			name: "inherit-parent",
			setup: []string{
				"CREATE TABLE p (id INT, a INT)",
				"CREATE TABLE child () INHERITS (p)",
			},
			table: "p",
		},
		{
			name: "inherit-child",
			setup: []string{
				"CREATE TABLE p (id INT, a INT)",
				"CREATE TABLE child () INHERITS (p)",
			},
			table: "child",
		},
		{
			name:  "temp",
			setup: []string{"CREATE TEMP TABLE t (id INT, a INT)"},
			table: "t",
			temp:  true,
		},
	}
	for _, route := range []struct {
		name string
		held bool
	}{{"direct", false}, {"held", true}} {
		for _, target := range targets {
			t.Run(route.name+"/"+target.name, func(t *testing.T) {
				fixture.ConcurrentIndexScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
					c := fixture.ConcurrentIndexConn(t, p, b)
					run := func(q string, count int64) {
						fixture.ConcurrentIndexExec(t, p, b, c, q, count)
					}
					for _, q := range target.setup {
						run(q, 0)
					}
					run("INSERT INTO "+target.table+" VALUES (1,10),(2,NULL),(3,30)", 3)
					create := "CREATE INDEX CONCURRENTLY ix ON " + target.table + " (a) WHERE a IS NOT NULL"
					step := fixture.Exec(create, 0)
					if route.held {
						step = fixture.Prepared(step)
					}
					fixture.RunStep(t, p.Ctx, c, b.Recorder, step)

					schema := "public"
					if target.temp {
						schema = "pg_temp"
					}
					definition := "CREATE INDEX ix ON " + schema + "." + target.table + " USING btree (a) WHERE (a IS NOT NULL)"
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select(
						`SELECT i.indkey::text AS keys,i.indisunique AS unique,i.indpred IS NOT NULL AS partial,
							i.indexprs IS NOT NULL AS expression,i.indisready AS ready,i.indisvalid AS valid,i.indislive AS live,
							pg_get_indexdef(i.indexrelid) AS definition
							FROM pg_index i WHERE i.indexrelid='ix'::regclass AND i.indrelid=$1::regclass`,
						[]string{"keys", "unique", "partial", "expression", "ready", "valid", "live", "definition"},
						[]string{"TEXT", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "BOOL", "TEXT"},
						[][]any{{"2", false, true, false, true, true, true, definition}}, target.table))

					run("UPDATE "+target.table+" SET a=NULL WHERE id=1", 1)
					run("UPDATE "+target.table+" SET a=40 WHERE id=2", 1)
					run("INSERT INTO "+target.table+" VALUES (4,50)", 1)
					run("DELETE FROM "+target.table+" WHERE id=3", 1)
					fixture.RunStep(t, p.Ctx, c, b.Recorder,
						fixture.PartialIndexIDs("SELECT id FROM "+target.table+" WHERE a IS NOT NULL ORDER BY id", 2, 4))
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Select(
						"SELECT id,a FROM "+target.table+" ORDER BY id",
						[]string{"id", "a"}, []string{"INT4", "INT4"},
						[][]any{{int64(1), nil}, {int64(2), int64(40)}, {int64(4), int64(50)}}))

					if target.unique {
						checkPartialConcurrentUniqueForms(t, p, b, c, route.held, target.table)
					}
				})
			})
		}
	}
}

func checkPartialConcurrentUniqueForms(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, held bool, table string) {
	t.Helper()
	run := func(s fixture.Step) {
		t.Helper()
		fixture.RunStep(t, p.Ctx, c, b.Recorder, s)
	}
	for _, q := range []string{
		"CREATE INDEX CONCURRENTLY ix_expr ON " + table + " ((a + 1)) WHERE a IS NOT NULL",
		"CREATE UNIQUE INDEX CONCURRENTLY ix_uniq ON " + table + " (a) WHERE a IS NOT NULL",
	} {
		s := fixture.Exec(q, 0)
		if held {
			s = fixture.Prepared(s)
		}
		run(s)
	}
	// Rows outside the predicate may repeat; qualifying ones may not.
	run(fixture.Exec("INSERT INTO "+table+" VALUES (5,NULL),(6,NULL)", 2))
	duplicate := fixture.ErrorDiagnostic("INSERT INTO "+table+" VALUES (7,50)",
		fixture.UniqueReferenceDuplicate(table, "ix_uniq", "Key (a)=(50) already exists."))
	duplicate.Prepared, duplicate.ErrorStage = held, "execute"
	run(duplicate)
	fixture.ConcurrentIndexExec(t, p, b, c, "DROP INDEX ix_expr", 0)
	fixture.ConcurrentIndexExec(t, p, b, c, "DROP INDEX ix_uniq", 0)
}
