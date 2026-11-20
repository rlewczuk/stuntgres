package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceRandomColumnDefaults(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }

			// The seed defines a replayable session stream, not a common sequence
			// across engines. Each demanded DEFAULT must consume exactly its next
			// draw; explicit values and definition/preparation must consume none.
			randomReseed(t, p, c, b, .25)
			var draws [8]any
			for i := range draws {
				draws[i] = randomScalar(t, p, c, b, "SELECT random()", "random", "FLOAT8")
			}
			randomReseed(t, p, c, b, .25)
			run(fixture.Exec("CREATE TABLE random_defaults(id integer DEFAULT 99, v double precision DEFAULT random())", 0))
			stmt, err := c.PrepareContext(p.Ctx, "INSERT INTO random_defaults(id) VALUES($1) RETURNING v")
			if err != nil {
				t.Fatal(err)
			}
			defer stmt.Close()
			held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: "INSERT INTO random_defaults(id) VALUES($1) RETURNING v"}
			run(fixture.Exec("INSERT INTO random_defaults VALUES(0,0.75)", 1))
			run(fixture.Select("INSERT INTO random_defaults(id) VALUES(1) RETURNING v", []string{"v"}, []string{"FLOAT8"}, [][]any{{draws[0]}}))
			run(fixture.Select("INSERT INTO random_defaults DEFAULT VALUES RETURNING id,v", []string{"id", "v"}, []string{"INT4", "FLOAT8"}, [][]any{{int64(99), draws[1]}}))
			run(fixture.Select("INSERT INTO random_defaults VALUES(3,DEFAULT),(4,0.75),(5,DEFAULT),(6,NULL) RETURNING id,v", []string{"id", "v"}, []string{"INT4", "FLOAT8"}, [][]any{{int64(3), draws[2]}, {int64(4), .75}, {int64(5), draws[3]}, {int64(6), nil}}))
			for i := range 2 {
				got := randomScalar(t, p, held, b, held.SQL, "v", "FLOAT8", i+7)
				if got != draws[i+4] {
					t.Fatalf("prepared default %d = %v, want next seeded draw %v", i, got, draws[i+4])
				}
			}
			run(fixture.Exec("ALTER TABLE random_defaults ALTER COLUMN v SET DEFAULT (10+random())", 0))
			run(fixture.Select("INSERT INTO random_defaults(id) VALUES(9) RETURNING v", []string{"v"}, []string{"FLOAT8"}, [][]any{{10 + draws[6].(float64)}}))
			run(fixture.Select("SELECT random()", []string{"random"}, []string{"FLOAT8"}, [][]any{{draws[7]}}))
			run(fixture.Select("SELECT id,v FROM random_defaults WHERE id IN (4,6) ORDER BY id", []string{"id", "v"}, []string{"INT4", "FLOAT8"}, [][]any{{int64(4), .75}, {int64(6), nil}}))

			// Admission remains consumer-specific: a CHECK can execute a volatile
			// call, whereas a generated expression must remain immutable.
			run(fixture.Exec("CREATE TABLE random_default_controls(v integer DEFAULT random(7,7), CHECK (random(1,1)=1))", 0))
			run(fixture.Select("INSERT INTO random_default_controls DEFAULT VALUES RETURNING v", []string{"v"}, []string{"INT4"}, [][]any{{int64(7)}}))
			run(fixture.ImplicitError("CREATE TABLE random_generated(v double precision GENERATED ALWAYS AS (random()) STORED)", fixture.Diagnostic{Code: "42P17", Message: "generation expression is not immutable"}))
		})
	}
}

func TestReferenceRandomDefaultConsumerControls(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, c, b.Recorder, s) }
			run(fixture.Exec("CREATE TABLE random_default_forms(a integer DEFAULT random(7,7), b integer DEFAULT (random(8,8)), c integer DEFAULT num_nulls(1,NULL), d integer DEFAULT (num_nulls(1,NULL)))", 0))
			step := fixture.Select("INSERT INTO random_default_forms DEFAULT VALUES RETURNING a,b,c,d", []string{"a", "b", "c", "d"}, []string{"INT4", "INT4", "INT4", "INT4"}, [][]any{{int64(7), int64(8), int64(1), int64(1)}})
			run(step)
			run(fixture.Prepared(step))
			for _, prepared := range []bool{false, true} {
				for _, tc := range []struct {
					query      string
					diagnostic fixture.Diagnostic
				}{
					{"CREATE TABLE random_default_row(v integer DEFAULT random(v,v))", fixture.Diagnostic{Code: "0A000", Message: "cannot use column reference in DEFAULT expression"}},
					{"CREATE TABLE random_default_parameter(v integer DEFAULT random($1,$1))", fixture.Diagnostic{Code: "42P02", Message: "there is no parameter $1"}},
					{"CREATE TABLE random_default_type(v boolean DEFAULT random())", fixture.Diagnostic{Code: "42804", Message: `column "v" is of type boolean but default expression is of type double precision`, Hint: "You will need to rewrite or cast the expression."}},
				} {
					if tc.diagnostic.Code == "0A000" {
						tc.diagnostic.Position = fixture.GeneratedStoredPosition(tc.query, "v,v")
					} else if tc.diagnostic.Code == "42P02" {
						tc.diagnostic.Position = fixture.GeneratedStoredPosition(tc.query, "$1")
					}
					s := fixture.ImplicitError(tc.query, tc.diagnostic)
					s.Prepared = prepared
					s.ErrorStage = "execute"
					run(s)
				}
			}
		})
	}
}
