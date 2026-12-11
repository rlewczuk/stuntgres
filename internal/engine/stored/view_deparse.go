package stored

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

type Presentation struct {
	Deparse, Pretty    bool
	Wrap               int64
	Rule               bool     // Catalog rule display, not replay or reduced-parenthesis pretty mode.
	RoutineDeclaration bool     // Metadata-only routine body, independent of executable replacements.
	RoutineInputNames  []string // Borrowed declaration input-slot names for body display.
	Policy             bool     // Policy expressions share rule sublink punctuation, not rule indentation.
	Indent             int
	HideLabels         bool // Nested expression/set-arm fallback names are not externally visible.
	AnchorLabels       bool // Restore original labels hidden by recursive execution's output schema.
	Path               []ids.ObjectAddress
	Columns            []catalog.Column
	Output             sqltype.OutputEnvironment
	NonstandardStrings bool
	TemporaryOwner     ids.SessionToken // Querying session, never the stored view's owner.
}

func (p Presentation) identifier(name string) string {
	if !p.Deparse {
		return catalog.QuoteIdentifier(name)
	}
	return (Deparser{Output: p.Output}).Identifier(name)
}

func (p Presentation) sourceRelationName(view catalog.Read, relation *catalog.Relation) (string, error) {
	if !p.Deparse {
		name := RelationDiagnosticNameAt(view, relation, p.Path)
		if p.Output.QuoteAllIdentifiers {
			name = p.identifier(relation.Name())
			if !relationVisibleAt(view, relation, p.Path) {
				name = p.identifier(view.Get(relation.Namespace()).Name()) + "." + name
			}
		}
		return name, nil
	}
	return (Deparser{Catalog: view, Path: p.Path, Output: p.Output, TemporaryOwner: p.TemporaryOwner}).RelationName(relation, false)
}

func (v *QueryRenderer) ExpressionSQL(ctx context.Context, catalog catalog.Read, raw parser.Expr, path analyze.ViewLiteralPath) (string, error) {
	path.Query = v.Frame
	ordinal := 0
	return v.ExpressionSQLAt(ctx, catalog, raw, path, &ordinal, DeparseParent{})
}

// Scalar alias names and non-expanding scalar stars retain the same analyzed
// frame/slot authority as ordinary columns.
func (v *QueryRenderer) columnSQL(ctx context.Context, catalog catalog.Read, path analyze.ViewLiteralPath) (string, error) {
	column, ok := v.parts.Capture.Columns[path]
	if !ok {
		return "", fmt.Errorf("stuntgres: missing view column occurrence")
	}
	if column.SystemAttribute != 0 {
		return v.systemAttributeSQL(catalog, column)
	}
	if column.RuleSide != 0 {
		if v.RewriteInquiry {
			if v.RewriteRelation == nil || column.RuleSide != 1 {
				return "", fmt.Errorf("stuntgres: invalid rewrite inquiry pseudo namespace")
			}
			name, err := (Deparser{Output: v.Presentation.Output}).Attribute(v.RewriteRelation, column.RuleRef.Address.SubID)
			if err != nil {
				return "", err
			}
			if path.Query == v.View.parts.Query.Root.(*plan.ProjectNode).Frame {
				return name, nil
			}
			return v.Presentation.identifier(v.RewriteRelation.Name()) + "." + name, nil
		}
		d, ok := catalog.Relation(ids.ObjectAddress{ClassID: column.RuleRef.Address.ClassID, ObjectID: column.RuleRef.Address.ObjectID})
		if !ok {
			return "", ids.ErrCatalogReplaced
		}
		deparser := Deparser{}
		if v.Presentation.Deparse {
			deparser.Output = v.Presentation.Output
		}
		name, err := deparser.Attribute(d, column.RuleRef.Address.SubID)
		if err != nil {
			return "", err
		}
		side := "OLD"
		if column.RuleSide == 2 {
			side = "NEW"
		}
		if v.Presentation.Deparse {
			side = "old"
			if column.RuleSide == 2 {
				side = "new"
			}
			if v.Presentation.Rule {
				side = v.rule.rootNames.pseudoName(column.RuleSide == 1)
			}
			side = v.Presentation.identifier(side)
		}
		return side + "." + name, nil
	}
	owner := v.parts.Frames[column.Frame]
	if owner == nil {
		return "", fmt.Errorf("stuntgres: missing view column frame")
	}
	root := analyze.ViewFromRoot(owner)
	if v.Presentation.Policy && !v.RewriteInquiry && column.Frame == 1 && path.Query == 1 {
		leaf := v.parts.Sources[0]
		return (Deparser{Output: v.Presentation.Output}).Attribute(v.PolicyRelation, leaf.Attributes[column.Slot])
	}
	if path.Clause == analyze.ViewJoinLiteral && column.Frame == path.Query {
		root = viewJoinAt(root, path.Target)
	}
	if path.Clause == analyze.ViewValuesOrderLiteral && column.Frame == path.Query {
		root = viewValuesAt(v.query.Root, path.Source)
	}
	// Only local simple-source keys need extra qualification to distinguish
	// source attributes from output labels. Correlated frames retain their
	// qualified lexical slots, and an explicit alias hides the relation name.
	if column.Frame == path.Query &&
		v.simple &&
		(path.Clause == analyze.ViewOrderLiteral || path.Clause == analyze.ViewGroupLiteral || path.Clause == analyze.ViewDistinctOnLiteral) {
		text, err := v.SlotSQL(ctx, catalog, root, column.Slot)
		if err != nil {
			return "", err
		}
		if strings.HasPrefix(text, v.simpleQualifier+".") {
			return text, nil
		}
		return v.simpleQualifier + "." + text, nil
	}
	return v.SlotSQL(ctx, catalog, root, column.Slot)
}

