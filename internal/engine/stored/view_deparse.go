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

func (v *View) SelectSQL(ctx context.Context, catalog catalog.Read, presentation Presentation) (string, error) {
	renderer := NewQueryRenderer(v)
	renderer.Presentation = presentation
	return renderer.SelectQuerySQL(ctx, catalog, v.parts.Syntax, v.parts.Queries[v.parts.Syntax])
}

// SelectDumpSQL renders the view declaration's replay query. Materialized
// view presentation still uses Deparse for source names and formatting.
func (v *View) SelectDumpSQL(ctx context.Context, view catalog.Read, presentation Presentation) (string, error) {
	renderer := NewQueryRenderer(v)
	renderer.Presentation = presentation
	renderer.dumpView = true
	return renderer.SelectQuerySQL(ctx, view, v.parts.Syntax, v.parts.Queries[v.parts.Syntax])
}

// ViewDefinitionSQL renders relation's stored query as pg_get_viewdef does:
// with the relation's current column names and current source names.
func ViewDefinitionSQL(ctx context.Context, view catalog.Read, relation *catalog.Relation, presentation Presentation) (string, error) {
	definition := ViewOf(relation)
	presentation.Columns = relation.Columns
	renderer := NewQueryRenderer(definition)
	renderer.Presentation = presentation
	renderer.CurrentNames = true
	return renderer.SelectQuerySQL(ctx, view, definition.parts.Syntax, definition.parts.Queries[definition.parts.Syntax])
}

func (renderer *QueryRenderer) SelectQuerySQL(ctx context.Context, view catalog.Read, s *parser.Select, project *plan.ProjectNode) (string, error) {
	var columns []catalog.Column
	if s == renderer.View.parts.Syntax {
		columns = renderer.Presentation.Columns
	}
	return renderer.selectQueryColumnsSQL(ctx, view, s, project, columns, false)
}

