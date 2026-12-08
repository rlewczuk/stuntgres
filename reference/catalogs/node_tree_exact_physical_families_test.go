package reference_test

import (
	"strings"
	"testing"

	"stuntgres/reference/fixture"
)

// These images are independent REL_18_6 physical-layout transcriptions. A zero
// run abbreviates literal padding, never a native encoder or evaluated value.
func ntePhysicalZeros(n int) string { return strings.TrimSpace(strings.Repeat("0 ", n)) }

func TestReferenceNodeTreeExactRepresentationPhysicalFamilies(t *testing.T) {
	byval := fixture.NodeTreeIntDatum
	byref := nteByrefConst
	for _, tc := range []struct{ name, typ, value, payload string }{
		{"char_high_bit", `"char"`, `'\200'::"char"`, byval(18, 1, "-128 -1 -1 -1 -1 -1 -1 -1")},
		{"oid_high_bit", "oid", "'4294967295'::oid", byval(26, 4, "-1 -1 -1 -1 0 0 0 0")},
		{"xid", "xid", "'4294967295'::xid", byval(28, 4, "-1 -1 -1 -1 0 0 0 0")},
		{"cid", "cid", "'4294967295'::cid", byval(29, 4, "-1 -1 -1 -1 0 0 0 0")},
		{"xid8", "xid8", "'18446744073709551615'::xid8", byval(5069, 8, "-1 -1 -1 -1 -1 -1 -1 -1")},
		{"lsn", "pg_lsn", "'FFFFFFFF/FFFFFFFF'::pg_lsn", byval(3220, 8, "-1 -1 -1 -1 -1 -1 -1 -1")},
		{"money_negative", "money", "'-0.01'::money", byval(790, 8, "-1 -1 -1 -1 -1 -1 -1 -1")},
		{"float4_negative_zero", "real", "'-0'::real", byval(700, 4, "0 0 0 -128 -1 -1 -1 -1")},
		{"float4_infinity", "real", "'Infinity'::real", byval(700, 4, "0 0 -128 127 0 0 0 0")},
		{"float4_negative_infinity", "real", "'-Infinity'::real", byval(700, 4, "0 0 -128 -1 -1 -1 -1 -1")},
		{"float4_nan", "real", "'NaN'::real", byval(700, 4, "0 0 -64 127 0 0 0 0")},
		{"float8_negative_zero", "double precision", "'-0'::float8", byval(701, 8, "0 0 0 0 0 0 0 -128")},
		{"float8_infinity", "double precision", "'Infinity'::float8", byval(701, 8, "0 0 0 0 0 0 -16 127")},
		{"float8_negative_infinity", "double precision", "'-Infinity'::float8", byval(701, 8, "0 0 0 0 0 0 -16 -1")},
		{"float8_nan", "double precision", "'NaN'::float8", byval(701, 8, "0 0 0 0 0 0 -8 127")},
		{"numeric_scale", "numeric", "'1.00'::numeric", byref(1700, 0, -1, 8, "32 0 0 0 0 -127 1 0")},
		{"numeric_scale_one", "numeric", "'1.0'::numeric", byref(1700, 0, -1, 8, "32 0 0 0 -128 -128 1 0")},
		{"numeric_negative", "numeric", "'-1'::numeric", byref(1700, 0, -1, 8, "32 0 0 0 0 -96 1 0")},
		{"numeric_long_scale", "numeric", "'0.0000000000000000000000000000000000000000000000000000000000000001'::numeric", byref(1700, 0, -1, 10, "40 0 0 0 64 0 -16 -1 1 0")},
		{"numeric_long_weight", "numeric", "'1e256'::numeric", byref(1700, 0, -1, 10, "40 0 0 0 0 0 64 0 1 0")},
		{"numeric_nan", "numeric", "'NaN'::numeric", byref(1700, 0, -1, 6, "24 0 0 0 0 -64")},
		{"numeric_infinity", "numeric", "'Infinity'::numeric", byref(1700, 0, -1, 6, "24 0 0 0 0 -48")},
		{"numeric_negative_infinity", "numeric", "'-Infinity'::numeric", byref(1700, 0, -1, 6, "24 0 0 0 0 -16")},
		{"refcursor", "refcursor", "'é'::refcursor", byref(1790, 0, -1, 6, "24 0 0 0 -61 -87")},
		{"json_whitespace", "json", "' {\"a\": 1} '::json", byref(114, 0, -1, 14, "56 0 0 0 32 123 34 97 34 58 32 49 125 32")},
		{"xml", "xml", "'<a/>'::xml", byref(142, 0, -1, 8, "32 0 0 0 60 97 47 62")},
		{"varbit_partial", "varbit", "B'10101'::varbit", "{RELABELTYPE :arg " + byref(1560, 0, -1, 9, "36 0 0 0 5 0 0 0 -88") + " :resulttype 1562 :resulttypmod -1 :resultcollid 0 :relabelformat 1 :location -1}"},
		{"varbit_multibyte", "varbit", "B'100000001'::varbit", "{RELABELTYPE :arg " + byref(1560, 0, -1, 10, "40 0 0 0 9 0 0 0 -128 -128") + " :resulttype 1562 :resulttypmod -1 :resultcollid 0 :relabelformat 1 :location -1}"},
		{"date_negative", "date", "DATE '1999-12-31'", byval(1082, 4, "-1 -1 -1 -1 -1 -1 -1 -1")},
		{"date_infinity", "date", "'infinity'::date", byval(1082, 4, "-1 -1 -1 127 0 0 0 0")},
		{"date_negative_infinity", "date", "'-infinity'::date", byval(1082, 4, "0 0 0 -128 -1 -1 -1 -1")},
		{"timestamp_negative", "timestamp", "TIMESTAMP '1999-12-31 23:59:59.999999'", byval(1114, 8, "-1 -1 -1 -1 -1 -1 -1 -1")},
		{"timestamptz", "timestamptz", "TIMESTAMPTZ '2000-01-01 01:00:00+01'", byval(1184, 8, ntePhysicalZeros(8))},
		{"timestamp_infinity", "timestamp", "'infinity'::timestamp", byval(1114, 8, "-1 -1 -1 -1 -1 -1 -1 127")},
		{"timestamp_negative_infinity", "timestamp", "'-infinity'::timestamp", byval(1114, 8, "0 0 0 0 0 0 0 -128")},
		{"time_microsecond", "time", "TIME '00:00:00.000001'", byval(1083, 8, "1 0 0 0 0 0 0 0")},
		{"timetz_nonzero_zone", "timetz", "TIMETZ '00:00:00+01'", byref(1266, 0, 12, 12, "0 0 0 0 0 0 0 0 -16 -15 -1 -1")},
		{"interval_mixed", "interval", "INTERVAL '-1 month 2 days -00:00:00.000001'", byref(1186, 0, 16, 16, "-1 -1 -1 -1 -1 -1 -1 -1 2 0 0 0 -1 -1 -1 -1")},
		{"cidr", "cidr", "'192.0.2.0/24'::cidr", byref(650, 0, -1, 10, "40 0 0 0 2 24 -64 0 2 0")},
		{"inet_ipv6", "inet", "'::1/128'::inet", byref(869, 0, -1, 22, "88 0 0 0 3 -128 "+ntePhysicalZeros(15)+" 1")},
		{"macaddr8", "macaddr8", "'00:01:02:03:04:05:80:ff'::macaddr8", byref(774, 0, 8, 8, "0 1 2 3 4 5 -128 -1")},
		{"tid", "tid", "'(65538,3)'::tid", byref(27, 0, 6, 6, "1 0 2 0 3 0")},
		{"snapshot_empty", "pg_snapshot", "'1:4:'::pg_snapshot", byref(5038, 0, -1, 24, "96 0 0 0 0 0 0 0 1 0 0 0 0 0 0 0 4 0 0 0 0 0 0 0")},
		{"snapshot", "pg_snapshot", "'1:4:2,2,3'::pg_snapshot", byref(5038, 0, -1, 40, "-96 0 0 0 2 0 0 0 1 0 0 0 0 0 0 0 4 0 0 0 0 0 0 0 2 0 0 0 0 0 0 0 3 0 0 0 0 0 0 0")},
		{"txid_snapshot", "txid_snapshot", "'1:4:2'::txid_snapshot", byref(2970, 0, -1, 32, "-128 0 0 0 1 0 0 0 1 0 0 0 0 0 0 0 4 0 0 0 0 0 0 0 2 0 0 0 0 0 0 0")},
		{"point", "point", "'(1,0)'::point", byref(600, 0, 16, 16, "0 0 0 0 0 0 -16 63 "+ntePhysicalZeros(8))},
		{"lseg", "lseg", "'[(0,0),(1,0)]'::lseg", byref(601, 0, 32, 32, ntePhysicalZeros(16)+" 0 0 0 0 0 0 -16 63 "+ntePhysicalZeros(8))},
		{"line", "line", "'{1,0,-1}'::line", byref(628, 0, 24, 24, "0 0 0 0 0 0 -16 63 "+ntePhysicalZeros(8)+" 0 0 0 0 0 0 -16 -65")},
		{"box", "box", "'(0,0),(1,1)'::box", byref(603, 0, 32, 32, "0 0 0 0 0 0 -16 63 0 0 0 0 0 0 -16 63 "+ntePhysicalZeros(16))},
		{"circle", "circle", "'<(0,0),1>'::circle", byref(718, 0, 24, 24, ntePhysicalZeros(16)+" 0 0 0 0 0 0 -16 63")},
		{"path", "path", "'[(0,0),(1,0)]'::path", byref(602, 0, -1, 48, "-64 0 0 0 2 0 0 0 "+ntePhysicalZeros(24)+" 0 0 0 0 0 0 -16 63 "+ntePhysicalZeros(8))},
		{"polygon", "polygon", "'((0,0),(1,0),(0,1))'::polygon", byref(604, 0, -1, 88, "96 1 0 0 3 0 0 0 0 0 0 0 0 0 -16 63 0 0 0 0 0 0 -16 63 "+ntePhysicalZeros(32)+" 0 0 0 0 0 0 -16 63 "+ntePhysicalZeros(16)+" 0 0 0 0 0 0 -16 63")},
		{"tsvector_empty", "tsvector", "''::tsvector", byref(3614, 0, -1, 8, "32 0 0 0 0 0 0 0")},
		{"tsvector", "tsvector", "'a'::tsvector", byref(3614, 0, -1, 13, "52 0 0 0 1 0 0 0 2 0 0 0 97")},
		{"tsvector_position", "tsvector", "'a:1A'::tsvector", byref(3614, 0, -1, 18, "72 0 0 0 1 0 0 0 3 0 0 0 97 0 1 0 1 -64")},
		{"tsquery_empty", "tsquery", "''::tsquery", byref(3615, 0, -1, 8, "32 0 0 0 0 0 0 0")},
		{"range_empty", "int4range", "'empty'::int4range", byref(3904, 0, -1, 9, "36 0 0 0 64 15 0 0 1")},
		{"range_infinite", "int4range", "'(,)'::int4range", byref(3904, 0, -1, 9, "36 0 0 0 64 15 0 0 24")},
		{"multirange_empty", "int4multirange", "'{}'::int4multirange", byref(4451, 0, -1, 12, "48 0 0 0 99 17 0 0 0 0 0 0")},
		{"array_empty", "integer[]", "'{}'::integer[]", byref(1007, 0, -1, 16, "64 0 0 0 0 0 0 0 0 0 0 0 23 0 0 0")},
		{"array_lower_bound", "integer[]", "'[0:1]={1,2}'::integer[]", byref(1007, 0, -1, 32, "-128 0 0 0 1 0 0 0 0 0 0 0 23 0 0 0 2 0 0 0 0 0 0 0 1 0 0 0 2 0 0 0")},
		{"array_dimensions", "integer[]", "'{{1,2},{3,4}}'::integer[]", byref(1007, 0, -1, 48, "-64 0 0 0 2 0 0 0 0 0 0 0 23 0 0 0 2 0 0 0 2 0 0 0 1 0 0 0 1 0 0 0 1 0 0 0 2 0 0 0 3 0 0 0 4 0 0 0")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := fixture.NewScenario(t)
			for _, b := range p.Backends() {
				t.Run(b.Name, func(t *testing.T) {
					nodeTreeExec(t, p, b, "CREATE TABLE nte_extra(v "+tc.typ+" DEFAULT "+tc.value+")")
					fixture.NodeTreeRoutes(t, p, b, "SELECT adbin FROM pg_attrdef WHERE adrelid='nte_extra'::regclass", tc.payload, nil, "")
					fixture.RunStep(t, p.Ctx, b.DB, b.Recorder, fixture.Select("SELECT count(*) AS n FROM nte_extra", []string{"n"}, []string{"INT8"}, [][]any{{int64(0)}}))
				})
			}
		})
	}
}