func (v *QueryRenderer) ExpressionSQLAt(
	ctx context.Context,
	catalogView catalog.Read,
	raw parser.Expr,
	path analyze.ViewLiteralPath,
	ordinal *int,
	parent DeparseParent,
) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	path.Node = *ordinal
	(*ordinal)++
	if _, captured := v.parts.Capture.RoutineRefs[path]; captured && !pgrowlocksRecipe(raw) && !pgStatStatementsRecipe(raw) && !tablefuncCrosstabRecipe(raw) {
		switch call := raw.(type) {
		case parser.FunctionExpr:
			if !call.StoredSQLRoutine && !call.StoredProviderRoutine {
				return "", fmt.Errorf("stuntgres: mismatched frozen routine occurrence")
			}
		case parser.AggregateExpr:
			if !call.StoredAggregate && !call.StoredProviderRoutine {
				return "", fmt.Errorf("stuntgres: mismatched frozen routine occurrence")
			}
		default:
			return "", fmt.Errorf("stuntgres: mismatched frozen routine occurrence")
		}
	}
	if literal, ok := v.parts.Capture.Literals[path]; ok {
		_, identity := v.parts.SequenceRefs[raw.SourcePosition().Offset]
		if v.Presentation.Deparse || literal.ResultUsage().Type.BaseType().ID() != sqltype.Regclass || !identity {
			if v.Presentation.Deparse {
				r := Deparser{
					Catalog:            catalogView,
					Pretty:             v.Presentation.Pretty,
					Path:               v.Presentation.Path,
					Output:             v.Presentation.Output,
					NonstandardStrings: v.Presentation.NonstandardStrings,
				}
				return r.SQL(ctx, literal, DeparseParent{})
			}
			return regobj.Literal(ctx, catalogView, literal)
		}
	}
	currentOrderedSetDirect := parent.orderedSetDirect
	f := expressionSQLFrame{
		v:                       v,
		ctx:                     ctx,
		catalogView:             catalogView,
		path:                    path,
		ordinal:                 ordinal,
		currentOrderedSetDirect: currentOrderedSetDirect,
	}
	// Provider provenance is checked for every occurrence, but an unchanged
	// builtin still owns its established SQL syntax and canonical presentation.
	providerCall := false
	var providerProcedure *catalog.Procedure
	if call, ok := raw.(parser.FunctionExpr); ok && call.StoredProviderRoutine {
		procedure, err := v.ProviderRecipeProcedure(catalogView, path, call)
		if err != nil {
			return "", err
		}
		providerProcedure = procedure
		providerCall = procedure.Builtin == nil ||
			procedure.Name() != procedure.Builtin.Identity.Name ||
			procedure.Namespace() != (ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PGCatalogNamespaceOID})
		// A recipe may have been captured while the builtin had another public
		// label, then restored to its released label. Do not replay that old alias.
		if call.Syntax == parser.OrdinaryFunctionSyntax &&
			(call.Name.Parts[len(call.Name.Parts)-1].Text != call.StoredProviderSymbol ||
				len(call.Name.Parts) > 1 && call.Name.Parts[len(call.Name.Parts)-2].Text != "pg_catalog") {
			providerCall = true
		}
	}
	if call, ok := raw.(parser.FunctionExpr); ok && (call.StoredSQLRoutine || providerCall) {
		var name string
		var err error
		if call.StoredProviderRoutine {
			name, err = v.providerProcedureName(catalogView, providerProcedure)
		} else {
			name, err = v.sqlRoutineRecipeName(catalogView, path, call)
		}
		if err != nil {
			return "", err
		}
		connection := providerProcedure != nil && providerProcedure.Implementation == extension.StockPostgresFDW && providerProcedure.Foreign == nil
		exactInput := v.dumpView && connection
		if (!v.Presentation.Deparse || exactInput) && connection &&
			len(call.Args) == 0 && providerProcedure.LiteralDefaults.Len() == 1 {
			return name + "(false)", nil
		}
		var input sqltype.Usage
		if exactInput && len(call.Args) != 0 {
			// Stock connection routines have at most one input. Render its
			// exact type and use positional notation, the shape tested by
			// the view event's overload isolation. No other calls change.
			id, err := strconv.ParseUint(string(providerProcedure.Signature), 10, 32)
			typ, ok := catalogView.LookupType(sqltype.ID(id))
			if err != nil || !ok {
				return "", fmt.Errorf("stuntgres: invalid postgres_fdw connection replay input type")
			}
			input = typ.Usage()
		}
		parts := make([]string, len(call.Args))
		for i, arg := range call.Args {
			parts[i], err = f.selectedOperandAs(i, arg, DeparseParent{functionArgument: true}, input)
			if err != nil {
				return "", err
			}
			if !exactInput && len(call.ArgNames) > i && call.ArgNames[i].Text != "" {
				parts[i] = v.Presentation.identifier(call.ArgNames[i].Text) + " => " + parts[i]
			}
			if call.Variadic && i == len(call.Args)-1 {
				parts[i] = "VARIADIC " + parts[i]
			}
		}
		return name + "(" + strings.Join(parts, ", ") + ")", nil
	}
	switch e := raw.(type) {
	case parser.GroupingExpr:
		text, err := f.args(e.Args)
		if err != nil {
			return "", err
		}
		return "GROUPING(" + text + ")", nil
	case parser.StarExpr:
		return f.starExprSQL()
	case parser.FieldExpr:
		return f.fieldExprSQL(e)
	case parser.RowExpr:
		parts := make([]string, len(e.Fields))
		for i, field := range e.Fields {
			var err error
			parts[i], err = f.selectedOperand(i, field, DeparseParent{functionArgument: true})
			if err != nil {
				return "", err
			}
		}
		text := strings.Join(parts, ", ")
		if e.Explicit {
			return "ROW(" + text + ")", nil
		}
		return "(" + text + ")", nil
	case parser.InListExpr:
		left, err := f.operand(e.Left, DeparseParent{Precedence: 5})
		if err != nil {
			return "", err
		}
		items, err := f.args(e.Items)
		if err != nil {
			return "", err
		}
		op := "IN"
		if e.Negate {
			op = "NOT IN"
		}
		return "(" + left + " " + op + " (" + items + "))", nil
	case parser.ArrayComparisonExpr:
		return f.arrayComparisonExprSQL(e)
	case parser.SubqueryExpr:
		return f.subqueryExprSQL(e)
	case parser.IdentityExpr:
		if v.Presentation.Policy {
			return strings.ToUpper(e.Name), nil
		}
		return e.Name, nil
	case parser.CurrentDateTimeExpr:
		name := e.Kind.Name()
		if name == "" || e.HasPrecision && (e.Kind == parser.CurrentDate || e.Precision < 0) {
			return "", fmt.Errorf("stuntgres: invalid current datetime syntax")
		}
		if e.HasPrecision {
			name += "(" + strconv.FormatInt(int64(min(e.Precision, 6)), 10) + ")"
		}
		return name, nil
	case parser.LiteralExpr:
		return f.literalExprSQL(e)
	case parser.ParameterExpr:
		if e.Number <= 0 || e.Number > len(v.parts.RoutineInputs) {
			return "", fmt.Errorf("stuntgres: invalid frozen routine parameter")
		}
		if v.Presentation.RoutineDeclaration && e.Number <= len(v.Presentation.RoutineInputNames) {
			if name := v.Presentation.RoutineInputNames[e.Number-1]; name != "" {
				return v.Presentation.identifier(name), nil
			}
		}
		return "$" + strconv.Itoa(e.Number), nil
	case parser.ColumnExpr:
		if captured, whole := v.parts.Capture.Composites[path]; whole {
			if captured.Kind != analyze.CompositeWholeRow {
				return "", fmt.Errorf("stuntgres: invalid frozen scalar whole row")
			}
			return v.wholeRowSQL(catalogView, captured, true)
		}
		return v.columnSQL(ctx, catalogView, path)
	case parser.TypedLiteralExpr:
		return "", fmt.Errorf("stuntgres: missing analyzed typed view literal")
	case parser.TimeZoneExpr:
		value, err := f.child(e.Value)
		if err != nil {
			return "", err
		}
		if e.Local {
			return "((" + value + ") AT LOCAL)", nil
		}
		zone, err := f.child(e.Zone)
		if err != nil {
			return "", err
		}
		return "((" + value + ") AT TIME ZONE (" + zone + "))", nil
	case parser.CollateExpr:
		text, err := f.child(e.Child)
		if err != nil {
			return "", err
		}
		id, ok := v.parts.Capture.Collations[path]
		if !ok {
			return "", fmt.Errorf("stuntgres: missing analyzed view collation")
		}
		name := typedef.CollationSQLName(catalogView, id)
		if v.Presentation.Deparse {
			name = CollationDisplayName(catalogView, id, v.Presentation.Path)
		}
		return "(" + text + " COLLATE " + name + ")", nil
	case parser.CastExpr:
		return f.castExprSQL(e, parent)
	case parser.OperatorExpr:
		return f.operatorExprSQL(e, parent)
	case parser.LogicalExpr:
		return f.logicalExprSQL(e, parent)
	case parser.PredicateExpr:
		return f.predicateExprSQL(e, parent)
	case parser.XMLConstructExpr:
		captured, err := v.capturedXML(path, e)
		if err != nil {
			return "", err
		}
		texts := make([]string, 0, len(e.Named)+len(e.Args)+1)
		for _, operand := range e.Children() {
			text, err := f.child(operand)
			if err != nil {
				return "", err
			}
			texts = append(texts, text)
		}
		return xmlConstructRecipe(e, texts, captured)
	case parser.XMLDocumentPredicateExpr:
		text, err := f.child(e.Child)
		if err != nil {
			return "", err
		}
		suffix := " IS DOCUMENT)"
		if e.Negated {
			suffix = " IS NOT DOCUMENT)"
		}
		return "(" + text + suffix, nil
	case parser.XMLParseExpr:
		text, err := f.child(e.Child)
		if err != nil {
			return "", err
		}
		mode := "CONTENT"
		if e.Document {
			mode = "DOCUMENT"
		}
		suffix := ")"
		if e.Whitespace != "" {
			suffix = " " + strings.ToUpper(e.Whitespace) + " WHITESPACE)"
		}
		return "XMLPARSE(" + mode + " " + text + suffix, nil
	case parser.XMLSerializeExpr:
		return f.xmlSerializeExprSQL(e)
	case parser.JSONPredicateExpr:
		text, err := f.child(e.Child)
		if err != nil {
			return "", err
		}
		return jsonPredicateRecipe(text, string(e.Kind), e.Unique, e.Not), nil
	case parser.SQLJSONQueryExpr:
		return f.sqlJSONQueryExprSQL(e)
	case parser.SQLJSONExpr:
		return f.sqlJSONExprSQL(e)
	case parser.AggregateExpr:
		return f.aggregateExprSQL(e)
	case parser.ConditionalExpr:
		text, err := f.args(e.Args)
		return e.Kind.String() + "(" + text + ")", err
	case parser.CaseExpr:
		return f.caseExprSQL(e)
	case parser.FunctionExpr:
		return f.functionExprSQL(e)
	case parser.CallExpr:
		text, err := f.args(e.Args)
		return catalog.ObjectNameText(e.Name) + "(" + text + ")", err
	case parser.ArrayExpr:
		text, err := f.args(e.Elements)
		return "ARRAY[" + text + "]", err
	case parser.SubscriptExpr:
		return f.subscriptExprSQL(e)
	case parser.RegclassExpr:
		text, err := f.child(e.Child)
		return "CAST(" + text + " AS regclass)", err
	}
	return "", fmt.Errorf("stuntgres: unsupported view deparser expression %T", raw)
}

