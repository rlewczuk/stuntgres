package reference_test

import (
	"database/sql"
	"encoding/binary"
	"strings"
	"stuntgres/reference/fixture"
	"testing"
)

// All datums are released native layouts, independently constructed. Extension
// OIDs are resolved by the installed descriptors, not copied between engines.
func TestReferencePageinspectGISTExtensionInclude(t *testing.T) {
	cube := append(brinLE32(2), append(append(append(brinLE64(0x3ff0000000000000), brinLE64(0x4000000000000000)...), brinLE64(0x4008000000000000)...), brinLE64(0x4010000000000000)...)...)
	hstore := append(brinLE32(0x80000002), append(append(append(append(brinLE32(0x80000001), brinLE32(2)...), brinLE32(4)...), brinLE32(0x40000004)...), []byte("axbq")...)...)
	tree := make([]byte, 20)
	binary.LittleEndian.PutUint16(tree, 2)
	binary.LittleEndian.PutUint16(tree[4:], 1)
	tree[6] = 'a'
	binary.LittleEndian.PutUint16(tree[12:], 2)
	copy(tree[14:], "bb")
	query := append(brinLE32(4), gistHex(t, "020000000100000002000000020000000300ffff210000000300fdff26000000")...)
	lquery := make([]byte, 60)
	binary.LittleEndian.PutUint16(lquery, 1)
	binary.LittleEndian.PutUint16(lquery[4:], 1)
	binary.LittleEndian.PutUint16(lquery[12:], 48)
	binary.LittleEndian.PutUint16(lquery[14:], 0x30)
	binary.LittleEndian.PutUint16(lquery[16:], 2)
	binary.LittleEndian.PutUint16(lquery[18:], 2)
	binary.LittleEndian.PutUint16(lquery[20:], 4)
	binary.LittleEndian.PutUint16(lquery[32:], 1)
	lquery[34] = 7
	lquery[35] = 'a'
	binary.LittleEndian.PutUint16(lquery[48:], 1)
	lquery[51] = 'b'
	textquery := append(brinLE32(4), gistHex(t, "03000300260000000000000003000100210000000000000002000000000000000001020002000000000000000701000061006200")...)
	cases := []struct {
		name, extension, typ string
		datum                []byte
		align                int
		want                 string
	}{
		{"cube", "cube", "cube", brinLong(cube), 8, `"(1, 2),(3, 4)"`},
		{"cube_empty", "cube", "cube", brinLong(brinLE32(0x80000000)), 8, `"()"`},
		{"hstore", "hstore", "hstore", brinLong(hstore), 4, `"""a""=>""x"", ""bq""=>NULL"`},
		{"hstore_empty", "hstore", "hstore", brinLong(brinLE32(0x80000000)), 4, `""`},
		{"hstore_old", "hstore", "hstore", brinLong(gistHex(t, "0100000001000100000000006178")), 4, `"""a""=>""x"""`},
		{"ltree", "ltree", "ltree", brinLong(tree), 4, "a.bb"},
		{"ltree_empty", "ltree", "ltree", brinLong([]byte{0, 0, 0, 0}), 4, `""`},
		{"lquery", "ltree", "lquery", brinLong(lquery), 4, `"!a%@*|b{2,4}"`},
		{"lquery_empty", "ltree", "lquery", brinLong(make([]byte, 12)), 4, `""`},
		{"ltxtquery", "ltree", "ltxtquery", brinLong(textquery), 4, `"a%@* & !b"`},
		{"query_int", "intarray", "query_int", brinLong(query), 4, `"1 & !2"`},
		{"seg", "seg", "seg", gistHex(t, "0000c03f0000204002023c3e"), 4, `"<1.5 .. >2.5"`},
		{"seg_precision", "seg", "seg", gistHex(t, "0000803f0000803fff000000"), 4, "1.00000"},
		{"seg_marker", "seg", "seg", gistHex(t, "0000803f0000803f01013f3f"), 4, "1"},
		{"seg_nan", "seg", "seg", gistHex(t, "0000c07f0000c07f01010000"), 4, `"NaN .. NaN"`},
		{"seg_infinity", "seg", "seg", gistHex(t, "0000807f0000807f01010000"), 4, "Infinity"},
		{"citext", "citext", "citext", brinLong([]byte("MiXeD")), 4, "MiXeD"},
		{"ean13", "isn", "ean13", brinLE64(1234567890128 << 1), 8, "123-456789012-8"},
		{"ean13_invalid_bit", "isn", "ean13", brinLE64(1234567890128<<1 | 1), 8, "123-456789012-8!"},
		{"isbn", "isn", "isbn", brinLE64(9780123456786 << 1), 8, "0-12-345678-9"},
		{"isbn13", "isn", "isbn13", brinLE64(9780123456786 << 1), 8, "978-0-12-345678-6"},
		{"isbn13_other_family", "isn", "isbn13", brinLE64(1234567890128 << 1), 8, "123-456789012-8"},
		{"isbn_other_family", "isn", "isbn", brinLE64(1234567890128 << 1), 8, "123-456789012-8"},
		{"ismn", "isn", "ismn", brinLE64(9790123456785 << 1), 8, "M-1234-5678-5"},
		{"ismn13", "isn", "ismn13", brinLE64(9790123456785 << 1), 8, "979-0-1234-5678-5"},
		{"issn", "isn", "issn", brinLE64(9771234567003 << 1), 8, "1234-5679"},
		{"issn13", "isn", "issn13", brinLE64(9771234567003 << 1), 8, "977-1234-567-00-3"},
		{"upc", "isn", "upc", brinLE64(123456789012 << 1), 8, "123456789012"},
		{"earth", "earthdistance", "earth", brinLong(append(brinLE32(0x80000003), make([]byte, 24)...)), 8, `"(0, 0, 0)"`},
		{"lo", "lo", "lo", brinLE32(42), 4, "42"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
				if tc.extension == "earthdistance" {
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("CREATE EXTENSION cube SCHEMA gist_part", 0))
				}
				for _, q := range []string{"CREATE EXTENSION " + tc.extension + " SCHEMA gist_part", "CREATE TABLE gist_include(p point,v gist_part." + tc.typ + ")", "CREATE INDEX gist_include_idx ON gist_include USING gist(p) INCLUDE(v)"} {
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
				}
				data := gistAppend(gistBox(), tc.datum, tc.align, false)
				gistTyped(t, p, b, c, gistImage(1, gistTuple(data, nil)), "gist_include_idx", `(p) INCLUDE (v)=("(4,5),(1,2)") INCLUDE (`+tc.want+`)`)
			})
		})
	}
	t.Run("cube_above_input_limit", func(t *testing.T) {
		gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			for _, q := range []string{"CREATE EXTENSION cube SCHEMA gist_part", "CREATE TABLE gist_include(p point,v gist_part.cube)", "CREATE INDEX gist_include_idx ON gist_include USING gist(p) INCLUDE(v)"} {
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
			}
			payload := append(brinLE32(0x80000065), make([]byte, 101*8)...)
			want := `(p) INCLUDE (v)=("(4,5),(1,2)") INCLUDE ("(` + strings.Repeat("0, ", 100) + `0)")`
			gistTyped(t, p, b, c, gistImage(1, gistTuple(append(gistBox(), brinLong(payload)...), nil)), "gist_include_idx", want)
		})
	})
}
