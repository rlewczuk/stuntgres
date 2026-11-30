package reference_test

import (
	"database/sql"
	"encoding/hex"
	"stuntgres/reference/fixture"
	"testing"
)

func gistHex(t *testing.T, text string) []byte {
	t.Helper()
	p, err := hex.DecodeString(text)
	if err != nil {
		t.Fatal(err)
	}
	return p
}
func TestReferencePageinspectGISTStructuredInclude(t *testing.T) {
	cases := []struct {
		name, typ, hex, want string
		align                int
	}{
		{"json", "json", "", `"{ ""a"":1,""a"":2 }"`, 4},
		{"node_tree", "pg_node_tree", "200000006e6f6465", "node", 4},
		{"refcursor", "refcursor", "200000006e6f6465", "node", 4},
		{"jsonb_empty", "jsonb", "2000000000000040", "[]", 4},
		{"jsonb_true", "jsonb", "3000000001000050000000b0", "true", 4},
		{"jsonb_nested", "jsonb", "8000000001000020010000800f0000506100000002000040000000b000000040", `"{""a"": [true, null]}"`, 4},
		{"jsonb_numeric", "jsonb", "58000000010000400a0000902800000000810100c409", "[1.25]", 4},
		{"jsonb_stored_numeric_nan", "jsonb", "4800000001000050060000901800000000c0", "NaN", 4},
		{"int2vector", "int2vector", "700000000100000000000000150000000200000000000000f9ff2a00", `"-7 42"`, 4},
		{"oidvector", "oidvector", "8000000001000000000000001a0000000200000000000000ffffffff1a000000", `"4294967295 26"`, 4},
		{"tsvector_empty", "tsvector", "2000000000000000", `""`, 4},
		{"tsvector_word", "tsvector", "3c0000000100000006000000636174", "'cat'", 4},
		{"tsvector_weighted", "tsvector", "58000000010000000700000063617400020001c00400", `"'cat':1A,4"`, 4},
		{"tsquery_empty", "tsquery", "2000000000000000", `""`, 4},
		{"tsquery_weight_prefix", "tsquery", "58000000010000000108010000000000010000006100", "'a':*A", 4},
		{"tsquery_and", "tsquery", "c00000000300000002020000020000000000000001000000000000000120000001000000000000000100000061006200", `"'a' & 'b'"`, 4},
		{"tsquery_unused_left", "tsquery", "c00000000300000002020000000000000000000001000000000000000120000001000000000000000100000061006200", `"'a' & 'b'"`, 4},
		{"jsonpath_root", "jsonpath", "40000000010000801b00000000000000", "$", 4},
		{"jsonpath_strict", "jsonpath", "40000000010000001b00000000000000", `"strict $"`, 4},
		{"jsonpath_key", "jsonpath", "78000000010000801b000000080000001900000000000000010000006100", `"$.""a"""`, 4},
		{"jsonpath_unaligned", "jsonpath", "90000000010000801b00000008000000190000000e0000000100000061001f00000000000000", `"$.""a"".type()"`, 4},
		{"snapshot", "pg_snapshot", "a00000000200000001000000000000000a0000000000000002000000000000000700000000000000", `"1:10:2,7"`, 8},
		{"acl", "aclitem", "00000000000000000200000002000000", "=r*/0", 8},
		{"multirange_empty", "int4multirange", "300000006311000000000000", "{}", 4},
		{"multirange_one", "int4multirange", "600000006311000001000000020000000100000005000000", `"{[1,5)}"`, 4},
		{"multirange_two", "int4multirange", "90000000631100000200000008000000020200000100000005000000080000000a000000", `"{[1,5),[8,10)}"`, 4},
		{"multirange_raw_flags", "int4multirange", "90000000631100000200000008000000040200000100000005000000080000000a000000", `"{(1,5],[8,10)}"`, 4},
		{"multirange_raw_order", "int4multirange", "9000000063110000020000000800000002020000080000000a0000000100000005000000", `"{[8,10),[1,5)}"`, 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
				for _, q := range []string{"CREATE TABLE gist_include(p point,v " + tc.typ + ")", "CREATE INDEX gist_include_idx ON gist_include USING gist(p) INCLUDE(v)"} {
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
				}
				datum := gistHex(t, tc.hex)
				if tc.name == "json" {
					datum = brinLong([]byte(`{ "a":1,"a":2 }`))
				}
				data := gistAppend(gistBox(), datum, tc.align, false)
				gistTyped(t, p, b, c, gistImage(1, gistTuple(data, nil)), "gist_include_idx", `(p) INCLUDE (v)=("(4,5),(1,2)") INCLUDE (`+tc.want+`)`)
			})
		})
	}
}