// castExprSQL is the parser.CastExpr case of QueryRenderer.ExpressionSQLAt.
func (f *expressionSQLFrame) castExprSQL(e parser.CastExpr, parent DeparseParent) (string, error) {
	literalPath := f.path
	literalPath.Node = *f.ordinal
	text, err := f.operand(e.Child, DeparseParent{orderedSetDirect: parent.orderedSetDirect})
	if err != nil {
		return "", err
	}
	if marker, target := f.v.capturedUnknownLiteralCast(f.path); marker != nil {
		if marker.CastTarget(e) != target || f.v.parts.Capture.CastUsages[f.path] != target.Usage() {
			return "", fmt.Errorf("stuntgres: mismatched frozen unknown cast source")
		}
		return text, nil
	}
	if rawLiteral, ok := e.Child.(parser.LiteralExpr); ok && (rawLiteral.Value.Kind == parser.NullValue || rawLiteral.Value.Kind == parser.StringValue) {
		if literal, ok := f.v.parts.Capture.Literals[literalPath]; ok && literal.UnknownInput != nil && literal.UnknownInput.MatchesCast(e) {
			if err := literal.UnknownInput.Validate(literal.Usage, literal.Value); err != nil {
				return "", err
			}
			return text, nil
		}
		if literal, ok := f.v.parts.Capture.Literals[literalPath]; ok && sqltype.IsSnapshot(literal.ResultUsage().Type.ID()) {
			return text, nil
		}
		if literal, ok := f.v.parts.Capture.Literals[literalPath]; ok &&
			(sqltype.IsOperatorAlias(literal.ResultUsage().Type.ID()) ||
				sqltype.IsRegTS(literal.ResultUsage().Type.ID()) ||
				sqltype.IsTransactionIdentifier(literal.ResultUsage().Type.ID()) ||
				literal.ResultUsage().Type.ID() == sqltype.Oid ||
				literal.ResultUsage().Type.ID() == sqltype.Name ||
				literal.ResultUsage().Type.ID() == sqltype.Money ||
				(literal.ResultUsage().Type.ID() == sqltype.Regtype || sqltype.IsRegObjectAlias(literal.ResultUsage().Type.ID())) &&
					rawLiteral.Value.Kind == parser.StringValue) {
			// Operator and text-search aliases own their NULL/string casts.
			// REGTYPE and collation/namespace aliases need the source cast for NULL.
			return text, nil
		}
	}
	usage, ok := f.v.parts.Capture.CastUsages[f.path]
	if !ok {
		return "", fmt.Errorf("stuntgres: missing analyzed view cast usage")
	}
	if usage.Type != nil && usage.Type.ID() != sqltype.Unknown && expr.TransparentUnknownTarget(usage.Type) {
		next := f.path
		next.Node++
		if incoming, ok := f.v.parts.Capture.CastUsages[next]; ok &&
			expr.TransparentUnknownTarget(incoming.Type) &&
			f.v.validCapturedCastUsage(f.catalogView, f.path, usage) {
			return text, nil
		}
	}
	if usage.Type != nil && usage.Type.ID() == sqltype.Unknown {
		declaration, err := regobj.UnknownInputDeclaration(f.catalogView, nil, usage)
		if err != nil {
			return "", err
		}
		return "CAST(" + text + " AS " + declaration + ")", nil
	}
	if f.v.Presentation.Deparse {
		switch e.Child.(type) {
		case parser.LiteralExpr, parser.TypedLiteralExpr:
			if literal, captured := f.v.parts.Capture.Literals[literalPath]; captured && literal.ResultUsage() == usage && !pgLiteralSimple(literal, text) {
				// The captured constant already owns this exact annotation.
				// Keep outer casts and conversions to different usages.
				return text, nil
			}
		}
	}
	if !f.v.Presentation.Deparse &&
		(usage.Type.BaseType().ID() == sqltype.Path ||
			usage.Type.BaseType().ID() == sqltype.Point ||
			usage.Type.BaseType().ID() == sqltype.Line ||
			usage.Type.BaseType().ID() == sqltype.Lseg ||
			usage.Type.BaseType().ID() == sqltype.Polygon ||
			usage.Type.BaseType().ID() == sqltype.Box ||
			usage.Type.BaseType().ID() == sqltype.Circle) {
		switch e.Child.(type) {
		case parser.LiteralExpr, parser.TypedLiteralExpr:
			if literal, captured := f.v.parts.Capture.Literals[literalPath]; captured && literal.ResultUsage() == usage {
				// Captured geometric literals already own this leaf's annotation,
				// including a domain's own cast. Preserve all outer casts,
				// conversions and different domain/typmod usages.
				return text, nil
			}
		}
	}
	if !f.v.Presentation.Deparse &&
		!usage.Type.IsDomain() &&
		(usage.Type.IsArray() ||
			usage.Type.IsEnum() ||
			usage.Type.IsComposite() ||
			usage.Type.IsCube() ||
			usage.Type.IsHstore() ||
			usage.Type.IsLtree() ||
			usage.Type.IsLquery() ||
			usage.Type.IsLtxtquery() ||
			usage.Type.IsISN() ||
			usage.Type.ID() == sqltype.Macaddr ||
			usage.Type.ID() == sqltype.Macaddr8 ||
			usage.Type.ID() == sqltype.JSON ||
			usage.Type.ID() == sqltype.JSONB ||
			usage.Type.ID() == sqltype.JSONPath ||
			usage.Type.ID() == sqltype.PgLSN ||
			sqltype.IsFTS(usage.Type.ID())) {
		switch e.Child.(type) {
		case parser.LiteralExpr, parser.TypedLiteralExpr:
			if literal, captured := f.v.parts.Capture.Literals[literalPath]; captured && literal.ResultUsage() == usage {
				// These captured typed datums already own their exact leaf cast.
				// Elide only this exact leaf annotation, not outer casts,
				// domain checks, typmod changes or actual conversions.
				return text, nil
			}
		}
	}
	if parent.orderedSetDirect && (usage.Type.IsArray() || usage.Type.IsEnum()) {
		if literal, captured := f.v.parts.Capture.Literals[literalPath]; captured && literal.ResultUsage() == usage {
			// Like retained registry-array constants, this captured datum
			// already renders its exact owning typed annotation. Elide only
			// that duplicated leaf annotation; outer casts, conversions and
			// domain annotations remain in the original cast chain.
			return text, nil
		}
	}
	if !f.v.Presentation.Deparse &&
		(usage.Type.IsArray() || usage.Type.IsDomain()) &&
		(usage.Type.ContainsRegclass() || usage.Type.ContainsRegrole() || usage.Type.ContainsRegObject()) {
		if literal, captured := f.v.parts.Capture.Literals[literalPath]; captured && literal.ResultUsage() == usage {
			// The captured datum already supplies its exact owning typed cast.
			// Rewrapping it would add another source cast on every replay.
			return text, nil
		}
	}
	if usage.Type.ContainsACLItem() {
		if literal, captured := f.v.parts.Capture.Literals[literalPath]; captured && literal.ResultUsage() == usage &&
			(f.v.Presentation.Deparse || !literal.Value.IsNull() || usage.Type.IsArray() || usage.Type.IsDomain() || usage.Type.IsComposite()) {
			// Public typed constants already own their annotation, including
			// NULL. Replay scalar NULL is untyped and retains its source cast.
			return text, nil
		}
	}
	if f.v.Presentation.Deparse {
		r := Deparser{Catalog: f.catalogView, Path: f.v.Presentation.Path, Pretty: f.v.Presentation.Pretty, Output: f.v.Presentation.Output}
		_, simpleColumn := e.Child.(parser.ColumnExpr)
		literal, capturedLiteral := f.v.parts.Capture.Literals[literalPath]
		simpleLiteral := capturedLiteral && pgLiteralSimple(literal, text)
		_, castChild := e.Child.(parser.CastExpr)
		nestedCast := castChild || capturedLiteral && !simpleLiteral
		simpleSleepCall := false
		if call, ok := e.Child.(parser.FunctionExpr); ok {
			name := call.Name.Parts[len(call.Name.Parts)-1].Text
			simpleSleepCall = name == "pg_sleep" ||
				name == "pg_sleep_for" ||
				name == "pg_sleep_until" ||
				parser.ArrayTransformFunctionName(name) ||
				parser.ArraySearchFunctionName(name) ||
				parser.ArrayInspectFunctionName(name)
		}
		return r.cast(text, usage, simpleColumn || simpleLiteral || simpleSleepCall || f.v.Presentation.Pretty && parent.functionArgument && nestedCast)
	}
	declaration, err := regobj.TypeDeclaration(f.catalogView, usage)
	if err != nil {
		return "", err
	}
	if _, constructor := e.Child.(parser.ArrayExpr); constructor {
		return text + "::" + declaration, nil
	}
	return "CAST(" + text + " AS " + declaration + ")", nil
}

