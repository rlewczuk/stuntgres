package reference_test

import (
	"strings"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceCommentConstraint(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, _ := fixture.LockConnections(t, p.Ctx, b.DB)
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
			both := func(s fixture.Step) {
				run(s)
				run(fixture.Prepared(s))
			}
			run(fixture.Exec("CREATE TABLE check_demo (a int, b int, c int, CONSTRAINT check_a CHECK (a > 0), CONSTRAINT check_u UNIQUE (c), CONSTRAINT check_p PRIMARY KEY (b), CONSTRAINT \"Check_B\" CHECK (c > 0))", 0))
			run(fixture.Exec("CREATE TABLE check_ref (id int PRIMARY KEY)", 0))
			run(fixture.Exec("CREATE TABLE check_fk (id int, CONSTRAINT check_f FOREIGN KEY (id) REFERENCES check_ref(id))", 0))
			both(fixture.Exec("COMMENT ON CONSTRAINT check_a ON check_demo IS 'This is a constraint'", 0))
			both(fixture.Exec("COMMENT ON CONSTRAINT check_p ON check_demo IS 'primary constraint'", 0))
			both(fixture.Exec("COMMENT ON CONSTRAINT check_u ON check_demo IS 'unique constraint'", 0))
			both(fixture.Exec("COMMENT ON CONSTRAINT \"Check_B\" ON check_demo IS 'quoted constraint'", 0))
			both(fixture.Exec("COMMENT ON CONSTRAINT check_f ON check_fk IS 'foreign constraint'", 0))
			// The spec's reduced read: the one-argument form answers by OID.
			both(fixture.Select(
				"SELECT obj_description(oid) AS description FROM pg_catalog.pg_constraint WHERE conname = 'check_a'",
				[]string{"description"}, []string{"TEXT"}, [][]any{{"This is a constraint"}},
			))
			both(fixture.Select(
				"SELECT obj_description(c.oid, 'pg_constraint') AS description FROM pg_catalog.pg_constraint c WHERE c.conname = 'check_a'",
				[]string{"description"}, []string{"TEXT"}, [][]any{{"This is a constraint"}},
			))
			// bob's aggregate shape over the constraint's own catalog row.
			both(fixture.Select(
				"SELECT max(obj_description(con.oid, 'pg_constraint')) AS description FROM pg_catalog.pg_constraint con JOIN pg_catalog.pg_class rel ON rel.oid = con.conrelid WHERE rel.relname = 'check_demo' AND con.conname = 'check_a'",
				[]string{"description"}, []string{"TEXT"}, [][]any{{"This is a constraint"}},
			))
			// Every commented constraint gets its own pg_description row.
			both(fixture.Select(
				"SELECT c.conname AS name, d.description AS description FROM pg_catalog.pg_description d JOIN pg_catalog.pg_constraint c ON c.oid = d.objoid AND d.classoid = 'pg_constraint'::regclass WHERE c.conname IN ('check_a','check_p','check_u','check_f','Check_B') AND d.objsubid = 0 ORDER BY c.conname",
				[]string{"name", "description"}, []string{"NAME", "TEXT"},
				[][]any{
					{"Check_B", "quoted constraint"},
					{"check_a", "This is a constraint"},
					{"check_f", "foreign constraint"},
					{"check_p", "primary constraint"},
					{"check_u", "unique constraint"},
				},
			))
			// Every constraint type keeps its own row and text.
			both(fixture.Select(
				"SELECT c.conname AS name, obj_description(c.oid, 'pg_constraint') AS description FROM pg_catalog.pg_constraint c JOIN pg_catalog.pg_class rel ON rel.oid = c.conrelid WHERE rel.relname IN ('check_demo','check_fk') AND c.conname IN ('check_a','check_p','check_u','check_f','Check_B') ORDER BY c.conname",
				[]string{"name", "description"}, []string{"NAME", "TEXT"},
				[][]any{
					{"Check_B", "quoted constraint"},
					{"check_a", "This is a constraint"},
					{"check_f", "foreign constraint"},
					{"check_p", "primary constraint"},
					{"check_u", "unique constraint"},
				},
			))
			both(fixture.ImplicitError("COMMENT ON CONSTRAINT missing ON check_demo IS 'x'", fixture.Diagnostic{Code: "42704", Message: `constraint "missing" for table "check_demo" does not exist`}))
			run(fixture.Exec("CREATE VIEW check_view AS SELECT * FROM check_demo", 0))
			both(fixture.ImplicitError("COMMENT ON CONSTRAINT check_a ON check_view IS 'x'", fixture.Diagnostic{Code: "42704", Message: `constraint "check_a" for table "check_view" does not exist`}))
			// IS NULL removes the stored text; re-setting restores it.
			both(fixture.Exec("COMMENT ON CONSTRAINT check_a ON check_demo IS NULL", 0))
			both(fixture.Select(
				"SELECT obj_description(c.oid, 'pg_constraint') AS description FROM pg_catalog.pg_constraint c WHERE c.conname = 'check_a'",
				[]string{"description"}, []string{"TEXT"}, [][]any{{nil}},
			))
			both(fixture.Exec("COMMENT ON CONSTRAINT check_a ON check_demo IS 'This is a constraint'", 0))
			if b.PG {
				return
			}
			dump := fixture.CheckDump(t, p)
			var commented []string
			for _, line := range strings.Split(string(dump), "\n") {
				if strings.HasPrefix(line, "COMMENT ON CONSTRAINT ") {
					commented = append(commented, line)
				}
			}
			wantCommented := strings.Join([]string{
				`COMMENT ON CONSTRAINT "Check_B" ON "public"."check_demo" IS E'quoted constraint';`,
				`COMMENT ON CONSTRAINT "check_a" ON "public"."check_demo" IS E'This is a constraint';`,
				`COMMENT ON CONSTRAINT "check_p" ON "public"."check_demo" IS E'primary constraint';`,
				`COMMENT ON CONSTRAINT "check_u" ON "public"."check_demo" IS E'unique constraint';`,
				`COMMENT ON CONSTRAINT "check_f" ON "public"."check_fk" IS E'foreign constraint';`,
			}, "\n")
			if got := strings.Join(commented, "\n"); got != wantCommented {
				t.Fatalf("dump constraint comments:\n%s\nwant:\n%s", got, wantCommented)
			}
			if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
				t.Fatal(err)
			}
			fixture.CheckRoundtrip(t, p, dump)
			both(fixture.Select(
				"SELECT obj_description(c.oid, 'pg_constraint') AS description FROM pg_catalog.pg_constraint c WHERE c.conname = 'check_a'",
				[]string{"description"}, []string{"TEXT"}, [][]any{{"This is a constraint"}},
			))
			// The foreign key's comment takes the deferred replay path.
			both(fixture.Select(
				"SELECT obj_description(c.oid, 'pg_constraint') AS description FROM pg_catalog.pg_constraint c WHERE c.conname = 'check_f'",
				[]string{"description"}, []string{"TEXT"}, [][]any{{"foreign constraint"}},
			))
		})
	}
}
