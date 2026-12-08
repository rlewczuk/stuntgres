package enginetests

import (
	"context"
	"errors"
	"strings"
	"testing"

	"stuntgres/internal/sqltype"
	"stuntgres/internal/util"
)

func exactTreeTypes() map[sqltype.ID]*sqltype.Descriptor {
	types := make(map[sqltype.ID]*sqltype.Descriptor)
	for _, d := range sqltype.Builtins() {
		types[d.ID()] = d
	}
	return types
}
func exactTreeCheck(t *testing.T, p *sqltype.NodeTreePayload, want string) {
	t.Helper()
	for range 2 {
		n, err := p.PayloadSize(context.Background())
		if err != nil || n != uint64(len(want)) {
			t.Fatalf("payload count = %d, %v; want %d", n, err, len(want))
		}
		bytes, err := p.AppendPayload(context.Background(), nil)
		if err != nil || string(bytes) != want {
			t.Fatalf("payload = %s, %v; want %s", bytes, err, want)
		}
	}
}
func TestNodeTreeExactRepresentationPayload(t *testing.T) {
	p, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeSQLValueFunction,
		sqltype.NodeTreeInt(4), sqltype.NodeTreeUint(1184), sqltype.NodeTreeInt(2), sqltype.NodeTreeLocation())
	if err != nil {
		t.Fatal(err)
	}
	exactTreeCheck(t, p, "{SQLVALUEFUNCTION :op 4 :type 1184 :typmod 2 :location -1}")
	exactTreeCheck(t, sqltype.NewNodeTreeEmpty(), "<>")
	list, err := sqltype.NewNodeTreeList(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	exactTreeCheck(t, list, "({SQLVALUEFUNCTION :op 4 :type 1184 :typmod 2 :location -1} <>)")
	exactTreeCheck(t, sqltype.NewNodeTreeBitmap(9, 1, 9), "(b 1 9)")
	exactTreeCheck(t, sqltype.NewNodeTreeBitmap(), "(b)")
	exactTreeCheck(t, sqltype.NewNodeTreeIntList(-2147483648, 2147483647), "(i -2147483648 2147483647)")
	exactTreeCheck(t, sqltype.NewNodeTreeOidList(0, 4294967295), "(o 0 4294967295)")
}
func TestNodeTreeExactRepresentationConst(t *testing.T) {
	types := exactTreeTypes()
	for _, tc := range []struct {
		id          sqltype.ID
		input, want string
	}{
		{sqltype.Int4, "1", "{CONST :consttype 23 :consttypmod -1 :constcollid 0 :constlen 4 :constbyval true :constisnull false :location -1 :constvalue 4 [ 1 0 0 0 0 0 0 0 ]}"},
		{sqltype.Int4, "-1", "{CONST :consttype 23 :consttypmod -1 :constcollid 0 :constlen 4 :constbyval true :constisnull false :location -1 :constvalue 4 [ -1 -1 -1 -1 -1 -1 -1 -1 ]}"},
		{sqltype.Text, "é", "{CONST :consttype 25 :consttypmod -1 :constcollid 100 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 6 [ 24 0 0 0 -61 -87 ]}"},
		{sqltype.Float4, "-1", "{CONST :consttype 700 :consttypmod -1 :constcollid 0 :constlen 4 :constbyval true :constisnull false :location -1 :constvalue 4 [ 0 0 -128 -65 -1 -1 -1 -1 ]}"},
		{sqltype.JSONB, `{"é":1}`, "{CONST :consttype 3802 :consttypmod -1 :constcollid 0 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 28 [ 112 0 0 0 1 0 0 32 2 0 0 -128 10 0 0 16 -61 -87 0 0 32 0 0 0 0 -128 1 0 ]}"},
		{sqltype.JSONPath, "$.x", "{CONST :consttype 4072 :consttypmod -1 :constcollid 0 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 30 [ 120 0 0 0 1 0 0 -128 27 0 0 0 8 0 0 0 25 0 0 0 0 0 0 0 1 0 0 0 120 0 ]}"},
	} {
		t.Run(tc.input+"/"+types[tc.id].DiagnosticName(), func(t *testing.T) {
			d := types[tc.id]
			v, err := d.Input(context.Background(), tc.input, -1)
			if err != nil {
				t.Fatal(err)
			}
			p, err := sqltype.NewNodeTreeConst(context.Background(), d.Usage(), v)
			if err != nil {
				t.Fatal(err)
			}
			exactTreeCheck(t, p, tc.want)
		})
	}
	d := types[sqltype.Int4]
	p, err := sqltype.NewNodeTreeConst(context.Background(), d.Usage(), sqltype.Null(d))
	if err != nil {
		t.Fatal(err)
	}
	exactTreeCheck(t, p, "{CONST :consttype 23 :consttypmod -1 :constcollid 0 :constlen 4 :constbyval true :constisnull true :location -1 :constvalue <>}")
}
func TestNodeTreeExactRepresentationTokens(t *testing.T) {
	for _, tc := range []struct{ text, want string }{
		{"", `""`}, {"é", "é"}, {"1x", `\1x`}, {"-.x", `\-.x`},
		{"<x", `\<x`}, {"\"x", `\"x`}, {"a b(c){d}\\e", `a\ b\(c\)\{d\}\\e`},
	} {
		p, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeAlias, sqltype.NodeTreeToken(tc.text), sqltype.NodeTreeChild(nil))
		if err != nil {
			t.Fatal(err)
		}
		exactTreeCheck(t, p, "{ALIAS :aliasname "+tc.want+" :colnames <>}")
	}
}
func TestNodeTreeExactRepresentationAuthority(t *testing.T) {
	if _, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeKind(255)); err == nil {
		t.Fatal("unknown tag accepted")
	}
	if _, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeSQLValueFunction, sqltype.NodeTreeInt(4)); err == nil {
		t.Fatal("truncated node accepted")
	}
	if _, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeSQLValueFunction, sqltype.NodeTreeInt(4), sqltype.NodeTreeToken("1184"), sqltype.NodeTreeInt(2), sqltype.NodeTreeLocation()); err == nil {
		t.Fatal("wrong field kind accepted")
	}
	if _, err := sqltype.NewNodeTreeList(&sqltype.NodeTreePayload{}); err == nil {
		t.Fatal("unchecked child accepted")
	}
	for _, bad := range []string{"\x00", "\xff"} {
		if _, err := sqltype.NewNodeTreeString(bad); err == nil {
			t.Fatal("invalid token accepted")
		}
	}
	a, b := exactTreeTypes()[sqltype.Int4], exactTreeTypes()[sqltype.Int4]
	foreign, err := sqltype.Integer(b, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sqltype.NewNodeTreeConst(context.Background(), a.Usage(), foreign); err == nil {
		t.Fatal("foreign descriptor accepted")
	}
}
func TestNodeTreeExactRepresentationCountAllocations(t *testing.T) {
	types := exactTreeTypes()
	d := types[sqltype.Text]
	p, err := sqltype.NewNodeTreeConst(context.Background(), d.Usage(), sqltype.String(d, strings.Repeat("é", 2048)))
	if err != nil {
		t.Fatal(err)
	}
	children := make([]*sqltype.NodeTreePayload, 257)
	for i := range children {
		children[i] = p
	}
	list, err := sqltype.NewNodeTreeList(children...)
	if err != nil {
		t.Fatal(err)
	}
	for _, root := range []*sqltype.NodeTreePayload{p, list} {
		var failure error
		// Repeated reads and first reads are measured separately. Every call
		// in the first-read sample gets a distinct, preconstructed root,
		// including the allocation helper's warmup and all three samples.
		for _, calls := range []int{1, 100} {
			allocations, _ := util.AllocationsPerCall(calls, func() { _, failure = root.PayloadSize(context.Background()) })
			if failure != nil || allocations != 0 {
				t.Fatalf("count allocations = %d, error %v", allocations, failure)
			}
		}
		const calls = 10
		fresh := make([]*sqltype.NodeTreePayload, 3*calls+1)
		for i := range fresh {
			fresh[i], err = sqltype.NewNodeTreeList(root)
			if err != nil {
				t.Fatal(err)
			}
		}
		index := 0
		allocations, _ := util.AllocationsPerCall(calls, func() {
			_, failure = fresh[index].PayloadSize(context.Background())
			index++
		})
		if failure != nil || allocations != 0 {
			t.Fatalf("first count allocations = %d, error %v", allocations, failure)
		}
	}
}

type exactTreeCancelContext struct {
	context.Context
	remaining int
}

func (c *exactTreeCancelContext) Err() error {
	c.remaining--
	if c.remaining <= 0 {
		return context.Canceled
	}
	return nil
}
func TestNodeTreeExactRepresentationCancellation(t *testing.T) {
	types := exactTreeTypes()
	d := types[sqltype.Text]
	p, err := sqltype.NewNodeTreeConst(context.Background(), d.Usage(), sqltype.String(d, strings.Repeat("é", 4096)))
	if err != nil {
		t.Fatal(err)
	}
	ctx := &exactTreeCancelContext{Context: context.Background(), remaining: 15}
	if n, err := p.PayloadSize(ctx); n != 0 || !errors.Is(err, context.Canceled) {
		t.Fatal("partial canceled count", n, err)
	}
	dst := []byte("prefix")
	ctx = &exactTreeCancelContext{Context: context.Background(), remaining: 15}
	if got, err := p.AppendPayload(ctx, dst); string(got) != "prefix" || !errors.Is(err, context.Canceled) {
		t.Fatal("partial canceled output", string(got), err)
	}
	if _, err := p.PayloadSize(context.Background()); err != nil {
		t.Fatal("cancellation poisoned payload", err)
	}
}
