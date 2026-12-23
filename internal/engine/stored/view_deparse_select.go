package stored

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
)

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
	saved := renderer.saveFrame()
	renderer.query, renderer.Frame = &plan.Query{Root: project}, project.Frame
	renderer.namespace = len(renderer.parts.Capture.Namespaces)
	if frame, ok := renderer.renderFrames[project.Frame]; ok {
		renderer.namespace = frame.namespace
	}
	renderer.depth++
	defer renderer.restoreFrame(saved)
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
					var text string
					var err error
					// An item that named an output column is stored as its
					// position. Display shows the column's expression, also
					// under DISTINCT; replay keeps the position.
					if ordinal, ok := item.Expr.(parser.LiteralExpr); presentation.Deparse && !renderer.dumpView && ok && ordinal.Value.Kind == parser.IntegerValue {
						text, err = renderer.outputTargetSQL(ctx, catalogView, int(ordinal.Value.Integer)-1)
					} else {
						text, err = renderer.ExpressionSQL(ctx, catalogView, item.Expr, analyze.ViewLiteralPath{Clause: analyze.ViewGroupLiteral, Target: leaf})
					}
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

// selectOutputSQL renders an ORDER BY key that names output slot.
func (renderer *QueryRenderer) selectOutputSQL(ctx context.Context, catalog catalog.Read, slot int) (string, error) {
	if project, ok := renderer.query.Root.(*plan.ProjectNode); ok && project.Syntax != nil && project.Syntax.Distinct != nil {
		// DISTINCT orders a selected occurrence, not a separately rebound
		// expression. In particular, repeating a scalar subquery creates a
		// different captured frame rather than the selected DISTINCT value.
		return strconv.Itoa(slot + 1), nil
	}
	return renderer.outputTargetSQL(ctx, catalog, slot)
}

// outputTargetSQL renders the target of output slot as a GROUP BY or ORDER BY
// item shows it, following PostgreSQL's get_rule_sortgroupclause: a constant
// carries its type, so that it does not read as a position, and an expression
// is parenthesized where it does not parenthesize itself.
func (renderer *QueryRenderer) outputTargetSQL(ctx context.Context, catalog catalog.Read, slot int) (string, error) {
	project, ok := renderer.query.Root.(*plan.ProjectNode)
	if !ok || project.Syntax == nil || slot < 0 || slot >= len(project.Schema()) {
		return "", fmt.Errorf("stuntgres: missing view output occurrence")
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
				if renderer.Presentation.Pretty {
					return "(" + fields[slot] + ")", nil
				}
				return fields[slot], nil
			}
			slot -= len(fields)
			continue
		}
		if slot != 0 {
			slot--
			continue
		}
		literal, constant := renderer.parts.Capture.Literals[path]
		if _, bare := raw.(parser.LiteralExpr); bare && (!constant || renderer.dumpView) {
			// Replay keeps the position: a bare rendered constant can be
			// reparsed as a different one, or as an invalid noninteger one.
			return strconv.Itoa(ordinal), nil
		}
		text, err := renderer.ExpressionSQL(ctx, catalog, raw, path)
		if err != nil || renderer.dumpView {
			return text, err
		}
		if cast, ok := raw.(parser.CastExpr); ok {
			// A cast string or NULL is a constant too, and prints its type.
			if child, ok := cast.Child.(parser.LiteralExpr); ok && (child.Value.Kind == parser.StringValue || child.Value.Kind == parser.NullValue) {
				return text, nil
			}
		}
		if constant {
			if !pgLiteralSimple(literal, text) {
				return text, nil
			}
			typ, err := (Deparser{Catalog: catalog, Path: renderer.Presentation.Path, Output: renderer.Presentation.Output}).typeSQL(literal.ResultUsage())
			return text + "::" + typ, err
		}
		if _, column := raw.(parser.ColumnExpr); !column && (renderer.Presentation.Pretty || functionSyntax(raw)) {
			text = "(" + text + ")"
		}
		return text, nil
	}
	return "", fmt.Errorf("stuntgres: missing view output target expression")
}

// functionSyntax reports syntax that PostgreSQL could misparse as a GROUP BY or
// ORDER BY item unless it is parenthesized.
func functionSyntax(raw parser.Expr) bool {
	switch e := raw.(type) {
	case parser.FunctionExpr:
		return !e.CompositeCandidate
	case parser.CallExpr, parser.AggregateExpr, parser.TimeZoneExpr, parser.SQLJSONExpr:
		return true
	}
	return false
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
