package enginetests

import (
	"context"
	"errors"
	"testing"

	"stuntgres/internal/sqltype"
)

func TestNodeTreeExactRepresentationRemap(t *testing.T) {
	ctx := context.Background()
	original, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeVar,
		sqltype.NodeTreeInt(60000), sqltype.NodeTreeInt(1), sqltype.NodeTreeUint(60000), sqltype.NodeTreeInt(-1),
		sqltype.NodeTreeUint(60001), sqltype.NodeTreeChild(sqltype.NewNodeTreeBitmap()), sqltype.NodeTreeUint(0),
		sqltype.NodeTreeInt(0), sqltype.NodeTreeUint(60000), sqltype.NodeTreeInt(1), sqltype.NodeTreeLocation())
	if err != nil {
		t.Fatal(err)
	}
	const source = "{VAR :varno 60000 :varattno 1 :vartype 60000 :vartypmod -1 :varcollid 60001 :varnullingrels (b) :varlevelsup 0 :varreturningtype 0 :varnosyn 60000 :varattnosyn 1 :location -1}"
	const destination = "{VAR :varno 60000 :varattno 1 :vartype 700000 :vartypmod -1 :varcollid 700001 :varnullingrels (b) :varlevelsup 0 :varreturningtype 0 :varnosyn 60000 :varattnosyn 1 :location -1}"
	mapper := sqltype.NodeTreeRemapper{Identity: func(_ context.Context, role sqltype.NodeTreeIdentityKind, oid uint32) (uint32, error) {
		switch {
		case role == sqltype.NodeTreeIdentityType && oid == 60000:
			return 700000, nil
		case role == sqltype.NodeTreeIdentityType && oid == 700000:
			return 800000, nil
		case role == sqltype.NodeTreeIdentityCollation && oid == 60001:
			return 700001, nil
		case role == sqltype.NodeTreeIdentityCollation && oid == 700001:
			return 800001, nil
		default:
			return 0, errors.New("unexpected identity role or remapped input")
		}
	}}
	mapped, err := mapper.Remap(ctx, original)
	if err != nil {
		t.Fatal(err)
	}
	exactTreeCheck(t, mapped, destination)
	exactTreeCheck(t, original, source)
	unchanged, err := (sqltype.NodeTreeRemapper{Identity: func(_ context.Context, _ sqltype.NodeTreeIdentityKind, oid uint32) (uint32, error) { return oid, nil }}).Remap(ctx, original)
	if err != nil || unchanged != original {
		t.Fatal("identity transfer replaced immutable backing", err)
	}

	left, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeRangeTblRef, sqltype.NodeTreeInt(1))
	if err != nil {
		t.Fatal(err)
	}
	right, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeRangeTblRef, sqltype.NodeTreeInt(2))
	if err != nil {
		t.Fatal(err)
	}
	set, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeSetOperationStmt,
		sqltype.NodeTreeInt(1), sqltype.NodeTreeBool(true), sqltype.NodeTreeChild(left), sqltype.NodeTreeChild(right),
		sqltype.NodeTreeChild(sqltype.NewNodeTreeOidList(60000)), sqltype.NodeTreeChild(sqltype.NewNodeTreeIntList(-1)),
		sqltype.NodeTreeChild(sqltype.NewNodeTreeOidList(60001)), sqltype.NodeTreeChild(nil))
	if err != nil {
		t.Fatal(err)
	}
	mapped, err = mapper.Remap(ctx, set)
	if err != nil {
		t.Fatal(err)
	}
	exactTreeCheck(t, mapped, "{SETOPERATIONSTMT :op 1 :all true :larg {RANGETBLREF :rtindex 1} :rarg {RANGETBLREF :rtindex 2} :colTypes (o 700000) :colTypmods (i -1) :colCollations (o 700001) :groupClauses <>}")
}

