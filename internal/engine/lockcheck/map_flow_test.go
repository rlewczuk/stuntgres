package lockcheck

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"maps"
	"slices"
)

// mapFlow follows the published maps of storage.Store through the analyzed
// packages. A node is a variable, parameter, result or struct field whose type
// is the type of one of the Store's maps. An edge says that the value of one
// node may be assigned to another. Every node that a Store field reaches may
// hold a published map, so nothing may write through it. The analysis knows no
// order and no calling context; a map from a source that it cannot follow (an
// element of a container, a function value) counts as published.
//
// A new map becomes published when it is installed: when it is given to a
// parameter, or to a field in a struct literal, that reaches a Store field.
// A write is reported when it stands later in the text of the same function and
// names the same variable or field; an alias, a loop that installs after the
// write and an installation by a plain assignment to a field are not seen.
type mapFlow struct {
	w        *world
	store    map[*types.Var]bool // the fields of Store
	maps     []types.Type        // their types
	setters  string              // file that may assign the fields
	unknown  *types.Var          // node for a source that cannot be followed
	edges    map[*types.Var][]*types.Var
	writes   []mapWrite
	installs []mapInstall
	dynamic  []mapWrite                  // arguments of calls through function values
	abstract map[*types.Func]bool        // called interface methods
	methods  map[string][]*types.Func    // concrete methods by name
	literals map[*types.Var]*ast.FuncLit // the only literal of a local function variable, or nil
	findings []mapFinding
	decl     ast.Decl // the declaration being read
}

// mapWrite is a write to an entry of a map that comes from sources.
type mapWrite struct {
	pos     token.Pos
	text    string
	sources []*types.Var
	decl    ast.Decl
}

// mapInstall gives the map of source to the parameter or struct field to. It
// installs the map if to reaches a Store field.
type mapInstall struct {
	pos    token.Pos
	to     *types.Var
	source *types.Var
	decl   ast.Decl
}

type mapFinding struct {
	pos token.Pos
	msg string
}

func newMapFlow(w *world) *mapFlow {
	m := &mapFlow{
		w: w, store: map[*types.Var]bool{}, setters: "internal/engine/storage/state_write.go",
		unknown: types.NewVar(token.NoPos, nil, "a source that cannot be followed", nil),
		edges:   map[*types.Var][]*types.Var{}, abstract: map[*types.Func]bool{}, methods: map[string][]*types.Func{},
		literals: map[*types.Var]*ast.FuncLit{},
	}
	store := w.l.pkgs[analyzedPath+"/storage"].types.Scope().Lookup("Store").Type().Underlying().(*types.Struct)
	for i := range store.NumFields() {
		if f := store.Field(i); isMap(f.Type()) {
			m.store[f] = true
			m.maps = append(m.maps, f.Type())
		}
	}
	return m
}

func isMap(t types.Type) bool { _, ok := t.Underlying().(*types.Map); return ok }

// tracked reports whether t is the type of one of the Store's maps.
func (m *mapFlow) tracked(t types.Type) bool {
	return t != nil && isMap(t) && slices.ContainsFunc(m.maps, func(s types.Type) bool { return types.Identical(t.Underlying(), s.Underlying()) })
}

func (m *mapFlow) find(pos token.Pos, format string, args ...any) {
	m.findings = append(m.findings, mapFinding{pos, fmt.Sprintf(format, args...)})
}

func (m *mapFlow) link(to *types.Var, from ...*types.Var) {
	if to == nil || !m.tracked(to.Type()) {
		return
	}
	for _, f := range from {
		m.edges[f] = append(m.edges[f], to)
	}
}

// give links from to a parameter or a field of a struct literal at pos.
func (m *mapFlow) give(pos token.Pos, to *types.Var, from ...*types.Var) {
	m.link(to, from...)
	for _, f := range from {
		m.installs = append(m.installs, mapInstall{pos, to, f, m.decl})
	}
}

