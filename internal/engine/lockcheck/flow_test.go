package lockcheck

import (
	"go/ast"
	"go/token"
	"go/types"
)

// kind is what is known about one result of a return: the final error result
// or the last bool result ("handled", "done", "ok").
type kind int8

const (
	kNone kind = iota // the function has no such result
	kAny              // unknown
	kZero             // nil error / false
	kSet              // non-nil error / true
)

type tag struct {
	obj types.Object
	val kind
}

const (
	nflags = 6 // bool variables
	nerrs  = 3 // error variables
	ntags  = nflags + nerrs
)

// state is one abstract path state: relative depth, which defer statements
// of the current activation are registered, and known values of a few
// interesting variables. Bool flags and error variables have separate slots
// so that a run of shadowed err variables cannot evict a "locked" flag.
type state struct {
	depth  int8
	defers uint32
	tags   [ntags]tag
}

type states map[state]struct{}

func one(st state) states { return states{st: {}} }

func (s states) addAll(o states) {
	for st := range o {
		s[st] = struct{}{}
	}
}

func (st state) tagOf(obj types.Object) kind {
	for _, t := range st.tags {
		if t.obj == obj {
			return t.val
		}
	}
	return kAny
}

func span(obj types.Object) (lo, hi int) {
	if obj != nil && obj.Type() != nil && isBool(obj.Type()) {
		return 0, nflags
	}
	return nflags, ntags
}

func (st state) clear(obj types.Object) state {
	lo, hi := span(obj)
	for i := lo; i < hi; i++ {
		if st.tags[i].obj == obj {
			copy(st.tags[i:hi], st.tags[i+1:hi])
			st.tags[hi-1] = tag{}
			return st
		}
	}
	return st
}

func (st state) set(obj types.Object, val kind) state {
	st = st.clear(obj)
	if val != kZero && val != kSet || obj == nil {
		return st
	}
	lo, hi := span(obj)
	n := lo
	for n < hi && st.tags[n].obj != nil {
		n++
	}
	if n == hi {
		// Full: drop the tag of the earliest-declared variable.
		copy(st.tags[lo:hi], st.tags[lo+1:hi])
		st.tags[hi-1] = tag{}
		n--
	}
	// Keep tags ordered by declaration position so equal facts compare equal.
	i := n
	for i > lo && st.tags[i-1].obj.Pos() > obj.Pos() {
		st.tags[i] = st.tags[i-1]
		i--
	}
	st.tags[i] = tag{obj, val}
	return st
}

type ret struct {
	st        state
	err, flag kind
}

type frame struct {
	label      string
	loop       bool
	breaks     states
	continues  states
	labelOwner ast.Stmt
}

// activation is one function body being interpreted: a declaration, or a
// literal interpreted inline at its call site.
type activation struct {
	sig     *types.Signature
	errIdx  int // index of the final error result, or -1
	flagIdx int // index of the last bool result, or -1
	defers  []*ast.DeferStmt
	frames  []*frame
	rets    []ret
}

type analyzer struct {
	w        *world
	f        *fn
	info     *types.Info
	root     *fn
	inlining int
	steps    int
	noTags   bool
	active   map[*ast.FuncLit]bool
	curRet   token.Pos
	// own is the declared contract of the function being checked. Depth is
	// absolute: 0 not held, 1 held.
	own contract
}

var universeError = types.Universe.Lookup("error").Type()

func isError(t types.Type) bool { return t != nil && types.Identical(t, universeError) }
func isBool(t types.Type) bool {
	b, ok := t.Underlying().(*types.Basic)
	return ok && b.Info()&types.IsBoolean != 0
}

// resultIdx returns the index of the final error result and of the last bool
// result of a result tuple (or single type), -1 when absent.
func resultIdx(t types.Type) (errIdx, flagIdx int) {
	errIdx, flagIdx = -1, -1
	if t == nil {
		return
	}
	tuple, ok := t.(*types.Tuple)
	if !ok {
		if isError(t) {
			errIdx = 0
		} else if isBool(t) {
			flagIdx = 0
		}
		return
	}
	n := tuple.Len()
	if n == 0 {
		return
	}
	if isError(tuple.At(n - 1).Type()) {
		errIdx = n - 1
	}
	for i := n - 1; i >= 0; i-- {
		if isBool(tuple.At(i).Type()) {
			flagIdx = i
			break
		}
	}
	return
}