func (renderer *QueryRenderer) selectQueryBodyColumnsSQL(
	ctx context.Context,
	catalogView catalog.Read,
	s *parser.Select,
	project *plan.ProjectNode,
	columns []catalog.Column,
	setOperand bool,
) (string, error) {
	if project == nil {
		return "", fmt.Errorf("stuntgres: missing frozen query frame")
	}
	previous, previousFrame, previousSimple, previousNamespace := renderer.query, renderer.Frame, renderer.simple, renderer.namespace
	previousSimpleQualifier := renderer.simpleQualifier
	renderer.query, renderer.Frame = &plan.Query{Root: project}, project.Frame
	renderer.namespace = len(renderer.parts.Capture.Namespaces)
	if frame, ok := renderer.renderFrames[project.Frame]; ok {
		renderer.namespace = frame.namespace
	}
	renderer.depth++
	defer func() {
		renderer.query, renderer.Frame, renderer.simple, renderer.namespace = previous, previousFrame, previousSimple, previousNamespace
		renderer.simpleQualifier = previousSimpleQualifier
		renderer.depth--
	}()
	presentation := renderer.Presentation
	presentation.Columns = columns
	simpleFrom := s.From
	if alias, ok := simpleFrom.(*parser.AliasReference); ok &&
		presentation.Deparse &&
		!setOperand &&
		(!presentation.Rule || renderer.RewriteInquiry && renderer.RewriteRelation == nil && renderer.depth == 1) {
		// A sole table still needs no column qualification when it has an
		// explicit alias. Portable replay keeps its positional bridge.
		simpleFrom = alias.Input
	}
	_, renderer.simple = simpleFrom.(*parser.TableReference)
	renderer.simple = renderer.simple &&
		(!presentation.Rule || renderer.RewriteInquiry && renderer.RewriteRelation == nil && renderer.depth == 1) &&
		!presentation.RoutineDeclaration &&
		(presentation.Deparse || renderer.CurrentNames) &&
		!renderer.renderFrames[project.Frame].correlated
	if table, ok := simpleFrom.(*parser.TableReference); ok && ViewCTETable(analyze.ViewFromRoot(project), table) != nil {
		renderer.simple = false
	}
	v := renderer
	if s.Set != nil {
		set := QuerySetNode(analyze.ViewFromRoot(project))
		if set == nil || set.Left == nil || set.Right == nil {
			return "", fmt.Errorf("stuntgres: missing frozen set query")
		}
		if columns == nil {
			columns = set.Schema()
		}
		if recursive, ok := analyze.ViewFromRoot(project).(*plan.RecursiveUnionNode); ok && (recursive.Search != nil || recursive.Cycle != nil) {
			// Symbolic clauses regenerate outputs and hidden parent carries.
			columns = columns[:recursive.Definition.UserWidth]
		}
		if presentation.Rule {
			// CTE output names belong to the CTE declaration, not either
			// operand's target entries.
			columns = nil
		}
		operandPresentation := renderer.Presentation
		if _, recursive := analyze.ViewFromRoot(project).(*plan.RecursiveUnionNode); presentation.Rule && recursive {
			renderer.Presentation.AnchorLabels = true
		}
		left, err := renderer.selectQueryColumnsSQL(ctx, catalogView, s.Set.Left, set.Left, columns, true)
		renderer.Presentation = operandPresentation
		if err != nil {
			return "", err
		}
		// The left arm inherits the set's visibility; the right arm does
		// not expose fallback labels, independently of enclosing boundaries.
		if presentation.Rule {
			renderer.Presentation.HideLabels = true
			renderer.Presentation.AnchorLabels = false
			if s.Set.Right.Set != nil {
				renderer.Presentation.Indent += 8
			}
		}
		right, err := renderer.selectQueryColumnsSQL(ctx, catalogView, s.Set.Right, set.Right, columns, true)
		renderer.Presentation = operandPresentation
		if err != nil {
			return "", err
		}
		// Preserve the exact binary tree, as well as any operand-local tail.
		// Undecorated leaves need no parentheses, matching ordinary view display.
		if viewSetOperandParentheses(s.Set.Left) {
			left = "(" + left + ")"
		}
		if viewSetOperandParentheses(s.Set.Right) {
			if presentation.Rule && s.Set.Right.Set != nil {
				right = "(" + presentation.line(8) + right + presentation.line(0) + ")"
			} else if presentation.Deparse && s.Set.Right.Set != nil {
				right = "(\n        " + strings.ReplaceAll(right, "\n", "\n        ") + "\n)"
			} else {
				right = "(" + right + ")"
			}
		}
		separator := " "
		if presentation.Deparse {
			separator = "\n"
			if presentation.Rule {
				separator = presentation.line(0)
			}
		}
		operator := strings.ToUpper(set.Operation)
		if set.All {
			operator += " ALL"
		}
		text := left + separator + operator + separator + right
		if presentation.Deparse && s.Set.Right.Set != nil {
			text = left + separator + operator + " " + right
		}
		// Set ORDER names refer to synthetic output slots. Emit ordinals so
		// current view column overrides and duplicate labels cannot change
		// their binding when this structural SQL is replayed.
		slots := make(map[int]string, len(set.Schema()))
		for i := range set.Schema() {
			slots[i] = strconv.Itoa(i + 1)
		}
		renderer.Slots[set] = slots
		return renderer.selectQueryTailSQL(ctx, catalogView, s, text, presentation, setOperand)
	}
	if s.Values != nil {
		values, ok := analyze.ViewFromRoot(project).(*plan.ValuesNode)
		if !ok {
			return "", fmt.Errorf("stuntgres: missing frozen VALUES query")
		}
		text, err := renderer.valuesSQL(ctx, catalogView, s.Values, values.ViewOrdinal)
		if err != nil {
			return "", err
		}
		if presentation.Rule {
			// A rule has no external result descriptor to force a VALUES
			// wrapper. CTE declaration names belong outside this body.
			return text, nil
		}
		labels := make([]string, len(v.query.Root.Schema()))
		renamed := false
		for i, column := range v.query.Root.Schema() {
			name := column.Name
			if len(presentation.Columns) > i {
				name = presentation.Columns[i].Name
			}
			labels[i] = catalog.QuoteIdentifier(name)
			renamed = renamed || name != fmt.Sprintf("column%d", i+1)
		}
		if presentation.Deparse && setOperand {
			targets := make([]string, len(labels))
			for i, column := range columns {
				targets[i] = "\"*VALUES*\"." + presentation.identifier(fmt.Sprintf("column%d", i+1))
				if column.Name != fmt.Sprintf("column%d", i+1) {
					targets[i] += " AS " + presentation.identifier(column.Name)
				}
			}
			return ViewTargetsSQL(targets, presentation, false) + "\n   FROM (" + text + ") \"*VALUES*\"", nil
		}
		if renamed {
			if presentation.Deparse {
				targets := make([]string, len(labels))
				for i, column := range v.query.Root.Schema() {
					name := column.Name
					if len(presentation.Columns) > i {
						name = presentation.Columns[i].Name
					}
					targets[i] = fmt.Sprintf("column%d AS %s", i+1, presentation.identifier(name))
				}
				return ViewTargetsSQL(targets, presentation, false) + "\n   FROM (" + text + ") AS __view_values", nil
			}
			text = "SELECT * FROM (" + text + ") AS __view_values(" + strings.Join(labels, ", ") + ")"
		}
		return text, nil
	}
	var from string
	var setSourceColumns []viewRenderColumn
	var sourceColumns []viewRenderColumn
	if s.From != nil {
		source, err := renderer.fromSQL(ctx, catalogView, s.From)
		if err != nil {
			return "", err
		}
		from = source.text
		sourceColumns = source.columns
		if setOperand && renderer.simple {
			root, ok := source.root.(*plan.SourceNode)
			if !ok {
				return "", fmt.Errorf("stuntgres: missing simple set-view source")
			}
			relation, ok := catalogView.Relation(root.Ref.Address)
			if !ok {
				return "", ids.ErrCatalogReplaced
			}
			// PostgreSQL qualifies simple source slots inside set operands.
			// Keep natural attribute labels separate from their displayed
			// qualification so unchanged labels still omit redundant AS.
			setSourceColumns = source.columns
			for _, column := range source.columns {
				source.slots[column.slot] = presentation.identifier(relation.Name()) + "." + presentation.identifier(column.name)
			}
		}
	}
	var targets []string
	for i, expr := range s.Targets {
		if _, star := expr.(parser.StarExpr); star {
			for _, column := range v.parts.Capture.Stars[analyze.ViewLiteralPath{Query: project.Frame, Clause: analyze.ViewTargetLiteral, Target: i}] {
				owner := v.parts.Frames[column.Frame]
				if owner == nil {
					return "", fmt.Errorf("stuntgres: missing frozen star frame")
				}
				text, err := renderer.SlotSQL(ctx, catalogView, analyze.ViewFromRoot(owner), column.Slot)
				if err != nil {
					return "", err
				}
				targets = append(targets, text)
			}
			continue
		}
		if expansion, ok := expr.(parser.FieldExpr); ok && expansion.Expansion {
			fields, err := renderer.compositeExpansionSQL(ctx, catalogView, expansion, analyze.ViewLiteralPath{Clause: analyze.ViewTargetLiteral, Target: i})
			if err != nil {
				return "", err
			}
			targets = append(targets, fields...)
			continue
		}
		text, err := renderer.ExpressionSQL(ctx, catalogView, expr, analyze.ViewLiteralPath{Clause: analyze.ViewTargetLiteral, Target: i})
		if err != nil {
			return "", err
		}
		targets = append(targets, text)
	}
	if presentation.Rule && presentation.AnchorLabels {
		var err error
		presentation.Columns, err = renderer.ruleAnchorColumns(s, project)
		if err != nil {
			return "", err
		}
	}
	for i := range targets {
		label := v.query.Root.Schema()[i].Name
		if len(presentation.Columns) > i {
			label = presentation.Columns[i].Name
		}
		natural := ""
		if presentation.Rule && presentation.HideLabels {
			natural = presentation.identifier("?column?")
		}
		if presentation.RoutineDeclaration && len(s.Targets) == len(targets) && i < len(project.Expressions) {
			// Routine bodies have no view result descriptor imposing labels.
			// Derive the natural label from the retained typed target instead.
			name, _ := analyze.ExpressionName(s.Targets[i], project.Expressions[i].ResultUsage(), project.Expressions[i])
			natural = presentation.identifier(name)
		}
		if presentation.Deparse && i < len(project.Expressions) {
			if column, ok := project.Expressions[i].(plan.ColumnExpr); ok && column.Scope == analyze.RulePseudoScope {
				address := column.Origin.Address
				address.SubID = 0
				relation, ok := catalogView.Relation(address)
				if !ok {
					return "", ids.ErrCatalogReplaced
				}
				name, err := (Deparser{Output: presentation.Output}).Attribute(relation, column.Origin.Address.SubID)
				if err != nil {
					return "", err
				}
				natural = name
			}
		}
		if renderer.simple {
			// Simple source slots carry current attribute names, not frozen
			// aliases; omit AS only when it does not change the result label.
			if setOperand {
				for _, column := range setSourceColumns {
					if targets[i] == renderer.Slots[analyze.ViewFromRoot(v.query.Root)][column.slot] {
						natural = presentation.identifier(column.name)
						break
					}
				}
			} else {
				for _, name := range renderer.Slots[analyze.ViewFromRoot(v.query.Root)] {
					if targets[i] == name {
						natural = name
						break
					}
				}
			}
		}
		if presentation.Deparse {
			for _, column := range sourceColumns {
				if column.slot >= 0 && targets[i] == renderer.Slots[analyze.ViewFromRoot(v.query.Root)][column.slot] {
					natural = presentation.identifier(column.name)
					break
				}
			}
		}
		if !presentation.Deparse || natural != presentation.identifier(label) {
			targets[i] += " AS " + presentation.identifier(label)
		}
	}
	if len(targets) == 0 {
		targets = append(targets, "(ROW()).*")
	}
	text := ViewTargetsSQL(targets, presentation, s.Distinct != nil)
	if s.Distinct != nil && len(s.Distinct.On) != 0 {
		keys := make([]string, len(s.Distinct.On))
		for i, raw := range s.Distinct.On {
			key, err := renderer.ExpressionSQL(ctx, catalogView, raw, analyze.ViewLiteralPath{Clause: analyze.ViewDistinctOnLiteral, Target: i})
			if err != nil {
				return "", err
			}
			keys[i] = key
		}
		text = strings.Replace(text, "SELECT DISTINCT ", "SELECT DISTINCT ON ("+strings.Join(keys, ", ")+") ", 1)
	}
	clause := " "
	if presentation.Deparse {
		clause = presentation.line(2)
	}
	if s.From != nil {
		if presentation.Deparse {
			text += presentation.line(3) + "FROM " + from
		} else {
			text += " FROM " + from
		}
	}
	if s.Where != nil {
		part, err := renderer.ExpressionSQL(ctx, catalogView, s.Where, analyze.ViewLiteralPath{Clause: analyze.ViewWhereLiteral})
		if err != nil {
			return "", err
		}
		text += clause + "WHERE " + part
	}
	if s.GroupBy != nil {
		leaf := 0
		var render func([]parser.GroupItem) (string, error)
		render = func(items []parser.GroupItem) (string, error) {
			parts := make([]string, len(items))
			for i, item := range items {
				if err := ctx.Err(); err != nil {
					return "", err
				}
				if item.Kind == parser.GroupExpression {
					text, err := renderer.ExpressionSQL(ctx, catalogView, item.Expr, analyze.ViewLiteralPath{Clause: analyze.ViewGroupLiteral, Target: leaf})
					if err != nil {
						return "", err
					}
					leaf++
					parts[i] = text
					continue
				}
				text, err := render(item.Items)
				if err != nil {
					return "", err
				}
				switch item.Kind {
				case parser.GroupEmpty:
					parts[i] = "()"
				case parser.GroupList:
					parts[i] = "(" + text + ")"
				case parser.GroupSets:
					parts[i] = "GROUPING SETS (" + text + ")"
				case parser.GroupRollup:
					parts[i] = "ROLLUP(" + text + ")"
				case parser.GroupCube:
					parts[i] = "CUBE(" + text + ")"
				default:
					return "", fmt.Errorf("stuntgres: invalid stored grouping item")
				}
			}
			return strings.Join(parts, ", "), nil
		}
		keys, err := render(s.GroupBy.Items)
		if err != nil {
			return "", err
		}
		modifier := ""
		if s.GroupBy.Distinct {
			modifier = "DISTINCT "
		} else if s.GroupBy.All {
			modifier = "ALL "
		}
		text += clause + "GROUP BY " + modifier + keys
	}
	if s.Having != nil {
		part, err := renderer.ExpressionSQL(ctx, catalogView, s.Having, analyze.ViewLiteralPath{Clause: analyze.ViewHavingLiteral})
		if err != nil {
			return "", err
		}
		text += clause + "HAVING " + part
	}
	if len(s.Windows) > 0 {
		definitions := make([]string, len(s.Windows))
		for i, definition := range s.Windows {
			path := analyze.ViewLiteralPath{Query: renderer.Frame, Clause: analyze.ViewWindowLiteral, Target: i}
			ordinal := 0
			part, err := windowSpecSQL(definition.Spec, func(expr parser.Expr) (string, error) {
				return renderer.ExpressionSQLAt(ctx, catalogView, expr, path, &ordinal, DeparseParent{})
			}, presentation)
			if err != nil {
				return "", err
			}
			name := catalog.QuoteIdentifier(definition.Name.Text)
			if presentation.Rule {
				name = presentation.identifier(definition.Name.Text)
			}
			definitions[i] = name + " AS (" + part + ")"
		}
		text += clause + "WINDOW " + strings.Join(definitions, ", ")
	}
	return renderer.selectQueryTailSQL(ctx, catalogView, s, text, presentation, setOperand)
}

