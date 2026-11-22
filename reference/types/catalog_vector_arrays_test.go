package reference_test

import (
	"database/sql"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceCatalogVectorsCompanionAdmission(t *testing.T) {
	catalogVectorScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
		run := func(s fixture.Step) { fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, s) }
		run(fixture.Select("SELECT oid::bigint AS id,typname::text AS name,typelem::bigint AS element FROM pg_type WHERE oid IN (1006,1013) ORDER BY oid", []string{"id", "name", "element"}, []string{"INT8", "TEXT", "INT8"}, [][]any{{int64(1006), "_int2vector", int64(22)}, {int64(1013), "_oidvector", int64(30)}}))
		run(fixture.Exec("CREATE TABLE vector_companions(id INT,s INT2VECTOR[],o OIDVECTOR[])", 0))
		run(fixture.Exec(`INSERT INTO vector_companions VALUES(1,'{"7 8",9}','{"7 8",9}'),(2,NULL,NULL)`, 2))
		run(fixture.Exec("INSERT INTO vector_companions VALUES(3,$1,$2)", 1, []byte(`{"",NULL}`), `{"",NULL}`))
		run(fixture.Prepared(fixture.Exec("INSERT INTO vector_companions VALUES(4,$1,$2)", 1, "{}", []byte("{}"))))
		want := [][]any{{int64(1), `{"7 8",9}`, `{"7 8",9}`}, {int64(2), nil, nil}, {int64(3), `{"",NULL}`, `{"",NULL}`}, {int64(4), "{}", "{}"}}
		for _, prepared := range []bool{false, true} {
			for _, tc := range []struct {
				where string
				rows  [][]any
			}{{"", want}, {" WHERE id=2", want[1:2]}, {" WHERE FALSE", nil}} {
				s := fixture.Select("SELECT id,s,o FROM vector_companions"+tc.where+" ORDER BY id", []string{"id", "s", "o"}, []string{"INT4", "_INT2VECTOR", "_OIDVECTOR"}, tc.rows)
				s.Prepared = prepared
				s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
					cols, err := rows.ColumnTypes()
					if err != nil {
						t.Fatal(err)
					}
					for _, c := range cols[1:] {
						nullable, known := c.Nullable()
						if b.PG {
							if known {
								t.Fatal("pq nullability unexpectedly known")
							}
						} else if !known || !nullable {
							t.Fatalf("stored nullable companion: %t/%t", nullable, known)
						}
					}
				}
				catalogVectorCompanionRows(t, p, b, b.DB, s)
			}
			s := fixture.Select("SELECT pg_typeof(s)::text AS st,pg_typeof(o)::text AS ot,pg_typeof(s[1])::text AS se,pg_typeof(o[2])::text AS oe,s[1] AS s,o[2] AS o FROM vector_companions WHERE id=1", []string{"st", "ot", "se", "oe", "s", "o"}, []string{"TEXT", "TEXT", "TEXT", "TEXT", "INT2VECTOR", "OIDVECTOR"}, [][]any{{"int2vector[]", "oidvector[]", "int2vector", "oidvector", "7 8", "9"}})
			s.Prepared = prepared
			catalogVectorCompanionRows(t, p, b, b.DB, s)
			for _, typ := range []struct{ sql, raw string }{{"int2vector[]", "_INT2VECTOR"}, {"oidvector[]", "_OIDVECTOR"}} {
				s = fixture.Select("SELECT $1::"+typ.sql+" AS a", []string{"a"}, []string{typ.raw}, [][]any{{`{"7 8",9}`}}, `{"7 8",9}`)
				s.Prepared = prepared
				catalogVectorCompanionRows(t, p, b, b.DB, s)
			}
		}
	})
}
