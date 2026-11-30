package reference_test

import (
	"database/sql"
	"encoding/binary"
	"stuntgres/reference/fixture"
	"testing"
)

func TestReferencePageinspectGISTOpaque(t *testing.T) {
	gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		q := gistQuery(0)
		st, err := c.PrepareContext(p.Ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		held := fixture.HeldStatement{Executor: c, Statement: st, SQL: q}
		check := func(page []byte, rows [][]any) {
			s := gistMetadata(gistStep(0, page, rows), b.PG, false)
			gistBoth(t, p, b, c, s)
			fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
		}
		for _, tc := range []struct {
			flags uint16
			want  string
		}{{0, "{}"}, {1, "{leaf}"}, {2, "{deleted}"}, {4, "{tuples_deleted}"}, {8, "{follow_right}"}, {16, "{has_garbage}"}, {0x8121, "{leaf,8120}"}, {0xffff, "{leaf,deleted,tuples_deleted,follow_right,has_garbage,ffe0}"}} {
			check(gistImage(tc.flags), [][]any{{"12345678/9ABCDEF0", "1020304/5060708", int64(4294967295), tc.want}})
		}
		check(nil, gistNullRows(0))
		check(make([]byte, 8192), gistNullRows(0))
		page := gistImage(0xffff)
		binary.LittleEndian.PutUint16(page[14:], 0)
		binary.LittleEndian.PutUint16(page[16:], 0xffff)
		binary.LittleEndian.PutUint16(page[8190:], 0)
		check(page, gistNullRows(0))
		page = gistImage(1)
		page[18] = 0xff
		check(page, gistRows(t, 0)) // no layout-version check in verify_gist_page
		page = gistImage(0)
		for _, off := range []int{0, 4, 8176, 8180, 8184} {
			binary.LittleEndian.PutUint32(page[off:], 0)
		}
		check(page, [][]any{{"0/0", "0/0", int64(0), "{}"}})
		check(gistImage(1), gistRows(t, 0))
	})
}