// bind finds the variables of p that hold one function literal and nothing else.
func (m *mapFlow) bind(p *pkg) {
	assign := func(to, from ast.Expr) {
		v := variable(p, ast.Unparen(to))
		if v == nil {
			return
		}
		if _, ok := v.Type().Underlying().(*types.Signature); !ok {
			return
		}
		lit, _ := ast.Unparen(from).(*ast.FuncLit)
		if _, again := m.literals[v]; again {
			lit = nil
		}
		m.literals[v] = lit
	}
	for _, file := range p.files {
		ast.Inspect(file, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.AssignStmt:
				for i, l := range x.Lhs {
					assign(l, x.Rhs[min(i, len(x.Rhs)-1)])
				}
			case *ast.ValueSpec:
				for i, v := range x.Values {
					assign(x.Names[i], v)
				}
			}
			return true
		})
	}
}

// add reads the bodies and declarations of p.
func (m *mapFlow) add(p *pkg) {
	m.bind(p)
	for _, file := range p.files {
		for _, d := range file.Decls {
			m.decl = d
			if fd, ok := d.(*ast.FuncDecl); ok {
				fn, _ := p.info.Defs[fd.Name].(*types.Func)
				if fn == nil || fd.Body == nil {
					continue
				}
				if fd.Recv != nil {
					m.methods[fn.Name()] = append(m.methods[fn.Name()], fn)
				}
				m.body(p, fn.Signature(), fd.Body)
				continue
			}
			m.body(p, nil, d)
		}
	}
}

// body reads one function body or declaration; sig receives its returns.
func (m *mapFlow) body(p *pkg, sig *types.Signature, root ast.Node) {
	typ := func(e ast.Expr) types.Type { return p.info.Types[e].Type }
	assign := func(to *types.Var, e ast.Expr) { m.link(to, m.sources(p, e)...) }
	write := func(e ast.Expr) {
		if m.tracked(typ(e)) {
			m.writes = append(m.writes, mapWrite{e.Pos(), types.ExprString(e), m.sources(p, e), m.decl})
		}
	}
	target := func(e ast.Expr) *types.Var {
		e = ast.Unparen(e)
		if x, ok := e.(*ast.IndexExpr); ok {
			write(x.X)
			return nil
		}
		v := variable(p, e)
		if m.store[v] && !m.setter(e.Pos()) {
			m.find(e.Pos(), "%s is assigned outside %s", types.ExprString(e), m.setters)
		}
		return v
	}
	results := func(to func(int) *types.Var, call ast.Expr, n int) {
		var from *types.Tuple
		if c, ok := ast.Unparen(call).(*ast.CallExpr); ok {
			if s := m.callee(p, c); s != nil {
				from = s.Results()
			}
		}
		for i := range n {
			if from != nil && i < from.Len() && m.tracked(from.At(i).Type()) {
				m.link(to(i), from.At(i))
			} else {
				m.link(to(i), m.unknown)
			}
		}
	}
	ast.Inspect(root, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.FuncLit:
			if n == root {
				return true
			}
			m.body(p, typ(x).(*types.Signature), x.Body)
			return false
		case *ast.AssignStmt:
			if len(x.Lhs) != len(x.Rhs) {
				results(func(i int) *types.Var { return target(x.Lhs[i]) }, x.Rhs[0], len(x.Lhs))
				break
			}
			for i, l := range x.Lhs {
				assign(target(l), x.Rhs[i])
			}
		case *ast.ValueSpec:
			names := func(i int) *types.Var { v, _ := p.info.Defs[x.Names[i]].(*types.Var); return v }
			if len(x.Values) == 1 && len(x.Names) > 1 {
				results(names, x.Values[0], len(x.Names))
				break
			}
			for i, v := range x.Values {
				assign(names(i), v)
			}
		case *ast.RangeStmt:
			for _, e := range []ast.Expr{x.Key, x.Value} {
				if e != nil {
					m.link(target(e), m.unknown)
				}
			}
		case *ast.ReturnStmt:
			if sig == nil {
				break
			}
			if len(x.Results) == 1 && sig.Results().Len() > 1 {
				results(sig.Results().At, x.Results[0], sig.Results().Len())
				break
			}
			for i, e := range x.Results {
				assign(sig.Results().At(i), e)
			}
		case *ast.CompositeLit:
			t := typ(x)
			if ptr, ok := t.Underlying().(*types.Pointer); ok {
				t = ptr.Elem()
			}
			s, ok := t.Underlying().(*types.Struct)
			if !ok {
				break
			}
			for i, e := range x.Elts {
				if kv, ok := e.(*ast.KeyValueExpr); ok {
					m.give(x.Pos(), target(kv.Key), m.sources(p, kv.Value)...)
				} else {
					m.give(x.Pos(), s.Field(i), m.sources(p, e)...)
				}
			}
		case *ast.UnaryExpr:
			if v := variable(p, ast.Unparen(x.X)); x.Op == token.AND && m.store[v] {
				m.find(x.Pos(), "the address of %s is taken", types.ExprString(x.X))
			}
		case *ast.CallExpr:
			m.call(p, x, write)
		}
		return true
	})
}

