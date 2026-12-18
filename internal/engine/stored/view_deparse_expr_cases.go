package stored

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// starExprSQL is the parser.StarExpr case of QueryRenderer.ExpressionSQLAt.
func (f *expressionSQLFrame) starExprSQL() (string, error) {
	if _, scalar := f.v.parts.Capture.Columns[f.path]; scalar {
		return f.v.columnSQL(f.ctx, f.catalogView, f.path)
	}
	captured, ok := f.v.parts.Capture.Composites[f.path]
	if !ok {
		return "", fmt.Errorf("stuntgres: missing frozen scalar star")
	}
	base, err := f.v.wholeRowSQL(f.catalogView, captured, false)
	if err != nil {
		return "", err
	}
	if captured.Kind == analyze.CompositeWholeRow {
		return base, nil
	}
	if captured.Kind != analyze.CompositeExpansion {
		return "", fmt.Errorf("stuntgres: invalid frozen scalar star interpretation")
	}
	fields, err := f.v.frozenCompositeFields(f.ctx, f.catalogView, captured, base)
	if err != nil {
		return "", err
	}
	return f.v.quantifiedFieldsSQL(f.ctx, f.catalogView, f.path, fields)
}

// fieldExprSQL is the parser.FieldExpr case of QueryRenderer.ExpressionSQLAt.
func (f *expressionSQLFrame) fieldExprSQL(e parser.FieldExpr) (string, error) {
	captured, ok := f.v.parts.Capture.Composites[f.path]
	if !ok {
		return "", fmt.Errorf("stuntgres: missing frozen field interpretation")
	}
	text, err := f.child(e.Base)
	if err != nil {
		return "", err
	}
	if captured.Kind == analyze.CompositeDotBuiltin {
		return frozenDotBuiltinSQL(captured, text)
	}
	fields, err := f.v.frozenCompositeFields(f.ctx, f.catalogView, captured, text)
	if err != nil {
		return "", err
	}
	return f.v.quantifiedFieldsSQL(f.ctx, f.catalogView, f.path, fields)
}

// arrayComparisonExprSQL is the parser.ArrayComparisonExpr case of QueryRenderer.ExpressionSQLAt.
func (f *expressionSQLFrame) arrayComparisonExprSQL(e parser.ArrayComparisonExpr) (string, error) {
	left, err := f.operand(e.Left, DeparseParent{Precedence: 5})
	if err != nil {
		return "", err
	}
	right, err := f.child(e.Right)
	if err != nil {
		return "", err
	}
	op := e.Name.Parts[len(e.Name.Parts)-1].Text
	if len(e.Name.Parts) == 2 {
		op = "OPERATOR(" + catalog.QuoteIdentifier(e.Name.Parts[0].Text) + "." + op + ")"
	}
	quantifier := "ANY"
	if e.All {
		quantifier = "ALL"
	}
	return "(" + left + " " + op + " " + quantifier + " (" + right + "))", nil
}

// subqueryExprSQL is the parser.SubqueryExpr case of QueryRenderer.ExpressionSQLAt.
func (f *expressionSQLFrame) subqueryExprSQL(e parser.SubqueryExpr) (string, error) {
	left := ""
	var err error
	if e.Left != nil {
		operand := e.Left
		if row, ok := operand.(parser.RowExpr); f.v.Presentation.Rule && ok {
			// SubLink test tuples are not ROW constructors, even when
			// explicit ROW syntax originally supplied their fields.
			row.Explicit = false
			operand = row
		}
		left, err = f.child(operand)
		if err != nil {
			return "", err
		}
	}
	previousPresentation := f.v.Presentation
	f.v.Presentation = previousPresentation.nestedQueryPresentation(false)
	query, err := f.v.SelectQuerySQL(f.ctx, f.catalogView, e.Query, f.v.parts.Queries[e.Query])
	f.v.Presentation = previousPresentation
	if err != nil {
		return "", err
	}
	if f.v.Presentation.Rule {
		operator := ""
		if len(e.Operator.Parts) != 0 {
			operator = e.Operator.Parts[len(e.Operator.Parts)-1].Text
			if len(e.Operator.Parts) == 2 {
				operator = "OPERATOR(" + catalog.QuoteIdentifier(e.Operator.Parts[0].Text) + "." + operator + ")"
			}
		}
		return ruleSublinkSQL(e.Kind, operator, left, query, e.Negate), nil
	}
	if e.Kind == parser.SubqueryScalar {
		return "(" + query + ")", nil
	}
	if e.Kind == parser.SubqueryArray {
		return "ARRAY(" + query + ")", nil
	}
	if e.Kind == parser.SubqueryExists {
		return "EXISTS (" + query + ")", nil
	}
	op := e.Operator.Parts[len(e.Operator.Parts)-1].Text
	if len(e.Operator.Parts) == 2 {
		op = "OPERATOR(" + catalog.QuoteIdentifier(e.Operator.Parts[0].Text) + "." + op + ")"
	}
	quantifier := "ANY"
	if e.Kind == parser.SubqueryAll {
		quantifier = "ALL"
	}
	text := "(" + left + " " + op + " " + quantifier + " (" + query + "))"
	if e.Negate {
		text = "(NOT " + text + ")"
	}
	return text, nil
}

