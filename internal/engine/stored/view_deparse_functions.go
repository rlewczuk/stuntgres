package stored

import (
	"context"
	"fmt"
	"strings"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func viewFunctionFromAt(root plan.Node, ordinal int, selected bool) *plan.FunctionFromNode {
	if root == nil {
		return nil
	}
	if node, ok := root.(*plan.FunctionFromNode); ok && node.ViewOrdinal == ordinal && node.RegexpNamespace == selected {
		return node
	}
	left, right := plan.QueryInputs(root)
	if found := viewFunctionFromAt(left, ordinal, selected); found != nil {
		return found
	}
	return viewFunctionFromAt(right, ordinal, selected)
}
func (v *QueryRenderer) renderFunctionTableSQL(
	ctx context.Context,
	catalog catalog.Read,
	raw *parser.FunctionTable,
	ns analyze.ViewNamespace,
	name ruleRangeName,
) (viewRenderFrom, error) {
	root := viewFunctionFromAt(analyze.ViewFromRoot(v.query.Root), ns.Ordinal, ns.Node == analyze.ViewRegexpNamespace)
	if root == nil {
		return viewRenderFrom{}, fmt.Errorf("stuntgres: missing frozen string function source")
	}
	calls := parser.NormalizedFunctionCalls(raw)
	texts := make([]string, len(calls))
	hasDefinitions := false
	for i, call := range calls {
		path := analyze.ViewLiteralPath{Clause: analyze.ViewFunctionLiteral, Target: root.ViewOrdinal + i}
		if root.RegexpNamespace {
			path.Source, path.Target = root.ViewOrdinal, i
		}
		text, err := v.ExpressionSQL(ctx, catalog, call, path)
		if err != nil {
			return viewRenderFrom{}, err
		}
		text, defined, err := functionColumnDefinitionsSQL(catalog, root.Calls[i], v.Presentation.identifier, text)
		if err != nil {
			return viewRenderFrom{}, err
		}
		hasDefinitions = hasDefinitions || defined
		texts[i] = text
	}
	text := texts[0]
	if raw.RowsFrom || len(calls) > 1 || hasDefinitions {
		text = "ROWS FROM (" + strings.Join(texts, ", ") + ")"
	}
	if raw.Ordinality {
		text += " WITH ORDINALITY"
	}
	if raw.Lateral || root.RegexpNamespace && v.Presentation.Deparse && root.Correlated {
		text = "LATERAL " + text
	}
	from := viewRenderFrom{text: text, relation: text, root: root}
	for i, column := range root.Schema() {
		from.columns = append(from.columns, viewRenderColumn{name: column.Name, slot: i})
	}
	if v.logicalSourceNames() {
		columns := make([]parser.Identifier, len(from.columns))
		for i, column := range from.columns {
			columns[i] = parser.Identifier{Text: column.name}
			if i < len(name.columns) {
				columns[i] = name.columns[i]
			}
		}
		from = v.sourceAlias(from, name.name, columns, true)
		from.relation = text
		return from, nil
	}
	if root.RegexpNamespace && v.Presentation.Deparse {
		return v.presentationAlias(from, ns, v.namespaceAlias(ns), nil, false), nil
	}
	aliased := v.aliasFrom(from, ns, v.namespaceAlias(ns))
	aliased.relation = text
	return aliased, nil
}

func functionColumnDefinitionsSQL(view catalog.Read, call expr.Expr, identifier func(string) string, text string) (string, bool, error) {
	var shape *sqltype.Descriptor
	switch record := call.(type) {
	case plan.InstalledConnectbyExpr:
		if record.Defined {
			shape = record.ResultUsage().Type
		}
	case plan.InstalledTablefuncCrosstabExpr:
		if record.Procedure.Result == 2249 {
			shape = record.ResultUsage().Type
		}
	case plan.InstalledXML2XPathTableExpr, plan.InstalledDblinkQueryExpr, plan.InstalledDblinkGetResultExpr, plan.InstalledDblinkFetchExpr, plan.InstalledPgBuffercacheExpr:
		shape = call.ResultUsage().Type
	case functions.JSONRecord:
		if record.Defined {
			shape = record.ResultUsage().Type
		}
	case functions.JSONBRecord:
		if record.Definitions {
			shape = record.RecordUsage().Type.BaseType()
		}
	}
	if shape == nil {
		return text, false, nil
	}
	var out strings.Builder
	out.WriteString(text)
	out.WriteString(" AS (")
	for i := range shape.CompositeLen() {
		member := shape.CompositeMember(i)
		declaration, err := regobj.TypeDeclaration(view, member.Usage)
		if err != nil {
			return "", false, err
		}
		if i != 0 {
			out.WriteString(", ")
		}
		out.WriteString(identifier(member.Name))
		out.WriteByte(' ')
		out.WriteString(declaration)
		if member.Usage.Collation.ID != 0 {
			name := typedef.CollationSQLName(view, member.Usage.Collation.ID)
			if name == "" {
				return "", false, fmt.Errorf("stuntgres: missing record member collation")
			}
			out.WriteString(" COLLATE ")
			out.WriteString(name)
		}
	}
	out.WriteByte(')')
	return out.String(), true, nil
}
