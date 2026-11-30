package enginetests

import (
	"context"
	"encoding/binary"
	"errors"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
	"testing"
)

// Permanent expectations observed by root on the pinned PostgreSQL 18.6
// fixture supersede differing moving-source output assumptions.
func TestGistPageOracleSEGSpecials(t *testing.T) {
	d, err := sqltype.Seg(71300, "seg", "seg")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ raw, want string }{{"0000c07f0000c07f01010000", `"NaN .. NaN"`}, {"0000807f0000807f01010000", "Infinity"}} {
		page, item, descriptor := gistUnitCustomInclude(t, d, gistUnitHex(t, tc.raw))
		text, err := page.Keys(context.Background(), item, descriptor, sqltype.OutputEnvironment{}, nil)
		want := `(p) INCLUDE (v)=("(4,5),(1,2)") INCLUDE (` + tc.want + `)`
		if err != nil || text != want {
			t.Fatal(text, want, err)
		}
	}
}
func TestGistPageCatalogVectorElementIdentity(t *testing.T) {
	page, item, d := gistUnitInclude(t, sqltype.Int2Vector, gistUnitHex(t, "700000000100000000000000bc0200000200000000000000f9ff2a00"))
	_, err := page.Keys(context.Background(), item, d, sqltype.OutputEnvironment{}, nil)
	var diagnostic *sqlstate.Error
	if !errors.As(err, &diagnostic) || diagnostic.Code != "42804" || diagnostic.Message != "array is not a valid int2vector" {
		t.Fatal("foreign int2vector element identity", err)
	}
}

func TestGistPageCatalogVectorRawPointer(t *testing.T) {
	payload := gistUnitHex(t, "0100000000000000150000000200000000000000f9ff2a00")
	short := append([]byte{51}, payload...)
	compressed := make([]byte, 8)
	binary.LittleEndian.PutUint32(compressed[4:], 24)
	for at := 0; at < len(payload); at += 8 {
		compressed = append(compressed, 0)
		compressed = append(compressed, payload[at:at+8]...)
	}
	binary.LittleEndian.PutUint32(compressed, uint32(len(compressed))<<2|2)
	for _, raw := range [][]byte{short, compressed} {
		page, item, d := gistUnitInclude(t, sqltype.Int2Vector, raw)
		_, err := page.Keys(context.Background(), item, d, sqltype.OutputEnvironment{}, nil)
		var diagnostic *sqlstate.Error
		if !errors.As(err, &diagnostic) || diagnostic.Code != "42804" || diagnostic.Message != "array is not a valid int2vector" {
			t.Fatal("vector output detoasted original pointer", err)
		}
	}
	// The released validator does not require a zero lower bound.
	raw := gistUnitHex(t, "700000000100000000000000150000000200000009000000f9ff2a00")
	page, item, d := gistUnitInclude(t, sqltype.Int2Vector, raw)
	text, err := page.Keys(context.Background(), item, d, sqltype.OutputEnvironment{}, nil)
	if err != nil || text != `(p) INCLUDE (v)=("(4,5),(1,2)") INCLUDE ("-7 42")` {
		t.Fatal("vector lower bound became an extra gate", text, err)
	}
}
