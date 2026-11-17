package stored

import (
	"context"
	"fmt"
	"strings"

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
	parts := make([]string, len(args))
	for i, arg := range args {
		if arg.Absorbed {
			if err := r.recordStoredRoutine(view, arg.Expr); err != nil {
				return "", err
			}
			continue
		}
		text, err := r.replayArgument(ctx, view, arg)
		if err != nil {
			return "", err
		}
		parts[i] = text
	}
	declaration := ""
	if returning.Type != nil {
		var err error
		declaration, err = regobj.TypeDeclarationAt(view, r.Definition, returning)
		if err != nil {
			return "", err
		}
	}
	if replay.Pieces != nil {
		return r.replayTemplate(replay.Pieces, args, parts, declaration)
	}
	switch spec.Form {
	case expr.FormLeaf:
		if replay.Text != "" {
			return replay.Text, nil
		}
		return spec.Text, nil
	case expr.FormCall:
		for i, arg := range args {
			if arg.Label != "" {
				label := arg.Label
				if spec.LabelQuote != expr.QuoteVerbatim {
					label = catalog.QuoteIdentifier(label)
				}
				parts[i] = label + " => " + parts[i]
			}
			if spec.Variadic && i == len(args)-1 {
				parts[i] = "VARIADIC " + parts[i]
			}
		}
		name := spec.Name
		if replay.Name != "" {
			name = replay.Name
		}
		if spec.Namespace != "" {
			return catalog.QuoteIdentifier(spec.Namespace) + "." + catalog.QuoteIdentifier(name) + "(" + strings.Join(parts, ", ") + ")", nil
		}
		return "pg_catalog." + name + "(" + strings.Join(parts, ", ") + ")", nil
	case expr.FormInfix:
		if len(parts) != 2 {
			return "", fmt.Errorf("stuntgres: invalid stored operator operands")
		}
		op := spec.Name
		if spec.Namespace != "" {
			namespace := catalog.Identifier(spec.Namespace)
			if replay.QuoteNamespace {
				namespace = catalog.QuoteIdentifier(spec.Namespace)
			}
			op = "OPERATOR(" + namespace + "." + op + ")"
		}
		return "(" + parts[0] + " " + op + " " + parts[1] + ")", nil
	case expr.FormTemplate:
		return r.replayTemplate(spec.Pieces, args, parts, declaration)
	default:
		return "", fmt.Errorf("stuntgres: unsupported stored default node")
	}
}

// replayTemplate assembles keyword syntax over the rendered arguments.
func (r ScalarRenderer) replayTemplate(pieces []expr.Piece, args []expr.RenderArg, parts []string, returning string) (string, error) {
	return templateSQL(pieces, parts, returning, func(piece expr.Piece) (string, error) {
		if piece.Identifier {
			return catalog.Identifier(piece.Text), nil
		}
		literal, ok := args[piece.Arg].Expr.(plan.LiteralExpr)
		if !ok {
			return "", fmt.Errorf("stuntgres: invalid normalization syntax form")
		}
		return literal.Value.Text()
	})
}

// templateSQL assembles template pieces over already rendered arguments; word
// renders identifier and value pieces.
func templateSQL(pieces []expr.Piece, parts []string, returning string, word func(expr.Piece) (string, error)) (string, error) {
	var text strings.Builder
	for _, piece := range pieces {
		switch {
		case piece.Returning:
			if returning != "" {
				text.WriteString(piece.Text)
				text.WriteString(returning)
				text.WriteString(piece.Suffix)
			}
			continue
		case piece.Identifier:
		case piece.Text != "":
			text.WriteString(piece.Text)
			continue
		case piece.Arg < 0 || piece.Arg >= len(parts):
			return "", fmt.Errorf("stuntgres: invalid stored syntax argument")
		case !piece.Value:
			text.WriteString(parts[piece.Arg])
			continue
		}
		part, err := word(piece)
		if err != nil {
			return "", err
		}
		text.WriteString(part)
	}
	return text.String(), nil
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

// rawSyntaxWord rejects identifier and value pieces, which raw SQL-standard
// call spellings never contain.
func rawSyntaxWord(expr.Piece) (string, error) {
	return "", fmt.Errorf("stuntgres: invalid SQL binary syntax")
}
