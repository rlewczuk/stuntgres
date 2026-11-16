package expr

import (
	"errors"
	"testing"

	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// testComposite is a protocol node; rebuilds counts Rebuild calls and failure
// makes Rebuild fail.
type testComposite struct {
	testNode
	name     string
	args     []Expr
	rebuilds *int
	failure  error
}

func (e testComposite) Children() []Expr      { return e.args }
func (testComposite) LooksLikeFunction() bool { return false }
func (e testComposite) Rebuild(info Info, args []Expr) (Expr, error) {
	if e.rebuilds != nil {
		*e.rebuilds++
	}
	if e.failure != nil {
		return nil, e.failure
	}
	e.Info, e.args = info, args
	return e, nil
}

type testLeaf struct {
	testNode
	name string
}

func testChildren(node Expr, walk func(Expr)) {
	if c, ok := node.(Composite); ok {
		for _, child := range c.Children() {
			walk(child)
		}
	}
}

func nodeName(node Expr) string {
	switch n := node.(type) {
	case testComposite:
		return n.name
	case testLeaf:
		return n.name
	}
	return "?"
}

func TestWalkVisitsPreOrderAndSkipsNil(t *testing.T) {
	leaf := func(name string) Expr { return testLeaf{name: name} }
	tree := testComposite{name: "root", args: []Expr{
		testComposite{name: "left", args: []Expr{leaf("a"), nil, leaf("b")}},
		nil,
		leaf("c"),
	}}
	var got []string
	Walk(tree, testChildren, func(node Expr) { got = append(got, nodeName(node)) })
	want := []string{"root", "left", "a", "b", "c"}
	if len(got) != len(want) {
		t.Fatalf("Walk visited %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Walk visited %v, want %v", got, want)
		}
	}
	visited := false
	Walk(nil, testChildren, func(Expr) { visited = true })
	if visited {
		t.Fatal("Walk visited a nil root")
	}
}

func TestMapUnchangedKeepsNode(t *testing.T) {
	rebuilds := 0
	args := []Expr{testLeaf{name: "a"}, nil}
	node := testComposite{name: "root", args: args, rebuilds: &rebuilds}
	var seen []Expr
	got, changed, err := Map(node, func(child Expr) (Expr, bool, error) {
		seen = append(seen, child)
		return child, false, nil
	})
	if err != nil || changed || rebuilds != 0 {
		t.Fatalf("Map = changed %v, err %v, rebuilds %d; want unchanged", changed, err, rebuilds)
	}
	if len(seen) != 1 || nodeName(seen[0]) != "a" {
		t.Fatalf("Map called child for %v, want only the non-nil child", seen)
	}
	if n, ok := got.(testComposite); !ok || n.name != "root" || &n.args[0] != &args[0] {
		t.Fatalf("Map returned %#v, want the original node", got)
	}
}

func TestMapChangedRebuildsCopy(t *testing.T) {
	rebuilds := 0
	info := Info{Usage: sqltype.Builtins()[sqltype.Int4].Usage(), Pos: parser.Position{Character: 7}, Property: Properties{Volatility: Stable}, RoutineReference: testRoutine(42)}
	args := []Expr{testLeaf{name: "a"}, nil, testLeaf{name: "b"}}
	node := testComposite{testNode: testNode{info}, name: "root", args: args, rebuilds: &rebuilds}
	got, changed, err := Map(node, func(child Expr) (Expr, bool, error) {
		if nodeName(child) == "b" {
			return testLeaf{name: "B"}, true, nil
		}
		return child, false, nil
	})
	if err != nil || !changed || rebuilds != 1 {
		t.Fatalf("Map = changed %v, err %v, rebuilds %d; want one rebuild", changed, err, rebuilds)
	}
	rebuilt := got.(testComposite)
	if InfoOf(rebuilt) != InfoOf(node) {
		t.Fatalf("rebuilt info %+v, want %+v", InfoOf(rebuilt), InfoOf(node))
	}
	if len(rebuilt.args) != 3 || nodeName(rebuilt.args[0]) != "a" || rebuilt.args[1] != nil || nodeName(rebuilt.args[2]) != "B" {
		t.Fatalf("rebuilt children %v", rebuilt.args)
	}
	if nodeName(args[2]) != "b" {
		t.Fatal("Map modified the original children")
	}
}

