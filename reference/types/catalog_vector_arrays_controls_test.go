package reference_test

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"stuntgres"
	"stuntgres/reference/fixture"
)

func catalogVectorCompanionControlData() [][]any {
	return [][]any{
		{int64(1), `{"7 8",9}`, `{"7 8",9}`},
		{int64(2), `[-2:-1]={"7 8",9}`, `[-2:-1]={"7 8",9}`},
		{int64(3), `{{"7 8",9},{"",NULL}}`, `{{"7 8",9},{"",NULL}}`},
		{int64(4), `{"",NULL}`, `{"",NULL}`},
		{int64(5), `{}`, `{}`},
		{int64(6), nil, nil},
	}
}

func TestReferenceCatalogVectorsCompanionControls(t *testing.T) {
	catalogVectorScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec("CREATE TABLE public.vector_arrays(id INT,s INT2VECTOR[],o OIDVECTOR[])", 0))
		fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec("CREATE TABLE public.vector_array_empty(s INT2VECTOR[],o OIDVECTOR[])", 0))
		for _, row := range catalogVectorCompanionControlData() {
			value := "NULL"
			if row[1] != nil {
				value = catalogVectorQuote(row[1].(string))
			}
			fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Exec("INSERT INTO public.vector_arrays VALUES ($1,"+value+","+value+")", 1, row[0]))
		}
		catalogVectorCompanionControlCheck(t, p, b, b.DB)
		if !b.PG {
			catalogVectorCompanionNativeControls(t, p, b)
		}
	})
}

func catalogVectorCompanionControlStored(t *testing.T, p *fixture.Pair, b fixture.Backend, executor fixture.Executor) {
	t.Helper()
	for _, s := range []fixture.Step{
		fixture.Select("SELECT id,s,o FROM public.vector_arrays ORDER BY id", []string{"id", "s", "o"}, []string{"INT4", "_INT2VECTOR", "_OIDVECTOR"}, catalogVectorCompanionControlData()),
		fixture.Select("SELECT s,o FROM public.vector_array_empty", []string{"s", "o"}, []string{"_INT2VECTOR", "_OIDVECTOR"}, nil),
	} {
		s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
			columns, err := rows.ColumnTypes()
			if err != nil {
				t.Fatal(err)
			}
			for _, column := range columns {
				if column.DatabaseTypeName() != "_INT2VECTOR" && column.DatabaseTypeName() != "_OIDVECTOR" {
					continue
				}
				if nullable, known := column.Nullable(); nullable != !b.PG || known != !b.PG {
					t.Fatalf("stored %s Nullable=%t/%t", column.Name(), nullable, known)
				}
			}
		}
		catalogVectorCompanionRows(t, p, b, executor, s)
		catalogVectorCompanionRows(t, p, b, executor, fixture.Prepared(s))
	}
}