func viewSetOperandParentheses(s *parser.Select) bool {
	return s.Set != nil || s.Order != nil || s.Bounds != nil || len(s.Locking) != 0 ||
		s.Values != nil && (s.Values.Order != nil || s.Values.Bounds != nil)
}

func (renderer *QueryRenderer) selectQueryTailSQL(
	ctx context.Context,
	catalog catalog.Read,
	s *parser.Select,
	text string,
	presentation Presentation,
	setOperand bool,
) (string, error) {
	clause := " "
	if presentation.Deparse {
		clause = presentation.line(2)
	}
	if s.Order != nil {
		keys := make([]string, len(s.Order.Keys))
		for i, key := range s.Order.Keys {
			path := analyze.ViewLiteralPath{Clause: analyze.ViewOrderLiteral, Target: i}
			var name string
			var err error
			if ordinal, ok := key.Expr.(parser.LiteralExpr); presentation.Deparse && s.Set == nil && ok && ordinal.Value.Kind == parser.IntegerValue {
				// Stored output references are frozen as ordinals. Public query
				// display uses the selected target expression; replay keeps its
				// positional reference independently of labels.
				name, err = renderer.selectOutputSQL(ctx, catalog, int(ordinal.Value.Integer)-1)
			} else {
				name, err = renderer.ExpressionSQL(ctx, catalog, key.Expr, path)
			}
			if err != nil {
				return "", err
			}
			if key.Desc {
				name += " DESC"
			}
			switch key.Nulls {
			case parser.NullsFirst:
				name += " NULLS FIRST"
			case parser.NullsLast:
				name += " NULLS LAST"
			}
			keys[i] = name
		}
		text += clause + "ORDER BY " + strings.Join(keys, ", ")
	}
	if s.Bounds != nil {
		boundClause := clause
		if presentation.Deparse && (presentation.Policy || setOperand || s.Set != nil) {
			boundClause = presentation.line(1)
		}
		for _, bound := range []struct {
			expr   parser.Expr
			clause analyze.ViewLiteralClause
			name   string
		}{
			{s.Bounds.Offset, analyze.ViewOffsetLiteral, "OFFSET"},
			{s.Bounds.Count, analyze.ViewLimitLiteral, "LIMIT"},
		} {
			if bound.expr == nil {
				continue
			}
			part, err := renderer.ExpressionSQL(ctx, catalog, bound.expr, analyze.ViewLiteralPath{Clause: bound.clause})
			if err != nil {
				return "", err
			}
			if s.Bounds.WithTies && bound.name == "LIMIT" {
				text += boundClause + "FETCH FIRST (" + part + ") ROWS WITH TIES"
			} else {
				text += boundClause + bound.name + " " + part
			}
		}
	}
	for _, mark := range s.Locking {
		text += clause + string(mark.Mode)
		if len(mark.Targets) != 0 {
			targets := make([]string, len(mark.Targets))
			for i, target := range mark.Targets {
				name, ok := renderer.rowTargets[target.Parts[0].Text]
				if !ok {
					return "", fmt.Errorf("stuntgres: missing view rowmark target")
				}
				targets[i] = name
			}
			text += " OF " + strings.Join(targets, ", ")
		}
		switch mark.Wait {
		case parser.RowLockNowait:
			text += " NOWAIT"
		case parser.RowLockSkip:
			text += " SKIP LOCKED"
		}
	}
	return text, nil
}

