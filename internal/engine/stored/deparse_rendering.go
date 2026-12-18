package stored

import (
	"context"
	"fmt"
	"strings"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"

	"stuntgres/internal/sqlstate"
)

// rendering displays a protocol node from its expr.Rendering. The node states
// its shape; this renderer owns quoting, casts and parenthesization. r is the
// renderer after sql reset its implicit-cast display.
func (r Deparser) rendering(ctx context.Context, node expr.Expr, spec expr.Rendering, parent DeparseParent) (string, error) {
	return r.renderingWithReturning(ctx, node, spec, parent, sqltype.Usage{})
}

func (r Deparser) renderingWithReturning(
	ctx context.Context,
	node expr.Expr,
	spec expr.Rendering,
	parent DeparseParent,
	returning sqltype.Usage,
) (string, error) {
	var identityErr error
	spec, identityErr = currentRoutineRendering(r.Catalog, node, spec)
	if identityErr != nil {
		return "", identityErr
	}
	if spec.OwnedReturning.Type != nil {
		returning = spec.OwnedReturning
	}
	operator := ""
	if spec.Form == expr.FormInfix {
		operator = r.operatorSpelling(spec.Namespace, spec.Name)
	}
	policy := protocolRenderPolicy{
		kind:     protocolDeparse,
		deparser: r,
		parent:   parent,
		operator: operator,
	}
	return renderProtocolForm(ctx, node, spec, returning, policy)
}

// templateWord renders a template's identifier or value piece.
func (r Deparser) templateWord(args []expr.RenderArg, piece expr.Piece) (string, error) {
	if piece.Identifier {
		return r.Identifier(piece.Text), nil
	}
	literal, ok := args[piece.Arg].Expr.(plan.LiteralExpr)
	if !ok {
		return "", fmt.Errorf("stuntgres: invalid deparse syntax keyword")
	}
	return literal.Value.Text()
}

// renderingInfix assembles an operator from its qualified spelling and
// rendered operands.
func (r Deparser) renderingInfix(spec expr.Rendering, operator string, operands [2]string, parent DeparseParent) string {
	text := operands[0] + " " + operator + " " + operands[1]
	grouped := true
	switch spec.Grouping {
	case expr.GroupPrecedence:
		grouped = !r.Pretty || OperatorGrouped(operator, true, parent)
	case expr.GroupNested:
		grouped = OperatorGrouped(spec.Name, true, parent)
	}
	if grouped {
		text = "(" + text + ")"
	}
	return text
}

func (r Deparser) renderingArg(ctx context.Context, spec expr.Rendering, arg expr.RenderArg, parent DeparseParent) (string, error) {
	if arg.XMLSource != (parser.Position{}) {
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
	argRenderer.ShowImplicit = !arg.HideImplicit
	if spec.UnknownTexts {
		argRenderer.unknownTextLiteral = arg.UnknownText
	}
	text, err := argRenderer.SQL(ctx, arg.Expr, parent)
	if err != nil || arg.Cast.Type == nil {
		return text, err
	}
	simple := false
	switch arg.Expr.(type) {
	case plan.ColumnExpr, plan.LiteralExpr:
		simple = arg.CastForm != expr.CastParenthesized
	case plan.CoercionExpr:
		simple = arg.CastForm == expr.CastLeafOrCoercion
	}
	return r.cast(text, arg.Cast, simple)
}

func (r Deparser) renderingName(name string, quote expr.Quote) string {
	switch quote {
	case expr.QuoteVerbatim:
		return name
	case expr.QuoteIdentifier:
		return r.Identifier(name)
	case expr.QuoteWhenNeeded:
		return catalog.Identifier(name)
	default:
		if r.Output.QuoteAllIdentifiers && !strings.HasPrefix(name, "\"") {
			return r.Identifier(name)
		}
		return name
	}
}

// operatorSpelling displays an operator, qualified outside pg_catalog.
func (r Deparser) operatorSpelling(namespace, spelling string) string {
	if namespace == "" || namespace == "pg_catalog" {
		return spelling
	}
	return "OPERATOR(" + r.Identifier(namespace) + "." + spelling + ")"
}

func DeparseAttribute(relation *catalog.Relation, attr int32) (string, error) {
	if relation == nil {
		return "", sqlstate.New("22023", "expression contains variables")
	}
	for i, live := range relation.Attributes {
		if live == attr {
			return catalog.Identifier(relation.Columns[i].Name), nil
		}
	}
	return "", sqlstate.New("XX000", fmt.Sprintf("invalid attnum %d for relation %q", attr, relation.Name()))
}