func catalogVectorCompanionControlCheck(t *testing.T, p *fixture.Pair, b fixture.Backend, executor fixture.Executor) {
	t.Helper()
	catalogVectorCompanionControlStored(t, p, b, executor)
	for _, tc := range []struct{ column, typ, vector string }{{"s", "int2vector[]", "INT2VECTOR"}, {"o", "oidvector[]", "OIDVECTOR"}} {
		v := tc.column
		query := "SELECT id,pg_typeof(" + v + ")::text AS typ," + v + " IS NULL AS is_null,array_ndims(" + v + ") AS rank,array_dims(" + v + ") AS dims"
		for _, dimension := range []string{"1", "2"} {
			query += ",array_lower(" + v + "," + dimension + ") AS lower" + dimension + ",array_upper(" + v + "," + dimension + ") AS upper" + dimension + ",array_length(" + v + "," + dimension + ") AS length" + dimension
		}
		query += ",cardinality(" + v + ") AS count FROM public.vector_arrays ORDER BY id"
		catalogVectorCompanionRows(t, p, b, executor, fixture.Select(query,
			[]string{"id", "typ", "is_null", "rank", "dims", "lower1", "upper1", "length1", "lower2", "upper2", "length2", "count"},
			[]string{"INT4", "TEXT", "BOOL", "INT4", "TEXT", "INT4", "INT4", "INT4", "INT4", "INT4", "INT4", "INT4"},
			[][]any{
				{int64(1), tc.typ, false, int64(1), "[1:2]", int64(1), int64(2), int64(2), nil, nil, nil, int64(2)},
				{int64(2), tc.typ, false, int64(1), "[-2:-1]", int64(-2), int64(-1), int64(2), nil, nil, nil, int64(2)},
				{int64(3), tc.typ, false, int64(2), "[1:2][1:2]", int64(1), int64(2), int64(2), int64(1), int64(2), int64(2), int64(4)},
				{int64(4), tc.typ, false, int64(1), "[1:2]", int64(1), int64(2), int64(2), nil, nil, nil, int64(2)},
				{int64(5), tc.typ, false, nil, nil, nil, nil, nil, nil, nil, nil, int64(0)},
				{int64(6), tc.typ, true, nil, nil, nil, nil, nil, nil, nil, nil, nil},
			}))
		catalogVectorCompanionRows(t, p, b, executor, fixture.Select(
			"SELECT id,"+v+"[1] AS first,"+v+"[2] AS second FROM public.vector_arrays WHERE id IN (1,4,5,6) ORDER BY id",
			[]string{"id", "first", "second"}, []string{"INT4", tc.vector, tc.vector},
			[][]any{{int64(1), "7 8", "9"}, {int64(4), "", nil}, {int64(5), nil, nil}, {int64(6), nil, nil}}))
		catalogVectorCompanionRows(t, p, b, executor, fixture.Select(
			"SELECT "+v+"[-2] AS first,"+v+"[-1] AS second FROM public.vector_arrays WHERE id=2",
			[]string{"first", "second"}, []string{tc.vector, tc.vector}, [][]any{{"7 8", "9"}}))
		catalogVectorCompanionRows(t, p, b, executor, fixture.Select(
			"SELECT "+v+"[1][1] AS first,"+v+"[1][2] AS second,"+v+"[2][1] AS third,"+v+"[2][2] AS fourth FROM public.vector_arrays WHERE id=3",
			[]string{"first", "second", "third", "fourth"}, []string{tc.vector, tc.vector, tc.vector, tc.vector}, [][]any{{"7 8", "9", "", nil}}))
		// The two outer leaves remain vectors with lower-zero inner headers.
		query = "SELECT id"
		for _, leaf := range []struct{ index, alias string }{{"1", "first"}, {"2", "second"}} {
			element := v + "[" + leaf.index + "]"
			query += ",pg_typeof(" + element + ")::text AS " + leaf.alias + "_type," + element + " IS NULL AS " + leaf.alias + "_null,array_ndims(" + element + ") AS " + leaf.alias + "_rank,array_dims(" + element + ") AS " + leaf.alias + "_dims,array_lower(" + element + ",1) AS " + leaf.alias + "_lower,array_upper(" + element + ",1) AS " + leaf.alias + "_upper,array_length(" + element + ",1) AS " + leaf.alias + "_length,cardinality(" + element + ") AS " + leaf.alias + "_count"
		}
		query += " FROM public.vector_arrays WHERE id IN (1,4) ORDER BY id"
		vectorName := strings.ToLower(tc.vector)
		catalogVectorCompanionRows(t, p, b, executor, fixture.Select(query,
			[]string{"id", "first_type", "first_null", "first_rank", "first_dims", "first_lower", "first_upper", "first_length", "first_count", "second_type", "second_null", "second_rank", "second_dims", "second_lower", "second_upper", "second_length", "second_count"},
			[]string{"INT4", "TEXT", "BOOL", "INT4", "TEXT", "INT4", "INT4", "INT4", "INT4", "TEXT", "BOOL", "INT4", "TEXT", "INT4", "INT4", "INT4", "INT4"},
			[][]any{
				{int64(1), vectorName, false, int64(1), "[0:1]", int64(0), int64(1), int64(2), int64(2), vectorName, false, int64(1), "[0:0]", int64(0), int64(0), int64(1), int64(1)},
				{int64(4), vectorName, false, int64(1), "[0:-1]", int64(0), int64(-1), int64(0), int64(0), vectorName, true, nil, nil, nil, nil, nil, nil},
			}))
	}
}