func (m *mapFlow) setter(pos token.Pos) bool { file, _ := m.w.rel(pos); return file == m.setters }

// call links the arguments of x to the parameters of its callee.
func (m *mapFlow) call(p *pkg, x *ast.CallExpr, write func(ast.Expr)) {
	if len(x.Args) == 0 || p.info.Types[x.Fun].IsType() {
		return
	}
	fun := ast.Unparen(x.Fun)
	if b, ok := object(p, fun).(*types.Builtin); ok {
		if b.Name() == "delete" || b.Name() == "clear" {
			write(x.Args[0])
		}
		return
	}
	fn, _ := object(p, fun).(*types.Func)
	if fn != nil && fn.Pkg() != nil && fn.Pkg().Path() == "maps" {
		switch fn.Name() {
		case "Copy", "Insert", "DeleteFunc":
			write(x.Args[0])
		}
		return
	}
	sig := m.callee(p, x)
	for i, a := range x.Args {
		if !m.tracked(p.info.Types[a].Type) {
			continue
		}
		from := m.sources(p, a)
		if fn == nil && sig == nil {
			m.dynamic = append(m.dynamic, mapWrite{a.Pos(), types.ExprString(a), from, m.decl})
			continue
		}
		if i < sig.Params().Len() {
			m.give(x.Pos(), sig.Params().At(i), from...)
		}
	}
}

// callee returns the declared signature of the function that x calls, or nil
// for a call through a function value.
func (m *mapFlow) callee(p *pkg, x *ast.CallExpr) *types.Signature {
	fun := ast.Unparen(x.Fun)
	if lit, ok := fun.(*ast.FuncLit); ok {
		return p.info.Types[lit].Type.(*types.Signature)
	}
	if v := variable(p, fun); v != nil && !v.IsField() && m.literals[v] != nil {
		return p.info.Types[m.literals[v]].Type.(*types.Signature)
	}
	fn, _ := object(p, fun).(*types.Func)
	if fn == nil {
		return nil
	}
	fn = fn.Origin()
	if recv := fn.Signature().Recv(); recv != nil && types.IsInterface(recv.Type()) {
		m.abstract[fn] = true
	}
	return fn.Signature()
}

// object returns the object that an identifier, a selector or an instantiated
// generic function names.
func object(p *pkg, e ast.Expr) types.Object {
	switch x := e.(type) {
	case *ast.IndexExpr:
		return object(p, x.X)
	case *ast.IndexListExpr:
		return object(p, x.X)
	case *ast.SelectorExpr:
		return p.info.Uses[x.Sel]
	case *ast.Ident:
		if d := p.info.Defs[x]; d != nil {
			return d
		}
		return p.info.Uses[x]
	}
	return nil
}

