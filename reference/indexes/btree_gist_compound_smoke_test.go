package reference_test

import (
	"bytes"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceBtreeGiSTCompoundFeatureSmoke(t *testing.T) {
	var emitted []byte
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		both := func(s fixture.Step) { classRoutes(t, p, b, conn, s) }
		run(fixture.Exec("SET lc_monetary='C'", 0))
		run(fixture.Exec("CREATE EXTENSION btree_gist VERSION '1.8'", 0))
		run(fixture.Exec("CREATE TYPE cg_smoke_enum AS ENUM('z','a','m')", 0))
		run(fixture.Exec("ALTER TYPE cg_smoke_enum ADD VALUE 'q' BEFORE 'a'", 0))
		run(fixture.Exec("CREATE TABLE cg_smoke(id integer NOT NULL,b bit(3),v varbit,e cg_smoke_enum,m money)", 0))
		run(fixture.Exec(`INSERT INTO cg_smoke VALUES
 (1,'000','','z','-2.00'), (2,'011','0','q','0.00'),
 (3,'100','01','a','0.00'), (4,'100','1','a','1.00'),
 (5,'111','10','m','2.50'), (6,NULL,NULL,NULL,NULL)`, 6))
		run(fixture.Prepared(fixture.Exec(`CREATE INDEX cg_smoke_mixed ON cg_smoke USING gist
 (b public.gist_bit_ops,v public.gist_vbit_ops,e public.gist_enum_ops,m public.gist_cash_ops)`, 0)))
		run(fixture.Exec("CREATE INDEX cg_smoke_money ON cg_smoke USING gist(m)", 0))
		run(fixture.Exec("CREATE TABLE cg_smoke_excl(m money,CONSTRAINT cg_smoke_excl_c EXCLUDE USING gist(m WITH =))", 0))
		run(fixture.Prepared(fixture.Exec("INSERT INTO cg_smoke_excl VALUES('1.25'),(NULL)", 2)))
		conflict := fixture.ErrorDiagnostic("INSERT INTO cg_smoke_excl VALUES('1.25')",
			fixture.ExclusionReferenceConflict("cg_smoke_excl", "cg_smoke_excl_c", "m", "$1.25", "$1.25"))
		conflict.ErrorStage = "execute"

		const lookup = "SELECT id FROM cg_smoke WHERE m <> $1::money ORDER BY id"
		held := classHeld(t, p, conn, lookup)
		nearest := moneySelect(b, "SELECT id,m <-> $1::money AS d FROM cg_smoke ORDER BY d,id LIMIT 4",
			[]string{"id", "d"}, []string{"INT4", "MONEY"},
			[][]any{{int64(2), "$0.00"}, {int64(3), "$0.00"}, {int64(4), "$1.00"}, {int64(1), "$2.00"}}, "0.00")

		check := func() {
			t.Helper()
			both(fixture.Select(`SELECT r.relname,i.indnkeyatts FROM pg_index i JOIN pg_class r ON r.oid=i.indexrelid
 WHERE i.indrelid='cg_smoke'::regclass AND i.indisvalid AND r.relam=783 ORDER BY r.relname`,
				[]string{"relname", "indnkeyatts"}, []string{"NAME", "INT2"},
				[][]any{{"cg_smoke_mixed", int64(4)}, {"cg_smoke_money", int64(1)}}))
			both(nearest)
			both(ginIDs(lookup, []int64{1, 4, 5}, "0.00"))
			fixture.RunStep(t, p.Ctx, held, b.Recorder, ginIDs(lookup, []int64{1, 4, 5}, "0.00"))
			fixture.RunStep(t, p.Ctx, held, b.Recorder, ginIDs(lookup, nil, nil))
			for _, search := range []struct {
				predicate string
				ids       []int64
			}{
				{"b='100'::bit(3)", []int64{3, 4}},
				{"v>='01'::varbit", []int64{3, 4, 5}},
				{"e<'a'::cg_smoke_enum", []int64{1, 2}},
				{"m>='1.00'::money", []int64{4, 5}},
				{"m IS NULL", []int64{6}},
			} {
				both(ginIDs("SELECT id FROM cg_smoke WHERE "+search.predicate+" ORDER BY id", search.ids))
			}
			both(conflict)
			both(amCount("SELECT count(*) FROM cg_smoke_excl", 2))
		}
		check()

		// Reject wrong opclass/type without partial index, and reject bit <-> bit.
		bad := fixture.ErrorDiagnostic("CREATE INDEX cg_smoke_bad ON cg_smoke USING gist(m gist_cash_ops,b gist_cash_ops)",
			fixture.ControlsReferenceDiagnostic("42804", `operator class "gist_cash_ops" does not accept data type bit`))
		bad.ErrorStage = "execute"
		both(bad)
		compoundIndexAbsent(run, "cg_smoke", "cg_smoke_bad", 2)
		d := fixture.ControlsReferenceDiagnostic("42883", "operator does not exist: bit <-> bit")
		d.Hint, d.Position = compoundOperatorHint, "22"
		btreeGiSTDistanceUnavailable(t, p, b, conn, "SELECT '100'::bit(3) <-> '000'::bit(3)", d)

		if !b.PG {
			var dump bytes.Buffer
			if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
				t.Fatal(err)
			}
			emitted = dump.Bytes()
			if len(emitted) == 0 {
				t.Fatal("empty native compound btree_gist smoke Dump")
			}
			if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
				t.Fatal(err)
			}
			if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(emitted)); err != nil {
				t.Fatal(err)
			}
		} else if len(emitted) != 0 {
			run(fixture.Exec("DROP TABLE cg_smoke,cg_smoke_excl", 0))
			run(fixture.Exec("DROP TYPE cg_smoke_enum", 0))
			run(fixture.Exec("DROP EXTENSION btree_gist", 0))
			if _, err := conn.ExecContext(p.Ctx, string(emitted)); err != nil {
				t.Fatalf("PostgreSQL rejected actual compound btree_gist smoke Dump: %v\n%s", err, emitted)
			}
		}
		check()
		run(fixture.Prepared(fixture.Exec("INSERT INTO cg_smoke(id,m) VALUES(7,$1::money)", 1, "3.00")))
		fixture.RunStep(t, p.Ctx, held, b.Recorder, ginIDs(lookup, []int64{1, 4, 5, 7}, "0.00"))
		run(fixture.Exec("UPDATE cg_smoke SET m='0.00' WHERE id=7", 1))
		fixture.RunStep(t, p.Ctx, held, b.Recorder, ginIDs(lookup, []int64{1, 4, 5}, "0.00"))
	})
}
