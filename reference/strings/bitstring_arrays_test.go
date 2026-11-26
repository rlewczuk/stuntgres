package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

const (
	bitstringArrayDDL     = `CREATE TABLE public.bitstring_array_values (id integer, b1 bit[], b8 bit(8)[], v varbit[]);`
	bitstringArrayCatalog = `SELECT a.attname::text AS col, t.typname::text AS array_name,
       a.atttypid::bigint AS array_oid, t.typelem::bigint AS element_oid,
       a.atttypmod AS typmod, e.typarray::bigint AS reverse_oid
FROM pg_catalog.pg_attribute AS a
JOIN pg_catalog.pg_type AS t ON t.oid = a.atttypid
JOIN pg_catalog.pg_type AS e ON e.oid = t.typelem
WHERE a.attrelid = 'public.bitstring_array_values'::regclass::oid
  AND a.attnum IN (2, 3, 4) AND NOT a.attisdropped
ORDER BY a.attnum;`
	bitstringArraySelect = `SELECT b1, b8, v FROM public.bitstring_array_values`
)

func TestReferenceBitstringArrays(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			conn, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := conn.Close(); err != nil {
					t.Errorf("connection close: %v", err)
				}
			})
			run := func(executor fixture.Executor, s fixture.Step) {
				t.Helper()
				fixture.RunStep(t, p.Ctx, executor, b.Recorder, s)
			}
			hold := func(query string) fixture.HeldStatement {
				t.Helper()
				stmt, err := conn.PrepareContext(p.Ctx, query)
				if err != nil {
					t.Fatalf("prepare %q: %v", query, err)
				}
				t.Cleanup(func() {
					if err := stmt.Close(); err != nil {
						t.Errorf("close statement %q: %v", query, err)
					}
				})
				return fixture.HeldStatement{Executor: conn, Statement: stmt, SQL: query}
			}

			run(conn, fixture.Exec(bitstringArrayDDL, 0))
			run(conn, fixture.Select(bitstringArrayCatalog,
				[]string{"col", "array_name", "array_oid", "element_oid", "typmod", "reverse_oid"},
				[]string{"TEXT", "TEXT", "INT8", "INT8", "INT4", "INT8"}, [][]any{
					{"b1", "_bit", int64(1561), int64(1560), int64(1), int64(1561)},
					{"b8", "_bit", int64(1561), int64(1560), int64(8), int64(1561)},
					{"v", "_varbit", int64(1563), int64(1562), int64(-1), int64(1563)},
				}))

			const empty = bitstringArraySelect + " LIMIT 0"
			emptyRows := bitstringArrayRows(b.PG, empty,
				[]string{"b1", "b8", "v"}, []string{"_BIT", "_BIT", "_VARBIT"}, nil)
			run(conn, emptyRows)
			run(hold(empty), emptyRows)

			const insertInto = "INSERT INTO public.bitstring_array_values(id,b1,b8,v) VALUES "
			const insert = insertInto + "($1,$2,$3,$4)"
			run(conn, fixture.Exec(insertInto+"(1, '{0,1,NULL}', '{00000001,11110000,NULL}', '{1,0010,NULL}')", 1))
			run(conn, fixture.Exec(insert, 1, 2, "{1,0}", "{10100101,01010101}", "{0,111,00010}"))
			insertStmt := hold(insert)
			run(insertStmt, fixture.Exec(insert, 1, 3, nil, nil, nil))
			run(insertStmt, fixture.Exec(insert, 1, 4, "{NULL}", "{NULL}", "{NULL}"))
			run(insertStmt, fixture.Exec(insert, 1, 5, "{}", "{}", "{}"))

			const stored = "SELECT id, b1, b8, v FROM public.bitstring_array_values"
			names := []string{"id", "b1", "b8", "v"}
			types := []string{"INT4", "_BIT", "_BIT", "_VARBIT"}
			want := [][]any{
				{int64(1), "{0,1,NULL}", "{00000001,11110000,NULL}", "{1,0010,NULL}"},
				{int64(2), "{1,0}", "{10100101,01010101}", "{0,111,00010}"},
				{int64(3), nil, nil, nil},
				{int64(4), "{NULL}", "{NULL}", "{NULL}"},
				{int64(5), "{}", "{}", "{}"},
			}
			run(conn, bitstringArrayRows(b.PG, stored+" ORDER BY id", names, types, want))
			const filtered = stored + " WHERE id >= $1 ORDER BY id"
			run(hold(filtered), bitstringArrayRows(b.PG, filtered, names, types, want, 1))
		})
	}
}

func bitstringArrayRows(postgres bool, query string, names, types []string, rows [][]any, args ...any) fixture.Step {
	s := fixture.ArrayReferenceSelect(query, names, types, types, rows, postgres, args...)
	s.CheckRaw = func(t *testing.T, col, row int, value any) bool {
		t.Helper()
		if types[col] != "_BIT" && types[col] != "_VARBIT" {
			return false
		}
		if value == nil {
			return true // The row goldens require SQL NULL in exactly the expected cells.
		}
		if postgres {
			if bytes, ok := value.([]byte); !ok || bytes == nil {
				t.Fatalf("row %d column %q: got %T (%#v), want nonnil []byte", row, names[col], value, value)
			}
		} else if _, ok := value.(string); !ok {
			t.Fatalf("row %d column %q: got %T (%#v), want string", row, names[col], value, value)
		}
		return true
	}
	return s
}
