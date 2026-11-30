package reference_test

import (
	"database/sql"
	"encoding/binary"
	"stuntgres/reference/fixture"
	"testing"
)

func gistCompositeNative(oid uint32, natts uint16, bitmap, data []byte) []byte {
	header := 24
	if bitmap != nil {
		header = (23 + len(bitmap) + 7) & -8
	}
	p := make([]byte, header)
	binary.LittleEndian.PutUint32(p[4:], 0xffffffff)
	binary.LittleEndian.PutUint32(p[8:], oid)
	binary.LittleEndian.PutUint16(p[18:], natts)
	mask := uint16(2)
	if bitmap != nil {
		mask |= 1
		copy(p[23:], bitmap)
	}
	binary.LittleEndian.PutUint16(p[20:], mask)
	p[22] = byte(header)
	p = append(p, data...)
	binary.LittleEndian.PutUint32(p, uint32(len(p))<<2)
	return p
}
func gistArrayNative(oid uint32, count int32, data []byte) []byte {
	p := append(append(append(append(brinLE32(1), brinLE32(0)...), brinLE32(oid)...), brinLE32(uint32(count))...), brinLE32(1)...)
	return brinLong(append(p, data...))
}
func gistTypeOID(t *testing.T, p *fixture.Pair, c *sql.Conn, name string) uint32 {
	t.Helper()
	var oid uint32
	if err := c.QueryRowContext(p.Ctx, "SELECT '"+name+"'::regtype::oid").Scan(&oid); err != nil {
		t.Fatal(err)
	}
	return oid
}
func TestReferencePageinspectGISTEmbeddedIdentities(t *testing.T) {
	cases := []struct {
		name, typ string
		datum     []byte
		want      string
	}{
		{"array", "integer[]", gistArrayNative(700, 1, brinLE32(0x3fc00000)), "{1.5}"},
		// No SQL macaddr[] declaration is needed to output an array whose embedded
		// element descriptor is macaddr. Only the element's real output is used.
		{"array_without_companion_admission", "integer[]", gistArrayNative(829, 1, []byte{0, 1, 2, 0xfe, 0xff, 7}), "{00:01:02:fe:ff:07}"},
		{"range", "int4range", gistRange(3912, append(brinLE32(0), brinLE32(2)...), 2), `"[2000-01-01,2000-01-03)"`},
		{"text_cstring", "text", brinLong([]byte{'a', 0, 'b'}), "a"},
		{"array_cstring", "text[]", gistArrayNative(25, 1, brinShort([]byte{'a', 0, 'b'})), "{a}"},
		{"jsonb_declared_vs_allocated", "jsonb", gistHex(t, "20000000010000500100008078"), `"""x"""`},
		{"jsonb_reserved_container6", "jsonb", gistHex(t, "4000000001000040040000e000000040"), "[[]]"},
		{"jsonb_reserved_container7", "jsonb", gistHex(t, "4000000001000040040000f000000040"), "[[]]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
				for _, q := range []string{"SET datestyle TO 'ISO, MDY'", "CREATE TABLE gist_include(p point,v " + tc.typ + ")", "CREATE INDEX gist_include_idx ON gist_include USING gist(p) INCLUDE(v)"} {
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
				}
				data := gistAppend(gistBox(), tc.datum, 4, false)
				gistTyped(t, p, b, c, gistImage(1, gistTuple(data, nil)), "gist_include_idx", `(p) INCLUDE (v)=("(4,5),(1,2)") INCLUDE (`+tc.want+`)`)
			})
		})
	}
	t.Run("composite_and_enum", func(t *testing.T) {
		gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			for _, q := range []string{"CREATE TYPE gist_part.first_row AS (i integer)", "CREATE TYPE gist_part.second_row AS (t text)", "CREATE TYPE gist_part.first_enum AS ENUM ('first')", "CREATE TYPE gist_part.second_enum AS ENUM ('second')", "CREATE TABLE gist_include(p point,r gist_part.first_row,e gist_part.first_enum)", "CREATE INDEX gist_include_idx ON gist_include USING gist(p) INCLUDE(r,e)"} {
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
			}
			oid := gistTypeOID(t, p, c, "gist_part.second_row")
			var enum uint32
			if err := c.QueryRowContext(p.Ctx, "SELECT e.oid FROM pg_enum e JOIN pg_type t ON t.oid=e.enumtypid JOIN pg_namespace n ON n.oid=t.typnamespace WHERE n.nspname='gist_part' AND t.typname='second_enum' AND e.enumlabel='second'").Scan(&enum); err != nil {
				t.Fatal(err)
			}
			datum := gistCompositeNative(oid, 1, nil, brinShort([]byte{'a', 0, 'b'}))
			data := gistAppend(gistBox(), datum, 8, false)
			data = gistAppend(data, brinLE32(enum), 4, false)
			gistTyped(t, p, b, c, gistImage(1, gistTuple(data, nil)), "gist_include_idx", `(p) INCLUDE (r, e)=("(4,5),(1,2)") INCLUDE ("(a)", second)`)
		})
	})
}

