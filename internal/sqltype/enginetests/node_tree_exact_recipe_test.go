package enginetests

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"stuntgres/internal/sqltype"
)

type nativeTreeOnly struct{}

func (nativeTreeOnly) StructuralOutput(context.Context) (string, error) { return "native", nil }

type capturedUnitTree struct {
	nativeTreeOnly
	root *sqltype.NodeTreePayload
}

func (t *capturedUnitTree) PostgresNodeTree() *sqltype.NodeTreePayload { return t.root }

func TestNodeTreeExactRepresentationDatumAuthority(t *testing.T) {
	types := exactTreeTypes()
	typ := types[sqltype.PgNodeTree]
	ctx := t.Context()
	root, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeSQLValueFunction,
		sqltype.NodeTreeInt(4), sqltype.NodeTreeType(types[sqltype.Timestamptz]), sqltype.NodeTreeInt(2), sqltype.NodeTreeLocation())
	if err != nil {
		t.Fatal(err)
	}
	owner := &capturedUnitTree{root: root}
	foreign := *typ
	for _, tc := range []struct {
		typ   *sqltype.Descriptor
		owner sqltype.StructuralTree
	}{
		{&foreign, owner},
		{typ, nativeTreeOnly{}},
		{typ, &capturedUnitTree{}},
		{typ, &capturedUnitTree{root: new(sqltype.NodeTreePayload)}},
	} {
		if v, err := sqltype.Tree(tc.typ, tc.owner); err == nil || v.Type() != nil {
			t.Fatal("invalid authority reached a datum", v.Type(), err)
		}
	}
	v, err := sqltype.Tree(typ, owner)
	if err != nil {
		t.Fatal(err)
	}
	// Reading exact authority must borrow the retained payload rather than
	// consulting the carrier again or deriving a count from native output.
	owner.root = nil
	if size, err := v.NodeTreePayloadSize(ctx); err != nil || size != 58 || v.ExactNodeTree() != root {
		t.Fatal("incorrect retained payload", size, err)
	}
	if text, err := typ.Output(ctx, v); err != nil || text != "native" {
		t.Fatal("changed native output", text, err)
	}
	domain, err := sqltype.Domain(90001, "tree_domain", "tree_domain", typ.Usage())
	if err != nil {
		t.Fatal(err)
	}
	wrapped, err := domain.Wrap(v)
	if err != nil || wrapped.ExactNodeTree() != root {
		t.Fatal("domain wrapping lost authentic authority", err)
	}
	retagged, err := v.Retag(exactTreeTypes()[sqltype.PgNodeTree])
	if err != nil || retagged.ExactNodeTree() != root {
		t.Fatal("compatible retag changed immutable backing", err)
	}
	if _, ok := v.StatisticsRetainedTree(); ok {
		t.Fatal("exact authority mistaken for grouping-only statistics")
	}
	group, err := sqltype.StatisticsRetainedTreeValue(typ.Usage(), "native")
	if err != nil {
		t.Fatal(err)
	}
	if key, ok := group.StatisticsRetainedTree(); !ok || key != "native" || group.ExactNodeTree() != nil {
		t.Fatal("grouping-only authority changed", key, ok)
	}
	for _, absent := range []sqltype.Value{group, sqltype.Null(typ)} {
		if _, err := absent.NodeTreePayloadSize(ctx); err == nil {
			t.Fatal("count granted without a non-NULL typed root")
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if n, err := v.NodeTreePayloadSize(canceled); n != 0 || !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation published a result", n, err)
	}
	if n, err := v.NodeTreePayloadSize(ctx); n != 58 || err != nil {
		t.Fatal("cancellation poisoned immutable replay", n, err)
	}
}

