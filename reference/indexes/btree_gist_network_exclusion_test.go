package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceBtreeGiSTNetworkExclusion(t *testing.T) {
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		both := func(s fixture.Step) { classRoutes(t, p, b, conn, s) }
		run(fixture.Exec("CREATE EXTENSION btree_gist", 0))

		// Multi-column exclusion: oid WITH =, uuid WITH <>.
		run(fixture.Prepared(fixture.Exec(`CREATE TABLE ng_excl_multi(id integer NOT NULL,o oid,u uuid,
 CONSTRAINT ng_excl_ou EXCLUDE USING gist(o WITH =,u WITH <>))`, 0)))
		const ins = "INSERT INTO ng_excl_multi VALUES($1,$2::oid,$3::uuid)"
		const u1 = "11111111-2222-3333-4444-555555555555"
		const u2 = "ffffffff-ffff-ffff-ffff-ffffffffffff"
		held := classHeld(t, p, conn, ins)
		put := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, held, b.Recorder, s) }
		run(fixture.Exec(ins, 1, 1, "100", u1))
		put(fixture.Exec(ins, 1, 2, "100", u1))
		d := fixture.ExclusionReferenceConflict("ng_excl_multi", "ng_excl_ou", "o, u", "100, "+u2, "100, "+u1)
		conflict := fixture.ErrorDiagnostic(ins, d, 3, "100", u2)
		conflict.ErrorStage = "execute"
		both(conflict)
		put(conflict)
		run(fixture.Prepared(fixture.Exec("INSERT INTO ng_excl_multi VALUES(3,200,'"+u2+"'),(4,100,NULL),(5,NULL,'"+u2+"')", 3)))
		both(fixture.ErrorDiagnostic("UPDATE ng_excl_multi SET u='"+u2+"' WHERE id=2", d))
		both(ginIDs("SELECT id FROM ng_excl_multi ORDER BY id", []int64{1, 2, 3, 4, 5}))

		// Single-column exclusions with NULL non-conflict for all 6 types plus cidr on gist_inet_ops.
		for _, tc := range []struct {
			name, sqlType, spec, v1, v2, conflictKey string
		}{
			{"oid", "oid", "v WITH =", "2147483648", "4294967295", "2147483648"},
			{"inet", "inet", "v WITH =", "10.0.0.1/24", "10.0.0.2/24", "10.0.0.1/24"},
			{"cidr", "cidr", "v WITH =", "10.0.0.0/24", "192.168.1.0/24", "10.0.0.0/24"},
			{"cidr_inet", "cidr", "v gist_inet_ops WITH =", "10.0.0.0/24", "192.168.1.0/24", "10.0.0.0/24"},
			{"macaddr", "macaddr", "v WITH =", "08:00:2b:01:02:03", "ff:ff:ff:ff:ff:ff", "08:00:2b:01:02:03"},
			{"macaddr8", "macaddr8", "v WITH =", "08:00:2b:ff:fe:01:02:03", "ff:ff:ff:ff:ff:ff:ff:ff", "08:00:2b:ff:fe:01:02:03"},
			{"uuid", "uuid", "v WITH =", u1, u2, u1},
		} {
			tbl := "ng_excl_" + tc.name
			con := tbl + "_c"
			run(fixture.Exec("CREATE TABLE "+tbl+"(id integer,v "+tc.sqlType+",CONSTRAINT "+con+" EXCLUDE USING gist("+tc.spec+"))", 0))
			run(fixture.Prepared(fixture.Exec("INSERT INTO "+tbl+" VALUES(1,'"+tc.v1+"'),(2,NULL),(3,NULL)", 3)))
			both(fixture.ErrorDiagnostic("INSERT INTO "+tbl+" VALUES(4,'"+tc.v2+"'),(5,'"+tc.v1+"')",
				fixture.ExclusionReferenceConflict(tbl, con, "v", tc.conflictKey, tc.conflictKey)))
			both(amCount("SELECT count(*) FROM "+tbl, 3))
		}

		// Not-equal exclusion on inet and cidr.
		for _, tc := range []struct {
			name, sqlType, v1, v2 string
		}{
			{"inet_ne", "inet", "10.0.0.1/24", "10.0.0.2/24"},
			{"cidr_ne", "cidr", "10.0.0.0/24", "192.168.1.0/24"},
		} {
			tbl := "ng_excl_" + tc.name
			con := tbl + "_c"
			run(fixture.Exec("CREATE TABLE "+tbl+"(id integer,v "+tc.sqlType+",CONSTRAINT "+con+" EXCLUDE USING gist(v WITH <>))", 0))
			run(fixture.Prepared(fixture.Exec("INSERT INTO "+tbl+" VALUES(1,'"+tc.v1+"'),(2,'"+tc.v1+"'),(3,NULL)", 3)))
			both(fixture.ErrorDiagnostic("INSERT INTO "+tbl+" VALUES(4,'"+tc.v2+"')",
				fixture.ExclusionReferenceConflict(tbl, con, "v", tc.v2, tc.v1)))
			both(amCount("SELECT count(*) FROM "+tbl, 3))
		}

		// Temporal PRIMARY KEY (k, valid_at WITHOUT OVERLAPS) for oid, inet, macaddr, macaddr8, uuid.
		for _, tc := range []struct {
			name, sqlType, k1, k2 string
		}{
			{"oid", "oid", "100", "200"},
			{"inet", "inet", "10.0.0.1/24", "10.0.0.2/24"},
			{"macaddr", "macaddr", "08:00:2b:01:02:03", "ff:ff:ff:ff:ff:ff"},
			{"macaddr8", "macaddr8", "08:00:2b:ff:fe:01:02:03", "ff:ff:ff:ff:ff:ff:ff:ff"},
			{"uuid", "uuid", u1, u2},
		} {
			tbl := "ng_temp_" + tc.name
			run(fixture.Exec("CREATE TABLE "+tbl+"(k "+tc.sqlType+",valid_at int4range,PRIMARY KEY(k,valid_at WITHOUT OVERLAPS))", 0))
			run(fixture.Exec("INSERT INTO "+tbl+" VALUES('"+tc.k1+"','[1,5)'),('"+tc.k1+"','[5,10)'),('"+tc.k2+"','[1,5)')", 3))
			both(fixture.ErrorDiagnostic("INSERT INTO "+tbl+" VALUES('"+tc.k1+"','[3,7)')",
				fixture.ExclusionReferenceConflict(tbl, tbl+"_pkey", "k, valid_at", tc.k1+", [3,7)", tc.k1+", [1,5)")))
			both(amCount("SELECT count(*) FROM "+tbl, 3))
		}

		// Temporal PRIMARY KEY on cidr rejects with 42704 because gist_cidr_ops registers (inet, inet), not (cidr, cidr).
		badCidrTemporal := fixture.ControlsReferenceDiagnostic("42704", `could not identify an equality operator for type cidr`)
		badCidrTemporal.Detail = `There is no suitable operator in operator family "gist_cidr_ops" for access method "gist".`
		cidrTemp := fixture.ErrorDiagnostic("CREATE TABLE ng_temp_cidr(k cidr,valid_at int4range,PRIMARY KEY(k,valid_at WITHOUT OVERLAPS))", badCidrTemporal)
		cidrTemp.ErrorStage = "execute"
		both(cidrTemp)

		// Network types cannot be the WITHOUT OVERLAPS period column.
		badPeriod := fixture.ControlsReferenceDiagnostic("42804", `column "v" in WITHOUT OVERLAPS is not a range or multirange type`)
		badPeriod.Position = "43"
		s := fixture.ErrorDiagnostic("CREATE TABLE ng_temp_bad(k integer,v inet,PRIMARY KEY(k,v WITHOUT OVERLAPS))", badPeriod)
		s.ErrorStage = "execute"
		both(s)
	})
}
