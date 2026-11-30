package enginetests

import (
	"context"
	"encoding/binary"
	"errors"
	"stuntgres/internal/sqltype"
	"testing"
)

func TestGistPageStoredVector(t *testing.T) {
	types := brinUnitTypes()
	class, ok := sqltype.LookupGiSTIndexClass("tsvector_ops")
	if !ok {
		t.Fatal("tsvector class")
	}
	column, err := sqltype.BindGistStoredColumn(types[sqltype.TSVector].Usage(), class, func(id sqltype.ID) (*sqltype.Descriptor, bool) { d, ok := types[id]; return d, ok })
	if err != nil {
		t.Fatal(err)
	}
	d, err := sqltype.OwnedGistStoredDescriptor([]sqltype.GistStoredColumn{column}, 1, "v", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ hex, want string }{{"40000000010000007b000000c8010000", `(v)=("2 unique words")`}, {"1b010000007b000000c8010000", `(v)=("2 unique words")`}, {"28000000020000000180", `(v)=("2 true bits, 14 false bits")`}, {"2000000006000000", `(v)=("all true bits")`}} {
		tuple := append([]byte{1, 0, 2, 0, 3, 0, 0, 0}, gistUnitHex(t, tc.hex)...)
		binary.LittleEndian.PutUint16(tuple[6:], uint16(len(tuple)))
		page, err := sqltype.ReadGistPage(string(gistUnitImage(tuple)))
		if err != nil {
			t.Fatal(err)
		}
		items, err := page.Items(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		got, err := page.Keys(context.Background(), items[0], d, sqltype.OutputEnvironment{}, nil)
		if err != nil || got != tc.want {
			t.Fatal(got, tc.want, err)
		}
		if tc.hex == "28000000020000000180" {
			ctx := &gistCancelContext{Context: context.Background(), left: 2}
			if _, err := page.Keys(ctx, items[0], d, sqltype.OutputEnvironment{}, nil); !errors.Is(err, context.Canceled) {
				t.Fatal("signature work cancellation", err)
			}
		}
	}
}
