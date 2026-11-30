package reference_test

import (
	"database/sql"
	"encoding/binary"
	"strings"
	"stuntgres/reference/fixture"
	"testing"
)

func gistTyped(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn, page []byte, index, want string) {
	t.Helper()
	tupleOffset := int(binary.LittleEndian.Uint32(page[24:]) & 0x7fff)
	size := int(binary.LittleEndian.Uint16(page[tupleOffset+6:]) & 0x1fff)
	s := gistStep(2, page, [][]any{{int64(1), "(65538,3)", int64(size), false, want}})
	s.Args[1] = index
	gistBoth(t, p, b, c, gistMetadata(s, b.PG, false))
}
func gistRange(oid uint32, data []byte, flags byte) []byte {
	return brinLong(append(append(brinLE32(oid), data...), flags))
}
func TestReferencePageinspectGISTDatums(t *testing.T) {
	cases := []struct {
		name, typ, col, class string
		data                  []byte
		want                  string
	}{
		{"point", "point", "p", "", gistBox(), `(p)=("(4,5),(1,2)")`},
		{"box", "box", "p", "", gistBox(), `(p)=("(4,5),(1,2)")`},
		{"polygon", "polygon", "p", "", gistBox(), `(p)=("(4,5),(1,2)")`},
		{"circle", "circle", "p", "", gistBox(), `(p)=("(4,5),(1,2)")`},
		{"tsquery", "tsquery", "q", "", brinLE64(0xfffffffffffffff9), `(q)=(-7)`},
		{"vector_array", "tsvector", "v", "", brinLong(append(append(brinLE32(1), brinLE32(123)...), brinLE32(456)...)), `(v)=("2 unique words")`},
		{"vector_short", "tsvector", "v", "", brinShort(append(append(brinLE32(1), brinLE32(123)...), brinLE32(456)...)), `(v)=("2 unique words")`},
		{"vector_all", "tsvector", "v", "", brinLong(brinLE32(6)), `(v)=("all true bits")`},
		{"vector_signature", "tsvector", "v", "", brinShort(append(brinLE32(2), 1, 128)), `(v)=("2 true bits, 14 false bits")`},
		{"int4range", "int4range", "r", "", gistRange(3904, append(brinLE32(1), brinLE32(5)...), 2), `(r)=("[1,5)")`},
		{"range_not_canonicalized", "int4range", "r", "", gistRange(3904, append(brinLE32(1), brinLE32(5)...), 4), `(r)=("(1,5]")`},
		{"range_empty", "int4range", "r", "", gistRange(3904, nil, 1), `(r)=(empty)`},
		{"range_infinite", "int4range", "r", "", gistRange(3904, nil, 0x18), `(r)=("(,)")`},
		{"range_contains_empty", "int4range", "r", "", gistRange(3904, append(brinLE32(1), brinLE32(5)...), 0x82), `(r)=("[1,5)")`},
		{"int4multirange", "int4multirange", "r", "", gistRange(3904, append(brinLE32(1), brinLE32(5)...), 2), `(r)=("[1,5)")`},
		{"int8range", "int8range", "r", "", gistRange(3926, append(brinLE64(1), brinLE64(5)...), 2), `(r)=("[1,5)")`},
		{"daterange", "daterange", "r", "", gistRange(3912, append(brinLE32(0), brinLE32(2)...), 2), `(r)=("[2000-01-01,2000-01-03)")`},
		{"tsrange", "tsrange", "r", "", gistRange(3908, append(brinLE64(0), brinLE64(1000000)...), 2), `(r)=("[""2000-01-01 00:00:00"",""2000-01-01 00:00:01"")")`},
		{"inet_storage_output", "inet", "n", "inet_ops", brinShort([]byte{2, 24, 32, 192, 0, 2, 7}), `(n)=(32.192.0.2/24)`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
				for _, q := range []string{"SET TIME ZONE 'UTC'", "SET datestyle TO 'ISO, MDY'", "CREATE TABLE gist_datum(" + tc.col + " " + tc.typ + ")", "CREATE INDEX gist_datum_idx ON gist_datum USING gist(" + tc.col + " " + tc.class + ")"} {
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
				}
				gistTyped(t, p, b, c, gistImage(1, gistTuple(tc.data, nil)), "gist_datum_idx", tc.want)
				gistBoth(t, p, b, c, fixture.Select("SELECT count(*) AS n FROM gist_datum", []string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))
			})
		})
	}
	t.Run("numrange", func(t *testing.T) {
		gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			for _, q := range []string{"CREATE TABLE gist_range(r numrange)", "CREATE INDEX gist_range_idx ON gist_range USING gist(r)"} {
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
			}
			// First short numeric ends at relative byte 13; second is packed as well.
			bounds := append(brinShort(brinWords(0x8000, 1)), brinShort(brinWords(0x8000, 5))...)
			gistTyped(t, p, b, c, gistImage(1, gistTuple(gistRange(3906, bounds, 2), nil)), "gist_range_idx", `(r)=("[1,5)")`)
		})
	})
	t.Run("custom_range", func(t *testing.T) {
		gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			for _, q := range []string{"CREATE TYPE gist_part.realrange AS RANGE (subtype=double precision)", "CREATE TABLE gist_range(r gist_part.realrange)", "CREATE INDEX gist_range_idx ON gist_range USING gist(r)"} {
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
			}
			var oid uint32
			if err := c.QueryRowContext(p.Ctx, "SELECT 'gist_part.realrange'::regtype::oid").Scan(&oid); err != nil {
				t.Fatal(err)
			}
			gistTyped(t, p, b, c, gistImage(1, gistTuple(gistRange(oid, append(brinLE64(0x3ff8000000000000), brinLE64(0x4004000000000000)...), 2), nil)), "gist_range_idx", `(r)=("[1.5,2.5)")`)
		})
	})
	t.Run("multirange_storage_alignment", func(t *testing.T) {
		gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("CREATE TABLE gist_mixed(v tsvector, r int4multirange)", 0))
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("CREATE INDEX gist_mixed_idx ON gist_mixed USING gist(v,r)", 0))
			// The packed gtsvector occupies offsets 8–16. The opclass's
			// anyrange storage is aligned at 24, not at offset 20 as int4range
			// would be. The embedded 3904 still selects int4range output.
			data := gistHex(t, "13010000007b0000000000000000000044000000400f0000010000000500000002")
			s := gistStep(2, gistImage(1, gistTuple(data, nil)), [][]any{{int64(1), "(65538,3)", int64(41), false, `(v, r)=("1 unique words", "[1,5)")`}})
			s.Args[1] = "gist_mixed_idx"
			gistBoth(t, p, b, c, gistMetadata(s, b.PG, false))
		})
	})
	t.Run("include", testGistInclude)
	t.Run("descriptor_lifetime", func(t *testing.T) {
		gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			for _, q := range []string{"CREATE TABLE gist_box(p box)", "CREATE INDEX gist_box_idx ON gist_box USING gist(p)", "CREATE TABLE gist_included(p point,t text)", "CREATE INDEX gist_included_idx ON gist_included USING gist(p) INCLUDE(t)"} {
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
			}
			q := gistQuery(2)
			st, err := c.PrepareContext(p.Ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			held := fixture.HeldStatement{Executor: c, Statement: st, SQL: q}
			for _, index := range []string{"gist_idx", "gist_box_idx", "gist_included_idx", "gist_idx"} {
				data := gistBox()
				want := `(p)=("(4,5),(1,2)")`
				if index == "gist_included_idx" {
					data = append(data, brinShort([]byte("not rows"))...)
					want = `(p) INCLUDE (t)=("(4,5),(1,2)") INCLUDE ("not rows")`
				}
				s := gistStep(2, gistImage(1, gistTuple(data, nil)), [][]any{{int64(1), "(65538,3)", int64(8 + len(data)), false, want}})
				s.Args[1] = index
				fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
			}
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec("ALTER TABLE gist_data RENAME COLUMN p TO renamed", 0))
			s := gistStep(2, gistImage(1, gistPointTuple()), [][]any{{int64(1), "(65538,3)", int64(40), false, `(renamed)=("(4,5),(1,2)")`}})
			fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
		})
	})
}

