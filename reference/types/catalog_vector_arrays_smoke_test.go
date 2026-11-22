package reference_test

import (
	"bytes"
	"database/sql/driver"
	"io"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func TestReferenceCatalogVectorsCompanionFeatureSmoke(t *testing.T) {
	catalogVectorScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }
		run(fixture.Exec("CREATE TABLE companion_smoke(id INT,s INT2VECTOR[],o OIDVECTOR[])", 0))
		run(fixture.Exec(`INSERT INTO companion_smoke VALUES(1,'{"7 8",9}','{"7 8",9}')`, 1))
		q := "INSERT INTO companion_smoke VALUES($1,$2,$3)"
		stmt, err := b.DB.PrepareContext(p.Ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		func() {
			defer stmt.Close()
			held := fixture.HeldStatement{Executor: b.DB, Statement: stmt, SQL: q}
			left, right := []byte(`{"",NULL}`), []byte(`[-2:-1]={"7 8",9}`)
			fixture.RunStep(t, p.Ctx, held, b.Recorder, fixture.Exec(q, 1, int64(2), left, right))
			for i := range left {
				left[i] = 'x'
			}
			for i := range right {
				right[i] = 'x'
			}
			fixture.RunStep(t, p.Ctx, held, b.Recorder, fixture.Exec(q, 1, int64(3), []byte(`{{"7 8",9},{"",NULL}}`), []byte("{}")))
			want := [][]any{
				{int64(1), `{"7 8",9}`, `{"7 8",9}`},
				{int64(2), `{"",NULL}`, `[-2:-1]={"7 8",9}`},
				{int64(3), `{{"7 8",9},{"",NULL}}`, "{}"},
			}
			check := func() {
				catalogVectorCompanionRows(t, p, b, b.DB, fixture.Select("SELECT id,s,o FROM companion_smoke ORDER BY id", []string{"id", "s", "o"}, []string{"INT4", "_INT2VECTOR", "_OIDVECTOR"}, want))
			}
			check()
			bad := `{"32768"}`
			invalid := "INSERT INTO companion_smoke VALUES(10,'{7}','{7}'),(11," + catalogVectorQuote(bad) + ",'{8}')"
			d := catalogVectorDiagnostic("22003", "smallint", "32768")
			d.Position = fixture.Position(utf8.RuneCountInString(invalid[:strings.LastIndex(invalid, catalogVectorQuote(bad))]) + 1)
			s := fixture.ErrorDiagnostic(invalid, d)
			s.ErrorStage = "execute"
			run(s)
			check()
			fixture.RunStep(t, p.Ctx, held, b.Recorder, fixture.Exec(q, 1, int64(4), nil, []byte(`{"2 3 4",5}`)))
			want = append(want, []any{int64(4), nil, `{"2 3 4",5}`})
			check()
			catalogVectorCompanionRows(t, p, b, b.DB, fixture.Select("SELECT s[1] AS empty,s[2] AS missing,s[1] IS NULL AS ez,s[2] IS NULL AS nz,array_dims(s[1]) AS inner,cardinality(s[1]) AS c,array_dims(o) AS outer,array_lower(o,1) AS l,o[-2] AS first FROM companion_smoke WHERE id=2", []string{"empty", "missing", "ez", "nz", "inner", "c", "outer", "l", "first"}, []string{"INT2VECTOR", "INT2VECTOR", "BOOL", "BOOL", "TEXT", "INT4", "TEXT", "INT4", "OIDVECTOR"}, [][]any{{"", nil, false, true, "[0:-1]", int64(0), "[-2:-1]", int64(-2), "7 8"}}))
			catalogVectorCompanionRows(t, p, b, b.DB, fixture.Select("SELECT array_ndims(s) AS n,array_dims(s) AS d,cardinality(s) AS c,s[2][1] AS empty,s[2][2] AS missing,array_ndims(o) AS onum,cardinality(o) AS oc,o IS NULL AS oz FROM companion_smoke WHERE id=3", []string{"n", "d", "c", "empty", "missing", "onum", "oc", "oz"}, []string{"INT4", "TEXT", "INT4", "INT2VECTOR", "INT2VECTOR", "INT4", "INT4", "BOOL"}, [][]any{{int64(2), "[1:2][1:2]", int64(4), "", nil, nil, int64(0), false}}))
			catalogVectorCompanionRows(t, p, b, b.DB, fixture.Select("SELECT s IS NULL AS z,array_ndims(s) AS n,cardinality(s) AS c FROM companion_smoke WHERE id=4", []string{"z", "n", "c"}, []string{"BOOL", "INT4", "INT4"}, [][]any{{true, nil, nil}}))
			if !b.PG {
				catalogVectorCompanionSmokeRoundtrip(t, p, b, want)
			}
		}()
	})
}

func catalogVectorCompanionSmokeRoundtrip(t *testing.T, p *fixture.Pair, b fixture.Backend, want [][]any) {
	t.Helper()
	var dump bytes.Buffer
	if err := stuntgres.Dump(p.Ctx, p.Native, &dump); err != nil {
		t.Fatal(err)
	}
	conn, err := p.Native.Conn(p.Ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	err = conn.Raw(func(raw any) error {
		cursor, err := raw.(driver.QueryerContext).QueryContext(p.Ctx, "SELECT id,s,o FROM companion_smoke ORDER BY id", nil)
		if err != nil {
			return err
		}
		defer cursor.Close()
		metadata := func() {
			names := cursor.Columns()
			if !reflect.DeepEqual(names, []string{"id", "s", "o"}) {
				t.Fatal("retained names", names)
			}
			names[1] = "corrupt"
			if cursor.Columns()[1] != "s" {
				t.Fatal("Columns aliases retained schema")
			}
			for i, typ := range []string{"_INT2VECTOR", "_OIDVECTOR"} {
				if got := cursor.(driver.RowsColumnTypeDatabaseTypeName).ColumnTypeDatabaseTypeName(i + 1); got != typ {
					t.Fatalf("retained type=%s want %s", got, typ)
				}
				if got := cursor.(driver.RowsColumnTypeScanType).ColumnTypeScanType(i + 1); got != reflect.TypeFor[string]() {
					t.Fatal("retained ScanType", got)
				}
			}
		}
		metadata()
		if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
			return err
		}
		if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(dump.Bytes())); err != nil {
			return err
		}
		metadata()
		catalogVectorCompanionRows(t, p, b, b.DB, fixture.Select("SELECT id,s,o FROM companion_smoke ORDER BY id", []string{"id", "s", "o"}, []string{"INT4", "_INT2VECTOR", "_OIDVECTOR"}, want))
		for _, row := range want {
			values := make([]driver.Value, 3)
			if err := cursor.Next(values); err != nil {
				return err
			}
			for i, typ := range []string{"INT4", "_INT2VECTOR", "_OIDVECTOR"} {
				fixture.AssertRawValue(t, false, typ, values[i])
				if !reflect.DeepEqual(values[i], row[i]) {
					t.Fatalf("retained raw=%#v want %#v", values[i], row[i])
				}
			}
		}
		if err := cursor.Next(make([]driver.Value, 3)); err != io.EOF {
			t.Fatalf("retained EOF=%v", err)
		}
		metadata()
		if err := cursor.Close(); err != nil {
			return err
		}
		metadata()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
