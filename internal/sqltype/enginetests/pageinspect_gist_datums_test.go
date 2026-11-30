package enginetests

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
	"testing"
)

func gistUnitHex(t *testing.T, s string) []byte {
	t.Helper()
	p, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return p
}
func gistUnitInclude(t *testing.T, id sqltype.ID, datum []byte) (sqltype.GistPage, sqltype.GistPageItem, sqltype.GistStoredDescriptor) {
	t.Helper()
	types := brinUnitTypes()
	box, err := sqltype.GistIncludeColumn(types[sqltype.Box].Usage())
	if err != nil {
		t.Fatal(err)
	}
	included, err := sqltype.GistIncludeColumn(types[id].Usage())
	if err != nil {
		t.Fatal(err)
	}
	descriptor, err := sqltype.OwnedGistStoredDescriptor([]sqltype.GistStoredColumn{box, included}, 1, "p", "v")
	if err != nil {
		t.Fatal(err)
	}
	tuple := append(gistUnitTuple(t), datum...)
	binary.LittleEndian.PutUint16(tuple[6:], uint16(len(tuple)))
	page, err := sqltype.ReadGistPage(string(gistUnitImage(tuple)))
	if err != nil {
		t.Fatal(err)
	}
	items, err := page.Items(context.Background())
	if err != nil || len(items) != 1 {
		t.Fatal(items, err)
	}
	return page, items[0], descriptor
}
func TestGistPageStoredDatums(t *testing.T) {
	for _, tc := range []struct {
		id        sqltype.ID
		hex, want string
	}{
		{sqltype.Bool, "01", "t"},
		{sqltype.JSONB, "58000000010000400a0000902800000000810100c409", "[1.25]"},
		{sqltype.JSONB, "20000000010000500100008078", `"""x"""`},
		{sqltype.JSONPath, "90000000010000801b00000008000000190000000e0000000100000061001f00000000000000", `"$.""a"".type()"`},
		{sqltype.Int4Range, "44000000400f0000010000000500000004", `"(1,5]"`},
		{sqltype.Int4Multirange, "90000000631100000200000008000000040200000100000005000000080000000a000000", `"{(1,5],[8,10)}"`},
		{sqltype.TSVector, "58000000010000000700000063617400020001c00400", `"'cat':1A,4"`},
		{sqltype.TSQuery, "58000000010000000108010000000000010000006100", "'a':*A"},
	} {
		page, item, d := gistUnitInclude(t, tc.id, gistUnitHex(t, tc.hex))
		text, err := page.Keys(context.Background(), item, d, sqltype.OutputEnvironment{}, nil)
		want := `(p) INCLUDE (v)=("(4,5),(1,2)") INCLUDE (` + tc.want + `)`
		if err != nil || text != want {
			t.Fatal(tc.id, text, want, err)
		}
	}
}
func TestGistPageStructuredUnsafeLayouts(t *testing.T) {
	for _, tc := range []struct {
		id  sqltype.ID
		hex string
	}{
		{sqltype.JSONB, "3000000001000040ff1f0080"}, // string offset beyond allocation
		{sqltype.TSVector, "300000000100000006f0ff01"},
		{sqltype.TSQuery, "5000000001000000010000000000000000f0ff01"},
		{sqltype.JSONPath, "58000000010000801900000000000000fe1f00006100"},
		{sqltype.JSONB, "0b01000050"}, // short allocation contains header only, no entry
	} {
		page, item, d := gistUnitInclude(t, tc.id, gistUnitHex(t, tc.hex))
		_, err := page.Keys(context.Background(), item, d, sqltype.OutputEnvironment{}, nil)
		if err == nil {
			t.Fatal("unsafe structured datum accepted", tc.id, tc.hex)
		}
		var diagnostic *sqlstate.Error
		if errors.As(err, &diagnostic) {
			t.Fatal("unsafe native bytes invented SQLSTATE", diagnostic)
		}
	}
}
func TestGistPageNullBitmapAndAlignment(t *testing.T) {
	types := brinUnitTypes()
	columns := make([]sqltype.GistStoredColumn, 4)
	var err error
	for i, id := range []sqltype.ID{sqltype.Box, sqltype.Text, sqltype.Int4, sqltype.Bool} {
		columns[i], err = sqltype.GistIncludeColumn(types[id].Usage())
		if err != nil {
			t.Fatal(err)
		}
	}
	d, err := sqltype.OwnedGistStoredDescriptor(columns, 1, "p", "t, i, b")
	if err != nil {
		t.Fatal(err)
	}
	tuple := make([]byte, 16)
	copy(tuple, []byte{1, 0, 2, 0, 3, 0, 53, 128})
	tuple[8] = 13
	tuple = append(tuple, gistUnitTuple(t)[8:]...)
	tuple = append(tuple, 249, 255, 255, 255, 1)
	page, err := sqltype.ReadGistPage(string(gistUnitImage(tuple)))
	if err != nil {
		t.Fatal(err)
	}
	items, err := page.Items(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	text, err := page.Keys(context.Background(), items[0], d, sqltype.OutputEnvironment{}, nil)
	if err != nil || text != `(p) INCLUDE (t, i, b)=("(4,5),(1,2)") INCLUDE (null, -7, t)` {
		t.Fatal(text, err)
	}
}
