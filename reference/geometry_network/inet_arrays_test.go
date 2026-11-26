package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

const (
	inetArraysDDL     = `CREATE TABLE public.inet_array_values (id integer, hosts inet[], networks cidr[])`
	inetArraysEmpty   = `SELECT hosts, networks FROM public.inet_array_values LIMIT 0`
	inetArraysCatalog = `SELECT a.attname::text AS col, t.typname::text AS array_name,
       a.atttypid::bigint AS array_oid, t.typelem::bigint AS element_oid,
       a.atttypmod AS typmod, e.typarray::bigint AS reverse_oid
FROM pg_catalog.pg_attribute AS a
JOIN pg_catalog.pg_type AS t ON t.oid = a.atttypid
JOIN pg_catalog.pg_type AS e ON e.oid = t.typelem
WHERE a.attrelid = 'public.inet_array_values'::regclass::oid
  AND a.attnum IN (2, 3) AND NOT a.attisdropped
ORDER BY a.attnum`
)

func TestReferenceINETCompanionArraysStorage(t *testing.T) {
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

			run(fixture.Exec(inetArraysDDL, 0))
			run(fixture.Select(inetArraysCatalog,
				[]string{"col", "array_name", "array_oid", "element_oid", "typmod", "reverse_oid"},
				[]string{"TEXT", "TEXT", "INT8", "INT8", "INT4", "INT8"}, [][]any{
					{"hosts", "_inet", int64(1041), int64(869), int64(-1), int64(1041)},
					{"networks", "_cidr", int64(651), int64(650), int64(-1), int64(651)},
				}))

			const insert = `INSERT INTO public.inet_array_values (id, hosts, networks) VALUES ($1, $2, $3)`
			run(fixture.Exec(`INSERT INTO public.inet_array_values (id, hosts, networks)
VALUES (1, '{192.0.2.129/25,NULL,2001:DB8::1/64}', '{192.0.2.128/25,NULL,2001:DB8::/64}')`, 1))
			run(fixture.Exec(insert, 1, 2, "{203.0.113.7/32}", "{203.0.113.7/32}"))
			run(fixture.Prepared(fixture.Exec(insert, 1, 3, "{198.51.100.9/24,NULL,::1/128}", "{10,NULL,::1/128}")))
			run(fixture.Prepared(fixture.Exec(insert, 1, 4, "{}", "{}")))
			run(fixture.Prepared(fixture.Exec(insert, 1, 5, nil, nil)))
			stored := fixture.ArrayReferenceSelect(`SELECT id, hosts, networks FROM public.inet_array_values ORDER BY id`,
				[]string{"id", "hosts", "networks"}, []string{"INT4", "_INET", "_CIDR"}, []string{"INT4", "_INET", "_CIDR"}, [][]any{
					{int64(1), "{192.0.2.129/25,NULL,2001:db8::1/64}", "{192.0.2.128/25,NULL,2001:db8::/64}"},
					{int64(2), "{203.0.113.7}", "{203.0.113.7/32}"},
					{int64(3), "{198.51.100.9/24,NULL,::1}", "{10.0.0.0/8,NULL,::1/128}"},
					{int64(4), "{}", "{}"},
					{int64(5), nil, nil},
				}, b.PG)
			stored.CheckRaw = func(t *testing.T, column, row int, value any) bool {
				t.Helper()
				if column == 0 {
					return false
				}
				if value == nil {
					return true
				}
				if b.PG {
					if raw, ok := value.([]byte); !ok || raw == nil {
						t.Fatalf("row %d column %d: got %T (%#v), want nonnil []byte", row, column, value, value)
					}
				} else if _, ok := value.(string); !ok {
					t.Fatalf("row %d column %d: got %T (%#v), want string", row, column, value, value)
				}
				return true
			}
			run(stored)
			run(fixture.Prepared(stored))
		})
	}
}