func newActivation(sig *types.Signature) *activation {
	c := &activation{sig: sig}
	c.errIdx, c.flagIdx = resultIdx(sig.Results())
	return c
}

func unparen(e ast.Expr) ast.Expr {
	for {
		p, ok := e.(*ast.ParenExpr)
		if !ok {
			return e
		}
		e = p.X
	}
}

// finish runs the registered defers of c for st and records the return.
func (a *analyzer) finish(c *activation, st state, errK, flagK kind) {
	// Named results take the returned kinds so that deferred closures that
	// test them see the right value.
	if res := c.sig.Results(); res != nil {
		if c.errIdx >= 0 && res.At(c.errIdx).Name() != "" {
			st = st.set(res.At(c.errIdx), errK)
		}
		if c.flagIdx >= 0 && res.At(c.flagIdx).Name() != "" {
			st = st.set(res.At(c.flagIdx), flagK)
		}
	}
	cur := one(st)
	for i := len(c.defers) - 1; i >= 0; i-- {
		next := states{}
		for s := range cur {
			if s.defers&(1<<uint(i)) == 0 {
				next[s] = struct{}{}
				continue
			}
			for _, r := range a.call(c, c.defers[i].Call, s) {
				next[r.st] = struct{}{}
			}
		}
		cur = next
	}
	for s := range cur {
		s.defers = 0
		if a.inlining == 0 {
			a.declReturn(s, errK, flagK)
		}
		c.rets = append(c.rets, ret{s, errK, flagK})
	}
}

func (a *analyzer) block(c *activation, list []ast.Stmt, in states) states {
	cur := in
	for _, s := range list {
		if len(cur) == 0 {
			return cur
		}
		cur = a.stmt(c, s, cur, "")
	}
	return cur
}

func (a *analyzer) findFrame(c *activation, label string, wantLoop bool) *frame {
	for i := len(c.frames) - 1; i >= 0; i-- {
		fr := c.frames[i]
		if label != "" {
			if fr.label == label {
				return fr
			}
			continue
		}
		if !wantLoop || fr.loop {
			return fr
		}
	}
	return nil
}

