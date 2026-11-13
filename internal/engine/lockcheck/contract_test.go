package lockcheck

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"sort"
	"strings"
)

// contract is the declared Engine.Mu contract of a function. The checker
// verifies every function against its own contract, taking the contracts of
// the functions it calls on trust (they are verified in turn).
type contract int

const (
	cFree             contract = iota // not held on entry, not held on return
	cHeld                             // …Locked: held on entry and return, never released inside
	cConsume                          // …AndUnlock: held on entry, released on every return
	cRelock                           // …Relock: held on entry and return, released inside
	cAcquire                          // lock bracket: not held on entry, held on return
	cRelease                          // lock bracket: held on entry, not held on return
	cReleaseOnError                   // legacy: held on entry; held on nil error, released on error
	cAcquireOnSuccess                 // …AndLock: not held on entry; held on return unless it returns an error
	cConsumeIfTrue                    // legacy: held on entry; released when the bool result is true
	cExempt                           // not checked
)

var contractNames = map[string]contract{
	"free": cFree, "held": cHeld, "consume": cConsume, "relock": cRelock, "acquire": cAcquire, "release": cRelease,
	"release-on-error": cReleaseOnError, "acquire-on-success": cAcquireOnSuccess, "consume-if-true": cConsumeIfTrue, "exempt": cExempt,
}

func (c contract) String() string {
	for name, v := range contractNames {
		if v == c {
			return name
		}
	}
	return "?"
}

// brackets are the host methods through which a runtime leaf package opens
// and closes a lock window. They are the only functions besides Lock and
// Unlock themselves that may change the lock without a suffix saying so.
var brackets = map[string]contract{
	"ReacquireEngine":                  cAcquire,
	"ReleaseEngineLocked":              cRelease,
	"ReacquireOwnerEngine":             cAcquire,
	"ReleaseOwnerEngineLocked":         cRelease,
	"LockHeapStatisticsCohort":         cAcquireOnSuccess,
	"UnlockHeapStatisticsCohortLocked": cRelease,
}

// nameContract is the contract a name declares.
func nameContract(name string) contract {
	if c, ok := brackets[name]; ok {
		return c
	}
	switch {
	case strings.HasSuffix(name, "Locked"):
		return cHeld
	case strings.HasSuffix(name, "AndUnlock"):
		return cConsume
	case strings.HasSuffix(name, "Relock"):
		return cRelock
	case strings.HasSuffix(name, "AndLock"):
		return cAcquireOnSuccess
	}
	return cFree
}

func (c contract) entry() int8 {
	switch c {
	case cHeld, cConsume, cRelock, cRelease, cReleaseOnError, cConsumeIfTrue:
		return 1
	}
	return 0
}

// requiresHeld reports whether a caller must hold the lock to call it.
func (c contract) requiresHeld() bool { return c.entry() == 1 }

// changes reports whether a call can leave the lock in another state or
// release it on the way.
func (c contract) changes() bool { return c != cFree && c != cHeld && c != cExempt }

type violation struct {
	file string
	line int
	fn   string
	msg  string
}

type declMode struct {
	legacy     map[string]contract // function or interface-method id -> contract
	violations map[violation]struct{}
}

// contractOfFn is the declared contract of an analyzed function.
func (w *world) contractOfFn(f *fn) contract {
	if c, ok := brackets[f.name]; ok && f.lit == nil {
		return c
	}
	if c, ok := w.decl.legacy[f.id]; ok {
		return c
	}
	if f.lit != nil {
		return cFree
	}
	return nameContract(f.name)
}

// contractOfTarget is the declared contract of what a call calls.
func (w *world) contractOfTarget(t target) (contract, string) {
	if t.iface != nil {
		id := ifaceID(t.iface)
		if c, ok := brackets[t.iface.Name()]; ok {
			return c, id
		}
		if c, ok := w.decl.legacy[id]; ok {
			return c, id
		}
		return nameContract(t.iface.Name()), id
	}
	if len(t.fns) == 1 {
		return w.contractOfFn(t.fns[0]), t.fns[0].id
	}
	return cFree, ""
}

func ifaceID(m *types.Func) string {
	recv := m.Type().(*types.Signature).Recv().Type()
	name := "?"
	if named, ok := recv.(*types.Named); ok {
		name = named.Obj().Name()
	}
	pkg := ""
	if m.Pkg() != nil {
		pkg = m.Pkg().Name()
	}
	return pkg + "." + name + "." + m.Name()
}

func (a *analyzer) violate(pos token.Pos, format string, args ...any) {
	file, line := a.w.rel(pos)
	a.w.decl.violations[violation{file, line, a.f.id, fmt.Sprintf(format, args...)}] = struct{}{}
}

