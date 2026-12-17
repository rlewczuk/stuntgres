package plan

import (
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
)

// InstalledCapture returns the captured installed-routine identity of node when
// node embeds RoutineCapture (any InstalledWrapper or InstalledTextExpr).
func InstalledCapture(node expr.Expr) (RoutineCapture, bool) {
	w, ok := node.(interface{ Captured() RoutineCapture })
	if !ok {
		return RoutineCapture{}, false
	}
	return w.Captured(), true
}

// InstalledChildren returns the lexical children of an installed-routine
// wrapper in source order. It reports false for non-installed nodes, including
// InstalledBtreeGiSTExpr.
func InstalledChildren(node expr.Expr) ([]expr.Expr, bool) {
	switch w := node.(type) {
	case InstalledTextExpr:
		if w.Dictionary != nil {
			return []expr.Expr{w.Dictionary, w.Arg}, true
		}
		return []expr.Expr{w.Arg}, true
	case InstalledWrapper:
		return w.Children(), true
	default:
		return nil, false
	}
}

// MapInstalledChildren maps the lexical children of an installed-routine
// wrapper copy-on-write, following MapLexicalChildren's contract.
//
// It visits every child slot in InstalledChildren order (including nil slots),
// stops at the first error and returns the original node, and returns the
// original node unchanged when no child changed and info is nil. When info is
// non-nil, it rebuilds the node with info(old) even if no child changed,
// without mutating or aliasing the original child slice. Non-installed nodes
// (including InstalledBtreeGiSTExpr) are returned untouched without invoking
// info or child.
func MapInstalledChildren(
	node expr.Expr,
	info func(expr.Info) expr.Info,
	child func(expr.Expr) (expr.Expr, bool, error),
) (expr.Expr, bool, error) {
	switch w := node.(type) {
	case InstalledTextExpr:
		var (
			changed bool
			err     error
		)
		if w.Dictionary != nil {
			changed, err = mapSlots(child, &w.Dictionary, &w.Arg)
		} else {
			changed, err = mapSlots(child, &w.Arg)
		}
		if keepOriginal(changed, err, info, &w.Info) {
			return node, false, err
		}
		return w, true, nil
	case InstalledWrapper:
		children := w.Children()
		var mapped []expr.Expr
		changed := false
		for i, old := range children {
			next, replaced, err := child(old)
			if err != nil {
				return node, false, err
			}
			if replaced {
				if mapped == nil {
					mapped = append([]expr.Expr(nil), children...)
				}
				mapped[i] = next
				changed = true
			}
		}
		if !changed && info == nil {
			return node, false, nil
		}
		nextInfo := expr.InfoOf(w)
		if info != nil {
			nextInfo = info(nextInfo)
		}
		if mapped == nil && len(children) > 0 {
			mapped = append([]expr.Expr(nil), children...)
		}
		rebuilt, err := w.Rebuild(nextInfo, mapped)
		if err != nil {
			return node, false, err
		}
		return rebuilt, true, nil
	default:
		return node, false, nil
	}
}

type installedBoundTreeSpec struct {
	tag       string
	signature bool
	validate  func(expr.Expr) error
	suffix    func(expr.Expr) string
}

var installedBoundTreeSpecs = map[InstalledKind]installedBoundTreeSpec{
	InstalledKindEarth: {
		tag:       "InstalledEarth",
		signature: true,
		validate:  func(node expr.Expr) error { return node.(InstalledEarthExpr).ValidateStoredProvider() },
	},
	InstalledKindCube: {
		tag:       "InstalledCube",
		signature: true,
		validate: func(node expr.Expr) error {
			if node.(InstalledCubeExpr).Procedure == nil {
				return fmt.Errorf("stuntgres: missing cube procedure")
			}
			return nil
		},
	},
	InstalledKindSoundex: {
		tag:       "InstalledSoundex",
		signature: true,
	},
	InstalledKindMetaphone: {
		tag:       "InstalledMetaphone",
		signature: true,
	},
	InstalledKindLevenshtein: {
		tag:       "InstalledLevenshtein",
		signature: true,
	},
	InstalledKindXML2: {
		tag:    "InstalledXML2",
		suffix: func(node expr.Expr) string { return node.(InstalledXML2Expr).Name },
	},
	InstalledKindSSLInfo: {
		tag:    "InstalledSSLInfo",
		suffix: func(node expr.Expr) string { return node.(InstalledSSLInfoExpr).Name },
	},
	InstalledKindUUIDOssp: {
		tag: "InstalledUUIDOssp",
	},
	InstalledKindCrypto: {
		tag:       "InstalledCrypto",
		signature: true,
	},
	InstalledKindEarthPoint: {
		tag:       "InstalledEarthPoint",
		signature: true,
	},
	InstalledKindBtreeGiST: {
		tag: "InstalledBtreeGiST",
	},
	InstalledKindCubeSpatial: {
		tag:       "InstalledCubeSpatial",
		signature: true,
	},
	InstalledKindSegInterval: {
		tag:       "InstalledSegInterval",
		signature: true,
	},
	InstalledKindRangeConstructor: {
		tag:    "RangeConstructor",
		suffix: func(node expr.Expr) string { return string(node.(RangeConstructorExpr).Procedure.Signature) },
	},
	InstalledKindSQLRoutine: {
		tag:    "SQLRoutine",
		suffix: func(node expr.Expr) string { return string(node.(SQLRoutineExpr).Procedure.Signature) },
	},
	InstalledKindText: {
		tag: "InstalledFunction",
	},
	InstalledKindPgStatStatements: {
		tag: "InstalledPgStatStatements",
	},
	InstalledKindPgStatStatementsReset: {
		tag: "InstalledPgStatStatementsReset",
	},
}

func installedBoundTree(node expr.Expr) (string, []expr.Expr, bool, error) {
	kind, installed := InstalledKindOf(node)
	if !installed {
		return "", nil, false, nil
	}
	spec, ok := installedBoundTreeSpecs[kind]
	if !ok {
		return "", nil, false, nil
	}
	if spec.validate != nil {
		if err := spec.validate(node); err != nil {
			return "", nil, true, err
		}
	}
	oid := node.(interface{ ObjectReference() ids.ObjectRef }).ObjectReference().Address.ObjectID
	var tree string
	switch {
	case spec.signature:
		capture, _ := InstalledCapture(node)
		tree = fmt.Sprintf("%s %d %s", spec.tag, oid, capture.Procedure.Signature)
	case spec.suffix != nil:
		tree = fmt.Sprintf("%s %d %s", spec.tag, oid, spec.suffix(node))
	default:
		tree = fmt.Sprintf("%s %d", spec.tag, oid)
	}
	inputs, ok := InstalledChildren(node)
	if !ok {
		inputs = node.(expr.Composite).Children()
	}
	return tree, inputs, true, nil
}
