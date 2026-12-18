package stored

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/sqltype"
)

// protocolRenderKind selects which renderer's rules a protocolRenderPolicy
// supplies.
type protocolRenderKind uint8

const (
	protocolDeparse protocolRenderKind = iota + 1
	protocolScalar
)

// protocolRenderPolicy carries one renderer's rules for the shared
// expr.Rendering form assembler as plain data, so it stays on the caller's
// stack. The renderer methods own quoting, literal transport, parenthesization
// and diagnostics.
type protocolRenderPolicy struct {
	kind     protocolRenderKind
	deparser Deparser
	scalar   ScalarRenderer
	view     catalog.Read
	parent   DeparseParent
	operator string
}

// renderProtocolForm assembles the shared expr.Rendering SQL shapes. Every
// argument renders once, in order, before the form is assembled; the policy
// owns quoting, literal transport, parenthesization and diagnostics.
func renderProtocolForm(ctx context.Context, node expr.Expr, spec expr.Rendering, returning sqltype.Usage, policy protocolRenderPolicy) (string, error) {
	if spec.Form == expr.FormInfix {
		if len(spec.Args) != 2 {
			return "", policy.invalidOperands()
		}
		var operands [2]string
		for i, arg := range spec.Args {
			text, err := policy.renderArg(ctx, spec, arg, i)
			if err != nil {
				return "", err
			}
			operands[i] = text
		}
		if returning.Type != nil {
			if _, err := policy.returningDeclaration(returning, spec); err != nil {
				return "", err
			}
		}
		return policy.infix(spec, operands)
	}
	parts := make([]string, len(spec.Args))
	for i, arg := range spec.Args {
		text, err := policy.renderArg(ctx, spec, arg, -1)
		if err != nil {
			return "", err
		}
		parts[i] = text
	}
	declaration := ""
	if returning.Type != nil {
		var err error
		declaration, err = policy.returningDeclaration(returning, spec)
		if err != nil {
			return "", err
		}
	}
	switch spec.Form {
	case expr.FormLeaf:
		return policy.leafText(spec), nil
	case expr.FormCall:
		for i, arg := range spec.Args {
			text := parts[i]
			if arg.Label != "" {
				text = policy.callLabel(arg.Label, spec.LabelQuote) + " => " + text
			}
			if spec.Variadic && i == len(spec.Args)-1 {
				text = "VARIADIC " + text
			}
			parts[i] = text
		}
		return policy.callName(spec) + "(" + strings.Join(parts, ", ") + ")", nil
	case expr.FormTemplate:
		return policy.template(spec, parts, declaration)
	default:
		return "", policy.unsupported(node)
	}
}

func (p *protocolRenderPolicy) leafText(spec expr.Rendering) string {
	if p.kind == protocolScalar && spec.Replay.Text != "" {
		return spec.Replay.Text
	}
	return spec.Text
}

func (p *protocolRenderPolicy) renderArg(ctx context.Context, spec expr.Rendering, arg expr.RenderArg, operand int) (string, error) {
	if p.kind == protocolDeparse {
		operandParent := DeparseParent{functionArgument: arg.Listed}
		if operand >= 0 && spec.Grouping == expr.GroupPrecedence {
			operandParent = DeparseParent{Precedence: 5, Operator: p.operator, Right: operand == 1}
		}
		return p.deparser.renderingArg(ctx, spec, arg, operandParent)
	}
	if arg.Absorbed {
		return "", p.scalar.recordStoredRoutine(p.view, arg.Expr)
	}
	return p.scalar.replayArgument(ctx, p.view, arg)
}

func (p *protocolRenderPolicy) callName(spec expr.Rendering) string {
	if p.kind == protocolDeparse {
		name := p.deparser.renderingName(spec.Name, spec.Quote)
		if spec.Namespace != "" {
			name = p.deparser.Identifier(spec.Namespace) + "." + name
		}
		return name
	}
	name := spec.Name
	if spec.Replay.Name != "" {
		name = spec.Replay.Name
	}
	if spec.Namespace != "" {
		return catalog.QuoteIdentifier(spec.Namespace) + "." + catalog.QuoteIdentifier(name)
	}
	return "pg_catalog." + name
}

