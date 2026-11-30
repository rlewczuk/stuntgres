package enginetests

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"reflect"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
	"testing"
)

func gistUnitImage(tuple []byte) []byte {
	p := make([]byte, 8192)
	binary.LittleEndian.PutUint32(p, 0x12345678)
	binary.LittleEndian.PutUint32(p[4:], 0x9abcdef0)
	binary.LittleEndian.PutUint16(p[12:], 24)
	binary.LittleEndian.PutUint16(p[14:], 8176)
	binary.LittleEndian.PutUint16(p[16:], 8176)
	binary.LittleEndian.PutUint16(p[18:], 0x2004)
	binary.LittleEndian.PutUint32(p[8176:], 0x01020304)
	binary.LittleEndian.PutUint32(p[8180:], 0x05060708)
	binary.LittleEndian.PutUint32(p[8184:], 0xffffffff)
	binary.LittleEndian.PutUint16(p[8188:], 1)
	binary.LittleEndian.PutUint16(p[8190:], 0xff81)
	if tuple != nil {
		offset := 8000
		if len(tuple) > 8176-offset {
			offset = (8176 - len(tuple)) & -8
		}
		copy(p[offset:], tuple)
		binary.LittleEndian.PutUint16(p[12:], 28)
		binary.LittleEndian.PutUint16(p[14:], uint16(offset))
		binary.LittleEndian.PutUint32(p[24:], uint32(offset)|3<<15|8<<17)
	}
	return p
}
func gistUnitTuple(t *testing.T) []byte {
	t.Helper()
	raw, err := hex.DecodeString("010002000300280000000000000010400000000000001440000000000000f03f0000000000000040")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
func TestGistPageHeadersAndItems(t *testing.T) {
	raw := gistUnitImage(gistUnitTuple(t))
	binary.LittleEndian.PutUint16(raw[8188:], 0xffff)
	page, err := sqltype.ReadGistPage(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	lsn, nsn, right, flags := page.Opaque()
	if lsn != 0x123456789abcdef0 || nsn != 0x0102030405060708 || right != 0xffffffff || !reflect.DeepEqual(flags, []string{"leaf", "deleted", "tuples_deleted", "follow_right", "has_garbage", "ffe0"}) {
		t.Fatal(lsn, nsn, right, flags)
	}
	if items, err := page.Items(context.Background()); err != nil || len(items) != 0 {
		t.Fatal("deleted page items", items, err)
	}
	binary.LittleEndian.PutUint16(raw[8188:], 1)
	raw[18] = 255
	page, err = sqltype.ReadGistPage(string(raw))
	if err != nil {
		t.Fatal("layout-version is not checked", err)
	}
	items, err := page.Items(context.Background())
	if err != nil || len(items) != 1 {
		t.Fatal(items, err)
	}
	item := items[0]
	if item.Offset != 1 || item.Length != 40 || item.Block != 65538 || item.Position != 3 || !item.Dead || item.Raw != string(gistUnitTuple(t)) {
		t.Fatal(item)
	}
	raw[8000] = 9
	if item.Raw != string(gistUnitTuple(t)) {
		t.Fatal("caller mutation changed immutable item")
	}
	types := brinUnitTypes()
	class, ok := sqltype.LookupGiSTIndexClass("point_ops")
	if !ok {
		t.Fatal("point class")
	}
	col, err := sqltype.BindGistStoredColumn(types[sqltype.Point].Usage(), class, func(id sqltype.ID) (*sqltype.Descriptor, bool) { d, ok := types[id]; return d, ok })
	if err != nil {
		t.Fatal(err)
	}
	descriptor, err := sqltype.OwnedGistStoredDescriptor([]sqltype.GistStoredColumn{col}, 1, "p", "")
	if err != nil {
		t.Fatal(err)
	}
	text, err := page.Keys(context.Background(), item, descriptor, sqltype.OutputEnvironment{}, nil)
	if err != nil || text != `(p)=("(4,5),(1,2)")` {
		t.Fatal(text, err)
	}
	binary.LittleEndian.PutUint16(raw[14:], 0)
	binary.LittleEndian.PutUint16(raw[16:], 65535)
	page, err = sqltype.ReadGistPage(string(raw))
	if err != nil || !page.IsNew() {
		t.Fatal("PageIsNew precedence", err)
	}
}
func TestGistPageUnsafeLayouts(t *testing.T) {
	ctx := context.Background()
	for _, mutate := range []func([]byte){
		func(p []byte) { binary.LittleEndian.PutUint16(p[12:], 65535) },
		func(p []byte) { binary.LittleEndian.PutUint32(p[24:], 8191|1<<15) }, func(p []byte) { binary.LittleEndian.PutUint16(p[8006:], 8191) },
	} {
		raw := gistUnitImage(gistUnitTuple(t))
		mutate(raw)
		p, err := sqltype.ReadGistPage(string(raw))
		if err == nil {
			_, err = p.Items(ctx)
		}
		if err == nil {
			t.Fatal("unsafe native layout accepted")
		}
		var diagnostic *sqlstate.Error
		if errors.As(err, &diagnostic) {
			t.Fatal("unsafe C read invented SQL diagnostic", diagnostic)
		}
	}
	for _, raw := range []string{"", "abc", string(make([]byte, 8191)), string(make([]byte, 8193))} {
		if _, err := sqltype.ReadGistPage(raw); err == nil {
			t.Fatal("invalid page length accepted")
		}
	}
	types := brinUnitTypes()
	col, err := sqltype.GistIncludeColumn(types[sqltype.Text].Usage())
	if err != nil {
		t.Fatal(err)
	}
	d, err := sqltype.OwnedGistStoredDescriptor([]sqltype.GistStoredColumn{col}, 1, "t", "")
	if err != nil {
		t.Fatal(err)
	}
	p, err := sqltype.ReadGistPage(string(gistUnitImage(nil)))
	if err != nil {
		t.Fatal(err)
	}
	for _, tuple := range []string{"", "1234567", "12345678", "\x00\x00\x00\x00\x00\x00\x08\x80", "\x00\x00\x00\x00\x00\x00\x0c\x00\xfc\xff\xff\xff"} {
		if _, err := p.Keys(ctx, sqltype.GistPageItem{Raw: tuple}, d, sqltype.OutputEnvironment{}, nil); err == nil {
			t.Fatal("truncated tuple/bitmap/varlena accepted")
		}
	}
}

// Deterministic cancellation during actual item/attribute loops, no SQL hook.
type gistCancelContext struct {
	context.Context
	calls, left int
}

func (c *gistCancelContext) Err() error {
	c.calls++
	if c.calls > c.left {
		return context.Canceled
	}
	return nil
}
func TestGistPageCancellation(t *testing.T) {
	page, err := sqltype.ReadGistPage(string(gistUnitImage(gistUnitTuple(t))))
	if err != nil {
		t.Fatal(err)
	}
	for _, left := range []int{0, 1} {
		ctx := &gistCancelContext{Context: context.Background(), left: left}
		if _, err := page.Items(ctx); !errors.Is(err, context.Canceled) {
			t.Fatal("item cancellation", left, err)
		}
	}
	items, err := page.Items(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	types := brinUnitTypes()
	col, err := sqltype.GistIncludeColumn(types[sqltype.Box].Usage())
	if err != nil {
		t.Fatal(err)
	}
	d, err := sqltype.OwnedGistStoredDescriptor([]sqltype.GistStoredColumn{col}, 1, "p", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, left := range []int{0, 1, 2} {
		ctx := &gistCancelContext{Context: context.Background(), left: left}
		_, err := page.Keys(ctx, items[0], d, sqltype.OutputEnvironment{}, nil)
		if !errors.Is(err, context.Canceled) {
			t.Fatal("attribute cancellation", left, err)
		}
		var diagnostic *sqlstate.Error
		if errors.As(err, &diagnostic) {
			t.Fatal("cancellation invented SQLSTATE")
		}
	}
}
