package enginetests

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
	"testing"
)

const gistNestedCompositeFirstID = 71000

type gistCompositeTrace struct {
	gistNativeSnapshot
	seen []sqltype.ID
}

func (s *gistCompositeTrace) PageinspectComposite(ctx context.Context, d *sqltype.Descriptor) (sqltype.NativeCompositeLayout, error) {
	layout, err := s.gistNativeSnapshot.PageinspectComposite(ctx, d)
	if err == nil {
		s.seen = append(s.seen, d.ID())
	}
	return layout, err
}

func gistUnitNestedComposite(t *testing.T, depth int, leaf *sqltype.Descriptor, raw []byte) (*sqltype.Descriptor, []byte, *gistCompositeTrace) {
	t.Helper()
	runtime := &gistCompositeTrace{gistNativeSnapshot: gistNativeSnapshot{
		types:   map[sqltype.ID]*sqltype.Descriptor{leaf.ID(): leaf},
		layouts: make(map[sqltype.ID]sqltype.NativeCompositeLayout, depth),
	}, seen: make([]sqltype.ID, 0, depth)}
	d := leaf
	for i := range depth {
		id := sqltype.ID(gistNestedCompositeFirstID + i)
		name := fmt.Sprintf("nested_%d", i)
		next, err := sqltype.Composite(id, name, name, 0, []sqltype.CompositeMember{{Attribute: 1, Name: "v", Usage: d.Usage()}})
		if err != nil {
			t.Fatal(err)
		}
		runtime.types[id] = next
		runtime.layouts[id] = sqltype.OwnedNativeCompositeLayout([]sqltype.NativeCompositeAttribute{
			{Usage: d.Usage(), Facts: d.AttributeFacts(), Output: 0},
		})
		raw = gistUnitComposite(uint32(id), 1, nil, raw)
		d = next
	}
	return d, raw, runtime
}

