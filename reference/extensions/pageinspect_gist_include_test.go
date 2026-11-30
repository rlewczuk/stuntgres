package reference_test

import (
	"database/sql"
	"stuntgres/reference/fixture"
	"testing"
)

// INCLUDE is a native index tuple descriptor, not an integer/text whitelist.
// Inputs deliberately violate typmods/domain constraints: output must not rerun
// input validation. Expected rendered strings are independent source outcomes.
func TestReferencePageinspectGISTIncludeDatums(t *testing.T) {
	name := make([]byte, 64)
	copy(name, "independent")
	cases := []struct {
		name, typ string
		data      []byte
		align     int
		short     bool
		want      string
	}{
		{"int2", "smallint", brinLE16(0x8000), 2, false, "-32768"},
		{"int4", "integer", brinLE32(0x80000000), 4, false, "-2147483648"},
		{"int8", "bigint", brinLE64(0x8000000000000000), 8, false, "-9223372036854775808"},
		{"oid", "oid", brinLE32(0xffffffff), 4, false, "4294967295"},
		{"regclass", "regclass", brinLE32(1259), 4, false, "pg_class"},
		{"char", "\"char\"", []byte{'Q'}, 1, false, "Q"},
		{"name", "name", name, 1, false, "independent"},
		{"float4", "real", brinLE32(0x80000000), 4, false, "-0"},
		{"float8", "double precision", brinLE64(0x7ff0000000000000), 8, false, "Infinity"},
		{"float8_nan", "double precision", brinLE64(0x7ff8000000000001), 8, false, "NaN"},
		{"text", "text", brinShort([]byte("é")), 4, true, "é"},
		{"varchar", "varchar(1)", brinShort([]byte("arbitrary")), 4, true, "arbitrary"},
		{"bpchar", "character(1)", brinShort([]byte("a   ")), 4, true, `"a   "`},
		{"bytea", "bytea", brinShort([]byte{0, 255, 92}), 4, true, `"\\x00ff5c"`},
		{"bool", "boolean", []byte{1}, 1, false, "t"},
		{"bit", "bit(11)", brinLong(append(brinLE32(11), 0xa5, 0xa0)), 4, false, "10100101101"},
		{"varbit", "bit varying", brinShort(append(brinLE32(3), 0xa0)), 4, true, "101"},
		{"numeric", "numeric(1,0)", brinShort(brinWords(0xa201, 1, 2345, 6789)), 4, true, "-12345.6789"},
		{"date", "date", brinLE32(0), 4, false, "2000-01-01"},
		{"time", "time", brinLE64(1234567), 8, false, "00:00:01.234567"},
		{"timetz", "time with time zone", append(brinLE64(1234567), brinLE32(18000)...), 8, false, "00:00:01.234567-05"},
		{"timestamp", "timestamp", brinLE64(1234567), 8, false, `"2000-01-01 00:00:01.234567"`},
		{"timestamptz", "timestamp with time zone", brinLE64(1234567), 8, false, `"2000-01-01 00:00:01.234567+00"`},
		{"interval", "interval", append(append(brinLE64(1234567), brinLE32(2)...), brinLE32(3)...), 8, false, `"3 mons 2 days 00:00:01.234567"`},
		{"inet", "inet", brinShort([]byte{2, 24, 192, 0, 2, 7}), 4, true, "192.0.2.7/24"},
		{"cidr", "cidr", brinShort([]byte{2, 24, 192, 0, 2, 0}), 4, true, "192.0.2.0/24"},
		{"macaddr", "macaddr", []byte{0, 1, 2, 0xfe, 0xff, 7}, 4, false, "00:01:02:fe:ff:07"},
		{"macaddr8", "macaddr8", []byte{0x80, 1, 2, 3, 4, 5, 6, 7}, 4, false, "80:01:02:03:04:05:06:07"},
		{"uuid", "uuid", []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}, 1, false, "00010203-0405-0607-0809-0a0b0c0d0e0f"},
		{"tid", "tid", []byte{1, 128, 2, 0, 0, 0}, 2, false, `"(2147549186,0)"`},
		// ArrayType header: ndim=1, dataoffset=0, element=int4, dimension2/lbound1.
		{"array", "integer[]", brinLong(append(append(append(append(append(brinLE32(1), brinLE32(0)...), brinLE32(23)...), brinLE32(2)...), brinLE32(1)...), append(brinLE32(7), brinLE32(42)...)...)), 4, false, `"{7,42}"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
				for _, q := range []string{"SET TIME ZONE 'UTC'", "SET datestyle TO 'ISO, MDY'", "SET intervalstyle TO 'postgres'", "SET bytea_output TO 'hex'", "CREATE TABLE gist_include(p point,v " + tc.typ + ")", "CREATE INDEX gist_include_idx ON gist_include USING gist(p) INCLUDE(v)"} {
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
				}
				data := gistAppend(gistBox(), tc.data, tc.align, tc.short)
				gistTyped(t, p, b, c, gistImage(1, gistTuple(data, nil)), "gist_include_idx", `(p) INCLUDE (v)=("(4,5),(1,2)") INCLUDE (`+tc.want+`)`)
			})
		})
	}
	t.Run("enum_domain_composite", func(t *testing.T) {
		gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			for _, q := range []string{"CREATE TYPE gist_part.mood AS ENUM ('quiet','loud')", "CREATE DOMAIN gist_part.positive AS integer CHECK (VALUE>1000)", "CREATE TYPE gist_part.pair AS (i integer,t text)", "CREATE TABLE gist_include(p point,e gist_part.mood,d gist_part.positive,c gist_part.pair)", "CREATE INDEX gist_include_idx ON gist_include USING gist(p) INCLUDE(e,d,c)"} {
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
			}
			var enumOID, typeOID uint32
			if err := c.QueryRowContext(p.Ctx, "SELECT e.oid FROM pg_enum e JOIN pg_type t ON t.oid=e.enumtypid JOIN pg_namespace n ON n.oid=t.typnamespace WHERE n.nspname='gist_part' AND t.typname='mood' AND e.enumlabel='quiet'").Scan(&enumOID); err != nil {
				t.Fatal(err)
			}
			if err := c.QueryRowContext(p.Ctx, "SELECT 'gist_part.pair'::regtype::oid").Scan(&typeOID); err != nil {
				t.Fatal(err)
			}
			// HeapTupleHeader: datum length, typmod=-1, typeid, ctid padding,
			// natts=2, HEAP_HASVARWIDTH, hoff=24; values int4 and packed text.
			composite := make([]byte, 24)
			copy(composite[4:], brinLE32(0xffffffff))
			copy(composite[8:], brinLE32(typeOID))
			copy(composite[18:], brinLE16(2))
			copy(composite[20:], brinLE16(2))
			composite[22] = 24
			composite = append(composite, brinLE32(7)...)
			composite = append(composite, brinShort([]byte("x"))...)
			copy(composite, brinLE32(uint32(len(composite))<<2))
			data := gistAppend(gistBox(), brinLE32(enumOID), 4, false)
			data = gistAppend(data, brinLE32(7), 4, false)
			data = gistAppend(data, composite, 8, false)
			gistTyped(t, p, b, c, gistImage(1, gistTuple(data, nil)), "gist_include_idx", `(p) INCLUDE (e, d, c)=("(4,5),(1,2)") INCLUDE (quiet, 7, "(7,x)")`)
		})
	})
}
