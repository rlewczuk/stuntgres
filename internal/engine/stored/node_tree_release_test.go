package stored

import (
	"context"
	"errors"
	"strings"
	"testing"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func releaseText(t *testing.T, root *sqltype.NodeTreePayload) string {
	t.Helper()
	text, err := root.AppendPayload(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func TestNodeTreeExactRepresentationOwnerProjection(t *testing.T) {
	read, relation, integer, _ := routineCaptureFixture(t)
	boolean, _ := read.LookupType(sqltype.Bool)
	owner := read.CatalogOwner().Domain.Ref(read.Epoch(), relation.Address())
	owner.Address.SubID = 7
	varTree, err := analyze.QueryVarTree(analyze.QueryVar{VarNo: 2, AttNo: 7, VarNoSyn: 2, AttNoSyn: 7, ReturningType: 1, NullingRels: []uint32{3}}, 1, integer.Usage())
	if err != nil {
		t.Fatal(err)
	}
	child := plan.ColumnExpr{Info: expr.Info{Usage: integer.Usage(), ReleaseTree: varTree}, Origin: owner, Slot: 0}
	root, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeNullTest, sqltype.NodeTreeChild(varTree), sqltype.NodeTreeInt(0), sqltype.NodeTreeBool(false), sqltype.NodeTreeLocation())
	if err != nil {
		t.Fatal(err)
	}
	original := plan.NullTestExpr{Info: expr.Info{Usage: boolean.Usage(), ReleaseTree: root}, Child: child}
	row := func(old ids.ObjectRef) ids.ObjectRef {
		if old == owner {
			old.Address.SubID = 12
		}
		return old
	}
	next, err := RemapScalar(original, nil, ScalarRemap{Context: t.Context(), RowRef: row, Slots: map[int32]int{12: 4}})
	if err != nil {
		t.Fatal(err)
	}
	column := next.(plan.NullTestExpr).Child.(plan.ColumnExpr)
	if column.Origin.Address.SubID != 12 || column.Slot != 4 {
		t.Fatal("wrong native projection", column)
	}
	const want = "{VAR :varno 2 :varattno 12 :vartype 23 :vartypmod -1 :varcollid 0 :varnullingrels (b 3) :varlevelsup 1 :varreturningtype 1 :varnosyn 2 :varattnosyn 12 :location -1}"
	if got := releaseText(t, column.ReleaseTree); got != want {
		t.Fatalf("projected Var = %s", got)
	}
	if got := releaseText(t, next.(plan.NullTestExpr).ReleaseTree); got != "{NULLTEST :arg "+want+" :nulltesttype 0 :argisrow false :location -1}" {
		t.Fatalf("projected enclosing release = %s", got)
	}
	if got := releaseText(t, child.ReleaseTree); got != strings.ReplaceAll(want, " 12", " 7") {
		t.Fatalf("original Var mutated: %s", got)
	}
}

func TestNodeTreeExactRepresentationQueryReleaseRemap(t *testing.T) {
	read, _, integer, _ := routineCaptureFixture(t)
	one, err := sqltype.Integer(integer, 1)
	if err != nil {
		t.Fatal(err)
	}
	constant, err := sqltype.NewNodeTreeConst(t.Context(), integer.Usage(), one)
	if err != nil {
		t.Fatal(err)
	}
	from, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeFromExpr, sqltype.NodeTreeChild(nil), sqltype.NodeTreeChild(nil))
	if err != nil {
		t.Fatal(err)
	}
	target, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeTargetEntry, sqltype.NodeTreeChild(constant), sqltype.NodeTreeInt(1), sqltype.NodeTreeToken("a"), sqltype.NodeTreeUint(0), sqltype.NodeTreeUint(901), sqltype.NodeTreeInt(7), sqltype.NodeTreeBool(false))
	if err != nil {
		t.Fatal(err)
	}
	targets, err := sqltype.NewNodeTreeList(target)
	if err != nil {
		t.Fatal(err)
	}
	root, err := (sqltype.NodeTreeQueryFields{CommandType: 1, CanSetTag: true, JoinTree: from, TargetList: targets}).Freeze()
	if err != nil {
		t.Fatal(err)
	}
	q := &plan.Query{Root: &plan.SingletonNode{}, ReleaseTree: root}
	native := func(ref ids.ObjectRef) ids.ObjectRef { return ref }
	identity := func(d *sqltype.Descriptor) *sqltype.Descriptor { return d }
	ctx, cancel := context.WithCancel(t.Context())
	calls := 0
	mappedAddress := func(old ids.ObjectAddress) ids.ObjectAddress {
		if old.ClassID == ids.RelationClassID && (old.ObjectID == 901 || old.ObjectID == 992) {
			calls++
			old.ObjectID += 91
		}
		return old
	}
	mapper := ViewQueryRemapper{Context: ctx, Catalog: read, Ref: native, Type: identity, state: remapOperationState{addressMapper: func(old ids.ObjectAddress) ids.ObjectAddress {
		cancel()
		return mappedAddress(old)
	}}}
	if next, err := mapper.remapQueryOwner(q); next != nil || !errors.Is(err, context.Canceled) || mapper.state.releaseMemo != nil {
		t.Fatal("failed operation retained a query or partial payload", next, err)
	}
	fresh := mapper.Fresh()
	fresh.Context, fresh.state.addressMapper = t.Context(), mappedAddress
	calls = 0
	next, err := fresh.remapQueryOwner(q)
	if err != nil {
		t.Fatal(err)
	}
	again, err := fresh.remapQueryOwner(q)
	if err != nil || next.ReleaseTree != again.ReleaseTree || calls != 1 {
		t.Fatal("remapping did not reuse the original-query payload", calls, err)
	}
	if got := releaseText(t, next.ReleaseTree); !strings.Contains(got, ":resorigtbl 992 :resorigcol 7 ") {
		t.Fatalf("destination origin/ordinal = %s", got)
	}
	if got := releaseText(t, q.ReleaseTree); !strings.Contains(got, ":resorigtbl 901 :resorigcol 7 ") {
		t.Fatalf("source unexpectedly changed: %s", got)
	}
	statement := &parser.Select{RoutineReturn: true}
	action := NewRuleAction(RuleActionParts{Syntax: statement, Binding: analyze.Binding{Query: next}})
	ret, err := NewStandardRoutineProgram([]RuleAction{action}, true)
	if err != nil || ret.PostgresNodeTree() != next.ReleaseTree {
		t.Fatal("bare RETURN did not retain its Query", err)
	}
	empty, err := NewStandardRoutineProgram(nil, false)
	if err != nil || releaseText(t, empty.PostgresNodeTree()) != "(<>)" {
		t.Fatal("empty atomic body did not retain its inner absent Query list", err)
	}
	atomic, err := NewStandardRoutineProgram([]RuleAction{action}, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := releaseText(t, atomic.PostgresNodeTree()); got != "(("+releaseText(t, next.ReleaseTree)+"))" {
		t.Fatalf("single-command atomic body = %s", got)
	}
	if bad, err := NewStandardRoutineProgram([]RuleAction{NewRuleAction(RuleActionParts{Syntax: statement})}, true); bad != nil || err == nil {
		t.Fatal("routine published an incomplete body", bad, err)
	}
}
