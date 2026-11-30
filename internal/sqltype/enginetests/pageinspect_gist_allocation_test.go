package enginetests

import (
	"context"
	"encoding/binary"
	"errors"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
	"testing"
)

func TestGistPageCopiedParentAllocation(t *testing.T) {
	types := brinUnitTypes()
	array, err := sqltype.Array(70003, "jsonb[]", types[sqltype.JSONB])
	if err != nil {
		t.Fatal(err)
	}
	types[array.ID()] = array
	// One JSONB element declares eight bytes, but needs the five following bytes
	// to render its scalar string. Normal array storage retains the page tail;
	// detoasting short/compressed parents must not let that tail escape the copy.
	payload := gistUnitHex(t, "0100000000000000da0e000001000000010000002000000001000050")
	normal := make([]byte, 4)
	binary.LittleEndian.PutUint32(normal, uint32(4+len(payload))<<2)
	normal = append(normal, payload...)
	short := append([]byte{byte((len(payload)+1)<<1) | 1}, payload...)
	// Independent PGLZ literal groups; no production compressor/encoder is used.
	compressed := make([]byte, 8)
	binary.LittleEndian.PutUint32(compressed[4:], uint32(len(payload)))
	for at := 0; at < len(payload); at += 8 {
		end := at + 8
		if end > len(payload) {
			end = len(payload)
		}
		compressed = append(compressed, 0)
		compressed = append(compressed, payload[at:end]...)
	}
	binary.LittleEndian.PutUint32(compressed, uint32(len(compressed))<<2|2)
	for _, tc := range []struct {
		name   string
		datum  []byte
		copied bool
	}{{"normal", normal, false}, {"short", short, true}, {"compressed", compressed, true}} {
		t.Run(tc.name, func(t *testing.T) {
			datum := append(append([]byte(nil), tc.datum...), gistUnitHex(t, "0100008078")...)
			page, item, d := gistUnitCustomInclude(t, array, datum)
			text, err := page.Keys(context.Background(), item, d, sqltype.OutputEnvironment{}, &gistNativeSnapshot{types: types})
			if !tc.copied {
				if err != nil || text != `(p) INCLUDE (v)=("(4,5),(1,2)") INCLUDE ("{""\\""x\\""""}")` {
					t.Fatal(text, err)
				}
				return
			}
			if err == nil {
				t.Fatal("copied parent exposed original page tail", text)
			}
			var diagnostic *sqlstate.Error
			if errors.As(err, &diagnostic) {
				t.Fatal("unsafe copied native datum invented SQLSTATE", diagnostic)
			}
		})
	}
}

func TestGistPageInstalledUnsafeLayouts(t *testing.T) {
	constructors := []struct {
		name, hex string
		make      func(sqltype.ID, string, string) (*sqltype.Descriptor, error)
	}{
		{"cube", "ffffffff", sqltype.Cube},
		{"hstore", "010000806400008064000000", sqltype.Hstore},
		{"ltree", "01000000050061", sqltype.Ltree},
		{"lquery", "010000000000000000000000", sqltype.Lquery},
		{"ltxtquery", "0100000002000000000000000000ffff", sqltype.Ltxtquery},
		{"query_int", "010000000300000021000000", sqltype.QueryInt},
	}
	for i, tc := range constructors {
		t.Run(tc.name, func(t *testing.T) {
			d, err := tc.make(sqltype.ID(70100+i), tc.name, tc.name)
			if err != nil {
				t.Fatal(err)
			}
			payload := gistUnitHex(t, tc.hex)
			datum := append([]byte{byte((len(payload)+1)<<1) | 1}, payload...)
			page, item, descriptor := gistUnitCustomInclude(t, d, datum)
			_, err = page.Keys(context.Background(), item, descriptor, sqltype.OutputEnvironment{}, nil)
			if err == nil {
				t.Fatal("unsafe installed layout accepted")
			}
			var diagnostic *sqlstate.Error
			if errors.As(err, &diagnostic) {
				t.Fatal("unsafe installed bytes invented SQLSTATE", diagnostic)
			}
		})
	}
}