func TestNodeTreeExactRepresentationRecipeRelocation(t *testing.T) {
	ctx := t.Context()
	source, dest := exactTreeTypes(), exactTreeTypes()
	makeConst := func(types map[sqltype.ID]*sqltype.Descriptor, oid uint32) *sqltype.NodeTreePayload {
		v, err := sqltype.RegprocValue(types[sqltype.Regproc], oid)
		if err != nil {
			t.Fatal(err)
		}
		p, err := sqltype.NewNodeTreeConst(ctx, v.Type().Usage(), v)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	args, err := sqltype.NewNodeTreeList(makeConst(source, 255))
	if err != nil {
		t.Fatal(err)
	}
	root, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeFuncExpr,
		sqltype.NodeTreeUint(999), sqltype.NodeTreeType(source[sqltype.Int4]), sqltype.NodeTreeBool(false),
		sqltype.NodeTreeBool(false), sqltype.NodeTreeInt(0), sqltype.NodeTreeUint(0), sqltype.NodeTreeUint(0),
		sqltype.NodeTreeChild(args), sqltype.NodeTreeLocation())
	if err != nil {
		t.Fatal(err)
	}
	enc := sqltype.NodeTreeRecipeEncoder{
		Type: func(_ context.Context, typ *sqltype.Descriptor) (uint32, error) {
			if typ != source[sqltype.Int4] {
				t.Fatal("lost source descriptor ownership")
			}
			return 0, nil
		},
		Identity: func(_ context.Context, kind sqltype.NodeTreeIdentityKind, id uint32) (uint32, error) {
			if kind != sqltype.NodeTreeIdentityRoutine || id != 999 {
				t.Fatal("lost routine identity", kind, id)
			}
			return 1, nil
		},
		Const: func(_ context.Context, _ *sqltype.NodeTreePayload, usage sqltype.Usage, v sqltype.Value) (uint32, error) {
			id, err := v.ProcedureOID()
			if usage.Type != source[sqltype.Regproc] || err != nil || id != 255 {
				t.Fatal("lost semantic Const provenance", id, err)
			}
			return 2, nil
		},
	}
	dec := sqltype.NodeTreeRecipeDecoder{
		Type: func(_ context.Context, token uint32) (*sqltype.Descriptor, error) {
			if token != 0 {
				t.Fatal("wrong type reference", token)
			}
			return dest[sqltype.Int4], nil
		},
		Identity: func(_ context.Context, kind sqltype.NodeTreeIdentityKind, token uint32) (uint32, error) {
			if kind != sqltype.NodeTreeIdentityRoutine || token != 1 {
				t.Fatal("wrong routine reference", kind, token)
			}
			return 10001, nil
		},
		Const: func(_ context.Context, token uint32) (*sqltype.NodeTreePayload, error) {
			if token != 2 {
				t.Fatal("wrong Const reference", token)
			}
			return makeConst(dest, 257), nil
		},
	}
	r, err := sqltype.ExportNodeTreeRecipe(ctx, root, enc)
	if err != nil {
		t.Fatal(err)
	}
	wire, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var copied sqltype.NodeTreeRecipe
	if err := json.Unmarshal(wire, &copied); err != nil {
		t.Fatal(err)
	}
	p, err := sqltype.ImportNodeTreeRecipe(ctx, &copied, dec)
	if err != nil || p.RecipeKind() != sqltype.NodeTreeRecipeScalar {
		t.Fatal("destination recipe", p, err)
	}
	const want = "{FUNCEXPR :funcid 10001 :funcresulttype 23 :funcretset false :funcvariadic false :funcformat 0 :funccollid 0 :inputcollid 0 :args ({CONST :consttype 24 :consttypmod -1 :constcollid 0 :constlen 4 :constbyval true :constisnull false :location -1 :constvalue 4 [ 1 1 0 0 0 0 0 0 ]}) :location -1}"
	exactTreeCheck(t, p, want)
	copied.Fields[0].Number = new(int64)
	if p, err := sqltype.ImportNodeTreeRecipe(ctx, &copied, dec); err == nil || p != nil {
		t.Fatal("mixed identity token and arbitrary OID accepted")
	}
	copied.Fields[0].Number = nil
	copied.Fields[7].Child.Children[0] = &copied
	if p, err := sqltype.ImportNodeTreeRecipe(ctx, &copied, dec); err == nil || p != nil {
		t.Fatal("cyclic recipe accepted")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if p, err := sqltype.ImportNodeTreeRecipe(canceled, r, dec); !errors.Is(err, context.Canceled) || p != nil {
		t.Fatal("cancellation published a replay result", err)
	}
	if p, err := sqltype.ImportNodeTreeRecipe(ctx, r, dec); err != nil || p == nil {
		t.Fatal("later replay failed", err)
	}
}

func TestNodeTreeExactRepresentationQueryLevel(t *testing.T) {
	ctx := t.Context()
	integer := exactTreeTypes()[sqltype.Int4]
	node := func(kind sqltype.NodeTreeKind, fields ...sqltype.NodeTreeField) *sqltype.NodeTreePayload {
		t.Helper()
		p, err := sqltype.NewNodeTreeNode(kind, fields...)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	query := func(arg *sqltype.NodeTreePayload) *sqltype.NodeTreePayload {
		t.Helper()
		target := node(sqltype.NodeTreeTargetEntry, sqltype.NodeTreeChild(arg), sqltype.NodeTreeInt(1), sqltype.NodeTreeToken("?column?"),
			sqltype.NodeTreeUint(0), sqltype.NodeTreeUint(0), sqltype.NodeTreeInt(0), sqltype.NodeTreeBool(false))
		targets, err := sqltype.NewNodeTreeList(target)
		if err != nil {
			t.Fatal(err)
		}
		p, err := (sqltype.NodeTreeQueryFields{CommandType: 1, CanSetTag: true, TargetList: targets,
			JoinTree: node(sqltype.NodeTreeFromExpr, sqltype.NodeTreeChild(nil), sqltype.NodeTreeChild(nil))}).Freeze()
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	variable := func(level uint64) *sqltype.NodeTreePayload {
		return node(sqltype.NodeTreeVar, sqltype.NodeTreeInt(1), sqltype.NodeTreeInt(2), sqltype.NodeTreeType(integer), sqltype.NodeTreeInt(-1),
			sqltype.NodeTreeUint(0), sqltype.NodeTreeChild(sqltype.NewNodeTreeBitmap()), sqltype.NodeTreeUint(level),
			sqltype.NodeTreeInt(0), sqltype.NodeTreeUint(1), sqltype.NodeTreeInt(2), sqltype.NodeTreeLocation())
	}
	subquery := func(level uint64) *sqltype.NodeTreePayload {
		return node(sqltype.NodeTreeSubLink, sqltype.NodeTreeInt(4), sqltype.NodeTreeInt(0), sqltype.NodeTreeChild(nil),
			sqltype.NodeTreeChild(nil), sqltype.NodeTreeChild(query(variable(level))), sqltype.NodeTreeLocation())
	}
	for _, tc := range []struct {
		root, want *sqltype.NodeTreePayload
		unchanged  bool
	}{
		{root: query(variable(1)), want: query(variable(2))},
		{root: query(subquery(2)), want: query(subquery(3))},
		{root: query(subquery(1)), want: query(subquery(1)), unchanged: true},
	} {
		shifted, err := sqltype.InsertNodeTreeQueryLevel(ctx, tc.root)
		if err != nil || (shifted == tc.root) != tc.unchanged {
			t.Fatal("unexpected lexical shift/backing", err)
		}
		expected, err := tc.want.AppendPayload(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		actual, err := shifted.AppendPayload(ctx, nil)
		if err != nil || string(actual) != string(expected) {
			t.Fatalf("lexical shift = %s, %v; want %s", actual, err, expected)
		}
	}
}

type exactConstRejectedTree struct {
	text    string
	payload *sqltype.NodeTreePayload
}

func (t exactConstRejectedTree) StructuralOutput(context.Context) (string, error) { return t.text, nil }
func (t exactConstRejectedTree) PostgresNodeTree() *sqltype.NodeTreePayload       { return t.payload }

func TestNodeTreeExactConstRejectsNonNullNodeTree(t *testing.T) {
	ctx := t.Context()
	typ := exactTreeTypes()[sqltype.PgNodeTree]
	if _, err := sqltype.NewNodeTreeConst(ctx, typ.Usage(), sqltype.Null(typ)); err != nil {
		t.Fatalf("NULL pg_node_tree Const rejected: %v", err)
	}
	retained, err := sqltype.StatisticsRetainedTreeValue(typ.Usage(), "{CONST 1}")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sqltype.NewNodeTreeConst(ctx, typ.Usage(), retained); err == nil {
		t.Fatal("grouping-only StatisticsRetainedTreeValue accepted as physical Const")
	}
	payload, err := sqltype.NewNodeTreeString("owner")
	if err != nil {
		t.Fatal(err)
	}
	value, err := sqltype.Tree(typ, exactConstRejectedTree{text: "{NATIVE}", payload: payload})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sqltype.NewNodeTreeConst(ctx, typ.Usage(), value); err == nil {
		t.Fatal("non-NULL pg_node_tree accepted as physical Const")
	}
}