func (a *analyzer) stmt(c *activation, s ast.Stmt, in states, label string) states {
	a.steps++
	if a.steps > 400000 && !a.noTags {
		a.noTags = true
		a.f.flag("step-limit")
	}
	if len(in) > 64 || a.noTags && len(in) > 1 {
		// Widen: drop tags.
		a.f.flag("widened")
		w := states{}
		for st := range in {
			st.tags = [ntags]tag{}
			w[st] = struct{}{}
		}
		in = w
	}
	switch s := s.(type) {
	case nil:
		return in
	case *ast.BlockStmt:
		return a.block(c, s.List, in)
	case *ast.ExprStmt:
		return a.expr(c, s.X, in)
	case *ast.LabeledStmt:
		return a.stmt(c, s.Stmt, in, s.Label.Name)
	case *ast.EmptyStmt:
		return in
	case *ast.IncDecStmt:
		return a.expr(c, s.X, in)
	case *ast.SendStmt:
		return a.expr(c, s.Value, a.expr(c, s.Chan, in))
	case *ast.GoStmt:
		// Arguments are evaluated here; the call runs on another goroutine.
		cur := in
		for _, arg := range s.Call.Args {
			cur = a.expr(c, arg, cur)
		}
		return cur
	case *ast.DeferStmt:
		idx := -1
		for i, d := range c.defers {
			if d == s {
				idx = i
			}
		}
		if idx < 0 {
			c.defers = append(c.defers, s)
			idx = len(c.defers) - 1
		}
		if idx >= 32 {
			a.f.flag("too-many-defers")
			return in
		}
		out := states{}
		for st := range in {
			st.defers |= 1 << uint(idx)
			out[st] = struct{}{}
		}
		return out
	case *ast.DeclStmt:
		return a.decl(c, s, in)
	case *ast.AssignStmt:
		return a.assign(c, s, in)
	case *ast.ReturnStmt:
		a.doReturn(c, s, in)
		return states{}
	case *ast.BranchStmt:
		name := ""
		if s.Label != nil {
			name = s.Label.Name
		}
		switch s.Tok {
		case token.BREAK:
			if fr := a.findFrame(c, name, false); fr != nil {
				fr.breaks.addAll(in)
			}
		case token.CONTINUE:
			if fr := a.findFrame(c, name, true); fr != nil {
				fr.continues.addAll(in)
			}
		case token.GOTO:
			a.f.flag("goto")
		case token.FALLTHROUGH:
			return in // handled by the switch
		}
		return states{}
	case *ast.IfStmt:
		cur := a.stmt(c, s.Init, in, "")
		t, f := a.cond(c, s.Cond, cur)
		out := a.block(c, s.Body.List, t)
		if s.Else != nil {
			f = a.stmt(c, s.Else, f, "")
		}
		res := states{}
		res.addAll(out)
		res.addAll(f)
		return res
	case *ast.ForStmt:
		cur := a.stmt(c, s.Init, in, "")
		fr := &frame{label: label, loop: true, breaks: states{}, continues: states{}}
		c.frames = append(c.frames, fr)
		head := states{}
		head.addAll(cur)
		exit := states{}
		for iter := 0; ; iter++ {
			t, f := head, states{}
			if s.Cond != nil {
				t, f = a.cond(c, s.Cond, head)
			}
			exit.addAll(f)
			fr.continues = states{}
			body := a.block(c, s.Body.List, t)
			body.addAll(fr.continues)
			body = a.stmt(c, s.Post, body, "")
			n := len(head)
			head.addAll(body)
			if len(head) == n || iter > 40 {
				if iter > 40 {
					a.f.flag("loop-not-converged")
				}
				break
			}
		}
		c.frames = c.frames[:len(c.frames)-1]
		exit.addAll(fr.breaks)
		return exit
	case *ast.RangeStmt:
		cur := a.expr(c, s.X, in)
		fr := &frame{label: label, loop: true, breaks: states{}, continues: states{}}
		c.frames = append(c.frames, fr)
		head := states{}
		head.addAll(cur)
		for iter := 0; ; iter++ {
			fr.continues = states{}
			t := states{}
			for st := range head {
				st = a.clearIdent(st, s.Key)
				st = a.clearIdent(st, s.Value)
				t[st] = struct{}{}
			}
			body := a.block(c, s.Body.List, t)
			body.addAll(fr.continues)
			n := len(head)
			head.addAll(body)
			if len(head) == n || iter > 40 {
				if iter > 40 {
					a.f.flag("loop-not-converged")
				}
				break
			}
		}
		c.frames = c.frames[:len(c.frames)-1]
		head.addAll(fr.breaks)
		return head
	case *ast.SwitchStmt:
		cur := a.stmt(c, s.Init, in, "")
		if s.Tag != nil {
			cur = a.expr(c, s.Tag, cur)
		}
		return a.clauses(c, s.Body, cur, label, s.Tag == nil)
	case *ast.TypeSwitchStmt:
		cur := a.stmt(c, s.Init, in, "")
		cur = a.stmt(c, s.Assign, cur, "")
		return a.clauses(c, s.Body, cur, label, false)
	case *ast.SelectStmt:
		fr := &frame{label: label, breaks: states{}, continues: states{}}
		c.frames = append(c.frames, fr)
		out := states{}
		for _, cl := range s.Body.List {
			cc := cl.(*ast.CommClause)
			cur := a.stmt(c, cc.Comm, in, "")
			out.addAll(a.block(c, cc.Body, cur))
		}
		c.frames = c.frames[:len(c.frames)-1]
		out.addAll(fr.breaks)
		return out
	}
	a.f.flag("unhandled-stmt")
	return in
}

