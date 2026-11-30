package reference_test

import (
	"bytes"
	"database/sql"
	"math"
	"reflect"
	"testing"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceBtreeGiSTScalarFeatureSmoke(t *testing.T) {
	var emitted []byte
	classBackends(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		conn, run := classConn(t, p, b)
		both := func(s fixture.Step) { classRoutes(t, p, b, conn, s) }
		run(fixture.Exec("CREATE EXTENSION btree_gist VERSION '1.8'", 0))
		run(fixture.Exec("CREATE TABLE sg_smoke(id integer NOT NULL,s int2,i int4,l int8,r float4,d float8,n numeric,b bool)", 0))
		run(fixture.Exec(`INSERT INTO sg_smoke VALUES
 (1,0,0,9007199254740993,'-0',1.5,1.0,false), (2,0,0,9007199254740994,'0',1.5,1.00,false),
 (3,1,2,9,1.25,2.5,2.01,true), (4,-1,-2,1,-1.25,-2.5,-2.01,true),
 (5,1,1,7,0.5,0.5,1.01,false), (6,NULL,NULL,NULL,NULL,NULL,NULL,NULL)`, 6))
		run(fixture.Prepared(fixture.Exec(`CREATE INDEX sg_smoke_mixed ON sg_smoke USING gist
 (s public.gist_int2_ops,i public.gist_int4_ops,l public.gist_int8_ops,r public.gist_float4_ops,
  d public.gist_float8_ops,n public.gist_numeric_ops,b public.gist_bool_ops)`, 0)))
		run(fixture.Exec("CREATE INDEX sg_smoke_int4 ON sg_smoke USING gist(i)", 0))
		run(fixture.Exec("CREATE TABLE sg_smoke_exclusion(v integer,CONSTRAINT sg_smoke_excl EXCLUDE USING gist(v WITH =))", 0))
		run(fixture.Prepared(fixture.Exec("INSERT INTO sg_smoke_exclusion VALUES(1),(NULL)", 2)))
		conflict := fixture.ErrorDiagnostic("INSERT INTO sg_smoke_exclusion VALUES(1)",
			fixture.ExclusionReferenceConflict("sg_smoke_exclusion", "sg_smoke_excl", "v", "1", "1"))
		conflict.ErrorStage = "execute"

		const lookup = "SELECT id FROM sg_smoke WHERE i <> $1::integer ORDER BY id"
		held := classHeld(t, p, conn, lookup)
		values := fixture.Select("SELECT s,i,l,r,d,n,b FROM sg_smoke WHERE id=$1",
			[]string{"s", "i", "l", "r", "d", "n", "b"}, []string{"INT2", "INT4", "INT8", "FLOAT4", "FLOAT8", "NUMERIC", "BOOL"},
			[][]any{{int64(0), int64(0), int64(9007199254740993), math.Copysign(0, -1), 1.5, "1.0", false}}, 1)
		values.CheckRaw = func(t *testing.T, column, row int, value any) bool {
			if column != 3 {
				return false
			}
			got, ok := value.(float64)
			if !ok || got != 0 || !math.Signbit(got) {
				t.Fatalf("negative zero = %T %v", value, value)
			}
			return true
		}
		values.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
			columns, err := rows.ColumnTypes()
			if err != nil {
				t.Fatal(err)
			}
			fixture.ScalarAssertDescription(t, columns, values.Columns, values.Types)
			fixture.ScalarAssertMetadata(t, b.PG, columns)
			wantReal, wantNumeric := reflect.TypeFor[float64](), reflect.TypeFor[string]()
			if b.PG {
				wantReal, wantNumeric = reflect.TypeFor[float32](), reflect.TypeFor[any]()
			}
			if columns[3].ScanType() != wantReal || columns[4].ScanType() != reflect.TypeFor[float64]() || columns[5].ScanType() != wantNumeric {
				t.Fatalf("real/float8/numeric ScanType = %v/%v/%v", columns[3].ScanType(), columns[4].ScanType(), columns[5].ScanType())
			}
			for _, column := range columns {
				if nullable, known := column.Nullable(); nullable != !b.PG || known != !b.PG {
					t.Fatalf("%s Nullable=(%t,%t)", column.Name(), nullable, known)
				}
			}
		}
		nearest := fixture.Select("SELECT id,i <-> $1::integer AS distance FROM sg_smoke ORDER BY distance,id LIMIT 4",
			[]string{"id", "distance"}, []string{"INT4", "INT4"}, [][]any{{int64(1), int64(0)}, {int64(2), int64(0)}, {int64(5), int64(1)}, {int64(3), int64(2)}}, 0)
		nearest.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
			columns, err := rows.ColumnTypes()
			if err != nil {
				t.Fatal(err)
			}
			fixture.ScalarAssertDescription(t, columns, nearest.Columns, nearest.Types)
			fixture.ScalarAssertMetadata(t, b.PG, columns, 1)
		}
		check := func() {
			t.Helper()
			both(fixture.Select(`SELECT r.relname,i.indnkeyatts FROM pg_index i JOIN pg_class r ON r.oid=i.indexrelid
 WHERE i.indrelid='sg_smoke'::regclass AND i.indisvalid AND r.relam=783 ORDER BY r.relname`, []string{"relname", "indnkeyatts"}, []string{"NAME", "INT2"}, [][]any{{"sg_smoke_int4", int64(1)}, {"sg_smoke_mixed", int64(7)}}))
			both(values)
			both(nearest)
			both(ginIDs(lookup, []int64{3, 4, 5}, 0))
			fixture.RunStep(t, p.Ctx, held, b.Recorder, ginIDs(lookup, []int64{3, 4, 5}, 0))
			fixture.RunStep(t, p.Ctx, held, b.Recorder, ginIDs(lookup, nil, nil))
			for _, search := range []struct {
				predicate string
				ids       []int64
			}{
				{"s>=1::int2", []int64{3, 5}},
				{"i<0", []int64{4}},
				{"l=9007199254740993", []int64{1}},
				{"r='0'::float4", []int64{1, 2}},
				{"d>1.5::float8", []int64{3}},
				{"n=1.00", []int64{1, 2}},
				{"n>=1.01", []int64{3, 5}},
				{"b<>false", []int64{3, 4}},
				{"i IS NULL", []int64{6}},
			} {
				both(ginIDs("SELECT id FROM sg_smoke WHERE "+search.predicate+" ORDER BY id", search.ids))
			}
			both(conflict)
			both(amCount("SELECT count(*) FROM sg_smoke_exclusion", 2))
		}
		check()
		bad := fixture.ErrorDiagnostic("CREATE INDEX sg_smoke_bad ON sg_smoke USING gist(i gist_int4_ops,b gist_int2_ops)",
			fixture.ControlsReferenceDiagnostic("42804", `operator class "gist_int2_ops" does not accept data type boolean`))
		bad.ErrorStage = "execute"
		both(bad)
		compoundIndexAbsent(run, "sg_smoke", "sg_smoke_bad", 2)
		d := fixture.ControlsReferenceDiagnostic("42883", "operator does not exist: boolean <-> boolean")
		d.Hint, d.Position = compoundOperatorHint, "13"
		missing := fixture.ErrorDiagnostic("SELECT true <-> false", d)
		missing.SelectRows, missing.ErrorStage = true, "execute"
		run(missing)
		missing.Prepared, missing.ErrorStage = true, "prepare"
		run(missing)
		if !b.PG {
			var dump bytes.Buffer
			if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
				t.Fatal(err)
			}
			emitted = dump.Bytes()
			if len(emitted) == 0 {
				t.Fatal("empty native btree_gist smoke Dump")
			}
			if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
				t.Fatal(err)
			}
			if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(emitted)); err != nil {
				t.Fatal(err)
			}
		} else if len(emitted) != 0 {
			run(fixture.Exec("DROP TABLE sg_smoke,sg_smoke_exclusion", 0))
			run(fixture.Exec("DROP EXTENSION btree_gist", 0))
			if _, err := conn.ExecContext(p.Ctx, string(emitted)); err != nil {
				t.Fatalf("PostgreSQL rejected actual btree_gist smoke Dump: %v\n%s", err, emitted)
			}
		}
		// The oracle-only checkpoint exercises the same assertions on its seed.
		check()
		run(fixture.Prepared(fixture.Exec("INSERT INTO sg_smoke(id,i) VALUES(7,$1::integer)", 1, 3)))
		fixture.RunStep(t, p.Ctx, held, b.Recorder, ginIDs(lookup, []int64{3, 4, 5, 7}, 0))
		run(fixture.Exec("UPDATE sg_smoke SET i=0 WHERE id=7", 1))
		fixture.RunStep(t, p.Ctx, held, b.Recorder, ginIDs(lookup, []int64{3, 4, 5}, 0))
	})
}
