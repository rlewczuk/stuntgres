package reference_test

import (
	"database/sql"
	"encoding/binary"
	"stuntgres/reference/fixture"
	"testing"
)

// index_deform_tuple uses the allocated page, not t_info/lp_len as a datum
// boundary. Returned raw bytea alone is sized by IndexTupleSize(t_info).
func TestReferencePageinspectGISTAllocatedTuple(t *testing.T) {
	gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		tuple := gistPointTuple()
		binary.LittleEndian.PutUint16(tuple[6:], 8)
		page := gistImage(1, tuple)
		gistBoth(t, p, b, c, gistStep(1, page, [][]any{{int64(1), "(65538,3)", int64(8), false, string([]byte{1, 0, 2, 0, 3, 0, 8, 0})}}))
		gistBoth(t, p, b, c, gistStep(2, page, [][]any{{int64(1), "(65538,3)", int64(8), false, `(p)=("(4,5),(1,2)")`}}))
		for _, lower := range []uint16{0, 23, 24, 27} {
			empty := gistImage(1)
			binary.LittleEndian.PutUint16(empty[12:], lower)
			for _, i := range []int{1, 2} {
				gistBoth(t, p, b, c, gistStep(i, empty, nil))
			}
		}
	})
}