func TestMapPropagatesErrors(t *testing.T) {
	childFailure := errors.New("child")
	node := testComposite{name: "root", args: []Expr{testLeaf{name: "a"}}}
	if _, _, err := Map(node, func(Expr) (Expr, bool, error) { return nil, false, childFailure }); !errors.Is(err, childFailure) {
		t.Fatalf("Map child error = %v, want %v", err, childFailure)
	}
	rebuildFailure := errors.New("rebuild")
	node.failure = rebuildFailure
	if _, _, err := Map(node, func(Expr) (Expr, bool, error) { return testLeaf{name: "x"}, true, nil }); !errors.Is(err, rebuildFailure) {
		t.Fatalf("Map rebuild error = %v, want %v", err, rebuildFailure)
	}
}

// orderedComposite evaluates its children in reverse written order.
type orderedComposite struct{ testComposite }

func (e orderedComposite) EvaluationOrder() []int {
	order := make([]int, len(e.args))
	for i := range order {
		order[i] = len(order) - 1 - i
	}
	return order
}

func TestMapSubstitutedFollowsEvaluationOrderAndKeepsPositions(t *testing.T) {
	args := []Expr{testLeaf{name: "a"}, nil, testLeaf{name: "b"}}
	var visited []string
	got, changed, err := MapSubstituted(orderedComposite{testComposite{name: "root", args: args}}, func(child Expr) (Expr, bool, error) {
		visited = append(visited, nodeName(child))
		return testLeaf{name: nodeName(child) + "'"}, true, nil
	})
	if err != nil || !changed || len(visited) != 2 || visited[0] != "b" || visited[1] != "a" {
		t.Fatalf("MapSubstituted visited %v, changed %v, err %v; want b then a", visited, changed, err)
	}
	rebuilt := got.(testComposite)
	if nodeName(rebuilt.args[0]) != "a'" || rebuilt.args[1] != nil || nodeName(rebuilt.args[2]) != "b'" {
		t.Fatalf("rebuilt children %v kept no written positions", rebuilt.args)
	}
	visited = nil
	if _, _, err := MapSubstituted(testComposite{name: "root", args: args}, func(child Expr) (Expr, bool, error) {
		visited = append(visited, nodeName(child))
		return child, false, nil
	}); err != nil || len(visited) != 2 || visited[0] != "a" {
		t.Fatalf("unordered node visited %v, err %v; want written order", visited, err)
	}
}

// substitutingComposite records substitutions instead of rebuilding.
type substitutingComposite struct {
	testComposite
	substitutions *int
}

func (e substitutingComposite) Substitute(info Info, args []Expr) (Expr, error) {
	*e.substitutions++
	e.Info, e.args = info, args
	return e, nil
}

func TestSubstitutePrefersTheHook(t *testing.T) {
	rebuilds, substitutions := 0, 0
	args := []Expr{testLeaf{name: "a"}}
	node := substitutingComposite{testComposite{name: "root", args: args, rebuilds: &rebuilds}, &substitutions}
	got, changed, err := MapSubstituted(node, func(Expr) (Expr, bool, error) { return testLeaf{name: "b"}, true, nil })
	if err != nil || !changed || substitutions != 1 || rebuilds != 0 || nodeName(got.(substitutingComposite).args[0]) != "b" {
		t.Fatalf("MapSubstituted: changed %v, err %v, substitutions %d, rebuilds %d", changed, err, substitutions, rebuilds)
	}
	plain := testComposite{name: "root", args: args, rebuilds: &rebuilds}
	if _, err := Substitute(plain, Info{}, []Expr{testLeaf{name: "c"}}); err != nil || rebuilds != 1 {
		t.Fatalf("Substitute without the hook: err %v, rebuilds %d; want one Rebuild", err, rebuilds)
	}
}
