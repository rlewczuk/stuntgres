package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceBtreeGiSTCompoundExclusion(t *testing.T) {
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		both := func(s fixture.Step) { classRoutes(t, p, b, conn, s) }
		run(fixture.Exec("SET lc_monetary='C'", 0))
		run(fixture.Exec("CREATE EXTENSION btree_gist", 0))
		run(fixture.Exec("CREATE TYPE cg_excl_enum_t AS ENUM('z','a','m')", 0))

		// Multi-column exclusion: money WITH =, enum WITH <>.
		run(fixture.Prepared(fixture.Exec(`CREATE TABLE cg_excl_multi(id integer NOT NULL,m money,e cg_excl_enum_t,
 CONSTRAINT cg_excl_me EXCLUDE USING gist(m WITH =,e WITH <>))`, 0)))
		const ins = "INSERT INTO cg_excl_multi VALUES($1,$2::money,$3::cg_excl_enum_t)"
		held := classHeld(t, p, conn, ins)
		put := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, held, b.Recorder, s) }
		run(fixture.Exec(ins, 1, 1, "1.50", "a"))
		put(fixture.Exec(ins, 1, 2, "1.50", "a"))
		d := fixture.ExclusionReferenceConflict("cg_excl_multi", "cg_excl_me", "m, e", "$1.50, z", "$1.50, a")
		conflict := fixture.ErrorDiagnostic(ins, d, 3, "1.50", "z")
		conflict.ErrorStage = "execute"
		both(conflict)
		put(conflict)
		run(fixture.Prepared(fixture.Exec("INSERT INTO cg_excl_multi VALUES(3,'2.00','z'),(4,'1.50',NULL),(5,NULL,'z')", 3)))
		both(fixture.ErrorDiagnostic("UPDATE cg_excl_multi SET e='z' WHERE id=2", d))
		both(ginIDs("SELECT id FROM cg_excl_multi ORDER BY id", []int64{1, 2, 3, 4, 5}))

		// Single-column exclusions with NULL non-conflict for bit(3), varbit, enum, money.
		for _, tc := range []struct {
			name, sqlType, v1, v2, conflictKey string
		}{
			{"bit", "bit(3)", "100", "011", "100"},
			{"varbit", "varbit", "01", "1", "01"},
			{"enum", "cg_excl_enum_t", "a", "m", "a"},
			{"money", "money", "2.50", "3.00", "$2.50"},
		} {
			tbl := "cg_excl_" + tc.name
			con := tbl + "_c"
			run(fixture.Exec("CREATE TABLE "+tbl+"(id integer,v "+tc.sqlType+",CONSTRAINT "+con+" EXCLUDE USING gist(v WITH =))", 0))
			run(fixture.Prepared(fixture.Exec("INSERT INTO "+tbl+" VALUES(1,'"+tc.v1+"'),(2,NULL),(3,NULL)", 3)))
			both(fixture.ErrorDiagnostic("INSERT INTO "+tbl+" VALUES(4,'"+tc.v2+"'),(5,'"+tc.v1+"')",
				fixture.ExclusionReferenceConflict(tbl, con, "v", tc.conflictKey, tc.conflictKey)))
			both(amCount("SELECT count(*) FROM "+tbl, 3))
		}

		// Temporal PRIMARY KEY (k, valid_at WITHOUT OVERLAPS) for all 4 compound equality types.
		for _, tc := range []struct {
			name, sqlType, k1, k2, keyDisplay string
		}{
			{"bit", "bit(3)", "100", "011", "100"},
			{"varbit", "varbit", "01", "1", "01"},
			{"enum", "cg_excl_enum_t", "a", "z", "a"},
			{"money", "money", "5.00", "6.00", "$5.00"},
		} {
			tbl := "cg_temp_" + tc.name
			run(fixture.Exec("CREATE TABLE "+tbl+"(k "+tc.sqlType+",valid_at int4range,PRIMARY KEY(k,valid_at WITHOUT OVERLAPS))", 0))
			run(fixture.Exec("INSERT INTO "+tbl+" VALUES('"+tc.k1+"','[1,5)'),('"+tc.k1+"','[5,10)'),('"+tc.k2+"','[1,5)')", 3))
			both(fixture.ErrorDiagnostic("INSERT INTO "+tbl+" VALUES('"+tc.k1+"','[3,7)')",
				fixture.ExclusionReferenceConflict(tbl, tbl+"_pkey", "k, valid_at", tc.keyDisplay+", [3,7)", tc.keyDisplay+", [1,5)")))
			both(amCount("SELECT count(*) FROM "+tbl, 3))
		}

		// Compound types cannot be the WITHOUT OVERLAPS period column.
		badPeriod := fixture.ControlsReferenceDiagnostic("42804", `column "m" in WITHOUT OVERLAPS is not a range or multirange type`)
		badPeriod.Position = "44"
		s := fixture.ErrorDiagnostic("CREATE TABLE cg_temp_bad(k integer,m money,PRIMARY KEY(k,m WITHOUT OVERLAPS))", badPeriod)
		s.ErrorStage = "execute"
		both(s)
	})
}
