package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceQueryArrayCastColumnNames(t *testing.T) {
	p := fixture.NewScenario(t)
	for _, backend := range p.Backends() {
		t.Run(backend.Name, func(t *testing.T) {
			for _, route := range []string{"direct", "prepared"} {
				t.Run(route, func(t *testing.T) {
					for _, tc := range []struct {
						query string
						label string
					}{
						{"SELECT '{1}'::int4[]", "int4"},
						{"SELECT '{1}'::int[]", "int4"},
						{"SELECT cast('{1}' as int4[])", "int4"},
						{"SELECT '{1}'::integer array", "int4"},
						{"SELECT '{1}'::pg_catalog.int4[]", "int4"},
						{"SELECT '{1}'::int4[][]", "int4"},
						{"SELECT null::int4[]", "int4"},
						{"SELECT '{a}'::text[]", "text"},
						{"SELECT '{a}'::varchar(10)[]", "varchar"},
						{"SELECT '{a}'::char(5)[]", "bpchar"},
						{"SELECT '{1.5}'::numeric(10,2)[]", "numeric"},
						{"SELECT '{}'::timestamptz[]", "timestamptz"},
						{"SELECT '{t}'::bool[]", "bool"},
						{"SELECT array[1]::int8[]", "array"},
						{"SELECT '{1}'::_int4", "_int4"},
						{"SELECT '1'::int4", "int4"},
						{"SELECT 'a'::char(5)", "bpchar"},
						{"SELECT array[1,2]", "array"},
						{"SELECT ('{1}'::int4[])[1]", "int4"},
						{"SELECT '{1}'::int4[] || 2", "?column?"},
					} {
						t.Run(tc.query, func(t *testing.T) {
							var rows *sql.Rows
							var err error
							if route == "prepared" {
								stmt, err := backend.DB.PrepareContext(p.Ctx, tc.query)
								if err != nil {
									t.Fatalf("prepare: %v", err)
								}
								defer func() {
									if err := stmt.Close(); err != nil {
										t.Errorf("close statement: %v", err)
									}
								}()
								rows, err = stmt.QueryContext(p.Ctx)
								if err != nil {
									t.Fatalf("prepared query: %v", err)
								}
							} else {
								rows, err = backend.DB.QueryContext(p.Ctx, tc.query)
								if err != nil {
									t.Fatalf("direct query: %v", err)
								}
							}
							defer func() {
								if err := rows.Close(); err != nil {
									t.Errorf("close rows: %v", err)
								}
							}()
							names, err := rows.Columns()
							if err != nil {
								t.Fatalf("columns: %v", err)
							}
							if len(names) != 1 || names[0] != tc.label {
								t.Errorf("columns = %q, want [%q]", names, tc.label)
							}
							for rows.Next() {
							}
							if err := rows.Err(); err != nil {
								t.Fatalf("rows: %v", err)
							}
						})
					}
				})
			}
		})
	}
}
