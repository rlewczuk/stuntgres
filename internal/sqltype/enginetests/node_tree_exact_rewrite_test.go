package enginetests

import (
	"context"
	"testing"

	"stuntgres/internal/sqltype"
)

func rewriteVar(t *testing.T, number, attribute int, level uint64) *sqltype.NodeTreePayload {
	t.Helper()
	root, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeVar,
		sqltype.NodeTreeInt(int64(number)), sqltype.NodeTreeInt(int64(attribute)), sqltype.NodeTreeUint(23), sqltype.NodeTreeInt(-1),
		sqltype.NodeTreeUint(0), sqltype.NodeTreeChild(sqltype.NewNodeTreeBitmap()), sqltype.NodeTreeUint(level),
		sqltype.NodeTreeInt(0), sqltype.NodeTreeUint(uint64(number)), sqltype.NodeTreeInt(int64(attribute)), sqltype.NodeTreeLocation())
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func rewriteAggregate(t *testing.T, level uint64, direct, argument *sqltype.NodeTreePayload) *sqltype.NodeTreePayload {
	t.Helper()
	list := func(root *sqltype.NodeTreePayload) sqltype.NodeTreeField {
		out, err := sqltype.NewNodeTreeList(root)
		if err != nil {
			t.Fatal(err)
		}
		return sqltype.NodeTreeChild(out)
	}
	root, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeAggref,
		sqltype.NodeTreeUint(2108), sqltype.NodeTreeUint(20), sqltype.NodeTreeUint(0), sqltype.NodeTreeUint(0), sqltype.NodeTreeUint(0),
		sqltype.NodeTreeChild(sqltype.NewNodeTreeOidList(23)), list(direct), list(argument), sqltype.NodeTreeChild(nil), sqltype.NodeTreeChild(nil), sqltype.NodeTreeChild(nil),
		sqltype.NodeTreeBool(false), sqltype.NodeTreeBool(false), sqltype.NodeTreeChar('o'), sqltype.NodeTreeBool(false), sqltype.NodeTreeUint(level),
		sqltype.NodeTreeInt(0), sqltype.NodeTreeInt(-1), sqltype.NodeTreeInt(-1), sqltype.NodeTreeLocation())
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func rewriteText(t *testing.T, root *sqltype.NodeTreePayload) string {
	t.Helper()
	text, err := root.AppendPayload(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func TestNodeTreeExactRepresentationGroupedSubstitution(t *testing.T) {
	key, group, other := rewriteVar(t, 1, 2, 0), rewriteVar(t, 3, 1, 0), rewriteVar(t, 1, 5, 0)
	s, err := sqltype.NewNodeTreeGroupedSubstitution([]*sqltype.NodeTreePayload{key}, []*sqltype.NodeTreePayload{group}, []int32{1})
	if err != nil {
		t.Fatal(err)
	}
	apply := func(root *sqltype.NodeTreePayload) *sqltype.NodeTreePayload {
		t.Helper()
		next, err := s.Apply(root)
		if err != nil {
			t.Fatal(err)
		}
		return next
	}
	if apply(rewriteVar(t, 1, 2, 0)) != group {
		t.Fatal("a separate occurrence of the grouping column kept its Var")
	}
	if apply(other) != other {
		t.Fatal("an ungrouped column was rewritten")
	}
	// A level-zero aggregate keeps its ordinary arguments; its direct arguments
	// are evaluated after grouping. An outer aggregate is left alone.
	same := rewriteAggregate(t, 0, key, key)
	if got, want := rewriteText(t, apply(same)), rewriteText(t, rewriteAggregate(t, 0, group, key)); got != want {
		t.Fatalf("aggregate:\n%s\n%s", got, want)
	}
	if outer := rewriteAggregate(t, 1, key, key); apply(outer) != outer {
		t.Fatal("an outer aggregate was rewritten")
	}
	// Inside a subquery only the grouped query's own level is replaced.
	query := func(expression *sqltype.NodeTreePayload) *sqltype.NodeTreePayload {
		from, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeFromExpr, sqltype.NodeTreeChild(nil), sqltype.NodeTreeChild(expression))
		if err != nil {
			t.Fatal(err)
		}
		root, err := (sqltype.NodeTreeQueryFields{CommandType: 1, CanSetTag: true, JoinTree: from}).Freeze()
		if err != nil {
			t.Fatal(err)
		}
		return root
	}
	if got, want := rewriteText(t, apply(query(rewriteVar(t, 1, 2, 1)))), rewriteText(t, query(rewriteVar(t, 3, 1, 1))); got != want {
		t.Fatalf("correlated:\n%s\n%s", got, want)
	}
	if local := query(rewriteVar(t, 1, 2, 0)); apply(local) != local {
		t.Fatal("a subquery's own column was rewritten")
	}
	if _, err := sqltype.NewNodeTreeGroupedSubstitution([]*sqltype.NodeTreePayload{key}, nil, []int32{1}); err == nil {
		t.Fatal("a key without its replacement was accepted")
	}
}

func TestNodeTreeExactRepresentationLexicalRewrites(t *testing.T) {
	root := rewriteVar(t, 1, 2, 0)
	project := func(change func(*sqltype.NodeTreeVarCoordinates)) error {
		_, err := (sqltype.NodeTreeRemapper{Var: func(_ context.Context, _ *sqltype.NodeTreePayload, v sqltype.NodeTreeVarCoordinates) (sqltype.NodeTreeVarCoordinates, error) {
			change(&v)
			return v, nil
		}}).Remap(t.Context(), root)
		return err
	}
	if err := project(func(v *sqltype.NodeTreeVarCoordinates) { v.AttNo, v.AttNoSyn = 7, 7 }); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*sqltype.NodeTreeVarCoordinates){
		"varno": func(v *sqltype.NodeTreeVarCoordinates) { v.VarNo = 2 },
		"level": func(v *sqltype.NodeTreeVarCoordinates) { v.LevelsUp = 1 },
	} {
		if project(change) == nil {
			t.Fatal("a row projection changed the namespace", name)
		}
	}
	// One transfer reuses its memo for every occurrence of a shared node.
	shared, err := sqltype.NewNodeTreeList(root, root)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	mapper := sqltype.NodeTreeRemapper{Memo: map[*sqltype.NodeTreePayload]*sqltype.NodeTreePayload{}, Identity: func(_ context.Context, _ sqltype.NodeTreeIdentityKind, id uint32) (uint32, error) {
		calls++
		return id + 100000, nil
	}}
	first, err := mapper.Remap(t.Context(), shared)
	if err != nil {
		t.Fatal(err)
	}
	before := calls
	if again, err := mapper.Remap(t.Context(), shared); err != nil || again != first || calls != before {
		t.Fatal("a memoized transfer mapped its source again", err)
	}

	var unknown, foreign *sqltype.Descriptor
	for _, d := range sqltype.Builtins() {
		if d.ID() == sqltype.Unknown {
			unknown = d
		}
	}
	for _, d := range sqltype.Builtins() {
		if d.ID() == sqltype.Unknown {
			foreign = d
		}
	}
	literal, err := sqltype.NewNodeTreeUnknownConst(t.Context(), unknown, "é", false)
	if err != nil {
		t.Fatal(err)
	}
	moved, err := literal.RemapUnknownConst(t.Context(), foreign)
	if err != nil || moved == literal || rewriteText(t, moved) != rewriteText(t, literal) {
		t.Fatal("UNKNOWN Const did not move to the destination descriptor", err)
	}
	if kept, err := literal.RemapUnknownConst(t.Context(), unknown); err != nil || kept != literal {
		t.Fatal("unchanged UNKNOWN Const lost its backing", err)
	}
	if _, err := root.RemapUnknownConst(t.Context(), foreign); err == nil {
		t.Fatal("a Var moved as an UNKNOWN Const")
	}
	if literal.ResultCollation() != 0 || root.ResultCollation() != 0 {
		t.Fatal("uncollated roots report a collation")
	}
}