// declCall applies one call in declared-contract mode. Depth is absolute:
// 0 not held, 1 held.
func (a *analyzer) declCall(t target, call *ast.CallExpr, s state) []ret {
	own := a.own
	switch {
	case t.op == "Lock" || t.op == "TryLock":
		if own == cHeld {
			a.violate(call.Pos(), "a …Locked function must not lock or unlock Engine.Mu")
			return nil
		}
		if s.depth == 1 {
			a.violate(call.Pos(), "Lock while Engine.Mu is held")
			return nil
		}
		if t.op == "TryLock" {
			held := s
			held.depth = 1
			return []ret{{s, kNone, kZero}, {held, kNone, kSet}}
		}
		s.depth = 1
		return []ret{{s, kNone, kNone}}
	case t.op == "Unlock":
		if own == cHeld {
			a.violate(call.Pos(), "a …Locked function must not lock or unlock Engine.Mu")
			return nil
		}
		if s.depth == 0 {
			a.violate(call.Pos(), "Unlock while Engine.Mu is not held")
			return nil
		}
		s.depth = 0
		return []ret{{s, kNone, kNone}}
	case t.panics:
		return nil
	case t.lit != nil:
		return a.inline(t.lit, s, call.Args)
	}
	k, id := a.w.contractOfTarget(t)
	errK, flagK := kNone, kNone
	if tv, ok := a.info.Types[call]; ok {
		ce, cf := resultIdx(tv.Type)
		if ce >= 0 {
			errK = kAny
		}
		if cf >= 0 {
			flagK = kAny
			if len(t.fns) == 1 && t.iface == nil {
				flagK = a.w.constFlag(t.fns[0], cf)
			}
		}
	}
	if k == cFree || k == cExempt {
		return []ret{{s, errK, flagK}}
	}
	if own == cHeld && k.changes() {
		a.violate(call.Pos(), "a …Locked function must not call %s (%s)", id, k)
		return []ret{{s, errK, flagK}}
	}
	if k.requiresHeld() && s.depth == 0 {
		// The …Locked suffix is also used for other mutexes (Session.Mu, a
		// transaction owner, the lock manager). Only a method of core.Engine
		// is known to mean Engine.Mu, so only those are checked here.
		// A function that also locks a second engine (otherEngine) may call
		// that engine's …Locked methods under the second lock.
		if k != cHeld || len(t.fns) == 1 && t.fns[0].recv == "Engine" && strings.HasSuffix(t.fns[0].p.path, "/core") && otherEngine[a.root.id] == "" {
			a.violate(call.Pos(), "calls %s (%s) without Engine.Mu", id, k)
		}
		return []ret{{s, errK, flagK}}
	}
	if !k.requiresHeld() && s.depth == 1 {
		a.violate(call.Pos(), "calls %s (%s) while Engine.Mu is held", id, k)
		return []ret{{s, errK, flagK}}
	}
	released, taken := s, s
	released.depth, taken.depth = 0, 1
	switch k {
	case cHeld, cRelock:
		return []ret{{s, errK, flagK}}
	case cConsume, cRelease:
		return []ret{{released, errK, flagK}}
	case cAcquire:
		return []ret{{taken, errK, flagK}}
	case cReleaseOnError:
		return []ret{{s, kZero, flagK}, {released, kSet, flagK}}
	case cAcquireOnSuccess:
		return []ret{{taken, kZero, flagK}, {s, kSet, flagK}}
	case cConsumeIfTrue:
		return []ret{{released, errK, kSet}, {s, errK, kZero}}
	}
	return []ret{{s, errK, flagK}}
}

// declReturn checks one return of the function against its own contract.
func (a *analyzer) declReturn(st state, errK, flagK kind) {
	want := int8(-1) // -1: either
	switch a.own {
	case cFree, cConsume, cRelease:
		want = 0
	case cHeld, cRelock, cAcquire:
		want = 1
	case cReleaseOnError:
		switch errK {
		case kZero:
			want = 1
		case kSet:
			want = 0
		}
	case cAcquireOnSuccess:
		switch errK {
		case kZero:
			want = 1
		case kSet:
			want = 0
		}
	case cConsumeIfTrue:
		switch flagK {
		case kZero:
			want = 1
		case kSet:
			want = 0
		}
	}
	if want >= 0 && st.depth != want {
		state := map[int8]string{0: "not held", 1: "held"}
		a.violate(a.curRet, "returns with Engine.Mu %s; its contract (%s) requires %s", state[st.depth], a.own, state[want])
	}
}

// needsCheck reports whether f's body has anything to verify: a contract of
// its own, a direct operation, or a call that changes the lock.
func (w *world) needsCheck(f *fn) bool {
	own := w.contractOfFn(f)
	if own == cExempt {
		return false
	}
	if own != cFree || f.nestedOps > 0 {
		return true
	}
	found := false
	ast.Inspect(f.body, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok && !found {
			if k, _ := w.contractOfTarget(w.resolve(f.p.info, f.root, call)); k.changes() && k != cRelock {
				found = true
			}
		}
		return !found
	})
	return found
}

// check verifies every function against its declared contract.
func (w *world) check(legacy map[string]contract) []violation {
	w.decl = &declMode{legacy: legacy, violations: map[violation]struct{}{}}
	for _, f := range w.fns {
		if f.sig == nil || f.litUse == "call" || f.litUse == "defer" || f.litUse == "bound" {
			continue // interpreted inside the enclosing function
		}
		if !w.needsCheck(f) {
			continue
		}
		own := w.contractOfFn(f)
		a := &analyzer{w: w, f: f, info: f.p.info, root: f.root, own: own}
		c := newActivation(f.sig)
		out := a.block(c, f.body.List, one(state{depth: own.entry()}))
		a.curRet = f.body.Rbrace
		for st := range out {
			errK, flagK := kNone, kNone
			if c.errIdx >= 0 {
				errK = kAny
			}
			if c.flagIdx >= 0 {
				flagK = kAny
			}
			a.finish(c, st, errK, flagK)
		}
	}
	var out []violation
	for v := range w.decl.violations {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].file != out[j].file {
			return out[i].file < out[j].file
		}
		if out[i].line != out[j].line {
			return out[i].line < out[j].line
		}
		return out[i].msg < out[j].msg
	})
	w.decl = nil
	return out
}
