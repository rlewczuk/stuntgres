package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceUpdateColumnDefaults(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
			run(fixture.Exec("CREATE TABLE update_defaults(id integer PRIMARY KEY,a integer DEFAULT 7,b text DEFAULT (upper('small')),n integer,g integer GENERATED ALWAYS AS (a+1) STORED)", 0))
			run(fixture.Exec("INSERT INTO update_defaults(id,a,b,n) VALUES(1,10,'old',30),(2,20,'other',40)", 2))
			q := "UPDATE update_defaults SET a=DEFAULT,b=DEFAULT,n=DEFAULT,g=DEFAULT WHERE id=$1 RETURNING a,b,n,g"
			stmt, err := c.PrepareContext(p.Ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			defer stmt.Close()
			held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: q}
			want := [][]any{{int64(7), "SMALL", nil, int64(8)}}
			run(fixture.Select(q, []string{"a", "b", "n", "g"}, []string{"INT4", "TEXT", "INT4", "INT4"}, want, 1))
			fixture.RunStep(t, p.Ctx, held, b.Recorder, fixture.Select(q, []string{"a", "b", "n", "g"}, []string{"INT4", "TEXT", "INT4", "INT4"}, want, 2))
			run(fixture.Exec("ALTER TABLE update_defaults ALTER COLUMN a SET DEFAULT 11", 0))
			fixture.RunStep(t, p.Ctx, held, b.Recorder, fixture.Select(q, []string{"a", "b", "n", "g"}, []string{"INT4", "TEXT", "INT4", "INT4"}, [][]any{{int64(11), "SMALL", nil, int64(12)}}, 1))
			run(fixture.Exec("ALTER TABLE update_defaults ALTER COLUMN b DROP DEFAULT", 0))
			run(fixture.Exec("UPDATE update_defaults SET (a,b,n)=ROW(DEFAULT,DEFAULT,DEFAULT),g=DEFAULT", 2))
			run(fixture.Select("SELECT id,a,b,n,g FROM update_defaults ORDER BY id", []string{"id", "a", "b", "n", "g"}, []string{"INT4", "INT4", "TEXT", "INT4", "INT4"}, [][]any{{int64(1), int64(11), nil, nil, int64(12)}, {int64(2), int64(11), nil, nil, int64(12)}}))
			run(fixture.Prepared(fixture.Exec("UPDATE update_defaults SET a=NULL,b='explicit',n=99", 2)))
			run(fixture.Select("SELECT a,b,n,g FROM update_defaults ORDER BY id", []string{"a", "b", "n", "g"}, []string{"INT4", "TEXT", "INT4", "INT4"}, [][]any{{nil, "explicit", int64(99), nil}, {nil, "explicit", int64(99), nil}}))
			run(fixture.ImplicitError("UPDATE update_defaults SET missing=DEFAULT", fixture.Diagnostic{Code: "42703", Message: `column "missing" of relation "update_defaults" does not exist`, Position: fixture.Position(28)}))
		})
	}
}