func TestGistPageDeepNativeValues(t *testing.T) {
	const depth = 70
	t.Run("composite", func(t *testing.T) {
		t.Run("quoted", func(t *testing.T) {
			leaf := brinUnitTypes()[sqltype.Text]
			d, raw, runtime := gistUnitNestedComposite(t, 2, leaf, []byte{32, 0, 0, 0, 'a', '"', '\\', 'b'})
			page, item, descriptor := gistUnitCustomInclude(t, d, raw)
			text, err := page.Keys(context.Background(), item, descriptor, sqltype.OutputEnvironment{}, runtime)
			// PG18 record_out emits ("a""\\b"), then ("(""a""""\\\\b"")").
			// gist_page_items quotes and doubles them once more.
			const want = `(p) INCLUDE (v)=("(4,5),(1,2)") INCLUDE ("(""(""""a""""""""\\\\\\\\b"""")"")")`
			if err != nil || text != want {
				t.Fatalf("keys = %q, %v; want %q", text, err, want)
			}
		})
		t.Run("limit", func(t *testing.T) {
			leaf := brinUnitTypes()[sqltype.Int4]
			d, raw, runtime := gistUnitNestedComposite(t, depth, leaf, []byte{7, 0, 0, 0})
			page, item, descriptor := gistUnitCustomInclude(t, d, raw)
			text, err := page.Keys(context.Background(), item, descriptor, sqltype.OutputEnvironment{}, runtime)
			// Starting at (7), a record at depth n has 2^n-2 quotes and
			// 2^n+2*n-1 bytes. At depth 30, record_out's one-byte appends
			// already overflow StringInfo's MaxAllocSize, including its NUL.
			want := sqlstate.Error{
				Severity:            "ERROR",
				SeverityUnlocalized: "ERROR",
				Code:                "54000",
				Message:             "string buffer exceeds maximum allowed length (1073741823 bytes)",
				Detail:              "Cannot enlarge string buffer containing 1073741822 bytes by 1 more bytes.",
			}
			var diagnostic *sqlstate.Error
			if !errors.As(err, &diagnostic) {
				t.Errorf("keys error = %v; want %+v", err, want)
			} else if *diagnostic != want {
				t.Errorf("keys diagnostic = %+v; want %+v", *diagnostic, want)
			}
			if text != "" {
				t.Errorf("keys returned %d bytes despite output overflow", len(text))
			}
			// Observe the actual layout requests, not just the final overflow,
			// so a rejection before decoding the innermost records cannot pass.
			if len(runtime.seen) != depth {
				t.Fatalf("decoded %d composite layouts; want %d", len(runtime.seen), depth)
			}
			for i, id := range runtime.seen {
				if want := sqltype.ID(gistNestedCompositeFirstID + depth - 1 - i); id != want {
					t.Fatalf("layout %d requested OID %d; want embedded OID %d", i, id, want)
				}
			}
		})
	})
	t.Run("jsonb", func(t *testing.T) {
		raw := []byte{0, 0, 0, 0x40}
		for range depth {
			container := make([]byte, 8)
			binary.LittleEndian.PutUint32(container, 0x40000001)
			binary.LittleEndian.PutUint32(container[4:], 0xd0000000|uint32(len(raw)))
			raw = append(container, raw...)
		}
		datum := make([]byte, 4)
		binary.LittleEndian.PutUint32(datum, uint32(4+len(raw))<<2)
		datum = append(datum, raw...)
		page, item, d := gistUnitInclude(t, sqltype.JSONB, datum)
		text, err := page.Keys(context.Background(), item, d, sqltype.OutputEnvironment{}, nil)
		want := `(p) INCLUDE (v)=("(4,5),(1,2)") INCLUDE (` + strings.Repeat("[", depth+1) + strings.Repeat("]", depth+1) + `)`
		if err != nil || text != want {
			t.Fatal(text, want, err)
		}
	})
	t.Run("ltxtquery", func(t *testing.T) {
		d, err := sqltype.Ltxtquery(71100, "ltxtquery", "ltxtquery")
		if err != nil {
			t.Fatal(err)
		}
		raw := make([]byte, 4+12*(depth+1))
		binary.LittleEndian.PutUint32(raw, depth+1)
		for i := range depth {
			at := 4 + 12*i
			binary.LittleEndian.PutUint16(raw[at:], 3)
			raw[at+4] = '!'
		}
		binary.LittleEndian.PutUint16(raw[4+12*depth:], 2)
		raw = append(raw, 'a', 0)
		datum := make([]byte, 4)
		binary.LittleEndian.PutUint32(datum, uint32(4+len(raw))<<2)
		datum = append(datum, raw...)
		page, item, descriptor := gistUnitCustomInclude(t, d, datum)
		text, err := page.Keys(context.Background(), item, descriptor, sqltype.OutputEnvironment{}, nil)
		want := `(p) INCLUDE (v)=("(4,5),(1,2)") INCLUDE ("` + strings.Repeat("!( ", depth-1) + "!a" + strings.Repeat(" )", depth-1) + `")`
		if err != nil || text != want {
			t.Fatal(text, want, err)
		}
	})
}

func TestGistPageNativeAncestorCycle(t *testing.T) {
	// The supplied field is a different legitimate composite, but the physical
	// record header redirects it to its parent's embedded identity at t_hoff=0.
	// This is an unsafe native-only graph, never an oracle fixture.
	types := brinUnitTypes()
	child, err := sqltype.Composite(71200, "child", "child", 0, []sqltype.CompositeMember{{Attribute: 1, Name: "i", Usage: types[sqltype.Int4].Usage()}})
	if err != nil {
		t.Fatal(err)
	}
	parent, err := sqltype.Composite(71201, "parent", "parent", 0, []sqltype.CompositeMember{{Attribute: 1, Name: "v", Usage: child.Usage()}})
	if err != nil {
		t.Fatal(err)
	}
	types[child.ID()], types[parent.ID()] = child, parent
	layout := sqltype.OwnedNativeCompositeLayout([]sqltype.NativeCompositeAttribute{{Usage: child.Usage(), Output: 0}})
	runtime := &gistNativeSnapshot{types: types, layouts: map[sqltype.ID]sqltype.NativeCompositeLayout{parent.ID(): layout}}
	raw := gistUnitComposite(uint32(parent.ID()), 1, nil, nil)
	raw[22] = 0
	page, item, d := gistUnitCustomInclude(t, parent, raw)
	_, err = page.Keys(context.Background(), item, d, sqltype.OutputEnvironment{}, runtime)
	if err == nil {
		t.Fatal("native ancestor cycle accepted")
	}
	var diagnostic *sqlstate.Error
	if errors.As(err, &diagnostic) {
		t.Fatal("unsafe graph invented SQLSTATE", diagnostic)
	}
}
