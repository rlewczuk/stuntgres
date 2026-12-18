package stored

import (
	"context"
	"errors"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/regobj"
)

// installedRenderKind selects which renderer's rules an installedRenderPolicy
// supplies.
type installedRenderKind uint8

const (
	installedRenderDeparse installedRenderKind = iota + 1
	installedRenderScalar
)

// installedRenderPolicy carries the renderer selection and quoting rule for
// installedRenderSQL as plain data, so it stays on the caller's stack. Its
// methods take the active renderer explicitly, so no renderer copy is stored
// in this policy.
type installedRenderPolicy struct {
	kind  installedRenderKind
	quote func(string) string
}

func (p installedRenderPolicy) namespaceError(form *installedForm) string {
	if p.kind == installedRenderDeparse {
		return form.deparseNamespace
	}
	return form.storedNamespace
}

// validateBtreeGiST validates a BtreeGiST node before its procedure lookup and
// returns the ref to record once its namespace resolves.
func (p installedRenderPolicy) validateBtreeGiST(scalar *ScalarRenderer, view catalog.Read, form *installedForm, n plan.InstalledBtreeGiSTExpr) (ids.ObjectRef, error) {
	if p.kind == installedRenderScalar && !ReferenceEpochValid(view, scalar.retainedConsumer(), n.Ref) {
		return ids.ObjectRef{}, errors.New(form.invalidReference)
	}
	return n.Ref, nil
}

// validateFDW validates a postgres_fdw node before its procedure lookup and
// returns the ref to record once its namespace resolves.
func (p installedRenderPolicy) validateFDW(scalar *ScalarRenderer, view catalog.Read, form *installedForm, n plan.PostgresFDWConnectionExpr) (ids.ObjectRef, error) {
	if p.kind == installedRenderDeparse {
		if !ReferenceEpochValid(view, nil, n.Ref) {
			return ids.ObjectRef{}, errors.New(form.invalidReference)
		}
	} else if !ReferenceEpochValid(view, scalar.retainedConsumer(), n.Ref) {
		return ids.ObjectRef{}, errors.New(form.invalidReference)
	}
	return n.Ref, nil
}

// validateWrapper validates a generic wrapper before its procedure lookup and
// returns the ref to record once its namespace resolves.
func (p installedRenderPolicy) validateWrapper(scalar *ScalarRenderer, view catalog.Read, form *installedForm, wrapper plan.InstalledWrapper) (ids.ObjectRef, error) {
	if p.kind == installedRenderDeparse {
		return ids.ObjectRef{}, nil
	}
	captured := wrapper.Captured()
	if form.invalidReference != "" && (!ReferenceEpochValid(view, scalar.retainedConsumer(), captured.Ref) ||
		form.rejectsSubID && captured.Ref.Address.SubID != 0 ||
		!scalar.sameRoutineDescriptor(view, captured.Ref.Address, captured.Procedure)) {
		return ids.ObjectRef{}, errors.New(form.invalidReference)
	}
	return captured.Ref, nil
}

// record records a validated ref after its namespace resolves.
func (p installedRenderPolicy) record(scalar *ScalarRenderer, ref ids.ObjectRef) {
	if p.kind == installedRenderScalar {
		scalar.record(ref)
	}
}

// btreeGiSTName builds the BtreeGiST call name; display rendering may omit the
// namespace when the procedure is visible.
func (p installedRenderPolicy) btreeGiSTName(deparser *Deparser, view catalog.Read, namespace *catalog.Namespace, procedure *catalog.Procedure) string {
	if p.kind == installedRenderScalar {
		return p.qualifiedName(namespace, procedure)
	}
	name := p.quote(procedure.Name())
	if !regobj.NamedObjectVisible(view, deparser.Path, procedure) {
		name = p.quote(namespace.Name()) + "." + name
	}
	return name
}

func (p installedRenderPolicy) qualifiedName(namespace *catalog.Namespace, procedure *catalog.Procedure) string {
	return p.quote(namespace.Name()) + "." + p.quote(procedure.Name())
}

// fdwArgs returns postgres_fdw call arguments when they differ from n.Args.
func (p installedRenderPolicy) fdwArgs(n plan.PostgresFDWConnectionExpr) []expr.Expr {
	if p.kind == installedRenderDeparse && n.Defaulted {
		return nil
	}
	return n.Args
}

// renderArg renders one call argument.
func (p installedRenderPolicy) renderArg(ctx context.Context, deparser *Deparser, scalar *ScalarRenderer, view catalog.Read, arg expr.Expr) (string, error) {
	if p.kind == installedRenderDeparse {
		// Both name components already passed through the caller's Identifier.
		// With quote-all enabled even empty or quote-containing names start
		// with a quote; the general renderer's whole-name fallback is unreachable.
		argRenderer := *deparser
		argRenderer.ShowImplicit = true
		return argRenderer.SQL(ctx, arg, DeparseParent{})
	}
	return scalar.SQL(ctx, view, arg)
}

// renderBtreeGiSTArg overrides renderArg for BtreeGiST arguments.
func (p installedRenderPolicy) renderBtreeGiSTArg(ctx context.Context, deparser *Deparser, scalar *ScalarRenderer, view catalog.Read, arg expr.Expr) (string, error) {
	if p.kind == installedRenderScalar {
		return scalar.distanceOperandSQL(ctx, view, arg)
	}
	return p.renderArg(ctx, deparser, scalar, view, arg)
}

func installedRenderArgsSQL(
	ctx context.Context,
	name string,
	args []expr.Expr,
	policy installedRenderPolicy,
	deparser *Deparser,
	scalar *ScalarRenderer,
	view catalog.Read,
	btreeGiST bool,
) (string, error) {
	parts := make([]string, len(args))
	for i, arg := range args {
		var (
			text string
			err  error
		)
		if btreeGiST {
			text, err = policy.renderBtreeGiSTArg(ctx, deparser, scalar, view, arg)
		} else {
			text, err = policy.renderArg(ctx, deparser, scalar, view, arg)
		}
		if err != nil {
			return "", err
		}
		parts[i] = text
	}
	return name + "(" + strings.Join(parts, ", ") + ")", nil
}