// clauses interprets the case clauses of a switch. A tagless switch refines
// tags like an if/else chain.
func (a *analyzer) clauses(c *activation, body *ast.BlockStmt, in states, label string, tagless bool) states {
	fr := &frame{label: label, breaks: states{}, continues: states{}}
	c.frames = append(c.frames, fr)
	out := states{}
	rest := in // states not yet taken by an earlier case (tagless only)
	hasDefault := false
	var fall states
	var defaultClause *ast.CaseClause
	run := func(cc *ast.CaseClause, entry states) {
		if fall != nil {
			entry.addAll(fall)
			fall = nil
		}
		res := a.block(c, cc.Body, entry)
		if n := len(cc.Body); n > 0 {
			if br, ok := cc.Body[n-1].(*ast.BranchStmt); ok && br.Tok == token.FALLTHROUGH {
				fall = res
				return
			}
		}
		out.addAll(res)
	}
	for _, cl := range body.List {
		cc := cl.(*ast.CaseClause)
		if cc.List == nil {
			hasDefault = true
			defaultClause = cc
			continue
		}
		entry := states{}
		if tagless {
			for _, e := range cc.List {
				t, f := a.cond(c, e, rest)
				entry.addAll(t)
				rest = f
			}
		} else {
			cur := in
			for _, e := range cc.List {
				if _, isType := a.info.Types[e]; isType && a.info.Types[e].IsType() {
					continue
				}
				cur = a.expr(c, e, cur)
			}
			entry.addAll(cur)
		}
		run(cc, entry)
	}
	if hasDefault {
		entry := states{}
		if tagless {
			entry.addAll(rest)
		} else {
			entry.addAll(in)
		}
		run(defaultClause, entry)
	} else if tagless {
		out.addAll(rest)
	} else {
		out.addAll(in)
	}
	if fall != nil {
		out.addAll(fall)
	}
	c.frames = c.frames[:len(c.frames)-1]
	out.addAll(fr.breaks)
	return out
}

func (a *analyzer) obj(id *ast.Ident) types.Object {
	if o := a.info.Defs[id]; o != nil {
		return o
	}
	return a.info.Uses[id]
}

func (a *analyzer) clearIdent(st state, e ast.Expr) state {
	if id, ok := e.(*ast.Ident); ok && id.Name != "_" {
		if o := a.obj(id); o != nil {
			return st.clear(o)
		}
	}
	return st
}

func (a *analyzer) decl(c *activation, s *ast.DeclStmt, in states) states {
	gd, ok := s.Decl.(*ast.GenDecl)
	if !ok || gd.Tok != token.VAR {
		return in
	}
	cur := in
	for _, spec := range gd.Specs {
		vs := spec.(*ast.ValueSpec)
		lhs := make([]ast.Expr, len(vs.Names))
		for i, n := range vs.Names {
			lhs[i] = n
		}
		if len(vs.Values) == 0 {
			out := states{}
			for st := range cur {
				for _, n := range vs.Names {
					if o := a.info.Defs[n]; o != nil && a.root.interesting[o] && (isError(o.Type()) || isBool(o.Type())) {
						st = st.set(o, kZero)
					}
				}
				out[st] = struct{}{}
			}
			cur = out
			continue
		}
		cur = a.assignExprs(c, lhs, vs.Values, cur)
	}
	return cur
}

func (a *analyzer) assign(c *activation, s *ast.AssignStmt, in states) states {
	if s.Tok != token.ASSIGN && s.Tok != token.DEFINE {
		cur := in
		for _, e := range s.Rhs {
			cur = a.expr(c, e, cur)
		}
		out := states{}
		for st := range cur {
			for _, l := range s.Lhs {
				st = a.clearIdent(st, l)
			}
			out[st] = struct{}{}
		}
		return out
	}
	return a.assignExprs(c, s.Lhs, s.Rhs, in)
}

func (a *analyzer) assignExprs(c *activation, lhs, rhs []ast.Expr, in states) states {
	// Index/selector expressions on the left may contain calls.
	cur := in
	for _, l := range lhs {
		if _, ok := l.(*ast.Ident); !ok {
			cur = a.expr(c, l, cur)
		}
	}
	if len(rhs) == 1 {
		if call, ok := unparen(rhs[0]).(*ast.CallExpr); ok {
			errIdx, flagIdx := -1, -1
			if tv, ok := a.info.Types[call]; ok {
				errIdx, flagIdx = resultIdx(tv.Type)
			}
			out := states{}
			for st := range cur {
				for _, r := range a.call(c, call, st) {
					ns := r.st
					for _, l := range lhs {
						ns = a.clearIdent(ns, l)
					}
					if errIdx >= 0 && errIdx < len(lhs) {
						ns = a.tagIdent(ns, lhs[errIdx], r.err)
					}
					if flagIdx >= 0 && flagIdx < len(lhs) {
						ns = a.tagIdent(ns, lhs[flagIdx], r.flag)
					}
					out[ns] = struct{}{}
				}
			}
			return out
		}
	}
	for _, e := range rhs {
		cur = a.expr(c, e, cur)
	}
	out := states{}
	for st := range cur {
		for i, l := range lhs {
			st = a.clearIdent(st, l)
			if len(lhs) == len(rhs) {
				st = a.tagIdent(st, l, a.literalKind(rhs[i], st))
			}
		}
		out[st] = struct{}{}
	}
	return out
}