func variable(p *pkg, e ast.Expr) *types.Var {
	if _, ok := e.(*ast.IndexExpr); ok {
		return nil
	}
	v, _ := object(p, e).(*types.Var)
	if v != nil {
		return v.Origin()
	}
	return nil
}

// sources returns the nodes whose map e may be; none for a new map or nil.
func (m *mapFlow) sources(p *pkg, e ast.Expr) []*types.Var {
	tv := p.info.Types[e]
	if tv.IsNil() || !m.tracked(tv.Type) {
		return nil
	}
	e = ast.Unparen(e)
	if v := variable(p, e); v != nil {
		return []*types.Var{v}
	}
	switch x := e.(type) {
	case *ast.CompositeLit:
		return nil
	case *ast.CallExpr:
		if p.info.Types[x.Fun].IsType() {
			return m.sources(p, x.Args[0])
		}
		switch o := object(p, ast.Unparen(x.Fun)).(type) {
		case *types.Builtin: // make
			return nil
		case *types.Func:
			if o.Pkg() != nil && o.Pkg().Path() == "maps" { // Clone, Collect
				return nil
			}
		}
		if s := m.callee(p, x); s != nil && m.tracked(s.Results().At(0).Type()) {
			return []*types.Var{s.Results().At(0)}
		}
	}
	return []*types.Var{m.unknown}
}

// installers returns the nodes whose map may reach a Store field.
func (m *mapFlow) installers() map[*types.Var]bool {
	reach := maps.Clone(m.store)
	for grown := true; grown; {
		grown = false
		for v, to := range m.edges {
			if !reach[v] && slices.ContainsFunc(to, func(t *types.Var) bool { return reach[t] }) {
				reach[v], grown = true, true
			}
		}
	}
	return reach
}

// check follows the published maps and returns every forbidden write.
func (m *mapFlow) check() []mapFinding {
	for method := range m.abstract {
		for _, impl := range m.methods[method.Name()] {
			a, b := method.Signature(), impl.Signature()
			if !types.Identical(types.NewSignatureType(nil, nil, nil, a.Params(), a.Results(), a.Variadic()), types.NewSignatureType(nil, nil, nil, b.Params(), b.Results(), b.Variadic())) {
				continue
			}
			for i := range a.Params().Len() {
				m.link(b.Params().At(i), a.Params().At(i))
			}
			for i := range a.Results().Len() {
				m.link(a.Results().At(i), b.Results().At(i))
			}
		}
	}
	// from names, for each node that may hold a published map, the node that
	// gave it the map.
	from := map[*types.Var]*types.Var{m.unknown: nil}
	queue := []*types.Var{m.unknown}
	for f := range m.store {
		from[f] = nil
		queue = append(queue, f)
	}
	for len(queue) > 0 {
		v := queue[0]
		queue = queue[1:]
		for _, to := range m.edges[v] {
			if _, seen := from[to]; !seen {
				from[to] = v
				queue = append(queue, to)
			}
		}
	}
	installers := m.installers()
	report := func(w mapWrite, what string) {
		for _, v := range w.sources {
			if _, published := from[v]; !published {
				continue
			}
			path := v.Name()
			for v = from[v]; v != nil; v = from[v] {
				file, line := m.w.rel(v.Pos())
				path = fmt.Sprintf("%s (%s:%d) -> %s", v.Name(), file, line, path)
			}
			m.find(w.pos, "%s %s, which may be a published map: %s", what, w.text, path)
			return
		}
	}
	for _, w := range m.writes {
		report(w, "write to")
		for _, i := range m.installs {
			if installers[i.to] && i.decl == w.decl && i.pos < w.pos && slices.Contains(w.sources, i.source) {
				m.find(w.pos, "write to %s after it was installed", w.text)
			}
		}
	}
	for _, d := range m.dynamic {
		report(d, "call of a function value with")
	}
	slices.SortFunc(m.findings, func(a, b mapFinding) int { return int(a.pos - b.pos) })
	return m.findings
}