// operatorExprSQL is the parser.OperatorExpr case of QueryRenderer.ExpressionSQLAt.
func (f *expressionSQLFrame) operatorExprSQL(e parser.OperatorExpr, parent DeparseParent) (string, error) {
	scalarDistance := false
	if ref, selected := f.v.parts.Capture.OperatorRefs[f.path]; selected {
		d, ok := f.catalogView.Operator(ref.Address)
		if !ok {
			return "", fmt.Errorf("stuntgres: missing frozen selected operator")
		}
		ns := f.catalogView.Get(d.Namespace()).Name()
		e.Name = parser.ObjectName{Parts: []parser.Identifier{{Text: ns}, {Text: d.Name()}}}
		if d.Function != 0 {
			procedure, ok := f.catalogView.Procedure(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: d.Function})
			scalarDistance = ok && extension.StockBtreeGiST.SupportsDistanceRoutine(procedure)
		}
	}
	spelling := e.Name.Parts[len(e.Name.Parts)-1].Text
	op := spelling
	if len(e.Name.Parts) == 2 {
		op = "OPERATOR(" + catalog.QuoteIdentifier(e.Name.Parts[0].Text) + "." + op + ")"
	} else if op == "^@" {
		op = "OPERATOR(pg_catalog.^@)"
	} else if e.SQLSimilar && !f.v.Presentation.Deparse {
		op = "SIMILAR TO"
		if spelling == "!~" {
			op = "NOT SIMILAR TO"
		}
	}
	precedence := 4
	if e.SQLSimilar || pgOperatorPriority(spelling) != 0 || len(e.Args) == 1 {
		precedence = 5
	}
	leftParent := DeparseParent{Precedence: precedence, Operator: spelling}
	if precedence == 4 {
		// Comparisons are nonassociative; predicate-valued operands retain
		// their grouping rather than becoming an unsupported comparison chain.
		leftParent = DeparseParent{Precedence: 5}
	}
	if len(e.Name.Parts) == 2 {
		// OPERATOR(schema.op) has generic SQL precedence, even for a
		// familiar arithmetic spelling. Keep operand groups conservatively.
		leftParent = DeparseParent{Precedence: 5}
	}
	leftParent.unary = len(e.Args) == 1
	// The parser retains row comparisons with scalar subqueries as an
	// operator over a tuple and a subquery, not as SubqueryExpr.Left.
	// PostgreSQL displays that test tuple without ROW and retains the
	// enclosing sublink parentheses even in reduced-parenthesis mode.
	rowSublink := false
	if f.v.Presentation.Rule && len(e.Args) == 2 {
		_, row := e.Args[0].(parser.RowExpr)
		query, subquery := e.Args[1].(parser.SubqueryExpr)
		rowSublink = row && subquery && (query.Kind == parser.SubqueryScalar || query.Kind == parser.SubqueryRow)
	}
	operatorOperand := func(index int, parent DeparseParent) (string, error) {
		if rowSublink && index == 0 {
			row := e.Args[0].(parser.RowExpr)
			row.Explicit = false
			return f.operand(row, parent)
		}
		if scalarDistance || analyze.ArrayMembershipName(spelling) || spelling == "||" {
			return f.selectedOperand(index, e.Args[index], parent)
		}
		return f.operand(e.Args[index], parent)
	}
	left, err := operatorOperand(0, leftParent)
	if err != nil {
		return "", err
	}
	if len(e.Args) == 1 {
		text := op + " " + left
		if !f.v.Presentation.Pretty || OperatorGrouped(spelling, false, parent) {
			text = "(" + text + ")"
		}
		return text, nil
	}
	rightParent := leftParent
	rightParent.Right = true
	right, err := operatorOperand(1, rightParent)
	if err != nil {
		return "", err
	}
	text := left + " " + op + " " + right
	grouped := rowSublink || !f.v.Presentation.Pretty || parent.Precedence > precedence
	if f.v.Presentation.Pretty && precedence == 5 {
		grouped = OperatorGrouped(spelling, true, parent)
	}
	if f.v.Presentation.Pretty && len(e.Name.Parts) == 2 && parent.Precedence != 0 {
		grouped = true
	}
	if grouped {
		text = "(" + text + ")"
	}
	return text, nil
}

