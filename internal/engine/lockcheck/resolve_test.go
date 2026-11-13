package lockcheck

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"strings"
)

// fn is one function declaration or function literal of the analyzed set.
type fn struct {
	id       string
	name     string // declared name; "" for literals
	recv     string
	file     string // repo-relative
	line     int
	p        *pkg
	decl     *ast.FuncDecl
	lit      *ast.FuncLit
	litUse   string // how a literal is used: call, defer, go, bound, arg, value
	parent   *fn
	root     *fn
	sig      *types.Signature
	body     *ast.BlockStmt
	exported bool

	// Direct, syntactic Engine.Mu operations in this body, nested literals
	// excluded. nested* include every literal below.
	locks, unlocks, deferUnlocks, deferLocks int
	nestedOps                                int

	flags map[string]bool

	// Root-only: literals bound to exactly one local variable, and variables
	// tested by a condition.
	bound       map[types.Object]*ast.FuncLit
	interesting map[types.Object]bool
	alwaysErr   int8           // 0 unknown, 1 yes, 2 no, 3 in progress
	receivers   map[string]int // root only: receiver expression of each direct lock operation
	constFlag   kind           // kNone unknown; else the kind every return gives the bool result
}

func (f *fn) flag(s string) {
	if f.flags == nil {
		f.flags = map[string]bool{}
	}
	f.flags[s] = true
}

type target struct {
	op     string // Lock, Unlock, TryLock on the tracked mutex
	panics bool
	lit    *ast.FuncLit
	fns    []*fn
	ext    *types.Func
	// iface is set for a call through an interface method.
	iface *types.Func
}

type world struct {
	l       *loader
	fns     []*fn
	byObj   map[*types.Func]*fn
	byLit   map[*ast.FuncLit]*fn
	targets map[*ast.CallExpr]target
	mu      map[types.Object]bool
	decl    *declMode
}

func (w *world) rel(pos token.Pos) (string, int) {
	p := w.l.fset.Position(pos)
	return strings.TrimPrefix(p.Filename, w.l.root+"/"), p.Line
}

// index creates the fn records of every analyzed package.
func (w *world) index(pkgs []*pkg) {
	for _, p := range pkgs {
		if !p.bodies {
			continue
		}
		for _, file := range p.files {
			for _, d := range file.Decls {
				switch d := d.(type) {
				case *ast.FuncDecl:
					if d.Body == nil {
						continue
					}
					obj, _ := p.info.Defs[d.Name].(*types.Func)
					if obj == nil {
						continue
					}
					f := &fn{name: d.Name.Name, p: p, decl: d, body: d.Body, sig: obj.Type().(*types.Signature), exported: d.Name.IsExported()}
					f.root = f
					f.file, f.line = w.rel(d.Pos())
					if d.Recv != nil && len(d.Recv.List) == 1 {
						f.recv = recvName(d.Recv.List[0].Type)
					}
					f.id = p.types.Name() + "." + f.name
					if f.recv != "" {
						f.id = p.types.Name() + "." + f.recv + "." + f.name
					}
					w.byObj[obj] = f
					w.fns = append(w.fns, f)
					w.indexBody(f)
				case *ast.GenDecl:
					// Package-level function literals (var x = func...).
					for _, spec := range d.Specs {
						vs, ok := spec.(*ast.ValueSpec)
						if !ok {
							continue
						}
						for _, v := range vs.Values {
							ast.Inspect(v, func(n ast.Node) bool {
								lit, ok := n.(*ast.FuncLit)
								if !ok {
									return true
								}
								sig, _ := p.info.Types[lit].Type.(*types.Signature)
								if sig == nil {
									return false
								}
								f := &fn{p: p, lit: lit, litUse: "value", body: lit.Body, sig: sig}
								f.root = f
								f.file, f.line = w.rel(lit.Pos())
								f.id = fmt.Sprintf("%s.$pkglit@%s:%d", p.types.Name(), f.file[strings.LastIndex(f.file, "/")+1:], f.line)
								w.byLit[lit] = f
								w.fns = append(w.fns, f)
								w.indexBody(f)
								return false
							})
						}
					}
				}
			}
		}
	}
}

