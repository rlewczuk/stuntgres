package enginetests

import (
	"context"
	"errors"
	"strings"
	"testing"
	"stuntgres/internal/sqltype"
)

// Expectations are derived from REL_18_6 typlen and the released structs in
// numeric.c, array.h, ts_type.h, jsonpath.c, geo_decls.h and xid8funcs.c.
// Neither the datum writer nor the function under test supplies expected sizes.
func TestDatumSizeLayouts(t *testing.T) {
	types := txidSnapshotTypes()
	ctx := context.Background()
	for _, tc := range []struct { id sqltype.ID; input string; size int32 }{
		{sqltype.Bool,"true",1}, {sqltype.Char,"a",1}, {sqltype.Int2,"1",2},
		{sqltype.Int4,"1",4}, {sqltype.Int8,"1",8}, {sqltype.Oid,"1",4},
		{sqltype.Xid,"1",4}, {sqltype.Cid,"1",4}, {sqltype.Xid8,"1",8},
		{sqltype.PgLSN,"0/1",8}, {sqltype.Float4,"1",4}, {sqltype.Float8,"1",8},
		{sqltype.Money,"1",8}, {sqltype.Date,"2000-01-01",4},
		{sqltype.Time,"12:00",8}, {sqltype.Timetz,"12:00+00",12},
		{sqltype.Timestamp,"2000-01-01 00:00",8}, {sqltype.Timestamptz,"2000-01-01 00:00+00",8},
		{sqltype.Interval,"1 day",16}, {sqltype.UUID,"00000000-0000-0000-0000-000000000001",16},
		{sqltype.Macaddr,"00:11:22:33:44:55",6}, {sqltype.Macaddr8,"00:11:22:33:44:55:66:77",8},
		{sqltype.Tid,"(1,2)",6}, {sqltype.Name,"abc",64},
		{sqltype.Text,"",4}, {sqltype.Text,"abc",7}, {sqltype.Text,"é",6},
		{sqltype.VarChar,"abc",7}, {sqltype.BPChar,"abc  ",9}, {sqltype.Refcursor,"abc",7},
		{sqltype.Bytea,`\x0001ff`,7}, {sqltype.Bytea,`\x`,4},
		{sqltype.JSON,` { "a" : 1 } `,17}, {sqltype.XML,"<x />",9},
		{sqltype.Numeric,"0",6}, {sqltype.Numeric,"NaN",6}, {sqltype.Numeric,"Infinity",6},
		{sqltype.Numeric,"1.2300",10}, {sqltype.Numeric,"1e256",10},
		{sqltype.Numeric,"0.0000000000000000000000000000000000000000000000000000000000000001",10},
		{sqltype.Inet,"127.0.0.1",10}, {sqltype.Cidr,"127.0.0.0/24",10}, {sqltype.Inet,"::1",22},
		{sqltype.Bit,"",8}, {sqltype.Bit,"1",9}, {sqltype.VarBit,"10101010",9}, {sqltype.VarBit,"101010101",10},
		{sqltype.JSONB,"null",12}, {sqltype.JSONB,"{}",8}, {sqltype.JSONB,"[]",8},
		{sqltype.JSONB,`"abc"`,15}, {sqltype.JSONB,"1",20}, {sqltype.JSONB,`{"a":1}`,28},
		{sqltype.JSONB,`[1,"a",null]`,29},
		{sqltype.Point,"(1,2)",16}, {sqltype.Lseg,"[(1,2),(3,4)]",32},
		{sqltype.Line,"{1,2,3}",24}, {sqltype.Box,"(1,2),(3,4)",32},
		{sqltype.Circle,"<(1,2),3>",24}, {sqltype.Path,"[(1,2),(3,4)]",48},
		{sqltype.Path,"((1,2),(3,4))",48}, {sqltype.Polygon,"((0,0),(1,0),(0,1))",88},
		{sqltype.PgSnapshot,"1:4:",24}, {sqltype.PgSnapshot,"1:4:2,3",40},
		{sqltype.TxidSnapshot,"1:4:",24}, {sqltype.TxidSnapshot,"1:4:2,3",40},
		{sqltype.Int2Vector,"",24}, {sqltype.OidVector,"",24},
		{sqltype.Int2Vector,"1 2",28}, {sqltype.OidVector,"1 2",32},
		{1007,"{}",16}, {1007,"{1,2}",32}, {1007,"{1,NULL}",36},
		{1007,"[0:1]={1,2}",32}, {1007,"{{1,2},{3,4}}",48},
		{1009,`{a,bbb}`,40}, {1009,`{a,NULL,bbb}`,48},
		{sqltype.Int4Range,"empty",9}, {sqltype.Int4Range,"[1,3)",17},
		{sqltype.Int4Range,"(,)",9}, {sqltype.Int4Range,"[1,)",13},
		{sqltype.Int8Range,"[1,3)",25}, {sqltype.NumRange,"[1,3)",19},
		{sqltype.Int4Multirange,"{}",12}, {sqltype.Int4Multirange,"{[1,3)}",24},
		{sqltype.Int4Multirange,"{[1,3),[5,7)}",36},
		{sqltype.Int4Multirange,"{[1,3),[3,7)}",24},
		{sqltype.TSVector,"",8}, {sqltype.TSVector,"abc",15}, {sqltype.TSVector,"abc:1",20},
		{sqltype.TSVector,"a:1 bbb:2",30}, {sqltype.TSQuery,"",8},
		{sqltype.TSQuery,"abc",24}, {sqltype.TSQuery,"a & b",48}, {sqltype.TSQuery,"a <2> b",48},
		{sqltype.JSONPath,"$",16}, {sqltype.JSONPath,"$.a",30},
		{sqltype.JSONPath,`"abc"`,24}, {sqltype.JSONPath,"1",24},
		{sqltype.JSONPath,"1 + 2",56}, {sqltype.JSONPath,"$[*]",24},
		{sqltype.JSONPath,"$.type()",24}, {sqltype.JSONPath,"$.**",32},
	} {
		t.Run(types[tc.id].Name()+"/"+tc.input, func(t *testing.T) {
			v, err := types[tc.id].Input(ctx,tc.input,-1)
			if err != nil { t.Fatal(err) }
			got, err := sqltype.DatumSize(ctx,v)
			if err != nil || got != tc.size { t.Fatal("size",got,"want",tc.size,err) }
			if v.DatumCompression() != "" { t.Fatal("fresh compression") }
			if _, ok := v.DatumToastChunkID(); ok { t.Fatal("invented external datum") }
		})
	}
}

