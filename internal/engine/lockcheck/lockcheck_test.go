package lockcheck

import (
	"go/ast"
	"go/types"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const (
	modulePath   = "stuntgres"
	analyzedPath = "stuntgres/internal/engine"
)

// moduleRoot finds the directory of the stuntgres go.mod above the test.
func moduleRoot(t *testing.T) string {
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		data, err := os.ReadFile(filepath.Join(dir, "go.mod"))
		if err == nil && strings.HasPrefix(string(data), "module "+modulePath+"\n") {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("lockcheck: module root not found")
		}
		dir = parent
	}
}

func newWorld(t *testing.T) *world {
	l := newLoader(moduleRoot(t), modulePath, analyzedPath)
	pkgs, err := l.loadTree()
	if err != nil {
		t.Fatal(err)
	}
	w := &world{l: l, byObj: map[*types.Func]*fn{}, byLit: map[*ast.FuncLit]*fn{}, targets: map[*ast.CallExpr]target{}, mu: map[types.Object]bool{}}
	// Engine.Mu points at DatabaseCluster.Mu: one mutex, two fields.
	core := l.pkgs[analyzedPath+"/core"]
	for _, name := range []string{"Engine", "DatabaseCluster"} {
		st := core.types.Scope().Lookup(name).Type().Underlying().(*types.Struct)
		for i := 0; i < st.NumFields(); i++ {
			if st.Field(i).Name() == "Mu" {
				w.mu[st.Field(i)] = true
			}
		}
	}
	if len(w.mu) != 2 {
		t.Fatalf("lockcheck: found %d Mu fields on core.Engine and core.DatabaseCluster, want 2", len(w.mu))
	}
	w.index(pkgs)
	return w
}

// TestEngineMuContract fails when a function under internal/engine breaks
// the Engine.Mu contract its name declares.
func TestEngineMuContract(t *testing.T) {
	w := newWorld(t)
	for _, v := range w.check(legacy) {
		t.Errorf("%s:%d: %s: %s", v.file, v.line, v.fn, v.msg)
	}
	// The legacy table may only shrink: an entry must name a function that
	// exists and whose name does not already declare the same contract.
	names := map[string]string{}
	for _, f := range w.fns {
		if f.lit == nil {
			names[f.id] = f.name
		}
	}
	for _, t := range w.targets {
		if t.iface != nil {
			names[ifaceID(t.iface)] = t.iface.Name()
		}
	}
	var ids []string
	for id := range legacy {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		name, ok := names[id]
		switch {
		case !ok:
			t.Errorf("legacy entry %q names no function: delete it", id)
		case nameContract(name) == legacy[id]:
			t.Errorf("legacy entry %q is redundant: the name already declares %s", id, legacy[id])
		}
	}
}
