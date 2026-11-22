package reference_test

import (
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceCatalogVectorsCompanionShape(t *testing.T) {
	for _, family := range []struct{ typ, raw, leaf, scalar string }{
		{"int2vector[]", "_INT2VECTOR", "INT2VECTOR", "INT2"},
		{"oidvector[]", "_OIDVECTOR", "OIDVECTOR", "OID"},
	} {
		t.Run(family.typ, func(t *testing.T) {
			catalogVectorScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
				cases := []struct {
					name, input string
					outer       []any
					indexes     []string
					leaves      []any
				}{
					{"default", `'{"7 8",9}'`, []any{`{"7 8",9}`, false, int64(1), "[1:2]", int64(1), int64(2), int64(2), nil, nil, nil, int64(2)}, []string{"[1]", "[2]"}, []any{"7 8", "9"}},
					{"negative", `'[-2:-1]={"7 8",9}'`, []any{`[-2:-1]={"7 8",9}`, false, int64(1), "[-2:-1]", int64(-2), int64(-1), int64(2), nil, nil, nil, int64(2)}, []string{"[-2]", "[-1]"}, []any{"7 8", "9"}},
					{"matrix", `'{{"7 8",9},{"",NULL}}'`, []any{`{{"7 8",9},{"",NULL}}`, false, int64(2), "[1:2][1:2]", int64(1), int64(2), int64(2), int64(1), int64(2), int64(2), int64(4)}, []string{"[1][1]", "[1][2]", "[2][1]", "[2][2]"}, []any{"7 8", "9", "", nil}},
					{"empty_vector_and_null", `'{"",NULL}'`, []any{`{"",NULL}`, false, int64(1), "[1:2]", int64(1), int64(2), int64(2), nil, nil, nil, int64(2)}, []string{"[1]", "[2]"}, []any{"", nil}},
					{"empty_outer", `'{}'`, []any{"{}", false, nil, nil, nil, nil, nil, nil, nil, nil, int64(0)}, []string{"[1]"}, []any{nil}},
					{"null_outer", "NULL", []any{nil, true, nil, nil, nil, nil, nil, nil, nil, nil, nil}, []string{"[1]"}, []any{nil}},
				}
				for _, tc := range cases {
					t.Run(tc.name, func(t *testing.T) {
						source := "(SELECT " + tc.input + "::" + family.typ + " AS a) AS source"
						q := "SELECT a,a IS NULL AS z,array_ndims(a) AS n,array_dims(a) AS d,array_lower(a,1) AS l1,array_upper(a,1) AS u1,array_length(a,1) AS c1,array_lower(a,2) AS l2,array_upper(a,2) AS u2,array_length(a,2) AS c2,cardinality(a) AS c FROM " + source
						for _, prepared := range []bool{false, true} {
							s := fixture.Select(q, []string{"a", "z", "n", "d", "l1", "u1", "c1", "l2", "u2", "c2", "c"}, []string{family.raw, "BOOL", "INT4", "TEXT", "INT4", "INT4", "INT4", "INT4", "INT4", "INT4", "INT4"}, [][]any{tc.outer})
							s.Prepared = prepared
							catalogVectorCompanionRows(t, p, b, b.DB, s)
							for i, index := range tc.indexes {
								leaf := tc.leaves[i]
								var header []any
								switch leaf {
								case "7 8":
									header = []any{int64(1), "[0:1]", int64(0), int64(1), int64(2), int64(2), int64(7), int64(8)}
								case "9":
									header = []any{int64(1), "[0:0]", int64(0), int64(0), int64(1), int64(1), int64(9), nil}
								case "":
									header = []any{int64(1), "[0:-1]", int64(0), int64(-1), int64(0), int64(0), nil, nil}
								case nil:
									header = []any{nil, nil, nil, nil, nil, nil, nil, nil}
								}
								leafType := "int2vector"
								if family.leaf == "OIDVECTOR" {
									leafType = "oidvector"
								}
								row := append([]any{leaf, leafType, leaf == nil}, header...)
								q := "SELECT v,pg_typeof(v)::text AS t,v IS NULL AS z,array_ndims(v) AS n,array_dims(v) AS d,array_lower(v,1) AS l,array_upper(v,1) AS u,array_length(v,1) AS c,cardinality(v) AS k,v[0] AS x,v[1] AS y FROM (SELECT a" + index + " AS v FROM " + source + ") AS element"
								s := fixture.Select(q, []string{"v", "t", "z", "n", "d", "l", "u", "c", "k", "x", "y"}, []string{family.leaf, "TEXT", "BOOL", "INT4", "TEXT", "INT4", "INT4", "INT4", "INT4", family.scalar, family.scalar}, [][]any{row})
								s.Prepared = prepared
								catalogVectorCompanionRows(t, p, b, b.DB, s)
							}
						}
					})
				}
			})
		})
	}
}