func (a *analyzer) tagIdent(st state, l ast.Expr, k kind) state {
	id, ok := l.(*ast.Ident)
	if !ok || id.Name == "_" {
		return st
	}
	o := a.obj(id)
	if o == nil || !a.root.interesting[o] {
		return st
	}
	return st.set(o, k)
}

// literalKind is the kind of a literal true/false/nil or a tagged identifier.
func (a *analyzer) literalKind(e ast.Expr, st state) kind {
	e = unparen(e)
	switch x := e.(type) {
	case *ast.Ident:
		switch a.info.Uses[x] {
		case types.Universe.Lookup("nil"), types.Universe.Lookup("false"):
			return kZero
		case types.Universe.Lookup("true"):
			return kSet
		}
		if o := a.info.Uses[x]; o != nil {
			return st.tagOf(o)
		}
	case *ast.UnaryExpr:
		if x.Op == token.NOT {
			switch a.literalKind(x.X, st) {
			case kZero:
				return kSet
			case kSet:
				return kZero
			}
		}
	}
	return kAny
}

// errKind is what is known about an expression returned as the error result.
func (a *analyzer) errKind(e ast.Expr, st state) kind {
	e = unparen(e)
	switch x := e.(type) {
	case *ast.Ident:
		o := a.info.Uses[x]
		if o == types.Universe.Lookup("nil") {
			return kZero
		}
		if o == nil {
			return kAny
		}
		if k := st.tagOf(o); k != kAny {
			return k
		}
		if v, ok := o.(*types.Var); ok && v.Parent() == v.Pkg().Scope() {
			return kSet // package-level sentinel
		}
	case *ast.SelectorExpr:
		if v, ok := a.info.Uses[x.Sel].(*types.Var); ok && !v.IsField() && v.Pkg() != nil && v.Parent() == v.Pkg().Scope() {
			return kSet
		}
	case *ast.UnaryExpr:
		if x.Op == token.AND {
			return kSet
		}
	case *ast.CompositeLit:
		return kSet
	case *ast.CallExpr:
		return a.w.callErrKind(a, x)
	}
	return kAny
}

func (a *analyzer) doReturn(c *activation, s *ast.ReturnStmt, in states) {
	if a.inlining == 0 {
		a.curRet = s.Pos()
	}
	nres := 0
	if c.sig.Results() != nil {
		nres = c.sig.Results().Len()
	}
	if len(s.Results) == 1 && nres >= 1 {
		if call, ok := unparen(s.Results[0]).(*ast.CallExpr); ok {
			// Tail call: the callee's result kinds pass through.
			ce, cf := -1, -1
			if tv, ok := a.info.Types[call]; ok {
				ce, cf = resultIdx(tv.Type)
			}
			for st := range in {
				for _, r := range a.call(c, call, st) {
					errK, flagK := kNone, kNone
					if c.errIdx >= 0 {
						errK = kAny
						if ce >= 0 && r.err != kNone {
							errK = r.err
						}
						if errK == kAny && ce >= 0 {
							errK = a.w.callErrKind(a, call)
						}
					}
					if c.flagIdx >= 0 {
						flagK = kAny
						if cf >= 0 && r.flag != kNone {
							flagK = r.flag
						}
					}
					a.finish(c, r.st, errK, flagK)
				}
			}
			return
		}
	}
	cur := in
	for _, e := range s.Results {
		cur = a.expr(c, e, cur)
	}
	for st := range cur {
		errK, flagK := kNone, kNone
		if c.errIdx >= 0 {
			errK = kAny
			if len(s.Results) == nres {
				errK = a.errKind(s.Results[c.errIdx], st)
			} else if len(s.Results) == 0 && c.sig.Results().At(c.errIdx).Name() != "" {
				errK = st.tagOf(c.sig.Results().At(c.errIdx))
			}
		}
		if c.flagIdx >= 0 {
			flagK = kAny
			if len(s.Results) == nres {
				flagK = a.literalKind(s.Results[c.flagIdx], st)
			} else if len(s.Results) == 0 && c.sig.Results().At(c.flagIdx).Name() != "" {
				flagK = st.tagOf(c.sig.Results().At(c.flagIdx))
			}
		}
		a.finish(c, st, errK, flagK)
	}
}

