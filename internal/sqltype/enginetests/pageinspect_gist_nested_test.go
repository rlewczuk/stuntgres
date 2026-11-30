package enginetests

import (
	"context"
	"encoding/binary"
	"fmt"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
	"testing"
)

type gistNativeSnapshot struct {
	types     map[sqltype.ID]*sqltype.Descriptor
	layouts   map[sqltype.ID]sqltype.NativeCompositeLayout
	authority sqltype.ACLAuthority
	notices   []sqlstate.Error
}

func (s *gistNativeSnapshot) ACLAuthority() *sqltype.ACLAuthority { return &s.authority }
func (s *gistNativeSnapshot) PageinspectNotice(n sqlstate.Error)  { s.notices = append(s.notices, n) }
func (s *gistNativeSnapshot) PageinspectType(id sqltype.ID) (*sqltype.Descriptor, bool) {
	d, ok := s.types[id]
	return d, ok
}
func (s *gistNativeSnapshot) PageinspectEnum(ctx context.Context, id uint32) (*sqltype.Descriptor, error) {
	for _, d := range s.types {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for i := range d.EnumMemberCount() {
			member, _ := d.EnumMemberAt(i)
			if member.ID == int64(id) {
				return d, nil
			}
		}
	}
	return nil, nil
}
func (s *gistNativeSnapshot) PageinspectComposite(ctx context.Context, d *sqltype.Descriptor) (sqltype.NativeCompositeLayout, error) {
	layout, ok := s.layouts[d.ID()]
	if !ok {
		return layout, fmt.Errorf("missing unit physical layout")
	}
	return layout, ctx.Err()
}
func gistUnitCustomInclude(t *testing.T, d *sqltype.Descriptor, datum []byte) (sqltype.GistPage, sqltype.GistPageItem, sqltype.GistStoredDescriptor) {
	t.Helper()
	box, err := sqltype.GistIncludeColumn(brinUnitTypes()[sqltype.Box].Usage())
	if err != nil {
		t.Fatal(err)
	}
	column, err := sqltype.GistIncludeColumn(d.Usage())
	if err != nil {
		t.Fatal(err)
	}
	descriptor, err := sqltype.OwnedGistStoredDescriptor([]sqltype.GistStoredColumn{box, column}, 1, "p", "v")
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
	if err != nil {
		t.Fatal(err)
	}
	return page, items[0], descriptor
}
func gistUnitComposite(oid uint32, natts uint16, bitmap []byte, data []byte) []byte {
	p := make([]byte, 24)
	binary.LittleEndian.PutUint32(p[4:], 0xffffffff)
	binary.LittleEndian.PutUint32(p[8:], oid)
	binary.LittleEndian.PutUint16(p[18:], natts)
	mask := uint16(2)
	if bitmap != nil {
		mask |= 1
		copy(p[23:], bitmap)
	}
	binary.LittleEndian.PutUint16(p[20:], mask)
	p[22] = 24
	p = append(p, data...)
	binary.LittleEndian.PutUint32(p, uint32(len(p))<<2)
	return p
}
func TestGistPageDroppedPhysicalAttributes(t *testing.T) {
	types := brinUnitTypes()
	d, err := sqltype.Composite(70000, "native_row", "native_row", 0, []sqltype.CompositeMember{{Attribute: 1, Name: "a", Usage: types[sqltype.Int4].Usage()}, {Attribute: 3, Name: "c", Usage: types[sqltype.Int4].Usage()}})
	if err != nil {
		t.Fatal(err)
	}
	types[d.ID()] = d
	layout := sqltype.OwnedNativeCompositeLayout([]sqltype.NativeCompositeAttribute{{Usage: types[sqltype.Int4].Usage(), Output: 0}, {Facts: types[sqltype.Text].AttributeFacts(), Output: -1}, {Usage: types[sqltype.Int4].Usage(), Output: 1}})
	snapshot := &gistNativeSnapshot{types: types, layouts: map[sqltype.ID]sqltype.NativeCompositeLayout{d.ID(): layout}}
	for _, tc := range []struct {
		bitmap []byte
		data   string
	}{{nil, "070000000578000009000000"}, {nil, "07000000220000006400000009000000"}, {[]byte{5}, "0700000009000000"}} {
		row := gistUnitComposite(uint32(d.ID()), 3, tc.bitmap, gistUnitHex(t, tc.data))
		page, item, descriptor := gistUnitCustomInclude(t, d, row)
		text, err := page.Keys(context.Background(), item, descriptor, sqltype.OutputEnvironment{}, snapshot)
		if err != nil || text != `(p) INCLUDE (v)=("(4,5),(1,2)") INCLUDE ("(7,9)")` {
			t.Fatal("dropped slot was decoded or lost alignment", text, err)
		}
	}
}
func TestGistPageEmbeddedEnumIdentity(t *testing.T) {
	types := brinUnitTypes()
	first, err := sqltype.EnumWithMembers(70001, "first", "first", []sqltype.EnumMember{{ID: 123, Label: "first", SortOrder: 1}})
	if err != nil {
		t.Fatal(err)
	}
	second, err := sqltype.EnumWithMembers(70002, "second", "second", []sqltype.EnumMember{{ID: 125, Label: "second", SortOrder: 1}})
	if err != nil {
		t.Fatal(err)
	}
	types[first.ID()], types[second.ID()] = first, second
	page, item, d := gistUnitCustomInclude(t, first, []byte{125, 0, 0, 0})
	snapshot := &gistNativeSnapshot{types: types}
	text, err := page.Keys(context.Background(), item, d, sqltype.OutputEnvironment{}, snapshot)
	if err != nil || text != `(p) INCLUDE (v)=("(4,5),(1,2)") INCLUDE (second)` {
		t.Fatal(text, err)
	}
}
