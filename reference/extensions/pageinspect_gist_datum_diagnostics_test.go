package reference_test

import (
	"database/sql"
	"stuntgres/reference/fixture"
	"testing"
)

// These are allocated-safe type-output errors, not C-unsafe offset/operator
// experiments. Full logical diagnostics are independently source-specified.
func TestReferencePageinspectGISTDatumDiagnostics(t *testing.T) {
	cases := []struct {
		name, typ, code, message, detail string
		datum                            []byte
	}{
		{"range_missing", "int4range", "42704", "type with OID 4294967000 does not exist", "", gistRange(4294967000, nil, 1)},
		{"range_wrong", "int4range", "XX000", "type 23 is not a range type", "", gistRange(23, nil, 1)},
		{"multirange_missing", "int4multirange", "42704", "type with OID 4294967000 does not exist", "", brinLong(append(brinLE32(4294967000), brinLE32(0)...))},
		{"multirange_wrong", "int4multirange", "XX000", "type 23 is not a multirange type", "", brinLong(append(brinLE32(23), brinLE32(0)...))},
		{"array_missing", "integer[]", "XX000", "cache lookup failed for type 4294967000", "", gistArrayNative(4294967000, 1, brinLE32(7))},
		{"int2vector_element", "int2vector", "42804", "array is not a valid int2vector", "", gistHex(t, "700000000100000000000000bc0200000200000000000000f9ff2a00")},
		{"int2vector_short_pointer", "int2vector", "42804", "array is not a valid int2vector", "", brinShort(gistHex(t, "0100000000000000150000000200000000000000f9ff2a00"))},
		{"int2vector_compressed_pointer", "int2vector", "42804", "array is not a valid int2vector", "", brinCompressed(0, gistHex(t, "0001000000000000000015000000020000000000000000f9ff2a00"), 24)},
		{"jsonb_container", "jsonb", "XX000", "unknown type of jsonb container", "", brinLong(brinLE32(0))},
		{"jsonb_key", "jsonb", "XX000", "unexpected jsonb type as object key", "", gistHex(t, "4000000001000020000000b0000000c0")},
		{"jsonpath_type", "jsonpath", "XX000", "unrecognized jsonpath item type: 255", "", gistHex(t, "4000000001000080ff00000000000000")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
				for _, q := range []string{"CREATE TABLE gist_include(p point,v " + tc.typ + ")", "CREATE INDEX gist_include_idx ON gist_include USING gist(p) INCLUDE(v)"} {
					fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
				}
				page := gistImage(1, gistTuple(gistAppend(gistBox(), tc.datum, 4, false), nil))
				s := gistError(2, page, tc.code, tc.message, tc.detail)
				s.Args[1] = "gist_include_idx"
				q := gistQuery(2)
				st, err := c.PrepareContext(p.Ctx, q)
				if err != nil {
					t.Fatal(err)
				}
				defer st.Close()
				held := fixture.HeldStatement{Executor: c, Statement: st, SQL: q}
				gistBoth(t, p, b, c, s)
				fixture.RunStep(t, p.Ctx, held, b.Recorder, s)
				// The error neither populates descriptor tables nor poisons later calls.
				gistBoth(t, p, b, c, fixture.Select("SELECT count(*) AS n FROM gist_include", []string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))
				fixture.RunStep(t, p.Ctx, held, b.Recorder, gistStep(2, gistImage(1, gistPointTuple()), gistRows(t, 2)))
			})
		})
	}
	t.Run("composite_enum", func(t *testing.T) {
		gistCase(t, func(t *testing.T, p *fixture.Pair, b fixture.Backend, c *sql.Conn) {
			for _, q := range []string{"CREATE TYPE gist_part.native_row AS (i integer)", "CREATE TYPE gist_part.mood AS ENUM ('quiet')", "CREATE TABLE gist_records(p point,v gist_part.native_row)", "CREATE INDEX gist_records_idx ON gist_records USING gist(p) INCLUDE(v)", "CREATE TABLE gist_enums(p point,v gist_part.mood)", "CREATE INDEX gist_enums_idx ON gist_enums USING gist(p) INCLUDE(v)"} {
				fixture.RunStep(t, p.Ctx, c, b.Recorder, fixture.Exec(q, 0))
			}
			for _, tc := range []struct {
				oid           uint32
				code, message string
			}{{4294967000, "42704", "type with OID 4294967000 does not exist"}, {23, "42809", "type integer is not composite"}, {2249, "42809", "record type has not been registered"}} {
				raw := gistCompositeNative(tc.oid, 0, nil, nil)
				s := gistError(2, gistImage(1, gistTuple(gistAppend(gistBox(), raw, 8, false), nil)), tc.code, tc.message, "")
				s.Args[1] = "gist_records_idx"
				gistBoth(t, p, b, c, s)
			}
			s := gistError(2, gistImage(1, gistTuple(append(gistBox(), brinLE32(4294967000)...), nil)), "22P03", "invalid internal value for enum: 4294967000", "")
			s.Args[1] = "gist_enums_idx"
			gistBoth(t, p, b, c, s)
		})
	})
}