// logicalExprSQL is the parser.LogicalExpr case of QueryRenderer.ExpressionSQLAt.
func (f *expressionSQLFrame) logicalExprSQL(e parser.LogicalExpr, parent DeparseParent) (string, error) {
	op, precedence := "AND", 2
	if e.Op == parser.LogicalOr {
		op, precedence = "OR", 1
	} else if e.Op == parser.LogicalNot {
		op, precedence = "NOT", 3
	}
	left, err := f.operand(e.Left, DeparseParent{Precedence: precedence, Operator: op})
	if err != nil {
		return "", err
	}
	text := op + " " + left
	if e.Op != parser.LogicalNot {
		right, err := f.operand(e.Right, DeparseParent{Precedence: precedence, Operator: op, Right: true})
		if err != nil {
			return "", err
		}
		text = left + " " + op + " " + right
	}
	if !f.v.Presentation.Pretty || parent.Precedence > precedence || e.Op == parser.LogicalNot && parent.Operator == "NOT" {
		text = "(" + text + ")"
	}
	return text, nil
}

// predicateExprSQL is the parser.PredicateExpr case of QueryRenderer.ExpressionSQLAt.
func (f *expressionSQLFrame) predicateExprSQL(e parser.PredicateExpr, parent DeparseParent) (string, error) {
	// DISTINCT from a bare NULL lowers to NullTestExpr. Capture retains
	// only its non-NULL operand, so the syntax-owned NULL consumes no
	// bound occurrence ordinal (including the NULL-on-left spelling).
	nullOperand := func(raw parser.Expr) bool {
		literal, ok := raw.(parser.LiteralExpr)
		return ok && literal.Value.Kind == parser.NullValue
	}
	distinctNull := (e.Kind == parser.IsDistinct || e.Kind == parser.IsNotDistinct) && (nullOperand(e.Left) || nullOperand(e.Right))
	left := "NULL"
	var err error
	if !distinctNull || !nullOperand(e.Left) {
		left, err = f.operand(e.Left, DeparseParent{Precedence: 5})
		if err != nil {
			return "", err
		}
	}
	operators := []string{
		"IS NULL",
		"IS NOT NULL",
		"IS TRUE",
		"IS NOT TRUE",
		"IS FALSE",
		"IS NOT FALSE",
		"IS UNKNOWN",
		"IS NOT UNKNOWN",
		"IS DISTINCT FROM",
		"IS NOT DISTINCT FROM",
	}
	text := left + " " + operators[e.Kind]
	if e.Right != nil {
		right := "NULL"
		if !distinctNull || !nullOperand(e.Right) {
			right, err = f.operand(e.Right, DeparseParent{Precedence: 5})
			if err != nil {
				return "", err
			}
		}
		text += " " + right
	}
	if !f.v.Presentation.Pretty || parent.Precedence > 4 {
		text = "(" + text + ")"
	}
	return text, nil
}