// literalExprSQL is the parser.LiteralExpr case of QueryRenderer.ExpressionSQLAt.
func (f *expressionSQLFrame) literalExprSQL(e parser.LiteralExpr) (string, error) {
	if ref, ok := f.v.parts.SequenceRefs[e.Value.Pos.Offset]; ok {
		d, exists := f.catalogView.Relation(ref.Address)
		if !exists {
			return "'" + strconv.FormatUint(uint64(ref.Address.ObjectID), 10) + "'", nil
		}
		name := catalog.QuoteIdentifier(f.catalogView.Get(d.Namespace()).Name()) + "." + catalog.QuoteIdentifier(d.Name())
		return sqltype.QuoteLiteral(name), nil
	}
	if (f.path.Clause == analyze.ViewGroupLiteral ||
		f.path.Clause == analyze.ViewOrderLiteral ||
		f.path.Clause == analyze.ViewDistinctOnLiteral ||
		f.path.Clause == analyze.ViewValuesOrderLiteral) &&
		f.path.Node == 0 &&
		e.Value.Kind == parser.IntegerValue {
		return strconv.FormatInt(e.Value.Integer, 10), nil
	}
	return "", fmt.Errorf("stuntgres: missing analyzed view literal")
}

// xmlSerializeExprSQL is the parser.XMLSerializeExpr case of QueryRenderer.ExpressionSQLAt.
func (f *expressionSQLFrame) xmlSerializeExprSQL(e parser.XMLSerializeExpr) (string, error) {
	text, err := f.child(e.Child)
	if err != nil {
		return "", err
	}
	usage, ok := f.v.parts.Capture.CastUsages[f.path]
	if !ok {
		return "", fmt.Errorf("stuntgres: missing XMLSERIALIZE target usage")
	}
	declaration, err := regobj.TypeDeclaration(f.catalogView, usage)
	if err != nil {
		return "", err
	}
	mode := "CONTENT"
	if e.Document {
		mode = "DOCUMENT"
	}
	suffix := ")"
	if e.Indent != "" {
		suffix = " " + strings.ToUpper(e.Indent) + ")"
	}
	return "XMLSERIALIZE(" + mode + " " + text + " AS " + declaration + suffix, nil
}

// sqlJSONQueryExprSQL is the parser.SQLJSONQueryExpr case of QueryRenderer.ExpressionSQLAt.
func (f *expressionSQLFrame) sqlJSONQueryExprSQL(e parser.SQLJSONQueryExpr) (string, error) {
	children := e.Children()
	parts := make([]string, len(children))
	for i, arg := range children {
		text, err := f.child(arg)
		if err != nil {
			return "", err
		}
		parts[i] = text
	}
	declaration := ""
	if e.Returning != nil {
		usage, ok := f.v.parts.Capture.CastUsages[f.path]
		if !ok {
			return "", fmt.Errorf("stuntgres: missing SQL/JSON query returning usage")
		}
		var err error
		declaration, err = regobj.TypeDeclaration(f.catalogView, usage)
		if err != nil {
			return "", err
		}
	}
	return templateSQL(functions.SQLJSONQueryPieces(e), nil, parts, declaration, "stuntgres: invalid stored syntax argument", &templateWordPolicy{kind: templateWordCatalogIdentifier})
}

