package stored

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// rendering replays a protocol node from its expr.Rendering. The node states
// its stored form; this renderer owns quoting, literal transport and the
// checks against engine state. Arguments render in order before the form is
// assembled, so literal capture and dependencies follow the argument order.
func (r ScalarRenderer) rendering(ctx context.Context, view catalog.Read, spec expr.Rendering) (string, error) {
	return r.renderingWithReturning(ctx, view, spec, sqltype.Usage{})
}

func (r ScalarRenderer) renderingWithReturning(ctx context.Context, view catalog.Read, spec expr.Rendering, returning sqltype.Usage) (string, error) {
	if spec.OwnedReturning.Type != nil {
		returning = spec.OwnedReturning
	}
	replay := spec.Replay
	if replay.RelationOnly && r.Owner == nil {
		return "", fmt.Errorf("stuntgres: volatile stored default")
	}
	if replay.Validate != nil {
		if err := replay.Validate(); err != nil {
			return "", err
		}
	}
	for _, t := range replay.Types {
		if t == nil {
			return "", fmt.Errorf("stuntgres: foreign stored function type")
		}
		if found, ok := catalog.DefinitionTypeAt(view, r.Definition, t.ID()); !ok || found != t {
			return "", fmt.Errorf("stuntgres: foreign stored function type")
		}
	}
	args := spec.Args
	if replay.Args != nil {
		args = replay.Args
	}
	if replay.CatalogSnapshot && r.CommentSnapshot != nil {
		*r.CommentSnapshot = true
	}
	if replay.AlwaysVisibilitySnapshot && r.VisibilitySnapshot != nil {
		*r.VisibilitySnapshot = true
	}
	if replay.VisibilitySnapshot && r.VisibilitySnapshot != nil {
		// A literal NULL argument decides the call without reading.
		demand := true
		for _, arg := range args {
			if exec.RandomLiteralNull(arg.Expr) {
				demand = false
				break
			}
		}
		*r.VisibilitySnapshot = *r.VisibilitySnapshot || demand
	}
	spec.Args = args
	if replay.Pieces != nil {
		spec.Form = expr.FormTemplate
		spec.Pieces = replay.Pieces
	}
	policy := protocolRenderPolicy{
		kind:   protocolScalar,
		scalar: r,
		view:   view,
	}
	return renderProtocolForm(ctx, nil, spec, returning, policy)
}

// replayTemplate assembles keyword syntax over the rendered arguments.
func (r ScalarRenderer) replayTemplate(pieces []expr.Piece, args []expr.RenderArg, parts []string, returning string) (string, error) {
	words := templateWordPolicy{kind: templateWordScalar}
	return templateSQL(pieces, args, parts, returning, "stuntgres: invalid stored syntax argument", &words)
}

// transportDeclaration is the type a replayed argument is cast to, or "".
// Literal transports leave arguments alone while CHECK rebinding transports
// literals privately.
func (r ScalarRenderer) transportDeclaration(view catalog.Read, arg expr.RenderArg) (string, error) {
	if arg.Transport == expr.TransportCast {
		return regobj.TypeDeclaration(view, arg.TransportType)
	}
	literal, ok := arg.Expr.(plan.LiteralExpr)
	if !ok || r.CheckLiterals != nil {
		return "", nil
	}
	id := literal.Usage.Type.ID()
	switch arg.Transport {
	case expr.TransportName:
		if id == sqltype.Name {
			return "NAME", nil
		}
	case expr.TransportLiteral:
		if !literal.Usage.Type.IsDomain() {
			return regobj.TypeDeclaration(view, literal.Usage)
		}
	case expr.TransportAmbiguous, expr.TransportAmbiguousText:
		if literal.UnknownNull || literal.Usage.Type.IsDomain() {
			break
		}
		spelled := id == sqltype.Text ||
			id == sqltype.Int4 ||
			id == sqltype.Bool ||
			id == sqltype.Regclass ||
			id == sqltype.Regtype ||
			sqltype.IsOperatorAlias(id) ||
			sqltype.IsRegTS(id) ||
			id == sqltype.Bit
		if !spelled || id == sqltype.Text && arg.Transport == expr.TransportAmbiguousText {
			return regobj.TypeDeclaration(view, literal.Usage)
		}
	}
	return "", nil
}

// replayArgument renders one argument with the transport that keeps its type
// on replay.
func (r ScalarRenderer) replayArgument(ctx context.Context, view catalog.Read, arg expr.RenderArg) (string, error) {
	if arg.XMLSource != (parser.Position{}) {
		var failure error
		plan.WalkExpression(arg.Expr, func(node expr.Expr) {
			if failure == nil {
				failure = r.recordStoredRoutine(view, node)
			}
		})
		if failure != nil {
			return "", failure
		}
		var err error
		arg.Expr, err = plan.XMLSourceOperand(arg.Expr, arg.XMLSource)
		if err != nil {
			return "", err
		}
	}
	if arg.JSONFormattedSource {
		arg.Expr = plan.SQLJSONSource(arg.Expr)
	}
	argRenderer := r
	if arg.Transport == expr.TransportIntervalNulls {
		argRenderer.uuidShiftIntervalNulls = true
	}
	text, err := argRenderer.SQL(ctx, view, arg.Expr)
	if err != nil {
		return "", err
	}
	declaration, err := r.transportDeclaration(view, arg)
	if err != nil || declaration == "" {
		return text, err
	}
	return "CAST(" + text + " AS " + declaration + ")", nil
}