func catalogVectorCompanionNativeControls(t *testing.T, p *fixture.Pair, b fixture.Backend) {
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
		cursor, err := raw.(driver.QueryerContext).QueryContext(p.Ctx, "SELECT id,s,o FROM public.vector_arrays ORDER BY id", nil)
		if err != nil {
			return err
		}
		defer cursor.Close()
		// Keep the original detached metadata alive through all replacements.
		names := cursor.Columns()
		types := []string{"INT4", "_INT2VECTOR", "_OIDVECTOR"}
		check := func() {
			if !reflect.DeepEqual(cursor.Columns(), []string{"id", "s", "o"}) {
				t.Fatal("retained companion column names", cursor.Columns())
			}
			for i, typ := range types {
				if got := cursor.(driver.RowsColumnTypeDatabaseTypeName).ColumnTypeDatabaseTypeName(i); got != typ {
					t.Fatalf("retained type %d=%s want %s", i, got, typ)
				}
				if i == 0 {
					continue
				}
				if got := cursor.(driver.RowsColumnTypeScanType).ColumnTypeScanType(i); got != reflect.TypeFor[string]() {
					t.Fatalf("retained companion ScanType=%v", got)
				}
				if n, known := cursor.(driver.RowsColumnTypeLength).ColumnTypeLength(i); n != 0 || known {
					t.Fatalf("retained companion Length=%d/%t", n, known)
				}
				if precision, scale, known := cursor.(driver.RowsColumnTypePrecisionScale).ColumnTypePrecisionScale(i); precision != 0 || scale != 0 || known {
					t.Fatalf("retained companion DecimalSize=%d/%d/%t", precision, scale, known)
				}
				if nullable, known := cursor.(driver.RowsColumnTypeNullable).ColumnTypeNullable(i); !nullable || !known {
					t.Fatalf("retained companion Nullable=%t/%t", nullable, known)
				}
			}
		}
		check()
		names[1] = "corrupt"
		check()
		if err := stuntgres.Reset(p.Ctx, p.Native); err != nil {
			return err
		}
		check()
		if err := stuntgres.Restore(p.Ctx, p.Native, bytes.NewReader(dump.Bytes())); err != nil {
			return err
		}
		check()
		catalogVectorCompanionControlCheck(t, p, b, b.DB)
		var redump bytes.Buffer
		if err := stuntgres.Dump(p.Ctx, p.Native, &redump); err != nil {
			return err
		}
		if dump.String() != redump.String() {
			t.Fatalf("nondeterministic companion redump\nfirst=%s\nsecond=%s", dump.String(), redump.String())
		}
		if err := stuntgres.Restore(p.Ctx, p.Native, strings.NewReader("CREATE TABLE public.vector_array_replacement(v TEXT); INSERT INTO public.vector_array_replacement VALUES ('new')")); err != nil {
			return err
		}
		check()
		for row, want := range catalogVectorCompanionControlData() {
			values := make([]driver.Value, 3)
			if err := cursor.Next(values); err != nil {
				return err
			}
			for i, value := range values {
				if i > 0 && value != nil {
					if _, ok := value.(string); !ok {
						t.Fatalf("old companion raw row %d column %d=%T", row, i, value)
					}
				}
				if !reflect.DeepEqual(value, want[i]) {
					t.Fatalf("old companion raw row %d column %d=%#v want %#v", row, i, value, want[i])
				}
			}
		}
		if err := cursor.Next(make([]driver.Value, 3)); err != io.EOF {
			t.Fatalf("old companion EOF=%v", err)
		}
		check()
		if err := cursor.Close(); err != nil {
			return err
		}
		check()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Select("SELECT v FROM public.vector_array_replacement", []string{"v"}, []string{"TEXT"}, [][]any{{"new"}}))

	// A separate Driver must remint the complete outer/vector/numeric graph.
	connector, err := stuntgres.NewDriver().OpenConnector("catalog-vector-companion-destination")
	if err != nil {
		t.Fatal(err)
	}
	destination := sql.OpenDB(connector)
	defer destination.Close()
	wrapped, recorder := fixture.RecordedNativePool(t, connector.(*stuntgres.Connector))
	copyBackend := b
	copyBackend.DB, copyBackend.Recorder = wrapped, recorder
	fixture.RunStep(t, p.Ctx, wrapped, recorder, fixture.Exec("CREATE TABLE public.vector_array_spacer(v TEXT)", 0))
	if err := stuntgres.Restore(p.Ctx, destination, bytes.NewReader(dump.Bytes())); err != nil {
		t.Fatal(err)
	}
	catalogVectorCompanionControlCheck(t, p, copyBackend, wrapped)
	preserved := func() {
		catalogVectorCompanionControlStored(t, p, copyBackend, wrapped)
		fixture.RunStep(t, p.Ctx, wrapped, recorder, fixture.Select("SELECT to_regclass('public.vector_array_staged') IS NULL AS absent", []string{"absent"}, []string{"BOOL"}, [][]any{{true}}))
		var current bytes.Buffer
		if err := stuntgres.Dump(p.Ctx, destination, &current); err != nil {
			t.Fatal(err)
		}
		if current.String() != dump.String() {
			t.Fatalf("companion destination schema/data changed\nwant=%s\ngot=%s", dump.String(), current.String())
		}
	}
	preserved()
	for _, tc := range []struct{ typ, input, code, message, detail string }{
		{"int2vector[]", `{"32768"}`, "22003", `value "32768" is out of range for type smallint`, ""},
		{"oidvector[]", `{"4294967296"}`, "22003", `value "4294967296" is out of range for type oid`, ""},
		{"int2vector[]", `{{"7"},{"8","9"}}`, "22P02", `malformed array literal: "{{"7"},{"8","9"}}"`, "Multidimensional arrays must have sub-arrays with matching dimensions."},
		{"oidvector[]", `{{"7"},{"8","9"}}`, "22P02", `malformed array literal: "{{"7"},{"8","9"}}"`, "Multidimensional arrays must have sub-arrays with matching dimensions."},
	} {
		script := "/*é*/ CREATE TABLE public.vector_array_staged(v " + tc.typ + "); INSERT INTO public.vector_array_staged VALUES ('{\"7 8\",9}'); INSERT INTO public.vector_array_staged VALUES (" + catalogVectorQuote(tc.input) + ");"
		err := stuntgres.Restore(p.Ctx, destination, strings.NewReader(script))
		want := fixture.ControlsReferenceDiagnostic(tc.code, tc.message)
		want.Detail = tc.detail
		want.Position = fixture.Position(utf8.RuneCountInString(script[:strings.LastIndex(script, catalogVectorQuote(tc.input))]) + 1)
		fixture.State(t, err, tc.code)
		fixture.AssertDiagnostic(t, err, &want)
		preserved()
	}
	ordinary := func(err, want error) {
		t.Helper()
		var state interface{ SQLState() string }
		if !errors.Is(err, want) || errors.As(err, &state) {
			t.Fatalf("ordinary control error=%v want %v without SQLSTATE", err, want)
		}
	}
	failure := errors.New("companion control I/O failure")
	ordinary(stuntgres.Dump(p.Ctx, destination, fixture.CatalogControlFailingWriter{Err: failure}), failure)
	preserved()
	prefix := "CREATE TABLE public.vector_array_staged(s INT2VECTOR[],o OIDVECTOR[]); INSERT INTO public.vector_array_staged VALUES ('{\"7 8\",9}','{\"\",NULL}');"
	ordinary(stuntgres.Restore(p.Ctx, destination, io.MultiReader(strings.NewReader(prefix), fixture.CatalogControlFailingReader{Err: failure})), failure)
	preserved()
	canceled, cancel := context.WithCancel(p.Ctx)
	defer cancel()
	input := strings.NewReader(prefix)
	ordinary(stuntgres.Restore(canceled, destination, &catalogVectorCancelReader{Reader: input, cancel: cancel}), context.Canceled)
	if input.Len() != 0 || !errors.Is(canceled.Err(), context.Canceled) {
		t.Fatal("Restore did not reach canceled EOF after consuming the complete replacement script")
	}
	preserved()

	if p.Postgres != nil {
		// Replay the actual emitted SQL, not a hand-built equivalent, on the pin.
		tx, err := p.Postgres.BeginTx(p.Ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(p.Ctx, "DROP TABLE IF EXISTS public.vector_arrays; DROP TABLE IF EXISTS public.vector_array_empty"); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(p.Ctx, dump.String()); err != nil {
			t.Fatal(err)
		}
		pg := b
		pg.PG, pg.DB, pg.Recorder = true, p.Postgres, p.PostgresRecord
		catalogVectorCompanionControlCheck(t, p, pg, tx)
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
	}
}
