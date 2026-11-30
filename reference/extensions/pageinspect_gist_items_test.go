package reference_test

import (
	"database/sql"
	"encoding/binary"
	"reflect"
	"stuntgres/reference/fixture"
	"testing"
)

func TestReferencePageinspectGISTItems(t *testing.T) {
	gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		var notices []fixture.Diagnostic
		_, nc, rec := fixture.NoticeReferencePool(t, p, b.PG, &notices)
		c = nc
		b.Recorder = rec
		for _, i := range []int{1, 2} {
			q := gistQuery(i)
			st, err := c.PrepareContext(p.Ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			held := fixture.HeldStatement{Executor: c, Statement: st, SQL: q}
			check := func(page []byte, rows [][]any, deleted bool) {
				s := gistMetadata(gistStep(i, page, rows), b.PG, false)
				for _, mode := range []int{0, 1, 2} {
					notices = nil
					switch mode {
					case 0:
						fixture.RunStep(t, p.Ctx, c, b.Recorder, s)
					case 1:
						fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Prepared(s))
					case 2:
						fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
					}
					var want []fixture.Diagnostic
					if deleted {
						want = []fixture.Diagnostic{{Severity: "NOTICE", SeverityUnlocalized: "NOTICE", Code: "00000", Message: "page is deleted"}}
					}
					if !reflect.DeepEqual(notices, want) {
						t.Fatal("GiST notices", notices, want)
					}
				}
			}
			check(gistImage(1, gistPointTuple()), gistRows(t, i), false)
			check(nil, nil, false)
			check(make([]byte, 8192), nil, false)
			check(gistImage(1), nil, false)
			check(gistImage(3, gistPointTuple()), nil, true)
			rows := gistRows(t, i)
			second := append([]any(nil), rows[0]...)
			second[0] = int64(2)
			second[3] = true
			rows = append(rows, second)
			page := gistImage(1, gistPointTuple(), gistPointTuple())
			word := binary.LittleEndian.Uint32(page[28:])
			binary.LittleEndian.PutUint32(page[28:], word & ^uint32(3<<15) | 3<<15)
			check(page, rows, false)
			// lp_len is ignored, and LP_UNUSED/LP_REDIRECT do not invalidate a pointer.
			for _, flags := range []uint32{0, 1, 2} {
				page := gistImage(1, gistPointTuple())
				word := binary.LittleEndian.Uint32(page[24:])
				binary.LittleEndian.PutUint32(page[24:], word&0x7fff|flags<<15|8<<17)
				check(page, gistRows(t, i), false)
			}
			// Deliberately unconventional but fully in-allocation tuple offset.
			page = gistImage(1)
			copy(page[3001:], gistPointTuple())
			binary.LittleEndian.PutUint16(page[12:], 28)
			binary.LittleEndian.PutUint32(page[24:], 3001|1<<15|40<<17)
			check(page, gistRows(t, i), false)
			tuple := gistPointTuple()
			binary.LittleEndian.PutUint16(tuple, 0)
			binary.LittleEndian.PutUint16(tuple[2:], 1)
			binary.LittleEndian.PutUint16(tuple[4:], 65535)
			rows = gistRows(t, i)
			rows[0][1] = "(1,65535)"
			if i == 1 {
				rows[0][4] = string(append([]byte{0, 0, 1, 0, 255, 255, 40, 0}, gistBox()...))
			}
			check(gistImage(0, tuple), rows, false)
			check(gistImage(1, gistPointTuple()), gistRows(t, i), false)
			if err := st.Close(); err != nil {
				t.Fatal(err)
			}
		}
		// Both SRFs also have a target-list record path, with independently spelled
		// record escaping rather than an assumed table-source-only implementation.
		for _, i := range []int{1, 2} {
			s := gistStep(i, nil, nil)
			s.Query = "SELECT gist_part." + gistMembers[i] + "($1"
			if i == 2 {
				s.Query += ",$2::regclass"
			}
			s.Query += ")"
			s.Columns = []string{gistMembers[i]}
			s.Types = []string{"RECORD"}
			gistBoth(t, p, b, c, s)
		}
	})
}
