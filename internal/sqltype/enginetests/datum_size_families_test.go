package enginetests

import (
	"context"
	"errors"
	"testing"
	"stuntgres/internal/sqltype"
)

func TestDatumSizeExtensions(t *testing.T) {
	ctx:=context.Background()
	for _,tc:=range []struct { name string; factory func(sqltype.ID,string,string)(*sqltype.Descriptor,error); input string; size int32 }{
		{"cube",sqltype.Cube,"(1,2)",24}, {"cube",sqltype.Cube,"(1,2),(3,4)",40},
		{"hstore",sqltype.Hstore,"",8}, {"hstore",sqltype.Hstore,"a=>b",18}, {"hstore",sqltype.Hstore,"a=>NULL",17},
		{"citext",sqltype.Citext,"AbC",7}, {"seg",sqltype.Seg,"1 .. 2",12},
		{"ltree",sqltype.Ltree,"",8}, {"ltree",sqltype.Ltree,"a.b",24},
		{"lquery",sqltype.Lquery,"*",32}, {"lquery",sqltype.Lquery,"a|bb.*{2,3}",80},
		{"ltxtquery",sqltype.Ltxtquery,"a",22}, {"ltxtquery",sqltype.Ltxtquery,"a & bb",49},
		{"query_int",sqltype.QueryInt,"1",16}, {"query_int",sqltype.QueryInt,"1 & 2",32},
	} {
		t.Run(tc.name+"/"+tc.input,func(t *testing.T) {
			d,err:=tc.factory(90001,tc.name,tc.name);if err!=nil { t.Fatal(err) }
			v,err:=d.Input(ctx,tc.input,-1);if err!=nil { t.Fatal(err) }
			got,err:=sqltype.DatumSize(ctx,v);if err!=nil || got!=tc.size { t.Fatal(got,tc.size,err) }
		})
	}
}

func TestDatumSizeCompositeDomainEnumStatistics(t *testing.T) {
	types:=txidSnapshotTypes();ctx:=context.Background()
	int4,text:=types[sqltype.Int4],types[sqltype.Text]
	one,err:=sqltype.Integer(int4,1);if err!=nil { t.Fatal(err) };abc:=sqltype.String(text,"abc")
	measure:=func(v sqltype.Value,want int32) { t.Helper();got,err:=sqltype.DatumSize(ctx,v);if err!=nil||got!=want { t.Fatal(got,want,err) } }
	for _,tc:=range []struct { members []sqltype.CompositeMember; fields []sqltype.Value; size int32 }{
		{[]sqltype.CompositeMember{{Attribute:1,Name:"i",Usage:int4.Usage()}},[]sqltype.Value{one},28},
		{[]sqltype.CompositeMember{{Attribute:1,Name:"i",Usage:int4.Usage()},{Attribute:2,Name:"t",Usage:text.Usage()}},[]sqltype.Value{one,abc},32},
		{[]sqltype.CompositeMember{{Attribute:1,Name:"i",Usage:int4.Usage()},{Attribute:2,Name:"t",Usage:text.Usage()}},[]sqltype.Value{sqltype.Null(int4),sqltype.Null(text)},24},
		{[]sqltype.CompositeMember{{Attribute:1,Name:"i",Usage:int4.Usage()},{Attribute:3,Name:"t",Usage:text.Usage()}},[]sqltype.Value{one,abc},32},
	} {
		d,err:=sqltype.Composite(90001,"pair","pair",0,tc.members);if err!=nil { t.Fatal(err) }
		v,err:=sqltype.CompositeValue(d,tc.fields);if err!=nil { t.Fatal(err) };measure(v,tc.size)
	}
	enum,err:=sqltype.Enum(90002,"state","state",[]string{"one"});if err!=nil { t.Fatal(err) }
	v,err:=enum.Input(ctx,"one",-1);if err!=nil { t.Fatal(err) };measure(v,4)
	domain,err:=sqltype.Domain(90003,"size_domain","size_domain",text.Usage());if err!=nil { t.Fatal(err) }
	v,err=domain.Input(ctx,"abc",-1);if err!=nil { t.Fatal(err) };measure(v,7)
	for _,tc:=range []struct{id sqltype.ID;size int32}{{sqltype.PgNDistinct,32},{sqltype.PgDependencies,30}} {
		v,err:=sqltype.StatisticsValue(types[tc.id],[]sqltype.StatisticsItem{{Attributes:[]int16{1,2},Value:1}});if err!=nil { t.Fatal(err) };measure(v,tc.size)
	}
	var dictionaries [8][]sqltype.Value;dictionaries[0]=[]sqltype.Value{one}
	v,err=sqltype.StatisticsMCVBuild(ctx,types[sqltype.PgMCVList],[]sqltype.Usage{int4.Usage()},dictionaries,[]sqltype.StatisticsMCVItem{{Frequency:1,BaseFrequency:1}})
	if err!=nil { t.Fatal(err) }
	// Released one-dimension framing38 + int4 dictionary4 + item19 + outer4.
	measure(v,65)
}

type datumSizeTreeOwner struct {
	structural string
	payload    *sqltype.NodeTreePayload
}

func (o datumSizeTreeOwner) StructuralOutput(context.Context) (string, error) { return o.structural, nil }
func (o datumSizeTreeOwner) PostgresNodeTree() *sqltype.NodeTreePayload       { return o.payload }

