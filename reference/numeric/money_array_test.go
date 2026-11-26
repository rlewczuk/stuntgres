package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

const (
	moneyArrayDDL     = `CREATE TABLE public.money_array_values (id integer, v money[])`
	moneyArrayEmpty   = `SELECT v FROM public.money_array_values LIMIT 0`
	moneyArrayCatalog = `SELECT a.attname::text AS col, t.typname::text AS array_name,
       a.atttypid::bigint AS array_oid, t.typelem::bigint AS element_oid,
       a.atttypmod AS typmod, e.typarray::bigint AS reverse_oid
FROM pg_catalog.pg_attribute AS a
JOIN pg_catalog.pg_type AS t ON t.oid = a.atttypid
JOIN pg_catalog.pg_type AS e ON e.oid = t.typelem
WHERE a.attrelid = 'public.money_array_values'::regclass::oid
  AND a.attnum = 2 AND NOT a.attisdropped`
)

func TestReferenceMoneyArrayStorage(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			conn, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			run := func(s fixture.Step) {
				t.Helper()
				fixture.RunStep(t, p.Ctx, conn, b.Recorder, s)
			}

			run(fixture.Exec("SET lc_monetary TO 'C'", 0))
			run(fixture.Exec(moneyArrayDDL, 0))
			run(fixture.Select(moneyArrayCatalog,
				[]string{"col", "array_name", "array_oid", "element_oid", "typmod", "reverse_oid"},
				[]string{"TEXT", "TEXT", "INT8", "INT8", "INT4", "INT8"},
				[][]any{{"v", "_money", int64(791), int64(790), int64(-1), int64(791)}}))

			empty := fixture.Select(moneyArrayEmpty, []string{"v"}, []string{"_MONEY"}, nil)
			run(empty)
			run(fixture.Prepared(empty))

			const insert = `INSERT INTO public.money_array_values (id, v) VALUES ($1, $2)`
			run(fixture.Exec(`INSERT INTO public.money_array_values (id, v) VALUES (1, '{12.34,NULL,"1,234.50"}')`, 1))
			run(fixture.Exec(insert, 1, 2, "{5.25}"))
			run(fixture.Prepared(fixture.Exec(insert, 1, 3, "{6.75,NULL}")))
			run(fixture.Prepared(fixture.Exec(insert, 1, 4, "{}")))
			run(fixture.Prepared(fixture.Exec(insert, 1, 5, nil)))

			stored := fixture.Select(`SELECT id, v FROM public.money_array_values ORDER BY id`,
				[]string{"id", "v"}, []string{"INT4", "_MONEY"}, [][]any{
					{int64(1), `{$12.34,NULL,"$1,234.50"}`},
					{int64(2), "{$5.25}"},
					{int64(3), "{$6.75,NULL}"},
					{int64(4), "{}"},
					{int64(5), nil},
				})
			stored.CheckRaw = func(t *testing.T, column, row int, value any) bool {
				t.Helper()
				if column != 1 {
					return false
				}
				if value == nil {
					return true
				}
				if b.PG {
					if raw, ok := value.([]byte); !ok || raw == nil {
						t.Fatalf("row %d money[] value = %T (%#v), want non-nil []byte", row, value, value)
					}
				} else if _, ok := value.(string); !ok {
					t.Fatalf("row %d money[] value = %T (%#v), want string", row, value, value)
				}
				return true
			}
			run(stored)
			run(fixture.Prepared(stored))
		})
	}
}
