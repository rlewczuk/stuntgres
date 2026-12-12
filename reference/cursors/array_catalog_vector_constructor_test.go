package reference_test

import (
	"database/sql"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceArrayCatalogVectorConstructors(t *testing.T) {
	arrayExpressionScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		// Independently specified PostgreSQL 18.6 outcomes, not native-derived goldens.
		step := func(q string, names, types []string, want [][]any, args ...any) fixture.Step {
			s := fixture.ArrayReferenceSelect(q, names, types, types, want, b.PG, args...)
			arrayMetadata := s.CheckMetadata
			s.CheckMetadata = func(t *testing.T, rows *sql.Rows) {
				arrayMetadata(t, rows)
				columns, err := rows.ColumnTypes()
				if err != nil {
					t.Fatal(err)
				}
				for i, col := range columns {
					scan := reflect.TypeFor[string]()
					length, lengthKnown := int64(0), false
					switch types[i] {
					case "INT4":
						scan = reflect.TypeFor[int64]()
						if b.PG {
							scan = reflect.TypeFor[int32]()
						}
					case "INT8":
						scan = reflect.TypeFor[int64]()
					case "BOOL":
						scan = reflect.TypeFor[bool]()
					case "TEXT":
						length, lengthKnown = 9223372036854775807, true
					default:
						if b.PG && (strings.HasPrefix(types[i], "_") || types[i] == "INT2VECTOR" || types[i] == "OIDVECTOR") {
							scan = reflect.TypeFor[any]()
						}
					}
					if col.ScanType() != scan {
						t.Fatalf("%s ScanType=%v want %v", names[i], col.ScanType(), scan)
					}
					if n, known := col.Length(); n != length || known != lengthKnown {
						t.Fatalf("%s Length=%d/%t want %d/%t", names[i], n, known, length, lengthKnown)
					}
					if precision, scale, known := col.DecimalSize(); precision != 0 || scale != 0 || known {
						t.Fatalf("%s DecimalSize=%d/%d/%t", names[i], precision, scale, known)
					}
					// These are computed expressions, not declared source columns.
					if nullable, known := col.Nullable(); nullable || known {
						t.Fatalf("%s Nullable=%t/%t want false/false", names[i], nullable, known)
					}
				}
			}
			return s
		}
		shapeNames := []string{"a", "typ", "rank", "dims", "lo", "hi", "len", "count"}
		shapeSQL := "SELECT a,pg_typeof(a)::text AS typ,array_ndims(a) AS rank,array_dims(a) AS dims," +
			"array_lower(a,1) AS lo,array_upper(a,1) AS hi,array_length(a,1) AS len,cardinality(a) AS count"
		for _, v := range []string{"int2vector", "oidvector"} {
			t.Run(v, func(t *testing.T) {
				names := append(append([]string(nil), shapeNames...), "first", "second", "first_type", "second_type", "first_text", "second_text", "first_null", "second_null")
				types := []string{"_" + strings.ToUpper(v), "TEXT", "INT4", "TEXT", "INT4", "INT4", "INT4", "INT4", strings.ToUpper(v), strings.ToUpper(v), "TEXT", "TEXT", "TEXT", "TEXT", "BOOL", "BOOL"}
				projection := shapeSQL + ",a[1] AS first,a[2] AS second,pg_typeof(a[1])::text AS first_type," +
					"pg_typeof(a[2])::text AS second_type,a[1]::text AS first_text,a[2]::text AS second_text," +
					"a[1] IS NULL AS first_null,a[2] IS NULL AS second_null FROM (SELECT %s AS a) AS s"
				type frame struct {
					name, outer   string
					first, second any
					n             int64
					args          []any
				}
				row := func(f frame) []any {
					return []any{f.outer, v + "[]", int64(1), fmt.Sprintf("[1:%d]", f.n), int64(1), f.n, f.n, f.n,
						f.first, f.second, v, v, f.first, f.second, f.first == nil, f.second == nil}
				}
				literals := []struct {
					expr string
					f    frame
				}{
					{"ARRAY['7 8'::%[1]s]", frame{"singleton", `{"7 8"}`, "7 8", nil, 1, nil}},
					{"ARRAY['7 8'::%[1]s,'9 10'::%[1]s]", frame{"equal", `{"7 8","9 10"}`, "7 8", "9 10", 2, nil}},
					{"ARRAY['7 8'::%[1]s,'9'::%[1]s]", frame{"unequal", `{"7 8",9}`, "7 8", "9", 2, nil}},
					{"ARRAY[''::%[1]s]", frame{"empty_vector", `{""}`, "", nil, 1, nil}},
					{"ARRAY[NULL::%[1]s]", frame{"null_vector", `{NULL}`, nil, nil, 1, nil}},
					{"ARRAY['7 8'::%[1]s,NULL::%[1]s]::%[1]s[]", frame{"explicit", `{"7 8",NULL}`, "7 8", nil, 2, nil}},
					{"ARRAY[''::%[1]s,NULL::%[1]s]", frame{"empty_null", `{"",NULL}`, "", nil, 2, nil}},
				}
				for _, tc := range literals {
					t.Run(tc.f.name, func(t *testing.T) {
						q := fmt.Sprintf(projection, fmt.Sprintf(tc.expr, v))
						arrayExpressionBoth(t, p, b, c, step(q, names, types, [][]any{row(tc.f)}))
					})
				}
				single := []frame{
					{"nonempty", `{"7 8"}`, "7 8", nil, 1, []any{"7 8"}},
					{"empty", `{""}`, "", nil, 1, []any{""}},
					{"null", `{NULL}`, nil, nil, 1, []any{nil}},
					{"back", `{9}`, "9", nil, 1, []any{"9"}},
				}
				multiple := []frame{
					{"equal", `{"7 8","9 10"}`, "7 8", "9 10", 2, []any{"7 8", "9 10"}},
					{"unequal", `{"7 8",9}`, "7 8", "9", 2, []any{"7 8", "9"}},
					{"empty_null", `{"",NULL}`, "", nil, 2, []any{"", nil}},
					{"null_empty", `{NULL,""}`, nil, "", 2, []any{nil, ""}},
					{"all_null", `{NULL,NULL}`, nil, nil, 2, []any{nil, nil}},
					{"back_reversed", `{9,"7 8"}`, "9", "7 8", 2, []any{"9", "7 8"}},
				}
				for _, family := range []struct {
					name, expr string
					frames     []frame
				}{
					{"parameter_singleton", "ARRAY[$1::%[1]s]", single},
					{"parameter_inferred", "ARRAY[$1::%[1]s,$2]", multiple},
					{"parameter_explicit", "ARRAY[$1::%[1]s,$2]::%[1]s[]", multiple},
				} {
					t.Run(family.name, func(t *testing.T) {
						q := fmt.Sprintf(projection, fmt.Sprintf(family.expr, v))
						for _, f := range family.frames {
							t.Run(f.name, func(t *testing.T) {
								arrayExpressionBoth(t, p, b, c, step(q, names, types, [][]any{row(f)}, f.args...))
							})
						}
						t.Run("held", func(t *testing.T) {
							stmt, err := c.PrepareContext(p.Ctx, q)
							if err != nil {
								t.Fatal(err)
							}
							defer stmt.Close()
							held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: q}
							for _, f := range family.frames {
								t.Run(f.name, func(t *testing.T) {
									fixture.RunStep(t, p.Ctx, held, b.Recorder, step(q, names, types, [][]any{row(f)}, f.args...))
								})
							}
						})
					})
				}
				t.Run("null_outer", func(t *testing.T) {
					want := [][]any{{nil, v + "[]", nil, nil, nil, nil, nil, nil, nil, nil, v, v, nil, nil, true, true}}
					q := fmt.Sprintf(projection, "NULL::"+v+"[]")
					arrayExpressionBoth(t, p, b, c, step(q, names, types, want))
					q = fmt.Sprintf(projection, "$1::"+v+"[]")
					stmt, err := c.PrepareContext(p.Ctx, q)
					if err != nil {
						t.Fatal(err)
					}
					defer stmt.Close()
					fixture.RunStep(t, p.Ctx, fixture.HeldStatement{Executor: c, Statement: stmt, SQL: q}, b.Recorder, step(q, names, types, want, nil))
				})
				t.Run("zero_rows", func(t *testing.T) {
					q := "SELECT a,a[1] AS first FROM (SELECT ARRAY[$1::" + v + ",NULL::" + v + "] AS a) AS s WHERE FALSE"
					zeroNames, zeroTypes := []string{"a", "first"}, []string{types[0], types[8]}
					for _, arg := range []any{"7 8", nil} {
						arrayExpressionBoth(t, p, b, c, step(q, zeroNames, zeroTypes, nil, arg))
					}
					stmt, err := c.PrepareContext(p.Ctx, q)
					if err != nil {
						t.Fatal(err)
					}
					defer stmt.Close()
					held := fixture.HeldStatement{Executor: c, Statement: stmt, SQL: q}
					for _, arg := range []any{"7 8", nil} {
						fixture.RunStep(t, p.Ctx, held, b.Recorder, step(q, zeroNames, zeroTypes, nil, arg))
					}
				})
			})
		}
		ordinary := []struct {
			name, expr, typ, sqlType string
			want                     []any
			inner                    []any
		}{
			{"scalar_null", "ARRAY[1,NULL,2]", "_INT4", "integer[]", []any{"{1,NULL,2}", "integer[]", int64(1), "[1:3]", int64(1), int64(3), int64(3), int64(3)}, nil},
			{"text_unknown", "ARRAY['x','NULL',NULL]", "_TEXT", "text[]", []any{`{x,"NULL",NULL}`, "text[]", int64(1), "[1:3]", int64(1), int64(3), int64(3), int64(3)}, nil},
			{"nested_common", "ARRAY[ARRAY[1],ARRAY[2::bigint]]", "_INT8", "bigint[]", []any{"{{1},{2}}", "bigint[]", int64(2), "[1:2][1:1]", int64(1), int64(2), int64(2), int64(2)}, []any{int64(1), int64(1), int64(1), int64(1), int64(2)}},
			{"nested_null", "ARRAY[ARRAY[NULL::int],ARRAY[1]]", "_INT4", "integer[]", []any{"{{NULL},{1}}", "integer[]", int64(2), "[1:2][1:1]", int64(1), int64(2), int64(2), int64(2)}, []any{int64(1), int64(1), int64(1), nil, int64(1)}},
			{"typed_empty", "ARRAY[]::integer[]", "_INT4", "integer[]", []any{"{}", "integer[]", nil, nil, nil, nil, nil, int64(0)}, nil},
			{"empty_null_children", "ARRAY[ARRAY[]::int[],NULL::int[]]", "_INT4", "integer[]", []any{"{}", "integer[]", nil, nil, nil, nil, nil, int64(0)}, nil},
			{"all_null_children", "ARRAY[NULL::int[],NULL::int[]]", "_INT4", "integer[]", []any{"{}", "integer[]", nil, nil, nil, nil, nil, int64(0)}, nil},
			{"inner_bounds", "ARRAY['[-2:-1]={7,8}'::integer[],'[-2:-1]={9,10}'::integer[]]", "_INT4", "integer[]", []any{"[1:2][-2:-1]={{7,8},{9,10}}", "integer[]", int64(2), "[1:2][-2:-1]", int64(1), int64(2), int64(2), int64(4)}, []any{int64(-2), int64(-1), int64(2), int64(7), int64(10)}},
		}
		for _, tc := range ordinary {
			t.Run(tc.name, func(t *testing.T) {
				names := append([]string(nil), shapeNames...)
				types := []string{tc.typ, "TEXT", "INT4", "TEXT", "INT4", "INT4", "INT4", "INT4"}
				q, want := shapeSQL, append([]any(nil), tc.want...)
				if tc.inner != nil {
					names = append(names, "inner_lo", "inner_hi", "inner_len", "first", "last")
					leafType := "INT4"
					if tc.sqlType == "bigint[]" {
						leafType = "INT8"
					}
					types = append(types, "INT4", "INT4", "INT4", leafType, leafType)
					q += ",array_lower(a,2) AS inner_lo,array_upper(a,2) AS inner_hi,array_length(a,2) AS inner_len"
					if tc.name == "inner_bounds" {
						q += ",a[1][-2] AS first,a[2][-1] AS last"
					} else {
						q += ",a[1][1] AS first,a[2][1] AS last"
					}
					want = append(want, tc.inner...)
				}
				q += " FROM (SELECT " + tc.expr + " AS a) AS s"
				arrayExpressionBoth(t, p, b, c, step(q, names, types, [][]any{want}))
			})
		}
		for _, tc := range []struct {
			name, query, code, message, position, hint string
			analysis                                   bool
		}{
			{"ragged", "SELECT ARRAY[ARRAY[1],ARRAY[2,3]] FROM public.one", "2202E", "multidimensional arrays must have array expressions with matching dimensions", "", "", false},
			{"null_subarray", "SELECT ARRAY[ARRAY[1],NULL::int[]] FROM public.one", "2202E", "multidimensional arrays must have array expressions with matching dimensions", "", "", false},
			{"empty_subarray", "SELECT ARRAY[ARRAY[1],ARRAY[]::int[]] FROM public.one", "2202E", "multidimensional arrays must have array expressions with matching dimensions", "", "", false},
			{"bounds_mismatch", "SELECT ARRAY['[0:1]={1,2}'::int[],'[1:2]={3,4}'::int[]] FROM public.one", "2202E", "multidimensional arrays must have array expressions with matching dimensions", "", "", false},
			{"incompatible", "SELECT ARRAY[1,TRUE] FROM public.one", "42804", "ARRAY types integer and boolean cannot be matched", "16", "", true},
			{"untyped_empty", "SELECT ARRAY[] FROM public.one", "42P18", "cannot determine type of empty array", "8", "Explicitly cast to the desired type, for example ARRAY[]::integer[].", true},
			{"bad_integer", "SELECT ARRAY[1,'oops'] FROM public.one", "22P02", `invalid input syntax for type integer: "oops"`, "16", "", true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				for _, prepared := range []bool{false, true} {
					want := fixture.ControlsReferenceDiagnostic(tc.code, tc.message)
					want.Position, want.Hint = tc.position, tc.hint
					s := fixture.ErrorDiagnostic(tc.query, want)
					s.SelectRows, s.Prepared, s.ErrorStage = true, prepared, "execute"
					if prepared && tc.analysis {
						s.ErrorStage = "prepare"
					}
					fixture.RunStep(t, p.Ctx, c, b.Recorder, s)
				}
			})
		}
	})
}
