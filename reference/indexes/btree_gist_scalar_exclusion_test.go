package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceBtreeGiSTScalarExclusion(t *testing.T) {
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		both := func(s fixture.Step) { classRoutes(t, p, b, conn, s) }
		run(fixture.Exec("CREATE EXTENSION btree_gist", 0))
		run(fixture.Prepared(fixture.Exec(`CREATE TABLE sg_exclusion(id integer NOT NULL,cage integer,kind boolean,
 CONSTRAINT sg_excl EXCLUDE USING gist(cage WITH =,kind WITH <>))`, 0)))
		const insert = "INSERT INTO sg_exclusion VALUES($1,$2::integer,$3::boolean)"
		held := classHeld(t, p, conn, insert)
		put := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, held, b.Recorder, s) }
		run(fixture.Exec(insert, 1, 1, 1, false))
		put(fixture.Exec(insert, 1, 2, 1, false))
		d := fixture.ExclusionReferenceConflict("sg_exclusion", "sg_excl", "cage, kind", "1, t", "1, f")
		conflict := fixture.ErrorDiagnostic(insert, d, 6, 1, true)
		conflict.ErrorStage = "execute"
		both(conflict)
		put(conflict)
		run(fixture.Prepared(fixture.Exec("INSERT INTO sg_exclusion VALUES(3,2,true),(4,1,NULL),(5,NULL,true)", 3)))
		both(fixture.ErrorDiagnostic("INSERT INTO sg_exclusion VALUES(6,7,false),(7,1,true)", d))
		both(fixture.ErrorDiagnostic("UPDATE sg_exclusion SET kind=true WHERE id=2", d))
		const ordered = "SELECT id,cage,kind FROM sg_exclusion ORDER BY id"
		columns, types := []string{"id", "cage", "kind"}, []string{"INT4", "INT4", "BOOL"}
		both(fixture.Select(ordered, columns, types, [][]any{
			{int64(1), int64(1), false}, {int64(2), int64(1), false}, {int64(3), int64(2), true},
			{int64(4), int64(1), nil}, {int64(5), nil, true},
		}))
		run(fixture.Prepared(fixture.Exec("DELETE FROM sg_exclusion WHERE cage=$1 AND kind=false", 2, 1)))
		put(fixture.Exec(insert, 1, 6, 1, true))
		both(fixture.Select(ordered, columns, types, [][]any{
			{int64(3), int64(2), true}, {int64(4), int64(1), nil}, {int64(5), nil, true}, {int64(6), int64(1), true},
		}))

		run(fixture.Exec(`CREATE TABLE sg_exclusion_int(v integer,CONSTRAINT sg_excl_int EXCLUDE USING gist(v WITH =))`, 0))
		run(fixture.Prepared(fixture.Exec("INSERT INTO sg_exclusion_int VALUES(7),(NULL),(NULL)", 3)))
		both(fixture.ErrorDiagnostic("INSERT INTO sg_exclusion_int VALUES(8),(7)",
			fixture.ExclusionReferenceConflict("sg_exclusion_int", "sg_excl_int", "v", "7", "7")))
		both(fixture.Select("SELECT v FROM sg_exclusion_int ORDER BY v NULLS LAST", []string{"v"}, []string{"INT4"}, [][]any{{int64(7)}, {nil}, {nil}}))

		run(fixture.Exec(`CREATE TABLE sg_exclusion_numeric(id integer,v numeric,CONSTRAINT sg_excl_numeric EXCLUDE USING gist(v WITH =))`, 0))
		run(fixture.Exec("INSERT INTO sg_exclusion_numeric VALUES(1,1.0),(2,'NaN'),(3,NULL),(4,NULL)", 4))
		both(fixture.ErrorDiagnostic("INSERT INTO sg_exclusion_numeric VALUES(5,1.00)",
			fixture.ExclusionReferenceConflict("sg_exclusion_numeric", "sg_excl_numeric", "v", "1.00", "1.0")))
		both(fixture.ErrorDiagnostic("INSERT INTO sg_exclusion_numeric VALUES(5,'NaN')",
			fixture.ExclusionReferenceConflict("sg_exclusion_numeric", "sg_excl_numeric", "v", "NaN", "NaN")))
		both(fixture.Select("SELECT id,v FROM sg_exclusion_numeric ORDER BY id", []string{"id", "v"}, []string{"INT4", "NUMERIC"},
			[][]any{{int64(1), "1.0"}, {int64(2), "NaN"}, {int64(3), nil}, {int64(4), nil}}))

		run(fixture.Exec(`CREATE TABLE sg_exclusion_float(id integer,v double precision,CONSTRAINT sg_excl_float EXCLUDE USING gist(v WITH =))`, 0))
		run(fixture.Prepared(fixture.Exec("INSERT INTO sg_exclusion_float VALUES(1,'0'),(2,'NaN'),(3,NULL)", 3)))
		both(fixture.ErrorDiagnostic("INSERT INTO sg_exclusion_float VALUES(4,'-0')",
			fixture.ExclusionReferenceConflict("sg_exclusion_float", "sg_excl_float", "v", "-0", "0")))
		both(fixture.ErrorDiagnostic("INSERT INTO sg_exclusion_float VALUES(4,'NaN')",
			fixture.ExclusionReferenceConflict("sg_exclusion_float", "sg_excl_float", "v", "NaN", "NaN")))
		both(fixture.Select("SELECT id,v::text AS value FROM sg_exclusion_float ORDER BY id", []string{"id", "value"}, []string{"INT4", "TEXT"},
			[][]any{{int64(1), "0"}, {int64(2), "NaN"}, {int64(3), nil}}))
	})
}