// cond splits in by the truth of e, using and refining tags.
func (a *analyzer) cond(c *activation, e ast.Expr, in states) (t, f states) {
	t, f = states{}, states{}
	if e == nil {
		t.addAll(in)
		return
	}
	e = unparen(e)
	switch x := e.(type) {
	case *ast.UnaryExpr:
		if x.Op == token.NOT {
			f, t = a.cond(c, x.X, in)
			return
		}
	case *ast.BinaryExpr:
		switch x.Op {
		case token.LAND:
			lt, lf := a.cond(c, x.X, in)
			rt, rf := a.cond(c, x.Y, lt)
			f.addAll(lf)
			f.addAll(rf)
			return rt, f
		case token.LOR:
			lt, lf := a.cond(c, x.X, in)
			rt, rf := a.cond(c, x.Y, lf)
			t.addAll(lt)
			t.addAll(rt)
			return t, rf
		case token.EQL, token.NEQ:
			l, r := unparen(x.X), unparen(x.Y)
			if a.isNil(l) {
				l, r = r, l
			}
			if a.isNil(r) {
				set, zero := t, f // for != nil
				if x.Op == token.EQL {
					set, zero = f, t
				}
				if id, ok := l.(*ast.Ident); ok {
					o := a.info.Uses[id]
					if o != nil && isError(o.Type()) {
						for st := range in {
							switch st.tagOf(o) {
							case kSet:
								set[st] = struct{}{}
							case kZero:
								zero[st] = struct{}{}
							default:
								if a.root.interesting[o] {
									set[st.set(o, kSet)] = struct{}{}
									zero[st.set(o, kZero)] = struct{}{}
								} else {
									set[st] = struct{}{}
									zero[st] = struct{}{}
								}
							}
						}
						return
					}
				}
				if call, ok := l.(*ast.CallExpr); ok {
					for st := range in {
						for _, r := range a.call(c, call, st) {
							if r.err != kZero {
								set[r.st] = struct{}{}
							}
							if r.err != kSet {
								zero[r.st] = struct{}{}
							}
						}
					}
					return
				}
			}
		}
	case *ast.Ident:
		o := a.info.Uses[x]
		if o != nil {
			if o == types.Universe.Lookup("true") {
				t.addAll(in)
				return
			}
			if o == types.Universe.Lookup("false") {
				f.addAll(in)
				return
			}
			for st := range in {
				switch st.tagOf(o) {
				case kSet:
					t[st] = struct{}{}
				case kZero:
					f[st] = struct{}{}
				default:
					if a.root.interesting[o] {
						t[st.set(o, kSet)] = struct{}{}
						f[st.set(o, kZero)] = struct{}{}
					} else {
						t[st] = struct{}{}
						f[st] = struct{}{}
					}
				}
			}
			return
		}
	case *ast.CallExpr:
		for st := range in {
			for _, r := range a.call(c, x, st) {
				if r.flag != kZero {
					t[r.st] = struct{}{}
				}
				if r.flag != kSet {
					f[r.st] = struct{}{}
				}
			}
		}
		return
	}
	cur := a.expr(c, e, in)
	t.addAll(cur)
	f.addAll(cur)
	return
}

func (a *analyzer) isNil(e ast.Expr) bool {
	id, ok := e.(*ast.Ident)
	return ok && a.info.Uses[id] == types.Universe.Lookup("nil")
}