// aggregateExprSQL is the parser.AggregateExpr case of QueryRenderer.ExpressionSQLAt.
func (f *expressionSQLFrame) aggregateExprSQL(e parser.AggregateExpr) (string, error) {
	name := e.Name
	// Ordinary aggregate/window calls name routines; SQL/JSON aggregate
	// forms are grammar syntax, not identifiers. Replay keeps its existing
	// unqualified-call spelling independently of display settings.
	if f.v.Presentation.Deparse && e.JSON == nil {
		name = f.v.Presentation.identifier(e.Name)
	}
	if e.Schema != nil {
		name = catalog.QuoteIdentifier(e.Schema.Text) + "." + catalog.QuoteIdentifier(e.Name)
	}
	if e.StoredProviderRoutine {
		procedure, err := f.v.ProviderRecipeProcedure(f.catalogView, f.path, e)
		if err != nil {
			return "", err
		}
		// SQL/JSON constructors retain their grammar independently of the
		// checked implementation's mutable name. Ordinary aggregate calls
		// still follow the current qualified callable name.
		if e.JSON == nil &&
			(procedure.Builtin == nil ||
				procedure.Name() != procedure.Builtin.Identity.Name ||
				procedure.Namespace() != (ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PGCatalogNamespaceOID}) ||
				e.Name != e.StoredProviderSymbol ||
				e.Schema != nil && e.Schema.Text != "pg_catalog") {
			name, err = f.v.providerProcedureName(f.catalogView, procedure)
			if err != nil {
				return "", err
			}
		}
	} else if e.StoredAggregate {
		var err error
		name, err = f.v.aggregateRecipeName(f.catalogView, f.path, e)
		if err != nil {
			return "", err
		}
	}
	if e.JSON != nil && f.v.Presentation.Deparse {
		switch e.Name {
		case "json_arrayagg":
			name = "JSON_ARRAYAGG"
		case "json_objectagg":
			name = "JSON_OBJECTAGG"
		}
	}
	var text string
	var err error
	if e.Star {
		text = "*"
	} else {
		if e.Name == "json_objectagg" && e.JSON != nil {
			key, keyErr := f.operand(e.Args[0], DeparseParent{functionArgument: true})
			if keyErr != nil {
				return "", keyErr
			}
			value, valueErr := f.operand(e.Args[1], DeparseParent{functionArgument: true})
			if valueErr != nil {
				return "", valueErr
			}
			if f.v.Presentation.Deparse {
				text = key + " : " + value
			} else {
				text = "(" + key + ") VALUE " + value
			}
		} else if e.Within {
			for i, arg := range e.Args {
				part, failure := f.operand(arg, DeparseParent{functionArgument: true, orderedSetDirect: true})
				if failure != nil {
					return "", failure
				}
				if i > 0 {
					text += ", "
				}
				text += part
			}
		} else {
			text, err = f.args(e.Args)
		}
		if err != nil {
			return "", err
		}
		if e.Distinct {
			text = "DISTINCT " + text
		}
	}
	if e.JSON != nil {
		text += functions.JSONFormatSQL(e.JSON.Input)
	}
	if len(e.Order) > 0 {
		if e.Within {
			text += ") WITHIN GROUP ("
		}
		text += " ORDER BY "
		for i, key := range e.Order {
			if i > 0 {
				text += ", "
			}
			part, err := f.child(key.Expr)
			if err != nil {
				return "", err
			}
			text += part
			if key.Desc {
				text += " DESC"
			} else if e.JSON == nil || !f.v.Presentation.Deparse {
				text += " ASC"
			}
			if key.Nulls == parser.NullsFirst {
				text += " NULLS FIRST"
			} else if key.Nulls == parser.NullsLast {
				text += " NULLS LAST"
			}
		}
	}
	if e.JSON != nil {
		emitNullPolicy := e.JSON.NullPos.Character > 0
		if f.v.Presentation.Deparse {
			emitNullPolicy = e.Name == "json_arrayagg" && !e.JSON.Absent || e.Name == "json_objectagg" && e.JSON.Absent
		}
		if emitNullPolicy {
			if e.JSON.Absent {
				text += " ABSENT ON NULL"
			} else {
				text += " NULL ON NULL"
			}
		}
		if e.JSON.UniquePos.Character > 0 && (!f.v.Presentation.Deparse || e.JSON.Unique) {
			if e.JSON.Unique {
				text += " WITH UNIQUE KEYS"
			} else {
				text += " WITHOUT UNIQUE KEYS"
			}
		}
		if e.JSON.Returning != nil {
			usage, ok := f.v.parts.Capture.CastUsages[f.path]
			if !ok {
				return "", fmt.Errorf("stuntgres: missing SQL/JSON returning usage")
			}
			var declaration string
			if f.v.Presentation.Deparse {
				r := Deparser{Catalog: f.catalogView, Path: f.v.Presentation.Path, Pretty: f.v.Presentation.Pretty, Output: f.v.Presentation.Output}
				declaration, err = r.typeSQL(usage)
			} else {
				declaration, err = regobj.TypeDeclaration(f.catalogView, usage)
			}
			if err != nil {
				return "", err
			}
			text += " RETURNING " + declaration
			if !f.v.Presentation.Deparse {
				text += functions.JSONFormatSQL(e.JSON.Output)
			}
		}
	}
	text = name + "(" + text + ")"
	if e.Filter != nil {
		filter, err := f.child(e.Filter)
		if err != nil {
			return "", err
		}
		text += " FILTER (WHERE " + filter + ")"
	}
	if e.Window != nil {
		spec, err := windowSpecSQL(*e.Window, f.child, f.v.Presentation)
		if err != nil {
			return "", err
		}
		if e.Window.Bare {
			text += " OVER " + spec
		} else {
			text += " OVER (" + spec + ")"
		}
	}
	return text, nil
}

