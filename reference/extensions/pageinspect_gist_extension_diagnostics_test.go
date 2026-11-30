package reference_test

import (
	"database/sql"
	"reflect"
	"strings"
	"stuntgres/reference/fixture"
	"testing"
)

func TestReferencePageinspectGISTExtensionDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		extension, typ, code, message, detail string
		datum                                 []byte
	}{
		{"intarray", "query_int", "22023", "empty query", "", brinLong(brinLE32(0))},
		{"ltree", "ltxtquery", "42601", "syntax error", "Empty query.", brinLong(brinLE32(0))},
		{"isn", "ean13", "22003", `value "10000000000000" is out of range for EAN13/UPC/ISxN type`, "", brinLE64(10000000000000 << 1)},
	} {
		t.Run(tc.typ, func(t *testing.T) {
			gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
				for _, q := range []string{"CREATE EXTENSION " + tc.extension + " SCHEMA gist_part", "CREATE TABLE gist_include(p point,v gist_part." + tc.typ + ")", "CREATE INDEX gist_include_idx ON gist_include USING gist(p) INCLUDE(v)"} {
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
				}
				align := 4
				if tc.extension == "isn" {
					align = 8
				}
				s := gistError(2, gistImage(1, gistTuple(gistAppend(gistBox(), tc.datum, align, false), nil)), tc.code, tc.message, tc.detail)
				s.Args[1] = "gist_include_idx"
				gistBoth(t, p, b, c, s)
			})
		})
	}
}

func TestReferencePageinspectGISTHstoreWarning(t *testing.T) {
	gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		for _, q := range []string{"CREATE EXTENSION hstore SCHEMA gist_part", "CREATE TABLE gist_include(p point,v gist_part.hstore)", "CREATE INDEX gist_include_idx ON gist_include USING gist(p) INCLUDE(v)"} {
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
		}
		// REL_18_6 hstore_compat.c: old entry empty key +32768-byte value also
		// resembles modern empty key/value with slop. Size>=32768 avoids the small
		// modern fast path. Standard contrib warns once and chooses old format.
		// Independent PGLZ: literal header, literal x, 120 offset1/len273 tags, len7.
		body := []byte{0, 1, 0, 0, 0, 0, 0, 0, 128, 0xe0, 0, 0, 0, 0, 'x'}
		for range 3 {
			body = append(body, 15, 1, 255)
		}
		for range 14 {
			body = append(body, 255)
			for range 8 {
				body = append(body, 15, 1, 255)
			}
		}
		body = append(body, 0x3f)
		for range 5 {
			body = append(body, 15, 1, 255)
		}
		body = append(body, 4, 1)
		datum := brinCompressed(0, body, 32780)
		page := gistImage(1, gistTuple(append(gistBox(), datum...), nil))
		want := `(p) INCLUDE (v)=("(4,5),(1,2)") INCLUDE ("""""=>""` + strings.Repeat("x", 32768) + `""")`
		var notices []fixture.Diagnostic
		_, nc, rec := fixture.NoticeReferencePool(t, p, b.PG, &notices)
		q := gistQuery(2)
		st, err := nc.PrepareContext(p.Ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		held := fixture.HeldStatement{Executor: nc, Statement: st, SQL: q}
		s := gistStep(2, page, [][]any{{int64(1), "(65538,3)", int64(440), false, want}})
		s.Args[1] = "gist_include_idx"
		for _, mode := range []int{0, 1, 2} {
			notices = nil
			switch mode {
			case 0:
				fixture.RunStep(t, p.Ctx, nc, rec, s)
			case 1:
				fixture.RunStep(t, p.Ctx, nc, rec, fixture.Prepared(s))
			case 2:
				fixture.RunStep(t, p.Ctx, held, rec, s)
			}
			expected := []fixture.Diagnostic{{Severity: "WARNING", SeverityUnlocalized: "WARNING", Code: "01000", Message: "ambiguous hstore value resolved as hstore-old"}}
			if !reflect.DeepEqual(notices, expected) {
				t.Fatal("hstore native warning", notices, expected)
			}
		}
	})
}