func TestReferenceUpdateDefaultConstraints(t *testing.T) {
	for _, prepared := range []bool{false, true} {
		t.Run(map[bool]string{false: "direct", true: "prepared"}[prepared], func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }
					run(fixture.Exec("CREATE TABLE default_constraints(id integer PRIMARY KEY,a integer DEFAULT 7,n integer NOT NULL,CONSTRAINT positive CHECK(a>0 AND n>0))", 0))
					run(fixture.Exec("INSERT INTO default_constraints VALUES(1,10,30),(2,20,40)", 2))
					for _, tc := range []struct {
						query      string
						diagnostic fixture.Diagnostic
					}{
						{"UPDATE default_constraints SET id=id+10,a=DEFAULT,n=DEFAULT WHERE id=1", fixture.Diagnostic{Code: "23502", Message: `null value in column "n" of relation "default_constraints" violates not-null constraint`, Detail: "Failing row contains (11, 7, null).", Schema: "public", Table: "default_constraints", Column: "n"}},
						{"UPDATE default_constraints SET id=id+10,a=CASE WHEN id=2 THEN -1 ELSE 7 END,n=DEFAULT WHERE id=2", fixture.Diagnostic{Code: "23502", Message: `null value in column "n" of relation "default_constraints" violates not-null constraint`, Detail: "Failing row contains (12, -1, null).", Schema: "public", Table: "default_constraints", Column: "n"}},
						{"UPDATE default_constraints SET id=id+10,a=DEFAULT,n=CASE WHEN id=2 THEN -1 ELSE n END", fixture.Diagnostic{Code: "23514", Message: `new row for relation "default_constraints" violates check constraint "positive"`, Detail: "Failing row contains (12, 7, -1).", Schema: "public", Table: "default_constraints", Constraint: "positive"}},
					} {
						s := fixture.ImplicitError(tc.query, tc.diagnostic)
						s.Prepared = prepared
						s.ErrorStage = "execute"
						run(s)
						run(fixture.Select("SELECT id,a,n FROM default_constraints ORDER BY id", []string{"id", "a", "n"}, []string{"INT4", "INT4", "INT4"}, [][]any{{int64(1), int64(10), int64(30)}, {int64(2), int64(20), int64(40)}}))
					}
					run(fixture.Exec("ALTER TABLE default_constraints ALTER COLUMN a SET DEFAULT -1", 0))
					s := fixture.ImplicitError("UPDATE default_constraints SET id=id+10,a=DEFAULT WHERE id=2", fixture.Diagnostic{Code: "23514", Message: `new row for relation "default_constraints" violates check constraint "positive"`, Detail: "Failing row contains (12, -1, 40).", Schema: "public", Table: "default_constraints", Constraint: "positive"})
					s.Prepared, s.ErrorStage = prepared, "execute"
					run(s)
					run(fixture.Select("SELECT id,a,n FROM default_constraints ORDER BY id", []string{"id", "a", "n"}, []string{"INT4", "INT4", "INT4"}, [][]any{{int64(1), int64(10), int64(30)}, {int64(2), int64(20), int64(40)}}))
				})
			}
		})
	}
}

func TestReferenceUpdateIdentityDefaults(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
			run(fixture.Exec("CREATE TABLE update_identity(k integer PRIMARY KEY,id integer GENERATED ALWAYS AS IDENTITY (START WITH 10),other integer GENERATED BY DEFAULT AS IDENTITY (START WITH 100))", 0))
			run(fixture.Exec("INSERT INTO update_identity(k) VALUES(1),(2)", 2))
			q := "UPDATE update_identity SET id=DEFAULT,other=DEFAULT WHERE k=$1 RETURNING id,other"
			stmt, err := c.PrepareContext(p.Ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			defer stmt.Close()
			held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: q}
			run(fixture.Select(q, []string{"id", "other"}, []string{"INT4", "INT4"}, [][]any{{int64(12), int64(102)}}, 1))
			fixture.RunStep(t, p.Ctx, held, b.Recorder, fixture.Select(q, []string{"id", "other"}, []string{"INT4", "INT4"}, [][]any{{int64(13), int64(103)}}, 2))
			run(fixture.Exec("UPDATE update_identity SET id=DEFAULT,other=DEFAULT", 2))
			s := fixture.Select("SELECT id,other FROM update_identity ORDER BY id", []string{"id", "other"}, []string{"INT4", "INT4"}, [][]any{{int64(14), int64(104)}, {int64(15), int64(105)}})
			run(s)
			for _, prepared := range []bool{false, true} {
				failure := fixture.ImplicitError("UPDATE update_identity SET id=7,other=999", fixture.Diagnostic{Code: "428C9", Message: `column "id" can only be updated to DEFAULT`, Detail: `Column "id" is an identity column defined as GENERATED ALWAYS.`})
				failure.Prepared = prepared
				failure.ErrorStage = map[bool]string{false: "execute", true: "prepare"}[prepared]
				run(failure)
				run(s)
			}
			run(fixture.Prepared(fixture.Exec("UPDATE update_identity SET other=999", 2)))
			run(fixture.Select("SELECT other FROM update_identity ORDER BY k", []string{"other"}, []string{"INT4"}, [][]any{{int64(999)}, {int64(999)}}))
		})
	}
}