func TestDatumSizeRepresentation(t *testing.T) {
	types := txidSnapshotTypes(); ctx := context.Background(); d := types[sqltype.Text]
	for _, length := range []int{0,3,126,127} {
		v := sqltype.String(d, strings.Repeat("a",length))
		for _, policy := range []string{"p","x","m","e"} {
			packed, err := sqltype.PackDatum(ctx,v,policy); if err != nil { t.Fatal(err) }
			want := int32(length+4); if policy != "p" && length <=126 { want -=3 }
			got, err := sqltype.DatumSize(ctx,packed); if err != nil || got !=want { t.Fatal(policy,length,got,want,err) }
			fresh, _ := sqltype.DatumSize(ctx,v); if fresh !=int32(length+4) { t.Fatal("packing mutated source") }
			if same, err := packed.SamePayload(ctx, v); err != nil || !same { t.Fatal("SamePayload distinguished packed from fresh", same, err) }
			copy, err := packed.Retag(d); if err != nil { t.Fatal(err) }; got,_ = sqltype.DatumSize(ctx,copy); if got !=want { t.Fatal("retag lost representation") }
			plain, err := sqltype.PackDatum(ctx,copy,"p"); if err != nil { t.Fatal(err) }; got,_ = sqltype.DatumSize(ctx,plain); if got !=want { t.Fatal("PLAIN expanded incoming short datum") }
		}
	}
	for _, image := range []struct { raw string; size int32; method string }{
		{string([]byte{9})+"abc",4,""},
		{string([]byte{28,0,0,0})+"abc",7,""},
		// Four-byte outer header, tcinfo(raw payload size3, method0),
		// PGLZ control byte followed by three uncompressed literals.
		{string([]byte{50,0,0,0,3,0,0,0,0})+"abc",12,"pglz"},
		{string([]byte{50,0,0,0,3,0,0,64,48})+"abc",12,"lz4"},
	} {
		v,end,err := sqltype.NativeDatum(image.raw,0,d.Usage()); if err != nil || end != len(image.raw) { t.Fatal("native image",end,err) }
		n,err := sqltype.DatumSize(ctx,v); if err != nil || n!=image.size || v.DatumCompression()!=image.method { t.Fatal(n,image,err) }
	}
	v := sqltype.String(d,"abc")
	short, err := sqltype.RestoreInlineDatum(ctx,v,"short"); if err != nil { t.Fatal(err) }
	if form,err := sqltype.InlineReplayForm(ctx,short,"p"); err !=nil || form!="short" { t.Fatal(form,err) }
	if form,err := sqltype.InlineReplayForm(ctx,short,"x"); err !=nil || form!="" { t.Fatal(form,err) }
	if form,err := sqltype.InlineReplayForm(ctx,v,"x"); err !=nil || form!="long" { t.Fatal(form,err) }
	if form,err := sqltype.InlineReplayForm(ctx,v,"p"); err !=nil || form!="" { t.Fatal(form,err) }
	if form,err := sqltype.InlineReplayForm(ctx,v,""); err !=nil || form!="long" { t.Fatal(form,err) }
	for _, form := range []string{"compressed","pglz","external",""} { if _,err := sqltype.RestoreInlineDatum(ctx,v,form);err==nil { t.Fatal("untrusted form accepted",form) } }
	if _,err := sqltype.RestoreInlineDatum(ctx,sqltype.String(d,strings.Repeat("a",127)),"short");err==nil { t.Fatal("impossible short form") }
	cancelled,cancel := context.WithCancel(ctx);cancel()
	if _,err := sqltype.DatumSize(cancelled,v);!errors.Is(err,context.Canceled) { t.Fatal(err) }
}