func (renderer *QueryRenderer) selectOutputSQL(ctx context.Context, catalog catalog.Read, slot int) (string, error) {
	project, ok := renderer.query.Root.(*plan.ProjectNode)
	if !ok || project.Syntax == nil || slot < 0 || slot >= len(project.Schema()) {
		return "", fmt.Errorf("stuntgres: missing view ORDER output occurrence")
	}
	if project.Syntax.Distinct != nil {
		// DISTINCT orders a selected occurrence, not a separately rebound
		// expression. In particular, repeating a scalar subquery creates a
		// different captured frame rather than the selected DISTINCT value.
		return strconv.Itoa(slot + 1), nil
	}
	ordinal := slot + 1
	for target, raw := range project.Syntax.Targets {
		path := analyze.ViewLiteralPath{Query: project.Frame, Clause: analyze.ViewTargetLiteral, Target: target}
		if _, star := raw.(parser.StarExpr); star {
			columns := renderer.parts.Capture.Stars[path]
			if slot < len(columns) {
				column := columns[slot]
				owner := renderer.parts.Frames[column.Frame]
				if owner == nil {
					return "", fmt.Errorf("stuntgres: missing frozen star frame")
				}
				return renderer.SlotSQL(ctx, catalog, analyze.ViewFromRoot(owner), column.Slot)
			}
			slot -= len(columns)
			continue
		}
		if expansion, ok := raw.(parser.FieldExpr); ok && expansion.Expansion {
			fields, err := renderer.compositeExpansionSQL(ctx, catalog, expansion, path)
			if err != nil {
				return "", err
			}
			if slot < len(fields) {
				return fields[slot], nil
			}
			slot -= len(fields)
			continue
		}
		if slot == 0 {
			if _, literal := raw.(parser.LiteralExpr); literal {
				// A bare rendered constant can be reparsed as a different
				// ordinal (or an invalid noninteger ORDER constant).
				return strconv.Itoa(ordinal), nil
			}
			return renderer.ExpressionSQL(ctx, catalog, raw, path)
		}
		slot--
	}
	return "", fmt.Errorf("stuntgres: missing view ORDER target expression")
}

