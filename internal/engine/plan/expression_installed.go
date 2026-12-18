package plan

import (
	"fmt"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/sqltype"
)

// Installed extension routine nodes wrap a functions kernel with the captured
// installed procedure and its object reference. SQL authority and stored
// recipes always use that captured identity, never a builtin alias or
// literal. The engine validates the identity against the extension providers.

// InstalledTextExpr retains the installed routine identity, not unaccent's
// mutable default dictionary selection.
type InstalledTextExpr struct {
	functions.InstalledText
	RoutineCapture
	textType, dictionaryType, resultType *sqltype.Descriptor
}

// CaptureTypes takes formal/result authority from the owning catalog, never
// from the children being validated. Ordinary child reconstruction preserves
// these pointers; catalog replacement explicitly recaptures destination types.
func (n InstalledTextExpr) CaptureTypes(view catalog.Read) InstalledTextExpr {
	n.textType, _ = view.LookupType(sqltype.Text)
	n.resultType, _ = view.LookupType(sqltype.ID(n.Procedure.Result))
	n.dictionaryType = nil
	if n.Dictionary != nil {
		n.dictionaryType, _ = view.LookupType(sqltype.Regdictionary)
	}
	return n
}

// ValidTypes rejects same-number descriptors from another catalog generation.
func (n InstalledTextExpr) ValidTypes() bool {
	return n.textType != nil && n.resultType != nil && n.Arg != nil &&
		n.Arg.ResultUsage().Type == n.textType && n.Usage.Type == n.resultType &&
		(n.Dictionary == nil && n.dictionaryType == nil ||
			n.Dictionary != nil && n.dictionaryType != nil && n.Dictionary.ResultUsage().Type == n.dictionaryType)
}

func sameInstalledRevision(left, right RoutineCapture) bool {
	return left.Ref == right.Ref && left.Procedure.Revision() == right.Procedure.Revision()
}

func sameInstalledArgs(left, right []expr.Expr, same func(a, b expr.Expr) bool) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if !same(left[i], right[i]) {
			return false
		}
	}
	return true
}

// Eval runs in the engine, which checks the captured provider first.
func (n InstalledTextExpr) Eval(ctx expr.Context) (sqltype.Value, error) {
	runtime, err := nodeRuntimeOf(ctx)
	if err != nil {
		return sqltype.Value{}, err
	}
	return runtime.Installed().InstalledText().EvalInstalledText(n)
}

func (e InstalledTextExpr) SameGroup(other expr.Expr, same func(a, b expr.Expr) bool, _ bool) bool {
	o, ok := other.(InstalledTextExpr)
	return ok && sameInstalledRevision(e.RoutineCapture, o.RoutineCapture) && same(e.Dictionary, o.Dictionary) && same(e.Arg, o.Arg)
}

// InstalledCryptoExpr is an installed pgcrypto routine.
type InstalledCryptoExpr struct {
	functions.Pgcrypto
	RoutineCapture
}

func (n InstalledCryptoExpr) ReferenceOperands() expr.ReferenceOperands {
	return expr.ReferenceOperands{Args: n.Args, Count: len(n.Args), Variadic: true}
}

func (n InstalledCryptoExpr) Rereference(operands expr.ReferenceOperands, reference ids.ObjectRef, err error) (expr.Expr, error) {
	n.Args = operands.Args
	n.Ref = reference
	if err == nil {
		n.Pgcrypto, err = n.Reconstruct(n.Info, n.Args)
	}
	return n, err
}

// Eval initializes only this authenticated installed provider occurrence. A
// pruned literal-NULL/CASE node never reaches this runtime path.
func (e InstalledCryptoExpr) Eval(ctx expr.Context) (sqltype.Value, error) {
	runtime, ok := installedRuntimeOf(ctx)
	if !ok {
		return sqltype.Value{}, fmt.Errorf("stuntgres: missing pgcrypto initialization context")
	}
	if err := runtime.Pgcrypto().InitializePgcrypto(e.Procedure, e.Ref); err != nil {
		return sqltype.Value{}, err
	}
	return e.Pgcrypto.Eval(ctx)
}