func TestDatumSizeNodeTree(t *testing.T) {
	types := txidSnapshotTypes()
	ctx := context.Background()
	treeType := types[sqltype.PgNodeTree]

	// Exact released witness: {SQLVALUEFUNCTION :op 4 :type 1184 :typmod 2 :location -1}
	// is 58 UTF-8 bytes; native StructuralOutput has a deliberately different length.
	sqlValueFn, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeSQLValueFunction,
		sqltype.NodeTreeInt(4), sqltype.NodeTreeUint(1184), sqltype.NodeTreeInt(2), sqltype.NodeTreeLocation())
	if err != nil { t.Fatal(err) }
	v, err := sqltype.Tree(treeType, datumSizeTreeOwner{structural: "native-debug-output-different-length", payload: sqlValueFn})
	if err != nil { t.Fatal(err) }
	if got, err := sqltype.DatumSize(ctx, v); err != nil || got != 62 { t.Fatal("fresh node_tree size", got, "want 62", err) }
	short, err := sqltype.PackDatum(ctx, v, "x")
	if err != nil { t.Fatal(err) }
	if got, err := sqltype.DatumSize(ctx, short); err != nil || got != 59 { t.Fatal("short node_tree size", got, "want 59", err) }
	plain, err := sqltype.PackDatum(ctx, v, "p")
	if err != nil { t.Fatal(err) }
	if got, err := sqltype.DatumSize(ctx, plain); err != nil || got != 62 { t.Fatal("plain node_tree size", got, "want 62", err) }
	if form, err := sqltype.InlineReplayForm(ctx, short, "p"); err != nil || form != "short" { t.Fatal("inline replay short form", form, err) }
	if form, err := sqltype.InlineReplayForm(ctx, short, "x"); err != nil || form != "" { t.Fatal("inline replay ext short form", form, err) }
	if form, err := sqltype.InlineReplayForm(ctx, plain, "x"); err != nil || form != "long" { t.Fatal("inline replay long form", form, err) }
	if form, err := sqltype.InlineReplayForm(ctx, plain, "p"); err != nil || form != "" { t.Fatal("inline replay plain long form", form, err) }
	restoredShort, err := sqltype.RestoreInlineDatum(ctx, v, "short")
	if err != nil { t.Fatal(err) }
	if got, err := sqltype.DatumSize(ctx, restoredShort); err != nil || got != 59 { t.Fatal("restored short size", got, err) }

	// Scalar Const (> 126 payload bytes -> 147 + 4 = 151, never short-packed).
	one, err := sqltype.Integer(types[sqltype.Int4], 1)
	if err != nil { t.Fatal(err) }
	constPayload, err := sqltype.NewNodeTreeConst(ctx, types[sqltype.Int4].Usage(), one)
	if err != nil { t.Fatal(err) }
	constVal, err := sqltype.Tree(treeType, datumSizeTreeOwner{structural: "1", payload: constPayload})
	if err != nil { t.Fatal(err) }
	if got, err := sqltype.DatumSize(ctx, constVal); err != nil || got != 151 { t.Fatal("const node_tree size", got, "want 151", err) }
	constPacked, err := sqltype.PackDatum(ctx, constVal, "x")
	if err != nil { t.Fatal(err) }
	if got, err := sqltype.DatumSize(ctx, constPacked); err != nil || got != 151 { t.Fatal("large const must stay 4-byte varlena", got, err) }
	if _, err := sqltype.RestoreInlineDatum(ctx, constVal, "short"); err == nil { t.Fatal("impossible short form accepted for 147-byte node_tree") }

	// Partition bound witness: {PARTITIONBOUNDSPEC :strategy h :is_default false :modulus 4 :remainder 1 :listdatums <> :lowerdatums <> :upperdatums <> :location -1} -> 134 bytes -> 138.
	partPayload, err := sqltype.NewNodeTreeNode(sqltype.NodeTreePartitionBoundSpec,
		sqltype.NodeTreeChar('h'), sqltype.NodeTreeBool(false), sqltype.NodeTreeInt(4), sqltype.NodeTreeInt(1),
		sqltype.NodeTreeChild(nil), sqltype.NodeTreeChild(nil), sqltype.NodeTreeChild(nil), sqltype.NodeTreeLocation())
	if err != nil { t.Fatal(err) }
	partVal, err := sqltype.Tree(treeType, datumSizeTreeOwner{structural: "hash", payload: partPayload})
	if err != nil { t.Fatal(err) }
	if got, err := sqltype.DatumSize(ctx, partVal); err != nil || got != 138 { t.Fatal("partition bound size", got, "want 138", err) }

	// List witness: ({SQLVALUEFUNCTION ...}) -> 60 bytes -> 64 fresh, 61 short.
	listPayload, err := sqltype.NewNodeTreeList(sqlValueFn)
	if err != nil { t.Fatal(err) }
	listVal, err := sqltype.Tree(treeType, datumSizeTreeOwner{structural: "list", payload: listPayload})
	if err != nil { t.Fatal(err) }
	if got, err := sqltype.DatumSize(ctx, listVal); err != nil || got != 64 { t.Fatal("list node_tree size", got, "want 64", err) }

	// Grouping-only StatisticsRetainedTreeValue lacks exact payload authority and must fail.
	retained, err := sqltype.StatisticsRetainedTreeValue(treeType.Usage(), "{SQLVALUEFUNCTION :op 4 :type 1184 :typmod 2 :location -1}")
	if err != nil { t.Fatal(err) }
	if _, err := sqltype.DatumSize(ctx, retained); err == nil { t.Fatal("grouping-only retained tree accepted for datum sizing") }

	// Cancellation must propagate cleanly.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := sqltype.DatumSize(cancelled, v); !errors.Is(err, context.Canceled) { t.Fatal("cancelled node_tree size", err) }
}