func TestNodeTreeExactRepresentationRemapConst(t *testing.T) {
	ctx := context.Background()
	types := exactTreeTypes()
	members := []sqltype.CompositeMember{{Attribute: 1, Name: "a", Usage: types[sqltype.Int4].Usage()}, {Attribute: 2, Name: "b", Usage: types[sqltype.Text].Usage()}}
	oldType, err := sqltype.Composite(60000, "pair", "pair", 60001, members)
	if err != nil {
		t.Fatal(err)
	}
	newType, err := sqltype.Composite(700000, "pair", "pair", 700001, members)
	if err != nil {
		t.Fatal(err)
	}
	one, err := sqltype.Integer(types[sqltype.Int4], 1)
	if err != nil {
		t.Fatal(err)
	}
	cells := []sqltype.Value{one, sqltype.String(types[sqltype.Text], "é")}
	oldValue, err := sqltype.CompositeValue(oldType, cells)
	if err != nil {
		t.Fatal(err)
	}
	newValue, err := sqltype.CompositeValue(newType, cells)
	if err != nil {
		t.Fatal(err)
	}
	original, err := sqltype.NewNodeTreeConst(ctx, oldType.Usage(), oldValue)
	if err != nil {
		t.Fatal(err)
	}
	const source = "{CONST :consttype 60000 :consttypmod -1 :constcollid 0 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 31 [ 124 0 0 0 -1 -1 -1 -1 96 -22 0 0 -1 -1 -1 -1 0 0 2 0 2 0 24 0 1 0 0 0 7 -61 -87 ]}"
	const destination = "{CONST :consttype 700000 :consttypmod -1 :constcollid 0 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 31 [ 124 0 0 0 -1 -1 -1 -1 96 -82 10 0 -1 -1 -1 -1 0 0 2 0 2 0 24 0 1 0 0 0 7 -61 -87 ]}"
	mapper := sqltype.NodeTreeRemapper{Const: func(ctx context.Context, root *sqltype.NodeTreePayload, usage sqltype.Usage, value sqltype.Value) (*sqltype.NodeTreePayload, error) {
		if root != original || usage.Type != oldType || value.Type() != oldType {
			return nil, errors.New("foreign Const occurrence")
		}
		return root.RemapConst(ctx, newType.Usage(), newValue)
	}}
	mapped, err := mapper.Remap(ctx, original)
	if err != nil {
		t.Fatal(err)
	}
	exactTreeCheck(t, mapped, destination)
	exactTreeCheck(t, original, source)
	unchanged, err := original.RemapConst(ctx, oldType.Usage(), oldValue)
	if err != nil || unchanged != original {
		t.Fatal("unchanged Const backing replaced", err)
	}

	failure := errors.New("typed destination rejected")
	bad := sqltype.NodeTreeRemapper{Const: func(context.Context, *sqltype.NodeTreePayload, sqltype.Usage, sqltype.Value) (*sqltype.NodeTreePayload, error) {
		return nil, failure
	}}
	if got, err := bad.Remap(ctx, original); got != nil || !errors.Is(err, failure) {
		t.Fatal("partial failed root", got, err)
	}
	bad.Const = func(context.Context, *sqltype.NodeTreePayload, sqltype.Usage, sqltype.Value) (*sqltype.NodeTreePayload, error) {
		return sqltype.NewNodeTreeEmpty(), nil
	}
	if got, err := bad.Remap(ctx, original); got != nil || err == nil {
		t.Fatal("non-Const replacement accepted", got, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if got, err := mapper.Remap(canceled, original); got != nil || !errors.Is(err, context.Canceled) {
		t.Fatal("canceled publication", got, err)
	}
	mapped, err = mapper.Remap(ctx, original)
	if err != nil {
		t.Fatal(err)
	}
	exactTreeCheck(t, mapped, destination)
	exactTreeCheck(t, original, source)
}

func TestNodeTreeExactRepresentationRemapDescriptor(t *testing.T) {
	ctx := context.Background()
	types := exactTreeTypes()
	members := []sqltype.CompositeMember{{Attribute: 1, Name: "a", Usage: types[sqltype.Int4].Usage()}}
	source, err := sqltype.Composite(60000, "pair", "pair", 60001, members)
	if err != nil {
		t.Fatal(err)
	}
	destination, err := sqltype.Composite(700000, "pair", "pair", 700001, members)
	if err != nil {
		t.Fatal(err)
	}
	param, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeParam,
		sqltype.NodeTreeInt(0), sqltype.NodeTreeInt(1), sqltype.NodeTreeType(source), sqltype.NodeTreeInt(-1), sqltype.NodeTreeUint(0), sqltype.NodeTreeLocation())
	if err != nil {
		t.Fatal(err)
	}
	mapper := sqltype.NodeTreeRemapper{Type: func(_ context.Context, typ *sqltype.Descriptor) (*sqltype.Descriptor, error) {
		if typ != source {
			return nil, errors.New("source descriptor was replaced or mapped twice")
		}
		return destination, nil
	}}
	next, err := mapper.Remap(ctx, param)
	if err != nil {
		t.Fatal(err)
	}
	exactTreeCheck(t, next, "{PARAM :paramkind 0 :paramid 1 :paramtype 700000 :paramtypmod -1 :paramcollid 0 :location -1}")
	exactTreeCheck(t, param, "{PARAM :paramkind 0 :paramid 1 :paramtype 60000 :paramtypmod -1 :paramcollid 0 :location -1}")
	identity := sqltype.NodeTreeRemapper{Type: func(_ context.Context, typ *sqltype.Descriptor) (*sqltype.Descriptor, error) { return typ, nil }}
	if same, err := identity.Remap(ctx, param); err != nil || same != param {
		t.Fatal("identity descriptor copy", err)
	}
	raw, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeParam,
		sqltype.NodeTreeInt(0), sqltype.NodeTreeInt(1), sqltype.NodeTreeUint(60000), sqltype.NodeTreeInt(-1), sqltype.NodeTreeUint(0), sqltype.NodeTreeLocation())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := mapper.Remap(ctx, raw); err == nil || got != nil {
		t.Fatal("missing source descriptor accepted", got, err)
	}

	backing := []*sqltype.Descriptor{source}
	typeList, err := sqltype.NewNodeTreeTypeList(backing...)
	if err != nil {
		t.Fatal(err)
	}
	backing[0] = destination
	left, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeRangeTblRef, sqltype.NodeTreeInt(1))
	if err != nil {
		t.Fatal(err)
	}
	right, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeRangeTblRef, sqltype.NodeTreeInt(2))
	if err != nil {
		t.Fatal(err)
	}
	set, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeSetOperationStmt,
		sqltype.NodeTreeInt(1), sqltype.NodeTreeBool(true), sqltype.NodeTreeChild(left), sqltype.NodeTreeChild(right),
		sqltype.NodeTreeChild(typeList), sqltype.NodeTreeChild(sqltype.NewNodeTreeIntList(-1)),
		sqltype.NodeTreeChild(sqltype.NewNodeTreeOidList(0)), sqltype.NodeTreeChild(nil))
	if err != nil {
		t.Fatal(err)
	}
	next, err = mapper.Remap(ctx, set)
	if err != nil {
		t.Fatal(err)
	}
	exactTreeCheck(t, next, "{SETOPERATIONSTMT :op 1 :all true :larg {RANGETBLREF :rtindex 1} :rarg {RANGETBLREF :rtindex 2} :colTypes (o 700000) :colTypmods (i -1) :colCollations (o 0) :groupClauses <>}")
	exactTreeCheck(t, set, "{SETOPERATIONSTMT :op 1 :all true :larg {RANGETBLREF :rtindex 1} :rarg {RANGETBLREF :rtindex 2} :colTypes (o 60000) :colTypmods (i -1) :colCollations (o 0) :groupClauses <>}")
}

func TestNodeTreeExactRepresentationAuthorityIdentitySlots(t *testing.T) {
	types := exactTreeTypes()
	for _, fields := range [][]sqltype.NodeTreeField{
		{sqltype.NodeTreeInt(0), sqltype.NodeTreeInt(1), sqltype.NodeTreeUint(1 << 32), sqltype.NodeTreeInt(-1), sqltype.NodeTreeUint(0), sqltype.NodeTreeLocation()},
		{sqltype.NodeTreeInt(0), sqltype.NodeTreeInt(1), sqltype.NodeTreeType(types[sqltype.Int4]), sqltype.NodeTreeInt(-1), sqltype.NodeTreeType(types[sqltype.Text]), sqltype.NodeTreeLocation()},
	} {
		if tree, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeParam, fields...); tree != nil || err == nil {
			t.Fatal("malformed identity role accepted", tree, err)
		}
	}
}