// Rebuild keeps the installed-routine identity; the promoted Rebuild would
// return the bare functions node.
func (e InstalledCryptoExpr) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	node, err := e.Pgcrypto.Rebuild(info, children)
	if err != nil {
		return nil, err
	}
	e.Pgcrypto = node.(functions.Pgcrypto)
	return e, nil
}

func (e InstalledCryptoExpr) SameGroup(other expr.Expr, same func(a, b expr.Expr) bool, _ bool) bool {
	o, ok := other.(InstalledCryptoExpr)
	return ok && sameInstalledRevision(e.RoutineCapture, o.RoutineCapture) && e.Plan == o.Plan && sameInstalledArgs(e.Args, o.Args, same)
}

// InstalledUUIDOsspExpr is an installed uuid-ossp generator. The embedded
// selector shares the UUID kernels.
type InstalledUUIDOsspExpr struct {
	functions.UUIDGeneration
	RoutineCapture
}

func (n InstalledUUIDOsspExpr) ReferenceOperands() expr.ReferenceOperands {
	return expr.ReferenceOperands{Args: n.Args, Count: len(n.Args), Variadic: true}
}

func (n InstalledUUIDOsspExpr) Rereference(operands expr.ReferenceOperands, reference ids.ObjectRef, err error) (expr.Expr, error) {
	n.Args = operands.Args
	n.Ref = reference
	if err == nil {
		n.UUIDGeneration, err = n.Reconstruct(n.Info, n.Args, nil)
	}
	return n, err
}

// Rebuild keeps the installed-routine identity; the promoted Rebuild would
// return the bare functions node.
func (e InstalledUUIDOsspExpr) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	node, err := e.UUIDGeneration.Rebuild(info, children)
	if err != nil {
		return nil, err
	}
	e.UUIDGeneration = node.(functions.UUIDGeneration)
	return e, nil
}

// Retag and Substitute must not promote the kernel's bare-node return values.
func (e InstalledUUIDOsspExpr) Retag(info expr.Info, children []expr.Expr, changed bool, env expr.Retag) (expr.Expr, bool, error) {
	node, changed, err := e.UUIDGeneration.Retag(info, children, changed, env)
	if err != nil {
		return nil, false, err
	}
	e.UUIDGeneration = node.(functions.UUIDGeneration)
	return e, changed, nil
}

func (e InstalledUUIDOsspExpr) Substitute(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	node, err := e.Rebuild(info, children)
	if err != nil {
		return nil, err
	}
	return node, nil
}

func (e InstalledUUIDOsspExpr) SameGroup(other expr.Expr, same func(a, b expr.Expr) bool, definition bool) bool {
	o, ok := other.(InstalledUUIDOsspExpr)
	return ok && e.Procedure == o.Procedure && e.Ref == o.Ref && e.UUIDGeneration.SameGroup(o.UUIDGeneration, same, definition)
}

// InstalledMetaphoneExpr is an installed fuzzystrmatch metaphone-family
// routine.
type InstalledMetaphoneExpr struct {
	functions.Metaphone
	RoutineCapture
}

func (n InstalledMetaphoneExpr) ReferenceOperands() expr.ReferenceOperands {
	return expr.ReferenceOperands{Args: n.Args, Count: len(n.Args), Variadic: true}
}

func (n InstalledMetaphoneExpr) Rereference(operands expr.ReferenceOperands, reference ids.ObjectRef, err error) (expr.Expr, error) {
	n.Args = operands.Args
	n.Ref = reference
	if err == nil {
		n.Metaphone, err = n.Reconstruct(n.Info, n.Args)
	}
	return n, err
}

// Rebuild keeps the installed-routine identity; the promoted Rebuild would
// return the bare functions node.
func (e InstalledMetaphoneExpr) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	node, err := e.Metaphone.Rebuild(info, children)
	if err != nil {
		return nil, err
	}
	e.Metaphone = node.(functions.Metaphone)
	return e, nil
}