// expr applies the lock effects of every call inside e, in post-order.
func (a *analyzer) expr(c *activation, e ast.Expr, in states) states {
	if e == nil || len(in) == 0 {
		return in
	}
	cur := in
	switch x := e.(type) {
	case *ast.CallExpr:
		out := states{}
		for st := range cur {
			for _, r := range a.call(c, x, st) {
				out[r.st] = struct{}{}
			}
		}
		return out
	case *ast.FuncLit:
		return cur // not called here
	case *ast.ParenExpr:
		return a.expr(c, x.X, cur)
	case *ast.SelectorExpr:
		return a.expr(c, x.X, cur)
	case *ast.StarExpr:
		return a.expr(c, x.X, cur)
	case *ast.UnaryExpr:
		return a.expr(c, x.X, cur)
	case *ast.BinaryExpr:
		return a.expr(c, x.Y, a.expr(c, x.X, cur))
	case *ast.IndexExpr:
		return a.expr(c, x.Index, a.expr(c, x.X, cur))
	case *ast.IndexListExpr:
		return a.expr(c, x.X, cur)
	case *ast.SliceExpr:
		cur = a.expr(c, x.X, cur)
		cur = a.expr(c, x.Low, cur)
		cur = a.expr(c, x.High, cur)
		return a.expr(c, x.Max, cur)
	case *ast.TypeAssertExpr:
		return a.expr(c, x.X, cur)
	case *ast.KeyValueExpr:
		return a.expr(c, x.Value, a.expr(c, x.Key, cur))
	case *ast.CompositeLit:
		for _, el := range x.Elts {
			cur = a.expr(c, el, cur)
		}
		return cur
	}
	return cur
}

// call applies one call to st and returns the possible resulting states with
// the kinds of the call's error and bool results.
func (a *analyzer) call(c *activation, call *ast.CallExpr, st state) []ret {
	// Operands first.
	cur := one(st)
	fun := unparen(call.Fun)
	switch f := fun.(type) {
	case *ast.SelectorExpr:
		cur = a.expr(c, f.X, cur)
	case *ast.IndexExpr:
		if s, ok := f.X.(*ast.SelectorExpr); ok {
			cur = a.expr(c, s.X, cur)
		}
	}
	for _, arg := range call.Args {
		cur = a.expr(c, arg, cur)
	}
	target := a.w.resolve(a.info, a.root, call)
	var out []ret
	for s := range cur {
		out = append(out, a.declCall(target, call, s)...)
	}
	return out
}

// inline interprets a function literal at its call site.
func (a *analyzer) inline(lit *ast.FuncLit, st state, args []ast.Expr) []ret {
	if a.inlining >= 6 || a.active[lit] {
		// A recursive local closure: its net effect is taken as none.
		if a.inlining >= 6 {
			a.f.flag("inline-depth")
		}
		return []ret{{st, kAny, kAny}}
	}
	if a.active == nil {
		a.active = map[*ast.FuncLit]bool{}
	}
	a.active[lit] = true
	defer delete(a.active, lit)
	sig, _ := a.info.Types[lit].Type.(*types.Signature)
	if sig == nil {
		return []ret{{st, kAny, kAny}}
	}
	a.inlining++
	defer func() { a.inlining-- }()
	sub := newActivation(sig)
	outer := st.defers
	st.defers = 0
	// Parameters take what is known about the arguments, so that a local
	// "fail(err)" helper returns a known non-nil error.
	if params := sig.Params(); params.Len() == len(args) && !sig.Variadic() {
		kinds := make([]kind, len(args))
		for i, arg := range args {
			p := params.At(i)
			switch {
			case isError(p.Type()):
				kinds[i] = a.errKind(arg, st)
			case isBool(p.Type()):
				kinds[i] = a.literalKind(arg, st)
			}
		}
		for i := range args {
			if p := params.At(i); p.Name() != "" && p.Name() != "_" {
				st = st.set(p, kinds[i])
			}
		}
	}
	out := a.block(sub, lit.Body.List, one(st))
	for s := range out {
		errK, flagK := kNone, kNone
		if sub.errIdx >= 0 {
			errK = kAny
		}
		if sub.flagIdx >= 0 {
			flagK = kAny
		}
		a.finish(sub, s, errK, flagK)
	}
	seen := map[ret]struct{}{}
	var res []ret
	for _, r := range sub.rets {
		r.st.defers = outer
		if _, dup := seen[r]; !dup {
			seen[r] = struct{}{}
			res = append(res, r)
		}
	}
	return res
}