func (p *protocolRenderPolicy) callLabel(label string, quote expr.Quote) string {
	if p.kind == protocolDeparse {
		return p.deparser.renderingName(label, quote)
	}
	if quote != expr.QuoteVerbatim {
		return catalog.QuoteIdentifier(label)
	}
	return label
}

func (p *protocolRenderPolicy) infix(spec expr.Rendering, operands [2]string) (string, error) {
	if p.kind == protocolDeparse {
		return p.deparser.renderingInfix(spec, p.operator, operands, p.parent), nil
	}
	op := spec.Name
	if spec.Namespace != "" {
		namespace := catalog.Identifier(spec.Namespace)
		if spec.Replay.QuoteNamespace {
			namespace = catalog.QuoteIdentifier(spec.Namespace)
		}
		op = "OPERATOR(" + namespace + "." + op + ")"
	}
	return "(" + operands[0] + " " + op + " " + operands[1] + ")", nil
}

func (p *protocolRenderPolicy) template(spec expr.Rendering, parts []string, declaration string) (string, error) {
	if p.kind == protocolDeparse {
		words := templateWordPolicy{kind: templateWordDeparse, deparser: p.deparser}
		return templateSQL(spec.Pieces, spec.Args, parts, declaration, "stuntgres: invalid deparse syntax argument", &words)
	}
	return p.scalar.replayTemplate(spec.Pieces, spec.Args, parts, declaration)
}

func (p *protocolRenderPolicy) returningDeclaration(usage sqltype.Usage, spec expr.Rendering) (string, error) {
	if p.kind == protocolDeparse {
		for _, piece := range spec.Pieces {
			if piece.Returning {
				return p.deparser.typeSQL(usage)
			}
		}
		return "", nil
	}
	return regobj.TypeDeclarationAt(p.view, p.scalar.Definition, usage)
}

func (p *protocolRenderPolicy) invalidOperands() error {
	if p.kind == protocolDeparse {
		return errors.New("stuntgres: invalid deparse operator operands")
	}
	return errors.New("stuntgres: invalid stored operator operands")
}

func (p *protocolRenderPolicy) unsupported(node expr.Expr) error {
	if p.kind == protocolDeparse {
		return fmt.Errorf("stuntgres: unsupported deparse node %T", node)
	}
	return fmt.Errorf("stuntgres: unsupported stored default node")
}

// templateWordKind selects how templateSQL spells identifier and value pieces.
type templateWordKind uint8

const (
	templateWordDeparse templateWordKind = iota + 1
	templateWordScalar
	templateWordCatalogIdentifier
	templateWordRaw
)

// templateWordPolicy carries the word rules as plain data so templateSQL needs
// no per-call closure.
type templateWordPolicy struct {
	kind     templateWordKind
	deparser Deparser
}

func (w *templateWordPolicy) render(args []expr.RenderArg, piece expr.Piece) (string, error) {
	switch w.kind {
	case templateWordDeparse:
		return w.deparser.templateWord(args, piece)
	case templateWordScalar:
		if piece.Identifier {
			return catalog.Identifier(piece.Text), nil
		}
		return literalTemplateWord(args, piece, "stuntgres: invalid normalization syntax form")
	case templateWordCatalogIdentifier:
		if piece.Identifier {
			return catalog.Identifier(piece.Text), nil
		}
	case templateWordRaw:
	}
	return "", errors.New("stuntgres: invalid SQL binary syntax")
}

func literalTemplateWord(args []expr.RenderArg, piece expr.Piece, invalid string) (string, error) {
	literal, ok := args[piece.Arg].Expr.(plan.LiteralExpr)
	if !ok {
		return "", errors.New(invalid)
	}
	return literal.Value.Text()
}

// templateSQL assembles template pieces over already rendered arguments;
// words renders identifier and value pieces. invalidArgument is the
// diagnostic for a piece referring to a missing argument.
func templateSQL(pieces []expr.Piece, args []expr.RenderArg, parts []string, returning, invalidArgument string, words *templateWordPolicy) (string, error) {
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
			return "", errors.New(invalidArgument)
		case !piece.Value:
			text.WriteString(parts[piece.Arg])
			continue
		}
		part, err := words.render(args, piece)
		if err != nil {
			return "", err
		}
		text.WriteString(part)
	}
	return text.String(), nil
}