// expressionSQLFrame is one ExpressionSQLAt occurrence: the renderer, catalog, path and node ordinal its operands are rendered with.
type expressionSQLFrame struct {
	v                       *QueryRenderer
	ctx                     context.Context
	catalogView             catalog.Read
	path                    analyze.ViewLiteralPath
	ordinal                 *int
	currentOrderedSetDirect bool
}

func (f *expressionSQLFrame) operand(expr parser.Expr, parent DeparseParent) (string, error) {
	parent.orderedSetDirect = parent.orderedSetDirect || f.currentOrderedSetDirect
	childPath := f.path
	childPath.Argument = 0
	return f.v.ExpressionSQLAt(f.ctx, f.catalogView, expr, childPath, f.ordinal, parent)
}

func (f *expressionSQLFrame) child(expr parser.Expr) (string, error) {
	return f.operand(expr, DeparseParent{})
}

func (f *expressionSQLFrame) args(expressions []parser.Expr) (string, error) {
	parts := make([]string, 0, len(expressions))
	for _, expr := range expressions {
		text, err := f.operand(expr, DeparseParent{functionArgument: true})
		if err != nil {
			return "", err
		}
		if text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, ", "), nil
}

func (f *expressionSQLFrame) selectedOperand(index int, expr parser.Expr, parent DeparseParent) (string, error) {
	return f.selectedOperandAs(index, expr, parent, sqltype.Usage{})
}

