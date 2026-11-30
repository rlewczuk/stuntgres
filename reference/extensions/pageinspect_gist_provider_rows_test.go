package reference_test

import (
	"database/sql"
	"fmt"
	"stuntgres/reference/fixture"
	"testing"
)

func TestReferencePageinspectGISTTablefuncInclude(t *testing.T) {
	for _, tc := range []struct {
		n    int
		want string
	}{{2, `"(row,"""",)"`}, {3, `"(row,"""",,last)"`}, {4, `"(row,"""",,last,x)"`}} {
		t.Run(fmt.Sprint(tc.n), func(t *testing.T) {
			gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
				name := fmt.Sprintf("gist_part.tablefunc_crosstab_%d", tc.n)
				for _, q := range []string{"CREATE EXTENSION tablefunc SCHEMA gist_part", "CREATE TABLE gist_include(p point,v " + name + ")", "CREATE INDEX gist_include_idx ON gist_include USING gist(p) INCLUDE(v)"} {
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
				}
				body := append(brinShort([]byte("row")), brinShort(nil)...)
				bitmap := byte(3)
				if tc.n >= 3 {
					body = append(body, brinShort([]byte("last"))...)
					bitmap |= 8
				}
				if tc.n == 4 {
					body = append(body, brinShort([]byte("x"))...)
					bitmap |= 16
				}
				row := gistCompositeNative(gistTypeOID(t, p, c, name), uint16(tc.n+1), []byte{bitmap}, body)
				data := gistAppend(gistBox(), row, 8, false)
				gistTyped(t, p, b, c, gistImage(1, gistTuple(data, nil)), "gist_include_idx", `(p) INCLUDE (v)=("(4,5),(1,2)") INCLUDE (`+tc.want+`)`)
			})
		})
	}
}
func TestReferencePageinspectGISTCLocaleQuoting(t *testing.T) {
	gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		for _, q := range []string{"CREATE TABLE gist_include(p point,v text)", "CREATE INDEX gist_include_idx ON gist_include USING gist(p) INCLUDE(v)"} {
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
		}
		for _, tc := range []struct{ text, want string }{{"a\u00a0b", "a\u00a0b"}, {"a\tb", "\"a\tb\""}, {"a\vb", "\"a\vb\""}} {
			gistTyped(t, p, b, c, gistImage(1, gistTuple(append(gistBox(), brinLong([]byte(tc.text))...), nil)), "gist_include_idx", `(p) INCLUDE (v)=("(4,5),(1,2)") INCLUDE (`+tc.want+`)`)
		}
	})
}