func (e InstalledMetaphoneExpr) SameGroup(other expr.Expr, same func(a, b expr.Expr) bool, _ bool) bool {
	o, ok := other.(InstalledMetaphoneExpr)
	return ok && sameInstalledRevision(e.RoutineCapture, o.RoutineCapture) && e.Function == o.Function && sameInstalledArgs(e.Args, o.Args, same)
}

// InstalledLevenshteinExpr is an installed fuzzystrmatch levenshtein routine.
type InstalledLevenshteinExpr struct {
	functions.Levenshtein
	RoutineCapture
}

func (n InstalledLevenshteinExpr) ReferenceOperands() expr.ReferenceOperands {
	return expr.ReferenceOperands{Args: n.Args, Count: len(n.Args), Variadic: true}
}

func (n InstalledLevenshteinExpr) Rereference(operands expr.ReferenceOperands, reference ids.ObjectRef, err error) (expr.Expr, error) {
	n.Args = operands.Args
	n.Ref = reference
	if err == nil {
		n.Levenshtein, err = n.Reconstruct(n.Info, n.Args)
	}
	return n, err
}

// Rebuild keeps the installed-routine identity; the promoted Rebuild would
// return the bare functions node.
func (e InstalledLevenshteinExpr) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	node, err := e.Levenshtein.Rebuild(info, children)
	if err != nil {
		return nil, err
	}
	e.Levenshtein = node.(functions.Levenshtein)
	return e, nil
}

func (e InstalledLevenshteinExpr) SameGroup(other expr.Expr, same func(a, b expr.Expr) bool, _ bool) bool {
	o, ok := other.(InstalledLevenshteinExpr)
	return ok && sameInstalledRevision(e.RoutineCapture, o.RoutineCapture) && e.Function == o.Function && sameInstalledArgs(e.Args, o.Args, same)
}

// InstalledSoundexExpr is an installed fuzzystrmatch soundex-family routine.
type InstalledSoundexExpr struct {
	functions.Soundex
	RoutineCapture
}

func (n InstalledSoundexExpr) ReferenceOperands() expr.ReferenceOperands {
	return expr.ReferenceOperands{Args: n.Args, Count: len(n.Args), Variadic: true}
}

func (n InstalledSoundexExpr) Rereference(operands expr.ReferenceOperands, reference ids.ObjectRef, err error) (expr.Expr, error) {
	n.Args = operands.Args
	n.Ref = reference
	if err == nil {
		n.Soundex, err = n.Reconstruct(n.Info, n.Args)
	}
	return n, err
}

// Rebuild keeps the installed-routine identity; the promoted Rebuild would
// return the bare functions node.
func (e InstalledSoundexExpr) Rebuild(info expr.Info, children []expr.Expr) (expr.Expr, error) {
	node, err := e.Soundex.Rebuild(info, children)
	if err != nil {
		return nil, err
	}
	e.Soundex = node.(functions.Soundex)
	return e, nil
}

func (e InstalledSoundexExpr) SameGroup(other expr.Expr, same func(a, b expr.Expr) bool, _ bool) bool {
	o, ok := other.(InstalledSoundexExpr)
	return ok && sameInstalledRevision(e.RoutineCapture, o.RoutineCapture) && e.Function == o.Function && sameInstalledArgs(e.Args, o.Args, same)
}

func (InstalledCryptoExpr) InstalledKind() InstalledKind { return InstalledKindCrypto }

func (InstalledLevenshteinExpr) InstalledKind() InstalledKind { return InstalledKindLevenshtein }

func (InstalledMetaphoneExpr) InstalledKind() InstalledKind { return InstalledKindMetaphone }

func (InstalledSoundexExpr) InstalledKind() InstalledKind { return InstalledKindSoundex }

func (InstalledTextExpr) InstalledKind() InstalledKind { return InstalledKindText }

func (InstalledUUIDOsspExpr) InstalledKind() InstalledKind { return InstalledKindUUIDOssp }
