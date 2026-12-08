package enginetests

import (
	"context"
	"testing"

	"stuntgres/internal/sqltype"
)

func TestNodeTreeExactRepresentationPartition(t *testing.T) {
	p, err := sqltype.NewNodeTreeNode(sqltype.NodeTreePartitionBoundSpec,
		sqltype.NodeTreeChar('h'), sqltype.NodeTreeBool(false), sqltype.NodeTreeInt(4), sqltype.NodeTreeInt(1),
		sqltype.NodeTreeChild(nil), sqltype.NodeTreeChild(nil), sqltype.NodeTreeChild(nil), sqltype.NodeTreeLocation())
	if err != nil {
		t.Fatal(err)
	}
	exactTreeCheck(t, p, "{PARTITIONBOUNDSPEC :strategy h :is_default false :modulus 4 :remainder 1 :listdatums <> :lowerdatums <> :upperdatums <> :location -1}")
}
func TestNodeTreeExactRepresentationQuery(t *testing.T) {
	types := exactTreeTypes()
	value, err := sqltype.Integer(types[sqltype.Int4], 1)
	if err != nil {
		t.Fatal(err)
	}
	constant, err := sqltype.NewNodeTreeConst(context.Background(), types[sqltype.Int4].Usage(), value)
	if err != nil {
		t.Fatal(err)
	}
	target, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeTargetEntry,
		sqltype.NodeTreeChild(constant), sqltype.NodeTreeInt(1), sqltype.NodeTreeToken("?column?"),
		sqltype.NodeTreeUint(0), sqltype.NodeTreeUint(0), sqltype.NodeTreeInt(0), sqltype.NodeTreeBool(false))
	if err != nil {
		t.Fatal(err)
	}
	targets, err := sqltype.NewNodeTreeList(target)
	if err != nil {
		t.Fatal(err)
	}
	from, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeFromExpr, sqltype.NodeTreeChild(nil), sqltype.NodeTreeChild(nil))
	if err != nil {
		t.Fatal(err)
	}
	p, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeQuery,
		sqltype.NodeTreeInt(1), sqltype.NodeTreeInt(0), sqltype.NodeTreeBool(true), sqltype.NodeTreeChild(nil), sqltype.NodeTreeInt(0),
		sqltype.NodeTreeBool(false), sqltype.NodeTreeBool(false), sqltype.NodeTreeBool(false), sqltype.NodeTreeBool(false),
		sqltype.NodeTreeBool(false), sqltype.NodeTreeBool(false), sqltype.NodeTreeBool(false), sqltype.NodeTreeBool(false),
		sqltype.NodeTreeBool(false), sqltype.NodeTreeBool(false), sqltype.NodeTreeBool(false),
		sqltype.NodeTreeChild(nil), sqltype.NodeTreeChild(nil), sqltype.NodeTreeChild(nil), sqltype.NodeTreeChild(from),
		sqltype.NodeTreeChild(nil), sqltype.NodeTreeInt(0), sqltype.NodeTreeChild(nil), sqltype.NodeTreeChild(targets),
		sqltype.NodeTreeInt(0), sqltype.NodeTreeChild(nil), sqltype.NodeTreeNullToken(), sqltype.NodeTreeNullToken(),
		sqltype.NodeTreeChild(nil), sqltype.NodeTreeChild(nil), sqltype.NodeTreeBool(false), sqltype.NodeTreeChild(nil),
		sqltype.NodeTreeChild(nil), sqltype.NodeTreeChild(nil), sqltype.NodeTreeChild(nil), sqltype.NodeTreeChild(nil),
		sqltype.NodeTreeChild(nil), sqltype.NodeTreeChild(nil), sqltype.NodeTreeInt(0), sqltype.NodeTreeChild(nil),
		sqltype.NodeTreeChild(nil), sqltype.NodeTreeChild(nil), sqltype.NodeTreeChild(nil), sqltype.NodeTreeLocation(), sqltype.NodeTreeLocation())
	if err != nil {
		t.Fatal(err)
	}
	const want = "{QUERY :commandType 1 :querySource 0 :canSetTag true :utilityStmt <> :resultRelation 0 :hasAggs false :hasWindowFuncs false :hasTargetSRFs false :hasSubLinks false :hasDistinctOn false :hasRecursive false :hasModifyingCTE false :hasForUpdate false :hasRowSecurity false :hasGroupRTE false :isReturn false :cteList <> :rtable <> :rteperminfos <> :jointree {FROMEXPR :fromlist <> :quals <>} :mergeActionList <> :mergeTargetRelation 0 :mergeJoinCondition <> :targetList ({TARGETENTRY :expr {CONST :consttype 23 :consttypmod -1 :constcollid 0 :constlen 4 :constbyval true :constisnull false :location -1 :constvalue 4 [ 1 0 0 0 0 0 0 0 ]} :resno 1 :resname ?column? :ressortgroupref 0 :resorigtbl 0 :resorigcol 0 :resjunk false}) :override 0 :onConflict <> :returningOldAlias <> :returningNewAlias <> :returningList <> :groupClause <> :groupDistinct false :groupingSets <> :havingQual <> :windowClause <> :distinctClause <> :sortClause <> :limitOffset <> :limitCount <> :limitOption 0 :rowMarks <> :setOperations <> :constraintDeps <> :withCheckOptions <> :stmt_location -1 :stmt_len -1}"
	exactTreeCheck(t, p, want)
}
func TestNodeTreeExactRepresentationCopies(t *testing.T) {
	one, err := sqltype.NewNodeTreeString("one")
	if err != nil {
		t.Fatal(err)
	}
	two, err := sqltype.NewNodeTreeString("two")
	if err != nil {
		t.Fatal(err)
	}
	children := []*sqltype.NodeTreePayload{one}
	list, err := sqltype.NewNodeTreeList(children...)
	if err != nil {
		t.Fatal(err)
	}
	children[0] = two
	exactTreeCheck(t, list, `("one")`)
	numbers := []int32{1, 2}
	ints := sqltype.NewNodeTreeIntList(numbers...)
	numbers[0] = 9
	exactTreeCheck(t, ints, "(i 1 2)")
	fields := []sqltype.NodeTreeField{sqltype.NodeTreeToken("old"), sqltype.NodeTreeChild(list)}
	alias, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeAlias, fields...)
	if err != nil {
		t.Fatal(err)
	}
	fields[0] = sqltype.NodeTreeToken("new")
	exactTreeCheck(t, alias, `{ALIAS :aliasname old :colnames ("one")}`)
}

