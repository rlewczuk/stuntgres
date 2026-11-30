package reference_test

import (
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"testing"

	"stuntgres/reference/fixture"
)

// Independent REL_18_6 amd64 layouts from bufpage.h, gist.h, itemid.h and
// itup.h. Descriptor tables remain empty; these bytes never come from rows,
// production encoders, or a physical get_raw_page call.
func gistImage(flags uint16, tuples ...[]byte) []byte {
	p := make([]byte, 8192)
	binary.LittleEndian.PutUint32(p, 0x12345678)
	binary.LittleEndian.PutUint32(p[4:], 0x9abcdef0)
	binary.LittleEndian.PutUint16(p[12:], uint16(24+4*len(tuples)))
	binary.LittleEndian.PutUint16(p[16:], 8176)
	binary.LittleEndian.PutUint16(p[18:], 0x2004)
	binary.LittleEndian.PutUint32(p[8176:], 0x01020304)
	binary.LittleEndian.PutUint32(p[8180:], 0x05060708)
	binary.LittleEndian.PutUint32(p[8184:], 0xffffffff)
	binary.LittleEndian.PutUint16(p[8188:], flags)
	binary.LittleEndian.PutUint16(p[8190:], 0xff81)
	upper := 8176
	for i, tuple := range tuples {
		upper = (upper - len(tuple)) & -8
		copy(p[upper:], tuple)
		binary.LittleEndian.PutUint32(p[24+i*4:], uint32(upper)|1<<15|uint32(len(tuple))<<17)
	}
	binary.LittleEndian.PutUint16(p[14:], uint16(upper))
	return p
}
func gistTuple(data []byte, bitmap []byte) []byte {
	n := 8
	if bitmap != nil {
		n = 16
	}
	p := make([]byte, n)
	binary.LittleEndian.PutUint16(p, 1)
	binary.LittleEndian.PutUint16(p[2:], 2)
	binary.LittleEndian.PutUint16(p[4:], 3)
	info := uint16(n + len(data))
	if bitmap != nil {
		info |= 0x8000
		copy(p[8:], bitmap)
	}
	binary.LittleEndian.PutUint16(p[6:], info)
	return append(p, data...)
}
func gistBox() []byte {
	var p []byte
	for _, v := range []uint64{0x4010000000000000, 0x4014000000000000, 0x3ff0000000000000, 0x4000000000000000} {
		p = append(p, brinLE64(v)...)
	}
	return p
}
func gistPointTuple() []byte { return gistTuple(gistBox(), nil) }

const gistPointHex = "010002000300280000000000000010400000000000001440000000000000f03f0000000000000040"

func gistExpectedTuple(t *testing.T) []byte {
	t.Helper()
	p, err := hex.DecodeString(gistPointHex)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

var gistMembers = []string{"gist_page_opaque_info", "gist_page_items_bytea", "gist_page_items"}
var gistNames = [][]string{{"lsn", "nsn", "rightlink", "flags"}, {"itemoffset", "ctid", "itemlen", "dead", "key_data"}, {"itemoffset", "ctid", "itemlen", "dead", "keys"}}
var gistTypes = [][]string{{"PG_LSN", "PG_LSN", "INT8", "_TEXT"}, {"INT2", "TID", "INT2", "BOOL", "BYTEA"}, {"INT2", "TID", "INT2", "BOOL", "TEXT"}}

func gistQuery(i int) string {
	q := "SELECT * FROM gist_part." + gistMembers[i] + "($1"
	if i == 2 {
		q += ",$2::regclass"
	}
	q += ")"
	if i > 0 {
		q += " ORDER BY itemoffset"
	}
	return q
}
func gistStep(i int, page []byte, rows [][]any) fixture.Step {
	args := []any{page}
	if i == 2 {
		args = append(args, "gist_idx")
	}
	return fixture.Select(gistQuery(i), gistNames[i], gistTypes[i], rows, args...)
}
func gistRows(t *testing.T, i int) [][]any {
	if i == 0 {
		return [][]any{{"12345678/9ABCDEF0", "1020304/5060708", int64(4294967295), "{leaf}"}}
	}
	var v any = `(p)=("(4,5),(1,2)")`
	if i == 1 {
		v = string(gistExpectedTuple(t))
	}
	return [][]any{{int64(1), "(65538,3)", int64(40), false, v}}
}
func gistNullRows(i int) [][]any {
	if i == 0 {
		return [][]any{{nil, nil, nil, nil}}
	}
	return nil
}
func gistBoth(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, s fixture.Step) {
	t.Helper()
	fixture.RunStep(t, p.Ctx, c, b.Recorder, s)
	fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Prepared(s))
}
func gistCase(t *testing.T, body func(*testing.T, *fixture.Pair, fixture.Backend, *sql.Conn)) {
	gistCaseSetup(t, true, body)
}
func gistCaseSetup(t *testing.T, installed bool, body func(*testing.T, *fixture.Pair, fixture.Backend, *sql.Conn)) {
	t.Helper()
	fixture.SchemaReferenceCleanup(t, "gist_part", "gist_moved")
	p := fixture.NewScenario(t)
	for _, b := range p.Backends() {
		t.Run(b.Name, func(t *testing.T) {
			c, err := b.DB.Conn(p.Ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if b.PG {
				clean := func() {
					for _, q := range []string{"ROLLBACK", "RESET SESSION AUTHORIZATION", "DROP EXTENSION IF EXISTS pageinspect CASCADE", "DROP SCHEMA IF EXISTS gist_part CASCADE", "DROP SCHEMA IF EXISTS gist_moved CASCADE"} {
						if _, err := c.ExecContext(p.Ctx, q); err != nil {
							t.Error(q, err)
						}
					}
				}
				clean()
				defer clean()
			}
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("CREATE SCHEMA gist_part", 0))
			if installed {
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("CREATE EXTENSION pageinspect SCHEMA gist_part", 0))
				for _, q := range []string{"CREATE TABLE gist_data(p point)", "CREATE INDEX gist_idx ON gist_data USING gist(p)"} {
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
				}
			}
			body(t, p, b, c)
		})
	}
}