func recvName(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.StarExpr:
		return recvName(x.X)
	case *ast.Ident:
		return x.Name
	case *ast.IndexExpr:
		return recvName(x.X)
	case *ast.IndexListExpr:
		return recvName(x.X)
	}
	return "?"
}

// indexBody creates fn records for the literals of root, counts direct lock
// operations, and collects bound literals and interesting variables.
func (w *world) indexBody(root *fn) {
	info := root.p.info
	root.bound = map[types.Object]*ast.FuncLit{}
	root.interesting = map[types.Object]bool{}
	assigned := map[types.Object]int{}
	if res := root.sig.Results(); res != nil {
		for i := 0; i < res.Len(); i++ {
			if v := res.At(i); v.Name() != "" && (isError(v.Type()) || isBool(v.Type())) {
				root.interesting[v] = true
			}
		}
	}
	var condIdents func(e ast.Expr)
	condIdents = func(e ast.Expr) {
		switch x := unparen(e).(type) {
		case *ast.Ident:
			if o := info.Uses[x]; o != nil {
				if _, ok := o.(*types.Var); ok && isBool(o.Type()) {
					root.interesting[o] = true
				}
			}
		case *ast.UnaryExpr:
			if x.Op == token.NOT {
				condIdents(x.X)
			}
		case *ast.BinaryExpr:
			switch x.Op {
			case token.LAND, token.LOR:
				condIdents(x.X)
				condIdents(x.Y)
			case token.EQL, token.NEQ:
				for _, side := range []ast.Expr{x.X, x.Y} {
					if id, ok := unparen(side).(*ast.Ident); ok {
						if o := info.Uses[id]; o != nil {
							if _, ok := o.(*types.Var); ok && isError(o.Type()) {
								root.interesting[o] = true
							}
						}
					}
				}
			}
		}
	}
	bind := func(l ast.Expr, r ast.Expr) {
		id, ok := l.(*ast.Ident)
		if !ok {
			return
		}
		o := info.Defs[id]
		if o == nil {
			o = info.Uses[id]
		}
		if o == nil {
			return
		}
		if _, isFunc := o.Type().Underlying().(*types.Signature); !isFunc {
			return
		}
		assigned[o]++
		if lit, ok := unparen(r).(*ast.FuncLit); ok && r != nil {
			root.bound[o] = lit
		}
	}
	type frame struct {
		f *fn
	}
	stack := []*fn{root}
	var nodes []ast.Node
	nlit := 0
	ast.Inspect(root.body, func(n ast.Node) bool {
		if n == nil {
			top := nodes[len(nodes)-1]
			nodes = nodes[:len(nodes)-1]
			if _, ok := top.(*ast.FuncLit); ok {
				stack = stack[:len(stack)-1]
			}
			return true
		}
		var parentNode ast.Node
		if len(nodes) > 0 {
			parentNode = nodes[len(nodes)-1]
		}
		nodes = append(nodes, n)
		cur := stack[len(stack)-1]
		switch x := n.(type) {
		case *ast.FuncLit:
			sig, _ := info.Types[x].Type.(*types.Signature)
			nlit++
			f := &fn{p: root.p, lit: x, body: x.Body, sig: sig, parent: cur, root: root}
			f.file, f.line = w.rel(x.Pos())
			f.id = fmt.Sprintf("%s$%d", root.id, nlit)
			f.litUse = "value"
			switch pn := parentNode.(type) {
			case *ast.CallExpr:
				if unparen(pn.Fun) == ast.Expr(x) {
					f.litUse = "call"
					if len(nodes) >= 3 {
						switch nodes[len(nodes)-3].(type) {
						case *ast.DeferStmt:
							f.litUse = "defer"
						case *ast.GoStmt:
							f.litUse = "go"
						}
					}
				} else {
					f.litUse = "arg"
				}
			case *ast.AssignStmt, *ast.ValueSpec:
				f.litUse = "bound"
			}
			w.byLit[x] = f
			if sig != nil {
				w.fns = append(w.fns, f)
			}
			stack = append(stack, f)
		case *ast.IfStmt:
			condIdents(x.Cond)
		case *ast.ForStmt:
			if x.Cond != nil {
				condIdents(x.Cond)
			}
		case *ast.SwitchStmt:
			if x.Tag == nil {
				for _, cl := range x.Body.List {
					for _, e := range cl.(*ast.CaseClause).List {
						condIdents(e)
					}
				}
			}
		case *ast.AssignStmt:
			if len(x.Lhs) == len(x.Rhs) {
				for i := range x.Lhs {
					bind(x.Lhs[i], x.Rhs[i])
				}
			} else {
				for _, l := range x.Lhs {
					bind(l, nil)
				}
			}
		case *ast.ValueSpec:
			for i, name := range x.Names {
				if i < len(x.Values) {
					bind(name, x.Values[i])
				}
			}
		case *ast.CallExpr:
			if op := w.muOp(info, x); op != "" {
				recv := types.ExprString(unparen(unparen(x.Fun).(*ast.SelectorExpr).X).(*ast.SelectorExpr).X)
				if otherEngine[root.id] == recv {
					// The mutex of a second, isolated engine: not the lock
					// this function's contract is about.
					w.targets[x] = target{}
					root.flag("other-engine:" + recv)
					break
				}
				if root.receivers == nil {
					root.receivers = map[string]int{}
				}
				root.receivers[recv]++
				deferred := false
				if _, ok := parentNode.(*ast.DeferStmt); ok {
					deferred = true
				}
				switch {
				case op == "Lock" && deferred:
					cur.deferLocks++
				case op == "Lock" || op == "TryLock":
					cur.locks++
				case deferred:
					cur.deferUnlocks++
				default:
					cur.unlocks++
				}
				for f := cur; f != nil; f = f.parent {
					f.nestedOps++
				}
			}
		}
		return true
	})
	for o, n := range assigned {
		if n != 1 {
			delete(root.bound, o)
		}
	}
}