func TestNodeTreeExactRepresentationNestedConst(t *testing.T) {
	types := exactTreeTypes()
	for _, tc := range []struct {
		id          sqltype.ID
		input, want string
	}{
		{1009, "{é,NULL}", "{CONST :consttype 1009 :consttypmod -1 :constcollid 100 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 40 [ -96 0 0 0 1 0 0 0 32 0 0 0 25 0 0 0 2 0 0 0 1 0 0 0 1 0 0 0 0 0 0 0 24 0 0 0 -61 -87 0 0 ]}"},
		{sqltype.Int4Range, "[1,2)", "{CONST :consttype 3904 :consttypmod -1 :constcollid 0 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 17 [ 68 0 0 0 64 15 0 0 1 0 0 0 2 0 0 0 2 ]}"},
		{sqltype.Int2Vector, "1 2 3", "{CONST :consttype 22 :consttypmod -1 :constcollid 0 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 30 [ 120 0 0 0 1 0 0 0 0 0 0 0 21 0 0 0 3 0 0 0 0 0 0 0 1 0 2 0 3 0 ]}"},
	} {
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
	}
	pair, err := sqltype.Composite(60000, "pair", "pair", 60001, []sqltype.CompositeMember{
		{Attribute: 1, Name: "a", Usage: types[sqltype.Int4].Usage()},
		{Attribute: 2, Name: "b", Usage: types[sqltype.Text].Usage()},
	})
	if err != nil {
		t.Fatal(err)
	}
	i, err := sqltype.Integer(types[sqltype.Int4], 1)
	if err != nil {
		t.Fatal(err)
	}
	v, err := sqltype.CompositeValue(pair, []sqltype.Value{i, sqltype.String(types[sqltype.Text], "é")})
	if err != nil {
		t.Fatal(err)
	}
	p, err := sqltype.NewNodeTreeConst(context.Background(), pair.Usage(), v)
	if err != nil {
		t.Fatal(err)
	}
	exactTreeCheck(t, p, "{CONST :consttype 60000 :consttypmod -1 :constcollid 0 :constlen -1 :constbyval false :constisnull false :location -1 :constvalue 31 [ 124 0 0 0 -1 -1 -1 -1 96 -22 0 0 -1 -1 -1 -1 0 0 2 0 2 0 24 0 1 0 0 0 7 -61 -87 ]}")
}