// Native attribute alignment is relative to the beginning of IndexTupleData.
func gistAppend(data, value []byte, align int, short bool) []byte {
	if !short {
		for (8+len(data))%align != 0 {
			data = append(data, 0)
		}
	}
	return append(data, value...)
}
func testGistInclude(t *testing.T) {
	gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
		for _, q := range []string{"CREATE TABLE gist_include(p point,t text,i integer,b boolean)", "CREATE INDEX gist_include_idx ON gist_include USING gist(p) INCLUDE(t,i,b)"} {
			fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
		}
		for _, tc := range []struct {
			value, want string
			long        bool
		}{{"", `""`, false}, {"null", "null", false}, {"a b", `"a b"`, false}, {"a,b", `"a,b"`, false}, {"(a)", `"(a)"`, false}, {`a"b`, `"a""b"`, false}, {`a\b`, `"a\\b"`, false}, {"long header", `"long header"`, true}} {
			text := brinShort([]byte(tc.value))
			if tc.long {
				text = brinLong([]byte(tc.value))
			}
			data := gistAppend(gistBox(), text, 4, !tc.long)
			data = gistAppend(data, brinLE32(42), 4, false)
			data = append(data, 1)
			gistTyped(t, p, b, c, gistImage(1, gistTuple(data, nil)), "gist_include_idx", `(p) INCLUDE (t, i, b)=("(4,5),(1,2)") INCLUDE (`+tc.want+`, 42, t)`)
		}
		// A fixed four-byte bitmap exists even with only four attributes. Only p
		// and b are nonnull: null attributes consume neither bytes nor alignment.
		gistTyped(t, p, b, c, gistImage(1, gistTuple(append(gistBox(), 0), []byte{9, 0, 0, 0})), "gist_include_idx", `(p) INCLUDE (t, i, b)=("(4,5),(1,2)") INCLUDE (null, null, f)`)
		gistTyped(t, p, b, c, gistImage(1, gistTuple(nil, []byte{0, 0, 0, 0})), "gist_include_idx", `(p) INCLUDE (t, i, b)=(null) INCLUDE (null, null, null)`)
		gistTyped(t, p, b, c, gistImage(0, gistPointTuple()), "gist_include_idx", `(p)=("(4,5),(1,2)")`)
		for _, method := range []uint32{0, 1} {
			payload := []byte{2, 'A', 15, 1, 81}
			if method == 1 {
				payload = []byte{0x1f, 'A', 1, 0, 75, 0x50, 'A', 'A', 'A', 'A', 'A'}
			}
			data := append(gistBox(), brinCompressed(method, payload, 100)...)
			data = gistAppend(data, brinLE32(7), 4, false)
			data = append(data, 0)
			gistTyped(t, p, b, c, gistImage(1, gistTuple(data, nil)), "gist_include_idx", `(p) INCLUDE (t, i, b)=("(4,5),(1,2)") INCLUDE (`+strings.Repeat("A", 100)+`, 7, f)`)
		}
	})
}
