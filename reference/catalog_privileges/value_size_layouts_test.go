package reference_test

import (
	"testing"
	"stuntgres/reference/fixture"
)

func TestReferenceValueSizeLayouts(t *testing.T) {
	// REL_18_6 native layouts; all constants are independently expected,
	// deliberately including places where send/output lengths are different.
	for _,tc:=range []struct { expression string;size int64 }{
		{"'1'::oid",4},{"'1'::xid",4},{"'1'::xid8",8},{"'0/1'::pg_lsn",8},
		{"'abc'::name",64},{"1::real",4},{"1::double precision",8},
		{"DATE '2000-01-01'",4},{"TIME '12:00'",8},{"TIMETZ '12:00+00'",12},
		{"TIMESTAMP '2000-01-01 00:00'",8},{"TIMESTAMPTZ '2000-01-01 00:00+00'",8},{"INTERVAL '1 day'",16},
		{"'00000000-0000-0000-0000-000000000001'::uuid",16},
		{"'00:11:22:33:44:55'::macaddr",6},{"'00:11:22:33:44:55:66:77'::macaddr8",8},
		{"'0'::numeric",6},{"'NaN'::numeric",6},{"'Infinity'::numeric",6},{"'1.2300'::numeric",10},{"'1e256'::numeric",10},
		{"'127.0.0.1'::inet",10},{"'::1'::inet",22},{"'127.0.0.0/24'::cidr",10},
		{"B''::varbit",8},{"B'1'",9},{"B'101010101'",10},
		{`' { "a" : 1 } '::json`,17},{"'<x />'::xml",9},
		{"'null'::jsonb",12},{"'{}'::jsonb",8},{"'[]'::jsonb",8},
		{`'"abc"'::jsonb`,15},{"'1'::jsonb",20},{`'{"a":1}'::jsonb`,28},{`'[1,"a",null]'::jsonb`,29},
		{"'{}'::integer[]",16},{"'{1,2}'::integer[]",32},{"'{1,NULL}'::integer[]",36},
		{"'{{1,2},{3,4}}'::integer[]",48},{"'[0:1]={1,2}'::integer[]",32},
		{`'{a,bbb}'::text[]`,40},{`'{a,NULL,bbb}'::text[]`,48},
		{"''::int2vector",24},{"''::oidvector",24},
		{"'1 2'::int2vector",28},{"'1 2'::oidvector",32},
		{"ROW(1::integer)",28},{"ROW(1::integer,'abc'::text)",32},{"ROW(NULL::integer,NULL::text)",24},
		{"'empty'::int4range",9},{"'[1,3)'::int4range",17},{"'(,)'::int4range",9},{"'[1,)'::int4range",13},
		{"'[1,3)'::int8range",25},{"'[1,3)'::numrange",19},{"'[2000-01-01,2000-01-03)'::daterange",17},
		{"'{}'::int4multirange",12},{"'{[1,3)}'::int4multirange",24},{"'{[1,3),[5,7)}'::int4multirange",36},{"'{[1,3),[3,7)}'::int4multirange",24},
		{"''::tsvector",8},{"'abc'::tsvector",15},{"'abc:1'::tsvector",20},{"'a:1 bbb:2'::tsvector",30},
		{"''::tsquery",8},{"'abc'::tsquery",24},{"'a & b'::tsquery",48},{"'a <2> b'::tsquery",48},
		{"'$'::jsonpath",16},{"'$.a'::jsonpath",30},{`'"abc"'::jsonpath`,24},{"'1'::jsonpath",24},
		{"'1 + 2'::jsonpath",56},{"'$[*]'::jsonpath",24},{"'$.type()'::jsonpath",24},{"'$.**'::jsonpath",32},
		{"'(1,2)'::point",16},{"'[(1,2),(3,4)]'::lseg",32},{"'{1,2,3}'::line",24},{"'(1,2),(3,4)'::box",32},
		{"'<(1,2),3>'::circle",24},{"'[(1,2),(3,4)]'::path",48},{"'((0,0),(1,0),(0,1))'::polygon",88},
		{"'1:4:'::pg_snapshot",24},{"'1:4:2,3'::pg_snapshot",40},{"'1:4:'::txid_snapshot",24},{"'1:4:2,3'::txid_snapshot",40},
	} {
		t.Run(tc.expression,func(t *testing.T) {
			p:=fixture.NewScenario(t)
			s:=valueSizeTriple(tc.expression,tc.size);p.Step(t,s);p.Step(t,fixture.Prepared(s))
		})
	}
}

func TestReferenceValueSizeExtensions(t *testing.T) {
	for _,extension:=range []struct {name string;cases []struct {expression string;size int64}}{
		{"cube",[]struct {expression string;size int64}{{"'(1,2)'::cube",24},{"'(1,2),(3,4)'::cube",40}}},
		{"hstore",[]struct {expression string;size int64}{{"''::hstore",8},{"'a=>b'::hstore",18},{"'a=>NULL'::hstore",17}}},
		{"citext",[]struct {expression string;size int64}{{"'AbC'::citext",7}}},
		{"seg",[]struct {expression string;size int64}{{"'1 .. 2'::seg",12}}},
		{"ltree",[]struct {expression string;size int64}{{"'a.b'::ltree",24},{"'*'::lquery",32},{"'a|bb.*{2,3}'::lquery",80},{"'a'::ltxtquery",22},{"'a & bb'::ltxtquery",49}}},
		{"intarray",[]struct {expression string;size int64}{{"'1'::query_int",16},{"'1 & 2'::query_int",32}}},
	} {
		t.Run(extension.name,func(t *testing.T) {
			p:=fixture.NewScenario(t);p.Step(t,fixture.Exec("CREATE EXTENSION "+extension.name,0))
			for _,tc:=range extension.cases { s:=valueSizeTriple(tc.expression,tc.size);p.Step(t,s);p.Step(t,fixture.Prepared(s)) }
		})
	}
}