// muOp reports Lock/Unlock/TryLock when call operates on a tracked mutex.
func (w *world) muOp(info *types.Info, call *ast.CallExpr) string {
	sel, ok := unparen(call.Fun).(*ast.SelectorExpr)
	if !ok {
		return ""
	}
	switch sel.Sel.Name {
	case "Lock", "Unlock", "TryLock":
	default:
		return ""
	}
	inner, ok := unparen(sel.X).(*ast.SelectorExpr)
	if !ok {
		return ""
	}
	if w.mu[info.Uses[inner.Sel]] {
		return sel.Sel.Name
	}
	return ""
}

// resolve finds what a call statically calls.
func (w *world) resolve(info *types.Info, root *fn, call *ast.CallExpr) target {
	if t, ok := w.targets[call]; ok {
		return t
	}
	t := w.resolve1(info, root, call)
	w.targets[call] = t
	return t
}

func (w *world) resolve1(info *types.Info, root *fn, call *ast.CallExpr) target {
	if op := w.muOp(info, call); op != "" {
		return target{op: op}
	}
	fun := unparen(call.Fun)
	switch x := fun.(type) {
	case *ast.IndexExpr:
		fun = unparen(x.X)
	case *ast.IndexListExpr:
		fun = unparen(x.X)
	}
	var obj types.Object
	switch x := fun.(type) {
	case *ast.FuncLit:
		return target{lit: x}
	case *ast.Ident:
		obj = info.Uses[x]
		if b, ok := obj.(*types.Builtin); ok && b.Name() == "panic" {
			return target{panics: true}
		}
	case *ast.SelectorExpr:
		obj = info.Uses[x.Sel]
	}
	switch o := obj.(type) {
	case *types.Var:
		if lit := root.bound[o]; lit != nil {
			return target{lit: lit}
		}
	case *types.Func:
		o = o.Origin()
		if o.Pkg() != nil && noReturn[o.Pkg().Path()+"."+o.Name()] {
			return target{panics: true}
		}
		if f := w.byObj[o]; f != nil {
			return target{fns: []*fn{f}}
		}
		sig := o.Type().(*types.Signature)
		if recv := sig.Recv(); recv != nil {
			if _, ok := recv.Type().Underlying().(*types.Interface); ok {
				return target{iface: o}
			}
		}
		return target{ext: o}
	}
	return target{}
}