func (f *expressionSQLFrame) selectedOperandAs(index int, expr parser.Expr, parent DeparseParent, exact sqltype.Usage) (string, error) {
	argumentPath := f.path
	argumentPath.Argument = 0
	argumentPath.Node = *f.ordinal
	text, err := f.operand(expr, parent)
	if err != nil {
		return "", err
	}
	key := f.path
	key.Argument = index + 1
	usage, captured := f.v.parts.Capture.CastUsages[key]
	if !captured {
		if exact.Type == nil {
			return text, nil
		}
		if literal, ok := expr.(parser.LiteralExpr); ok && literal.Value.Kind == parser.BooleanValue && exact.Type.ID() == sqltype.Bool {
			return text, nil
		}
		usage = exact
	}
	if _, explicitCast := expr.(parser.CastExpr); explicitCast && (!f.v.Presentation.Deparse || exact.Type != nil) {
		// Replayed selected arguments already carry this formal annotation.
		// Preserve different usages and conversions, but do not nest the same
		// transport cast on every Dump/Restore cycle.
		if written, captured := f.v.parts.Capture.CastUsages[argumentPath]; captured && written == usage {
			return text, nil
		}
	}
	if f.v.Presentation.Deparse && exact.Type == nil {
		if literal, captured := f.v.parts.Capture.Literals[argumentPath]; captured && literal.ResultUsage() == usage {
			return text, nil // Canonical literal text already carries this type.
		}
		r := Deparser{Catalog: f.catalogView, Path: f.v.Presentation.Path, Pretty: f.v.Presentation.Pretty, Output: f.v.Presentation.Output}
		simple := false
		switch expr.(type) {
		case parser.ColumnExpr, parser.LiteralExpr, parser.TypedLiteralExpr:
			simple = true
		case parser.CastExpr:
			simple = f.v.Presentation.Pretty && parent.functionArgument
		case parser.FunctionExpr:
			call := expr.(parser.FunctionExpr)
			simple = len(call.Name.Parts) != 0 &&
				(parser.ArrayTransformFunctionName(call.Name.Parts[len(call.Name.Parts)-1].Text) ||
					parser.ArraySearchFunctionName(call.Name.Parts[len(call.Name.Parts)-1].Text) ||
					parser.ArrayInspectFunctionName(call.Name.Parts[len(call.Name.Parts)-1].Text))
		}
		return r.cast(text, usage, simple)
	}
	declaration, err := regobj.TypeDeclaration(f.catalogView, usage)
	if err != nil {
		return "", err
	}
	return "CAST(" + text + " AS " + declaration + ")", nil
}
