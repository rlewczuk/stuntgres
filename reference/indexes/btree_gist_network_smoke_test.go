package reference_test

import (
	"bytes"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceBtreeGiSTNetworkFeatureSmoke(t *testing.T) {
	var emitted []byte
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		both := func(s fixture.Step) { classRoutes(t, p, b, conn, s) }
		const u0 = "00000000-0000-0000-0000-000000000000"
		const u1 = "11111111-2222-3333-4444-555555555555"
		const u2 = "ffffffff-ffff-ffff-ffff-ffffffffffff"
		run(fixture.Exec("CREATE EXTENSION btree_gist VERSION '1.8'", 0))
		run(fixture.Exec("CREATE TABLE ng_smoke(id integer NOT NULL,o oid,n inet,c cidr,m macaddr,m8 macaddr8,u uuid)", 0))
		run(fixture.Exec(`INSERT INTO ng_smoke VALUES
 (1,0,'0.0.0.0/0','0.0.0.0/0','00:00:00:00:00:00','00:00:00:00:00:00:00:00','`+u0+`'),
 (2,100,'10.0.0.1/24','10.0.0.0/24','08:00:2b:01:02:03','08:00:2b:ff:fe:01:02:03','`+u1+`'),
 (3,105,'10.0.0.2/24','10.0.0.0/24','08:00:2b:01:02:03','08:00:2b:ff:fe:01:02:03','`+u1+`'),
 (4,95,'2001:db8::1/64','192.168.1.0/24','ff:ff:ff:ff:ff:ff','ff:ff:ff:ff:ff:ff:ff:ff','`+u2+`'),
 (5,4294967295,'ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff/128','2001:db8::/32','ff:ff:ff:ff:ff:ff','ff:ff:ff:ff:ff:ff:ff:ff','`+u2+`'),
 (6,NULL,NULL,NULL,NULL,NULL,NULL)`, 6))
		run(fixture.Prepared(fixture.Exec(`CREATE INDEX ng_smoke_mixed ON ng_smoke USING gist
 (o public.gist_oid_ops,n public.gist_inet_ops,c public.gist_cidr_ops,m public.gist_macaddr_ops,m8 public.gist_macaddr8_ops,u public.gist_uuid_ops)`, 0)))
		run(fixture.Exec("CREATE INDEX ng_smoke_oid ON ng_smoke USING gist(o)", 0))
		run(fixture.Exec("CREATE INDEX ng_smoke_cidr ON ng_smoke USING gist(c)", 0))
		run(fixture.Exec("CREATE TABLE ng_smoke_excl(u uuid,CONSTRAINT ng_smoke_excl_c EXCLUDE USING gist(u WITH =))", 0))
		run(fixture.Prepared(fixture.Exec("INSERT INTO ng_smoke_excl VALUES('"+u1+"'),(NULL)", 2)))
		conflict := fixture.ErrorDiagnostic("INSERT INTO ng_smoke_excl VALUES('"+u1+"')",
			fixture.ExclusionReferenceConflict("ng_smoke_excl", "ng_smoke_excl_c", "u", u1, u1))
		conflict.ErrorStage = "execute"

		const lookup = "SELECT id FROM ng_smoke WHERE o <> $1::oid ORDER BY id"
		held := classHeld(t, p, conn, lookup)
		nearest := oidSelect(b, "SELECT id,o <-> $1::oid AS d FROM ng_smoke ORDER BY d,id LIMIT 4",
			[]string{"id", "d"}, []string{"INT4", "OID"},
			[][]any{{int64(2), int64(0)}, {int64(3), int64(5)}, {int64(4), int64(5)}, {int64(1), int64(100)}}, "100")

		check := func() {
			t.Helper()
			both(fixture.Select(`SELECT r.relname,i.indnkeyatts FROM pg_index i JOIN pg_class r ON r.oid=i.indexrelid
 WHERE i.indrelid='ng_smoke'::regclass AND i.indisvalid AND r.relam=783 ORDER BY r.relname`,
				[]string{"relname", "indnkeyatts"}, []string{"NAME", "INT2"},
				[][]any{{"ng_smoke_cidr", int64(1)}, {"ng_smoke_mixed", int64(6)}, {"ng_smoke_oid", int64(1)}}))
			both(nearest)
			both(ginIDs(lookup, []int64{1, 3, 4, 5}, "100"))
			fixture.RunStep(t, p.Ctx, held, b.Recorder, ginIDs(lookup, []int64{1, 3, 4, 5}, "100"))
			fixture.RunStep(t, p.Ctx, held, b.Recorder, ginIDs(lookup, nil, nil))
			for _, search := range []struct {
				predicate string
				ids       []int64
			}{
				{"o>=4294967295::oid", []int64{5}},
				{"n<'10.0.0.2/24'::inet", []int64{1, 2}},
				{"c='10.0.0.0/24'::cidr", []int64{2, 3}},
				{"m='08:00:2b:01:02:03'::macaddr", []int64{2, 3}},
				{"m8>='ff:ff:ff:ff:ff:ff:ff:ff'::macaddr8", []int64{4, 5}},
				{"u<>'"+u1+"'::uuid", []int64{1, 4, 5}},
				{"o IS NULL", []int64{6}},
			} {
				both(ginIDs("SELECT id FROM ng_smoke WHERE "+search.predicate+" ORDER BY id", search.ids))
			}
			both(conflict)
			both(amCount("SELECT count(*) FROM ng_smoke_excl", 2))
		}
		check()

		// Reject wrong opclass/type without partial index, and reject uuid <-> uuid and inet <-> inet.
		bad := fixture.ErrorDiagnostic("CREATE INDEX ng_smoke_bad ON ng_smoke USING gist(o gist_oid_ops,n gist_cidr_ops)",
			fixture.ControlsReferenceDiagnostic("42804", `operator class "gist_cidr_ops" does not accept data type inet`))
		bad.ErrorStage = "execute"
		both(bad)
		compoundIndexAbsent(run, "ng_smoke", "ng_smoke_bad", 3)
		for _, tc := range []struct{ query, sig, pos string }{
			{"SELECT '" + u0 + "'::uuid <-> '" + u2 + "'::uuid", "uuid <-> uuid", "53"},
			{"SELECT '10.0.0.1/24'::inet <-> '10.0.0.2/24'::inet", "inet <-> inet", "28"},
		} {
			d := fixture.ControlsReferenceDiagnostic("42883", "operator does not exist: "+tc.sig)
			d.Hint, d.Position = compoundOperatorHint, tc.pos
			btreeGiSTDistanceUnavailable(t, p, b, conn, tc.query, d)
		}

		if !b.PG {
			var dump bytes.Buffer
			if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
				t.Fatal(err)
			}
			emitted = dump.Bytes()
			if len(emitted) == 0 {
				t.Fatal("empty native network btree_gist smoke Dump")
			}
			if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
				t.Fatal(err)
			}
			if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(emitted)); err != nil {
				t.Fatal(err)
			}
		} else if len(emitted) != 0 {
			run(fixture.Exec("DROP TABLE ng_smoke,ng_smoke_excl", 0))
			run(fixture.Exec("DROP EXTENSION btree_gist", 0))
			if _, err := conn.ExecContext(p.Ctx, string(emitted)); err != nil {
				t.Fatalf("PostgreSQL rejected actual network btree_gist smoke Dump: %v\n%s", err, emitted)
			}
		}
		check()
		run(fixture.Prepared(fixture.Exec("INSERT INTO ng_smoke(id,o) VALUES(7,$1::oid)", 1, "300")))
		fixture.RunStep(t, p.Ctx, held, b.Recorder, ginIDs(lookup, []int64{1, 3, 4, 5, 7}, "100"))
		run(fixture.Exec("UPDATE ng_smoke SET o=100 WHERE id=7", 1))
		fixture.RunStep(t, p.Ctx, held, b.Recorder, ginIDs(lookup, []int64{1, 3, 4, 5}, "100"))
	})
}