// otherEngine names the functions that also lock a second, isolated engine
// (a Restore stage or a replacement source) and the receiver expression of
// that engine. Its operations are not part of the function's contract.
var otherEngine = map[string]string{
	"core.Engine.replaceCatalogContents":          "source",
	"core.Engine.repairRemappedGenerationsRelock": "stage",
	"core.Engine.preserveTemporaryRelock":         "installedStage",
}

// noReturn lists functions and methods that end the goroutine or process.
var noReturn = map[string]bool{
	"testing.Fatal": true, "testing.Fatalf": true, "testing.FailNow": true, "testing.Skip": true, "testing.Skipf": true, "testing.SkipNow": true,
	"os.Exit": true, "runtime.Goexit": true, "log.Fatal": true, "log.Fatalf": true, "log.Fatalln": true,
}

var errorCtorPkgs = map[string]bool{"errors": true, "fmt": true, "stuntgres/internal/sqlstate": true}

// callErrKind is kSet when the call always returns a non-nil error.
func (w *world) callErrKind(a *analyzer, call *ast.CallExpr) kind {
	t := w.resolve(a.info, a.root, call)
	if t.ext != nil && t.ext.Pkg() != nil && errorCtorPkgs[t.ext.Pkg().Path()] {
		return kSet
	}
	if len(t.fns) == 0 {
		return kAny
	}
	for _, f := range t.fns {
		if !w.isAlwaysErr(f) {
			return kAny
		}
	}
	return kSet
}

func (w *world) isAlwaysErr(f *fn) bool {
	switch f.alwaysErr {
	case 1:
		return true
	case 2, 3:
		return false
	}
	f.alwaysErr = 3
	res := f.sig.Results()
	ok := res != nil && res.Len() >= 1 && isError(res.At(res.Len()-1).Type())
	seen := false
	if ok {
		ast.Inspect(f.body, func(n ast.Node) bool {
			if !ok {
				return false
			}
			switch x := n.(type) {
			case *ast.FuncLit:
				return false
			case *ast.ReturnStmt:
				seen = true
				if len(x.Results) != res.Len() {
					ok = false
					return false
				}
				switch e := unparen(x.Results[len(x.Results)-1]).(type) {
				case *ast.UnaryExpr:
					ok = e.Op == token.AND
				case *ast.CompositeLit:
				case *ast.CallExpr:
					t := w.resolve(f.p.info, f.root, e)
					switch {
					case t.ext != nil && t.ext.Pkg() != nil && errorCtorPkgs[t.ext.Pkg().Path()]:
					case len(t.fns) == 1 && w.isAlwaysErr(t.fns[0]):
					default:
						ok = false
					}
				default:
					ok = false
				}
			}
			return true
		})
	}
	if ok && seen {
		f.alwaysErr = 1
		return true
	}
	f.alwaysErr = 2
	return false
}

// constFlag is kSet or kZero when every return of f gives the literal true
// or false as result idx, else kAny.
func (w *world) constFlag(f *fn, idx int) kind {
	if f.constFlag != kNone {
		return f.constFlag
	}
	result := kNone
	ast.Inspect(f.body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.ReturnStmt:
			k := kAny
			if len(x.Results) == f.sig.Results().Len() {
				if id, ok := unparen(x.Results[idx]).(*ast.Ident); ok {
					switch f.p.info.Uses[id] {
					case types.Universe.Lookup("true"):
						k = kSet
					case types.Universe.Lookup("false"):
						k = kZero
					}
				}
			}
			if result == kNone {
				result = k
			} else if result != k {
				result = kAny
			}
		}
		return true
	})
	if result == kNone {
		result = kAny
	}
	f.constFlag = result
	return result
}
