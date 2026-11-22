package reference_test

import (
	"reflect"
	"testing"

	"stuntgres/reference/fixture"
)

func TestReferenceCatalogVectorsCompanionFrames(t *testing.T) {
	for _, family := range []struct{ typ, raw string }{{"int2vector[]", "_INT2VECTOR"}, {"oidvector[]", "_OIDVECTOR"}} {
		for _, route := range []string{"direct", "fresh", "held"} {
			t.Run(family.typ+"/"+route, func(t *testing.T) {
				catalogVectorScenario(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend) {
					conn, err := b.DB.Conn(p.Ctx)
					if err != nil {
						t.Fatal(err)
					}
					defer conn.Close()
					fixture.RunStep(t, p.Ctx, conn, b.Recorder, fixture.Exec("CREATE TABLE companion_frames(id INT,a "+family.typ+",b "+family.typ+")", 0))
					insert := "INSERT INTO companion_frames VALUES($1,$2,$2)"
					query := "SELECT $1::" + family.typ + " AS a,$1::" + family.typ + " AS b"
					var write, read fixture.Executor = conn, conn
					if route == "held" {
						ins, err := conn.PrepareContext(p.Ctx, insert)
						if err != nil {
							t.Fatal(err)
						}
						defer ins.Close()
						sel, err := conn.PrepareContext(p.Ctx, query)
						if err != nil {
							t.Fatal(err)
						}
						defer sel.Close()
						write = fixture.HeldStatement{Executor: conn, Statement: ins, SQL: insert}
						read = fixture.HeldStatement{Executor: conn, Statement: sel, SQL: query}
					}
					var typedNil []byte
					frames := []struct{ arg, want any }{
						{[]byte(`{"7 8",9}`), `{"7 8",9}`},
						{`{"",NULL}`, `{"",NULL}`},
						{[]byte("{}"), "{}"},
						{nil, nil}, {typedNil, nil},
						{[]byte(`{"2 3 4",5}`), `{"2 3 4",5}`},
					}
					var stored [][]any
					type savedCell struct{ raw, want any }
					var retained []savedCell
					for i, frame := range frames {
						if i == len(frames)-1 {
							d := fixture.ControlsReferenceDiagnostic("22P02", `malformed array literal: ""`)
							d.Detail = `Array value must start with "{" or dimension information.`
							d.Context = "unnamed portal parameter $1 = ''"
							s := fixture.ErrorDiagnostic(query, d, []byte{})
							s.SelectRows, s.Prepared, s.ErrorStage = true, route == "fresh", "execute"
							fixture.RunStep(t, p.Ctx, read, b.Recorder, s)
						}
						s := fixture.Exec(insert, 1, int64(i+1), frame.arg)
						s.Prepared = route == "fresh"
						fixture.RunStep(t, p.Ctx, write, b.Recorder, s)
						s = fixture.Select(query, []string{"a", "b"}, []string{family.raw, family.raw}, [][]any{{frame.want, frame.want}}, frame.arg)
						s.Prepared = route == "fresh"
						s.CheckRaw = func(t *testing.T, _, _ int, v any) bool {
							retained = append(retained, savedCell{v, frame.want})
							return false // Keep the exact raw-family assertion on both streams.
						}
						catalogVectorCompanionRows(t, p, b, read, s)
						if bytes, ok := frame.arg.([]byte); ok {
							for j := range bytes {
								bytes[j] = 'x'
							}
						}
						stored = append(stored, []any{int64(i + 1), frame.want, frame.want})
						for _, cell := range retained {
							if got := fixture.Normalize(cell.raw); !reflect.DeepEqual(got, cell.want) {
								t.Fatalf("retained raw frame=%#v want %#v", got, cell.want)
							}
						}
						catalogVectorCompanionRows(t, p, b, conn, fixture.Select("SELECT id,a,b FROM companion_frames ORDER BY id", []string{"id", "a", "b"}, []string{"INT4", family.raw, family.raw}, stored))
					}
				})
			})
		}
	}
}