func TestReferencePageinspectGISTNestedRecordQuoting(t *testing.T) {
	gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		for _, q := range []string{
			"CREATE TYPE gist_part.quote_inner AS (n integer)",
			"CREATE TYPE gist_part.quote_middle AS (v gist_part.quote_inner)",
			"CREATE TYPE gist_part.quote_outer AS (v gist_part.quote_middle)",
			"CREATE TABLE gist_quote(p point, v gist_part.quote_outer)",
			"CREATE INDEX gist_quote_idx ON gist_quote USING gist(p) INCLUDE(v)",
		} {
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
		}
		data := brinLE32(7)
		for _, name := range []string{"quote_inner", "quote_middle", "quote_outer"} {
			data = gistCompositeNative(gistTypeOID(t, p, c, "gist_part."+name), 1, nil, data)
		}
		page := gistImage(1, gistTuple(gistAppend(gistBox(), data, 8, false), nil))
		s := gistStep(2, page, [][]any{{int64(1), "(65538,3)", int64(116), false, `(p) INCLUDE (v)=("(4,5),(1,2)") INCLUDE ("(""(""""(7)"""")"")")`}})
		s.Args[1] = "gist_quote_idx"
		gistBoth(t, p, b, c, gistMetadata(s, b.PG, false))
	})
}

func TestReferencePageinspectGISTDroppedComposite(t *testing.T) {
	gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		for _, q := range []string{"CREATE TYPE gist_part.native_row AS (a integer,b text,c integer)", "CREATE TABLE gist_include(p point,v gist_part.native_row)", "CREATE INDEX gist_include_idx ON gist_include USING gist(p) INCLUDE(v)"} {
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
		}
		oid := gistTypeOID(t, p, c, "gist_part.native_row")
		data := append(append(brinLE32(7), brinShort([]byte("x"))...), 0, 0)
		data = append(data, brinLE32(9)...)
		page := gistImage(1, gistTuple(gistAppend(gistBox(), gistCompositeNative(oid, 3, nil, data), 8, false), nil))
		q := gistQuery(2)
		st, err := c.PrepareContext(p.Ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		held := fixture.HeldStatement{Executor: c, Statement: st, SQL: q}
		check := func(want string) {
			s := gistStep(2, page, [][]any{{int64(1), "(65538,3)", int64(76), false, want}})
			s.Args[1] = "gist_include_idx"
			gistBoth(t, p, b, c, s)
			fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
		}
		check(`(p) INCLUDE (v)=("(4,5),(1,2)") INCLUDE ("(7,x,9)")`)
		fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("ALTER TYPE gist_part.native_row DROP ATTRIBUTE b", 0))
		check(`(p) INCLUDE (v)=("(4,5),(1,2)") INCLUDE ("(7,9)")`)
	})
}

func TestReferencePageinspectGISTDroppedPhysicalLayouts(t *testing.T) {
	cases := []struct {
		name, gone, body string
		bitmap           []byte
		itemlen          int64
		domain           bool
	}{
		{"fixed", "bigint", "080706050403020107000000", nil, 76, false},
		{"short_varlena", "text", "096f6c6407000000", nil, 72, false},
		{"null_varlena", "text", "07000000", []byte{2}, 68, false},
		{"deleted_domain", "gist_part.gone_domain", "080706050403020107000000", nil, 76, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
				if tc.domain {
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("CREATE DOMAIN gist_part.gone_domain AS bigint", 0))
				}
				for _, q := range []string{"CREATE TYPE gist_part.drop_pair AS (gone " + tc.gone + ",keep integer)", "CREATE TABLE gist_include(p point,v gist_part.drop_pair)", "CREATE INDEX gist_include_idx ON gist_include USING gist(p) INCLUDE(v)", "ALTER TYPE gist_part.drop_pair DROP ATTRIBUTE gone"} {
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
				}
				if tc.domain {
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("DROP DOMAIN gist_part.gone_domain", 0))
				}
				oid := gistTypeOID(t, p, c, "gist_part.drop_pair")
				datum := gistCompositeNative(oid, 2, tc.bitmap, gistHex(t, tc.body))
				page := gistImage(1, gistTuple(gistAppend(gistBox(), datum, 8, false), nil))
				s := gistStep(2, page, [][]any{{int64(1), "(65538,3)", tc.itemlen, false, `(p) INCLUDE (v)=("(4,5),(1,2)") INCLUDE ("(7)")`}})
				s.Args[1] = "gist_include_idx"
				gistBoth(t, p, b, c, gistMetadata(s, b.PG, false))
			})
		})
	}
}
