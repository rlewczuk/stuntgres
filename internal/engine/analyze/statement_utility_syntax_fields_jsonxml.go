package analyze

import "stuntgres/internal/parser"

// utilityJSONXMLSyntaxFields projects SQL/JSON and XML syntax, with the value
// cases of its expression types.
func (j *StatementJumble) utilityJSONXMLSyntaxFields(node any, anchor *int) bool {
	switch n := node.(type) {
	case *parser.JSONFormat:
		if utilityNode(j, n, "JSONFormat") {
			j.utilityPosition(n.Pos, anchor)
			j.text(n.Encoding)
		}
	case *parser.JSONAggregateOptions:
		if utilityNode(j, n, "JSONAggregateOptions") {
			j.utilitySyntax(n.Input, anchor)
			j.flag(n.Absent)
			j.flag(n.Unique)
			j.utilitySyntax(n.Returning, anchor)
			j.utilitySyntax(n.Output, anchor)
		}
	case *parser.SQLJSONExpr:
		if utilityNode(j, n, "SQLJSONExpr") {
			j.utilityPosition(n.Pos, anchor)
			j.text(string(n.Kind))
			utilitySlice(j, n.Args, anchor)
			utilitySlice(j, n.Formats, anchor)
			j.utilitySyntax(n.Query, anchor)
			j.utilitySyntax(n.Returning, anchor)
			j.utilitySyntax(n.Output, anchor)
			j.flag(n.Absent)
			j.flag(n.Unique)
		}
	case parser.SQLJSONExpr:
		return j.utilityJSONXMLSyntaxFields(&n, anchor)
	case *parser.SQLJSONQueryExpr:
		if utilityNode(j, n, "SQLJSONQueryExpr") {
			j.utilityPosition(n.Pos, anchor)
			j.text(string(n.Kind))
			j.utilitySyntax(n.Document, anchor)
			j.utilitySyntax(n.Path, anchor)
			j.utilitySyntax(n.Input, anchor)
			j.utilitySyntax(n.Output, anchor)
			utilitySlice(j, n.Passing, anchor)
			j.utilitySyntax(n.Returning, anchor)
			j.text(n.Wrapper)
			j.text(n.Quotes)
			j.utilitySyntax(&n.Empty, anchor)
			j.utilitySyntax(&n.Error, anchor)
		}
	case parser.SQLJSONQueryExpr:
		return j.utilityJSONXMLSyntaxFields(&n, anchor)
	case *parser.SQLJSONPassing:
		if utilityNode(j, n, "SQLJSONPassing") {
			j.utilitySyntax(n.Value, anchor)
			j.utilitySyntax(&n.Name, anchor)
		}
	case *parser.SQLJSONBehavior:
		if utilityNode(j, n, "SQLJSONBehavior") {
			j.utilityPosition(n.Pos, anchor)
			j.text(string(n.Kind))
			j.utilitySyntax(n.Default, anchor)
		}
	case *parser.JSONPredicateExpr:
		if utilityNode(j, n, "JSONPredicateExpr") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(n.Child, anchor)
			j.text(string(n.Kind))
			j.flag(n.Unique)
			j.flag(n.Not)
		}
	case parser.JSONPredicateExpr:
		return j.utilityJSONXMLSyntaxFields(&n, anchor)
	case *parser.JSONTable:
		if utilityNode(j, n, "JSONTable") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(n.Document, anchor)
			j.utilitySyntax(n.Path, anchor)
			j.utilitySyntax(n.Input, anchor)
			j.utilitySyntax(n.PathName, anchor)
			utilitySlice(j, n.Passing, anchor)
			utilitySlice(j, n.Columns, anchor)
			j.utilitySyntax(&n.Error, anchor)
			j.flag(n.Lateral)
		}
	case *parser.JSONTableColumn:
		if utilityNode(j, n, "JSONTableColumn") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(&n.Type, anchor)
			j.flag(n.Ordinality)
			j.flag(n.Exists)
			j.utilitySyntax(n.Format, anchor)
			j.utilitySyntax(n.Path, anchor)
			j.utilitySyntax(n.PathName, anchor)
			j.text(n.Wrapper)
			j.text(n.Quotes)
			j.utilitySyntax(&n.Empty, anchor)
			j.utilitySyntax(&n.Error, anchor)
			utilitySlice(j, n.Columns, anchor)
		}
	case *parser.XMLParseExpr:
		if utilityNode(j, n, "XMLParseExpr") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(n.Child, anchor)
			j.flag(n.Whitespace == "preserve")
		}
	case parser.XMLParseExpr:
		return j.utilityJSONXMLSyntaxFields(&n, anchor)
	case *parser.XMLSerializeExpr:
		if utilityNode(j, n, "XMLSerializeExpr") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(n.Child, anchor)
			j.flag(n.Document)
			j.utilitySyntax(&n.Target, anchor)
			j.flag(n.Indent == "indent")
		}
	case parser.XMLSerializeExpr:
		return j.utilityJSONXMLSyntaxFields(&n, anchor)
	case *parser.XMLDocumentPredicateExpr:
		if utilityNode(j, n, "XMLDocumentPredicateExpr") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(n.Child, anchor)
			j.flag(n.Negated)
		}
	case parser.XMLDocumentPredicateExpr:
		return j.utilityJSONXMLSyntaxFields(&n, anchor)
	case *parser.XMLConstructExpr:
		if utilityNode(j, n, "XMLConstructExpr") {
			j.utilityPosition(n.Pos, anchor)
			j.number(uint64(n.Kind))
			utilitySlice(j, n.Named, anchor)
			utilitySlice(j, n.Args, anchor)
			if n.Kind == parser.XMLRoot && n.Version == nil {
				j.text("LiteralExpr")
				j.text("A_Const")
				j.number(uint64(parser.NullValue))
			} else {
				j.utilitySyntax(n.Version, anchor)
			}
			j.number(uint64(n.Standalone))
		}
	case parser.XMLConstructExpr:
		return j.utilityJSONXMLSyntaxFields(&n, anchor)
	case *parser.XMLNamedOperand:
		if utilityNode(j, n, "XMLNamedOperand") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(n.Expr, anchor)
		}
	case *parser.XMLTable:
		if utilityNode(j, n, "XMLTable") {
			j.utilityPosition(n.Pos, anchor)
			utilitySlice(j, n.Namespaces, anchor)
			j.utilitySyntax(n.Row, anchor)
			j.utilitySyntax(n.Document, anchor)
			utilitySlice(j, n.Columns, anchor)
			j.flag(n.Lateral)
		}
	case *parser.XMLNamespace:
		if utilityNode(j, n, "XMLNamespace") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(n.URI, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.flag(n.Default)
		}
	case *parser.XMLTableOption:
		if utilityNode(j, n, "XMLTableOption") {
			j.utilityPosition(n.Pos, anchor)
			j.text(n.Kind)
			j.utilitySyntax(n.Value, anchor)
		}
	case *parser.XMLTableColumn:
		if utilityNode(j, n, "XMLTableColumn") {
			j.utilityPosition(n.Pos, anchor)
			j.utilitySyntax(&n.Name, anchor)
			j.utilitySyntax(&n.Type, anchor)
			j.flag(n.Ordinality)
			utilitySlice(j, n.Options, anchor)
		}
	default:
		return false
	}
	return true
}