// ViewTargetsSQL lays out complete rendered SELECT targets, measuring bytes
// without splitting identifiers, literals or expressions.
func ViewTargetsSQL(targets []string, presentation Presentation, distinct bool) string {
	prefix := "SELECT "
	if distinct {
		prefix += "DISTINCT "
	}
	if !presentation.Deparse {
		return prefix + strings.Join(targets, ", ")
	}
	var layout strings.Builder
	layout.WriteString(" " + prefix)
	lineBytes := 1 + len(prefix)
	for i, target := range targets {
		if i > 0 {
			if presentation.Wrap >= 0 && (presentation.Wrap == 0 || int64(lineBytes+2+len(target)) > presentation.Wrap) {
				layout.WriteString("," + presentation.line(4))
				lineBytes = presentation.Indent + 4
			} else {
				layout.WriteString(", ")
				lineBytes += 2
			}
		}
		layout.WriteString(target)
		lineBytes += len(target)
	}
	return layout.String()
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
				side = v.ruleRootNames.pseudoName(column.RuleSide == 1)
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
			return v.wholeRowSQL(captured, true)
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

// starExprSQL is the parser.StarExpr case of QueryRenderer.ExpressionSQLAt.
func (f *expressionSQLFrame) starExprSQL() (string, error) {
	if _, scalar := f.v.parts.Capture.Columns[f.path]; scalar {
		return f.v.columnSQL(f.ctx, f.catalogView, f.path)
	}
	captured, ok := f.v.parts.Capture.Composites[f.path]
	if !ok {
		return "", fmt.Errorf("stuntgres: missing frozen scalar star")
	}
	base, err := f.v.wholeRowSQL(captured, false)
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
	return templateSQL(functions.SQLJSONQueryPieces(e), parts, declaration, func(piece expr.Piece) (string, error) {
		if piece.Identifier {
			return catalog.Identifier(piece.Text), nil
		}
		return rawSyntaxWord(piece)
	})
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
	return templateSQL(functions.SQLJSONPieces(e, len(parts)), parts, declaration, rawSyntaxWord)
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

// functionExprSQL is the parser.FunctionExpr case of QueryRenderer.ExpressionSQLAt.
func (f *expressionSQLFrame) functionExprSQL(e parser.FunctionExpr) (string, error) {
	if captured, projected := f.v.parts.Capture.Composites[f.path]; projected {
		if captured.Kind != analyze.CompositeSelection || len(e.Args) != 1 {
			return "", fmt.Errorf("stuntgres: invalid frozen functional projection")
		}
		base, err := f.child(e.Args[0])
		if err != nil {
			return "", err
		}
		fields, err := f.v.frozenCompositeFields(f.ctx, f.catalogView, captured, base)
		if err != nil {
			return "", err
		}
		return fields[0], nil
	}
	name := e.Name.Parts[len(e.Name.Parts)-1].Text
	if member, selected := functions.UUIDOsspLookup(name); selected && member.Signature != "" {
		return f.uuidOsspCallSQL(e)
	}
	if tablefuncCrosstabRecipe(e) {
		qualified, err := f.v.tablefuncCrosstabRecipeName(f.catalogView, f.path)
		if err != nil {
			return "", err
		}
		text, err := f.args(e.Args)
		return qualified + "(" + text + ")", err
	}
	if name == "pgrowlocks" {
		qualified, err := f.v.pgrowlocksRecipeName(f.catalogView, f.path)
		if err != nil {
			return "", err
		}
		text, err := f.args(e.Args)
		return qualified + "(" + text + ")", err
	}
	if pgStatStatementsRecipe(e) {
		qualified, err := f.v.pgStatStatementsRecipeName(f.catalogView, f.path)
		if err != nil {
			return "", err
		}
		text, err := f.args(e.Args)
		return qualified + "(" + text + ")", err
	}
	if name == "generate_subscripts" && !f.v.Presentation.Deparse {
		return f.generateSubscriptsSQL(e)
	}
	if name == "parse_ident" || parser.ArrayTransformFunctionName(name) || parser.ArraySearchFunctionName(name) || parser.ArrayInspectFunctionName(name) {
		return f.selectedArgumentsCallSQL(e, name)
	}
	if e.Syntax == parser.SimilarEscapeFunctionSyntax {
		return f.similarEscapeSQL(e)
	}
	if f.v.parts.Capture.SimilarSubstrings[f.path] {
		return f.similarSubstringSQL(e, name)
	}
	if f.v.parts.Capture.PosixSubstrings[f.path] {
		return f.posixSubstringSQL(e, name)
	}
	if name == "overlaps" {
		ordinary := "pg_catalog.overlaps"
		if f.v.Presentation.Deparse {
			ordinary = catalog.QuoteIdentifier(name)
		}
		return RenderOverlapsCall(e.Syntax, e.Args, ordinary, func(_ int, arg parser.Expr) (string, error) { return f.child(arg) })
	}
	if parser.IdentityFunctionName(name) && len(e.Args) == 0 {
		// A bound identity call is a pg_catalog builtin. In particular,
		// decoded quoted keyword names cannot be replayed unqualified.
		return "pg_catalog." + name + "()", nil
	}
	if functions.VersionInformationKindForName(name) != 0 && len(e.Args) == 0 {
		if f.v.Presentation.Deparse {
			return name + "()", nil
		}
		return "pg_catalog." + name + "()", nil
	}
	if functions.TransactionTimeKindForName(name) != 0 && len(e.Args) == 0 {
		if f.v.Presentation.Deparse {
			return name + "()", nil
		}
		return "pg_catalog." + name + "()", nil
	}
	if e.StringSyntax == parser.TrimStringSyntax {
		return f.trimSyntaxSQL(e, name)
	}
	if e.Syntax == parser.SQLFunctionSyntax && name == "extract" {
		return f.extractSyntaxSQL(e)
	}
	if e.Syntax == parser.SQLFunctionSyntax {
		// Render every argument in order before the keyword spelling.
		parts := make([]string, len(e.Args))
		for i, arg := range e.Args {
			text, err := f.child(arg)
			if err != nil {
				return "", err
			}
			parts[i] = text
		}
		pieces, err := functions.SyntaxPieces(name, len(parts))
		if err != nil {
			return "", err
		}
		return templateSQL(pieces, parts, "", rawSyntaxWord)
	}
	if name == "position" {
		text, err := f.args(e.Args)
		return "pg_catalog.position(" + text + ")", err
	}
	if (name == "format" || functions.StringVariadicFunctionName(name) || functions.JSONCreateKind(name) != 0) && e.Variadic {
		return f.variadicCallSQL(e, name)
	}
	if name == "pg_wal_lsn_diff" ||
		name == "pg_logical_emit_message" ||
		name == "pg_promote" ||
		name == "pg_backup_start" ||
		name == "pg_backup_stop" ||
		name == "pg_restore_relation_stats" ||
		name == "pg_clear_relation_stats" ||
		name == "pg_restore_attribute_stats" ||
		name == "pg_clear_attribute_stats" ||
		name == "pg_create_physical_replication_slot" ||
		name == "pg_create_logical_replication_slot" ||
		name == "pg_drop_replication_slot" ||
		name == "pg_copy_physical_replication_slot" ||
		name == "pg_copy_logical_replication_slot" ||
		name == "pg_replication_slot_advance" ||
		name == "pg_wal_summary_contents" ||
		parser.ACLValueFunctionName(name) ||
		parser.ObjectAddressFunctionName(name) ||
		parser.RegexpFunctionName(name) ||
		name == "pg_get_acl" ||
		name == "make_date" ||
		name == "make_time" ||
		name == "make_timestamp" ||
		name == "make_timestamptz" ||
		name == "make_interval" ||
		name == "json_strip_nulls" ||
		name == "jsonb_strip_nulls" ||
		parser.JSONBSetFunctionName(name) ||
		parser.JSONBPathQueryFunctionName(name) ||
		name == "json_extract_path" ||
		name == "json_extract_path_text" ||
		name == "jsonb_extract_path" ||
		name == "jsonb_extract_path_text" {
		return f.catalogQualifiedCallSQL(e, name)
	}
	text, err := f.args(e.Args)
	switch name {
	case "pg_sleep", "pg_sleep_for", "pg_sleep_until":
		if err != nil {
			return "", err
		}
		if f.v.Presentation.Deparse {
			if usage, ok := f.v.parts.Capture.CastUsages[f.path]; ok {
				r := Deparser{Catalog: f.catalogView, Path: f.v.Presentation.Path, Pretty: f.v.Presentation.Pretty}
				simple := false
				switch e.Args[0].(type) {
				case parser.LiteralExpr, parser.TypedLiteralExpr, parser.ColumnExpr, parser.CastExpr:
					simple = true
				}
				text, err = r.cast(text, usage, simple)
			}
			return name + "(" + text + ")", err
		}
		return "pg_catalog." + name + "(" + text + ")", err
	case "left", "right", "substring", "substr":
		functionName := "pg_catalog." + catalog.QuoteIdentifier(name)
		if f.v.Presentation.Deparse {
			functionName = f.v.Presentation.identifier(name)
		}
		return functionName + "(" + text + ")", err
	case "num_nulls",
		"num_nonnulls",
		"convert",
		"convert_from",
		"convert_to",
		"encode",
		"decode",
		"lpad",
		"rpad",
		"repeat",
		"reverse",
		"ascii",
		"chr",
		"to_ascii",
		"unistr",
		"unicode_assigned",
		"bit_count",
		"get_bit",
		"get_byte",
		"set_bit",
		"set_byte":
		if f.v.Presentation.Deparse {
			return name + "(" + text + ")", err
		}
		return "pg_catalog." + name + "(" + text + ")", err
	case "btrim",
		"ltrim",
		"rtrim",
		"normalize",
		"is_normalized",
		"lower",
		"upper",
		"casefold",
		"initcap",
		"bit_length",
		"char_length",
		"character_length",
		"length",
		"octet_length",
		"strpos",
		"overlay",
		"replace",
		"translate",
		"starts_with":
		return "pg_catalog." + name + "(" + text + ")", err
	case "isempty", "lower_inc", "upper_inc", "lower_inf", "upper_inf", "range_merge":
		return "pg_catalog." + name + "(" + text + ")", err
	}
	if name == "generate_series" ||
		name == "generate_subscripts" ||
		functions.StringVariadicFunctionName(name) ||
		name == "format" ||
		name == "json_object" ||
		name == "jsonb_object" ||
		parser.JSONFunctionName(name) ||
		functions.JSONCreateKind(name) != 0 {
		functionName := "pg_catalog." + name
		if f.v.Presentation.Deparse {
			functionName = f.v.Presentation.identifier(name)
		}
		return functionName + "(" + text + ")", err
	}
	return catalog.ObjectNameText(e.Name) + "(" + text + ")", err
}

// uuidOsspCallSQL renders a call of a uuid-ossp member with the formal labels of its captured arguments.
func (f *expressionSQLFrame) uuidOsspCallSQL(e parser.FunctionExpr) (string, error) {
	// Captured arguments retain lexical order. Preserve formal labels
	// instead of replaying a reordered named call as positional input.
	// Rendering operands in that same order also preserves capture ordinals.
	parts := make([]string, len(e.Args))
	identifier := catalog.QuoteIdentifier
	if f.v.Presentation.Deparse {
		identifier = f.v.Presentation.identifier
	}
	for i, arg := range e.Args {
		text, err := f.operand(arg, DeparseParent{functionArgument: true})
		if err != nil {
			return "", err
		}
		if i < len(e.ArgNames) && e.ArgNames[i].Text != "" {
			text = identifier(e.ArgNames[i].Text) + " => " + text
		}
		parts[i] = text
	}
	return catalog.ObjectNameText(e.Name) + "(" + strings.Join(parts, ", ") + ")", nil
}

// generateSubscriptsSQL renders a generate_subscripts call for Dump, keeping the captured array argument.
func (f *expressionSQLFrame) generateSubscriptsSQL(e parser.FunctionExpr) (string, error) {
	parts := make([]string, len(e.Args))
	for i, arg := range e.Args {
		var text string
		var err error
		if i == 0 {
			argumentPath := f.path
			argumentPath.Argument = 0
			text, err = f.v.subscriptsArraySQLAt(f.ctx, f.catalogView, arg, argumentPath, f.ordinal)
		} else {
			text, err = f.operand(arg, DeparseParent{functionArgument: true})
		}
		if err != nil {
			return "", err
		}
		parts[i] = text
	}
	return "pg_catalog.generate_subscripts(" + strings.Join(parts, ", ") + ")", nil
}

// selectedArgumentsCallSQL renders parse_ident and the array functions with the casts of their selected arguments.
func (f *expressionSQLFrame) selectedArgumentsCallSQL(e parser.FunctionExpr, name string) (string, error) {
	parts := make([]string, len(e.Args))
	for i, arg := range e.Args {
		text, err := f.selectedOperand(i, arg, DeparseParent{functionArgument: true})
		if err != nil {
			return "", err
		}
		if len(e.ArgNames) != 0 && e.ArgNames[i].Text != "" {
			text = catalog.QuoteIdentifier(e.ArgNames[i].Text) + " => " + text
		}
		parts[i] = text
	}
	functionName := "pg_catalog." + name
	if f.v.Presentation.Deparse {
		functionName = f.v.Presentation.identifier(name)
	}
	return functionName + "(" + strings.Join(parts, ", ") + ")", nil
}

// similarEscapeSQL renders the SIMILAR ... ESCAPE function syntax.
func (f *expressionSQLFrame) similarEscapeSQL(e parser.FunctionExpr) (string, error) {
	if len(e.Args) < 1 || len(e.Args) > 2 {
		return "", fmt.Errorf("stuntgres: invalid stored SIMILAR normalizer arity")
	}
	pattern, err := f.child(e.Args[0])
	if err != nil {
		return "", err
	}
	if f.v.Presentation.Deparse {
		if len(e.Args) == 1 {
			return "similar_to_escape(" + pattern + ")", nil
		}
		escape, err := f.child(e.Args[1])
		if err != nil {
			return "", err
		}
		return "similar_to_escape(" + pattern + ", " + escape + ")", nil
	}
	if len(e.Args) == 1 {
		return pattern, nil
	}
	escape, err := f.child(e.Args[1])
	if err != nil {
		return "", err
	}
	return pattern + " ESCAPE " + escape, nil
}

// similarSubstringSQL renders SUBSTRING ... SIMILAR ... ESCAPE.
func (f *expressionSQLFrame) similarSubstringSQL(e parser.FunctionExpr, name string) (string, error) {
	if name != "substring" || len(e.Args) != 3 {
		return "", fmt.Errorf("stuntgres: invalid stored SIMILAR substring occurrence")
	}
	source, err := f.child(e.Args[0])
	if err != nil {
		return "", err
	}
	pattern, err := f.child(e.Args[1])
	if err != nil {
		return "", err
	}
	escape, err := f.child(e.Args[2])
	if err != nil {
		return "", err
	}
	if e.Syntax == parser.SQLFunctionSyntax {
		return "SUBSTRING(" + source + " SIMILAR " + pattern + " ESCAPE " + escape + ")", nil
	}
	functionName := `pg_catalog."substring"`
	if f.v.Presentation.Deparse {
		functionName = `"substring"`
	}
	return functionName + "(" + source + ", " + pattern + ", " + escape + ")", nil
}

// posixSubstringSQL renders the POSIX regular-expression form of SUBSTRING.
func (f *expressionSQLFrame) posixSubstringSQL(e parser.FunctionExpr, name string) (string, error) {
	if name != "substring" || len(e.Args) != 2 {
		return "", fmt.Errorf("stuntgres: invalid stored POSIX substring occurrence")
	}
	source, err := f.child(e.Args[0])
	if err != nil {
		return "", err
	}
	pattern, err := f.child(e.Args[1])
	if err != nil {
		return "", err
	}
	if e.Syntax == parser.SQLFunctionSyntax && !f.v.Presentation.Deparse {
		return "SUBSTRING(" + source + " FROM " + pattern + ")", nil
	}
	functionName := `pg_catalog."substring"`
	if f.v.Presentation.Deparse {
		functionName = `"substring"`
	}
	return functionName + "(" + source + ", " + pattern + ")", nil
}

// trimSyntaxSQL renders the TRIM syntax.
func (f *expressionSQLFrame) trimSyntaxSQL(e parser.FunctionExpr, name string) (string, error) {
	if len(e.Args) < 1 || len(e.Args) > 2 {
		return "", fmt.Errorf("stuntgres: invalid stored TRIM arity")
	}
	source, err := f.child(e.Args[0])
	if err != nil {
		return "", err
	}
	set := ""
	if len(e.Args) == 2 {
		set, err = f.child(e.Args[1])
		if err != nil {
			return "", err
		}
	}
	pieces, err := functions.TrimPieces(name, len(e.Args))
	if err != nil {
		return "", err
	}
	return templateSQL(pieces, []string{source, set}, "", rawSyntaxWord)
}

// extractSyntaxSQL renders the EXTRACT syntax.
func (f *expressionSQLFrame) extractSyntaxSQL(e parser.FunctionExpr) (string, error) {
	if len(e.Args) != 2 {
		return "", fmt.Errorf("stuntgres: invalid stored EXTRACT arity")
	}
	field, err := f.child(e.Args[0])
	if err != nil {
		return "", err
	}
	if f.v.Presentation.Deparse {
		literal, ok := e.Args[0].(parser.LiteralExpr)
		if !ok {
			return "", fmt.Errorf("stuntgres: invalid stored EXTRACT field")
		}
		// PG's catalog renderer quotes the field as an identifier. The
		// child call above still advances literal capture.
		field = f.v.Presentation.identifier(literal.Value.Text)
	}
	source, err := f.child(e.Args[1])
	if err != nil {
		return "", err
	}
	return "EXTRACT(" + field + " FROM " + source + ")", nil
}

// variadicCallSQL renders a VARIADIC call of format and the variadic string and JSON constructors.
func (f *expressionSQLFrame) variadicCallSQL(e parser.FunctionExpr, name string) (string, error) {
	parts := make([]string, len(e.Args))
	for i, arg := range e.Args {
		text, err := f.child(arg)
		if err != nil {
			return "", err
		}
		if i == len(e.Args)-1 {
			text = "VARIADIC " + text
		}
		parts[i] = text
	}
	functionName := catalog.ObjectNameText(e.Name)
	if functions.JSONCreateKind(name) != 0 {
		functionName = "pg_catalog." + name
	}
	if f.v.Presentation.Deparse {
		functionName = f.v.Presentation.identifier(name)
	}
	return functionName + "(" + strings.Join(parts, ", ") + ")", nil
}

// catalogQualifiedCallSQL renders the functions that keep a pg_catalog-qualified name and named arguments.
func (f *expressionSQLFrame) catalogQualifiedCallSQL(e parser.FunctionExpr, name string) (string, error) {
	functionName, identifier := "pg_catalog."+name, catalog.QuoteIdentifier
	if f.v.Presentation.Deparse {
		functionName, identifier = f.v.Presentation.identifier(name), f.v.Presentation.identifier
	}
	parts := make([]string, len(e.Args))
	for i, arg := range e.Args {
		text, err := f.operand(arg, DeparseParent{functionArgument: true})
		if err != nil {
			return "", err
		}
		if len(e.ArgNames) > i && e.ArgNames[i].Text != "" {
			text = identifier(e.ArgNames[i].Text) + " => " + text
		}
		if (name == "pg_restore_relation_stats" ||
			name == "pg_restore_attribute_stats" ||
			parser.JSONBSetFunctionName(name) ||
			parser.JSONBPathQueryFunctionName(name) ||
			name == "json_strip_nulls" ||
			name == "jsonb_strip_nulls" ||
			name == "json_extract_path" ||
			name == "json_extract_path_text" ||
			name == "jsonb_extract_path" ||
			name == "jsonb_extract_path_text") &&
			e.Variadic &&
			i == len(e.Args)-1 {
			text = "VARIADIC " + text
		}
		parts[i] = text
	}
	return functionName + "(" + strings.Join(parts, ", ") + ")", nil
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

func windowSpecSQL(spec parser.WindowSpec, child func(parser.Expr) (string, error), policy Presentation) (string, error) {
	parts := make([]string, 0, 3)
	if spec.Name != nil {
		name := catalog.QuoteIdentifier(spec.Name.Text)
		if policy.Rule {
			name = policy.identifier(spec.Name.Text)
		}
		parts = append(parts, name)
	}
	if len(spec.Partition) > 0 {
		keys := make([]string, len(spec.Partition))
		for i, key := range spec.Partition {
			var err error
			keys[i], err = child(key)
			if err != nil {
				return "", err
			}
		}
		parts = append(parts, "PARTITION BY "+strings.Join(keys, ", "))
	}
	if len(spec.Order) > 0 {
		keys := make([]string, len(spec.Order))
		for i, key := range spec.Order {
			part, err := child(key.Expr)
			if err != nil {
				return "", err
			}
			if key.Desc {
				part += " DESC"
			}
			if key.Nulls == parser.NullsFirst {
				part += " NULLS FIRST"
			} else if key.Nulls == parser.NullsLast {
				part += " NULLS LAST"
			}
			keys[i] = part
		}
		parts = append(parts, "ORDER BY "+strings.Join(keys, ", "))
	}
	if spec.Frame != nil {
		boundSQL := func(bound parser.FrameBound) (string, error) {
			switch bound.Kind {
			case parser.FrameUnboundedPreceding:
				return "UNBOUNDED PRECEDING", nil
			case parser.FrameUnboundedFollowing:
				return "UNBOUNDED FOLLOWING", nil
			case parser.FrameCurrentRow:
				return "CURRENT ROW", nil
			}
			text, err := child(bound.Offset)
			if bound.Kind == parser.FrameOffsetPreceding {
				return text + " PRECEDING", err
			}
			return text + " FOLLOWING", err
		}
		start, err := boundSQL(spec.Frame.Start)
		if err != nil {
			return "", err
		}
		end, err := boundSQL(spec.Frame.End)
		if err != nil {
			return "", err
		}
		unit := "RANGE"
		if spec.Frame.Unit == parser.FrameGroups {
			unit = "GROUPS"
		} else if spec.Frame.Unit == parser.FrameRows {
			unit = "ROWS"
		}
		parts = append(parts, unit+" BETWEEN "+start+" AND "+end)
		switch spec.Frame.Exclusion {
		case parser.ExcludeCurrentRow:
			parts = append(parts, "EXCLUDE CURRENT ROW")
		case parser.ExcludeGroup:
			parts = append(parts, "EXCLUDE GROUP")
		case parser.ExcludeTies:
			parts = append(parts, "EXCLUDE TIES")
		}
	}
	return strings.Join(parts, " "), nil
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