// sqlJSONExprSQL is the parser.SQLJSONExpr case of QueryRenderer.ExpressionSQLAt.
func (f *expressionSQLFrame) sqlJSONExprSQL(e parser.SQLJSONExpr) (string, error) {
	parts := make([]string, len(e.Args))
	for i, arg := range e.Args {
		text, err := f.child(arg)
		if err != nil {
			return "", err
		}
		parts[i] = text
	}
	if e.Query != nil {
		query, err := f.v.SelectQuerySQL(f.ctx, f.catalogView, e.Query, f.v.parts.Queries[e.Query])
		if err != nil {
			return "", err
		}
		parts = []string{query}
	}
	declaration := ""
	if e.Returning != nil {
		usage, ok := f.v.parts.Capture.CastUsages[f.path]
		if !ok {
			return "", fmt.Errorf("stuntgres: missing SQL/JSON returning usage")
		}
		var err error
		declaration, err = regobj.TypeDeclaration(f.catalogView, usage)
		if err != nil {
			return "", err
		}
	}
	return templateSQL(functions.SQLJSONPieces(e, len(parts)), nil, parts, declaration, "stuntgres: invalid stored syntax argument", &templateWordPolicy{kind: templateWordRaw})
}

// caseExprSQL is the parser.CaseExpr case of QueryRenderer.ExpressionSQLAt.
func (f *expressionSQLFrame) caseExprSQL(e parser.CaseExpr) (string, error) {
	text := "CASE"
	separator, ending := " ", " END"
	if f.v.Presentation.Deparse {
		// Match the existing PG CASE layout without losing the frozen AST
		// of undemanded extraction branches.
		text, separator, ending = "    CASE", "\n            ", "\n        END"
	}
	if e.Test != nil {
		part, err := f.child(e.Test)
		if err != nil {
			return "", err
		}
		text += " " + part
	}
	for _, arm := range e.Arms {
		condition, err := f.child(arm.Condition)
		if err != nil {
			return "", err
		}
		result, err := f.child(arm.Result)
		if err != nil {
			return "", err
		}
		text += separator + "WHEN " + condition + " THEN " + result
	}
	if e.Else != nil {
		part, err := f.child(e.Else)
		if err != nil {
			return "", err
		}
		text += separator + "ELSE " + part
	}
	return text + ending, nil
}

// subscriptExprSQL is the parser.SubscriptExpr case of QueryRenderer.ExpressionSQLAt.
func (f *expressionSQLFrame) subscriptExprSQL(e parser.SubscriptExpr) (string, error) {
	text, err := f.child(e.Base)
	if err != nil {
		return "", err
	}
	// Display parenthesizes the base unless it is a plain column or a
	// field selection, as PostgreSQL's ruleutils does.
	if _, column := e.Base.(parser.ColumnExpr); !f.v.Presentation.Deparse || !column {
		if _, field := e.Base.(parser.FieldExpr); !f.v.Presentation.Deparse || !field {
			text = "(" + text + ")"
		}
	}
	for _, s := range e.Subscripts {
		text += "["
		if s.Lower != nil {
			part, err := f.child(s.Lower)
			if err != nil {
				return "", err
			}
			text += part
		}
		if s.Slice {
			text += ":"
		}
		if s.Upper != nil {
			part, err := f.child(s.Upper)
			if err != nil {
				return "", err
			}
			text += part
		}
		text += "]"
	}
	return text, nil
}

func (v *QueryRenderer) quantifiedFieldsSQL(ctx context.Context, catalog catalog.Read, path analyze.ViewLiteralPath, fields []string) (string, error) {
	for i, text := range fields {
		key := path
		key.Argument = i + 1
		usage, captured := v.parts.Capture.CastUsages[key]
		if !captured {
			continue
		}
		if v.Presentation.Deparse {
			r := Deparser{Catalog: catalog, Path: v.Presentation.Path, Pretty: v.Presentation.Pretty, Output: v.Presentation.Output}
			var err error
			fields[i], err = r.cast(text, usage, false)
			if err != nil {
				return "", err
			}
		} else {
			declaration, err := regobj.TypeDeclaration(catalog, usage)
			if err != nil {
				return "", err
			}
			fields[i] = "CAST(" + text + " AS " + declaration + ")"
		}
	}
	return strings.Join(fields, ", "), nil
}
