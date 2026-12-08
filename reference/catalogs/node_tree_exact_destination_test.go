package reference_test

import (
	"bytes"
	"database/sql"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

// Stored expressions that retain an UNKNOWN Const or call a builtin routine
// with a released declaration body move to another destination and keep their
// definitions, behavior and published trees. TEMP owners survive in place.
func TestReferenceNodeTreeExactRepresentationDestinationOwners(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			nodeTreeExec(t, p, b,
				"CREATE TABLE nte_destination(a integer, i inet DEFAULT 1 + '10.0.0.1'::inet, CONSTRAINT nte_unknown CHECK (num_nulls(a, NULL, NULL::unknown) = 2))",
				"CREATE VIEW nte_destination_view AS SELECT d.a, 2 + d.i AS next FROM nte_destination d")
			check := func(target fixture.Backend) {
				t.Helper()
				relation := "'nte_destination'::regclass"
				fixture.RunStep(t, p.Ctx, target.DB, target.Recorder, fixture.Prepared(fixture.Select(
					"SELECT pg_get_constraintdef(oid) AS def, conbin IS NOT NULL AS published FROM pg_constraint WHERE conrelid="+relation+" AND conname='nte_unknown'",
					[]string{"def", "published"}, []string{"TEXT", "BOOL"},
					[][]any{{"CHECK ((num_nulls(a, NULL::unknown, NULL::unknown) = 2))", true}})))
				fixture.RunStep(t, p.Ctx, target.DB, target.Recorder, fixture.Prepared(fixture.Select(
					"SELECT pg_get_expr(adbin,adrelid) AS def FROM pg_attrdef WHERE adrelid="+relation,
					[]string{"def"}, []string{"TEXT"}, [][]any{{"((1)::bigint + '10.0.0.1'::inet)"}})))
				fixture.RunStep(t, p.Ctx, target.DB, target.Recorder, fixture.Exec("INSERT INTO nte_destination(a) VALUES (7)", 1))
				bad := fixture.ImplicitError("INSERT INTO nte_destination(a) VALUES (NULL)", fixture.Diagnostic{
					Code: "23514", Message: `new row for relation "nte_destination" violates check constraint "nte_unknown"`, Detail: "Failing row contains (null, 10.0.0.2).",
					Table: "nte_destination", Constraint: "nte_unknown", Schema: "public",
				})
				bad.ErrorStage = "execute"
				fixture.RunStep(t, p.Ctx, target.DB, target.Recorder, bad)
				fixture.RunStep(t, p.Ctx, target.DB, target.Recorder, fixture.Prepared(fixture.Select(
					"SELECT a, next::text AS next FROM nte_destination_view", []string{"a", "next"}, []string{"INT4", "TEXT"},
					[][]any{{int64(7), "10.0.0.4/32"}})))
				fixture.RunStep(t, p.Ctx, target.DB, target.Recorder, fixture.Exec("DELETE FROM nte_destination", 1))
			}
			check(b)
			if b.PG {
				return
			}
			source := p.Native
			for _, name := range []string{"nte_destination_one", "nte_destination_two"} {
				var script bytes.Buffer
				if err := stuntgres.Dump(p.Ctx, source, &script); err != nil {
					t.Fatal("Dump", name, err)
				}
				connector, err := stuntgres.NewDriver().OpenConnector(name)
				if err != nil {
					t.Fatal(err)
				}
				raw := sql.OpenDB(connector)
				t.Cleanup(func() { raw.Close() })
				pool, recorder := fixture.RecordedNativePool(t, connector)
				destination := fixture.Backend{Name: name, DB: pool, Recorder: recorder}
				nodeTreeExec(t, p, destination,
					"CREATE TEMP TABLE nte_temporary(a integer, i inet DEFAULT 1 + '10.0.0.1'::inet, CONSTRAINT nte_temporary_unknown CHECK (num_nulls(a, NULL) = 1))")
				for range 2 {
					if err := stuntgres.Restore(p.Ctx, raw, bytes.NewReader(script.Bytes())); err != nil {
						t.Fatal("Restore", name, err)
					}
					check(destination)
				}
				source = raw
			}
		})
	}
}
