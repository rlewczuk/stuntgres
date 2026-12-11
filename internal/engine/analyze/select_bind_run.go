package analyze

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// selectBindRun is the run of one bindSelectScoped call for a SELECT with a
// FROM list: the query tree as it grows (root), the target list (projection
// and its names), the bound clauses and the result columns. It lives on the
// stack of bindSelectScoped, whose deferred restores of the binder state run
// after its phases; the phases are methods.
type selectBindRun struct {
	b                *Binder
	s                *parser.Select
	contextual       bool
	plainDistinct    bool
	root             plan.Node
	namespace        QueryNamespace
	projection       []expr.Expr
	targetNames      []string
	literalTargets   []int
	width            int
	keys             []expr.Expr
	comparisons      []plan.Grouping
	sets             [][]int
	having           expr.Expr
	order            []plan.SortKey
	on               []plan.SortKey
	onFamilies       []plan.Grouping
	distinctOrder    []int
	bounds           *plan.LimitNode
	results          []catalog.Column
	regclassOutput   bool
	distinctFamilies []plan.Grouping
	grouped          bool
	stringAnalysis   []expr.Expr
	preparedWindows  []plan.WindowCall
	definitions      []*plan.CTEDefinition
	release          *pendingReleaseSelect // Released Query facts captured before lowering.
}

// bindFromAndTargets binds the FROM list, installs its namespace as the
// query namespace and binds the target list: star and composite
// expansions and the output names.
func (r *selectBindRun) bindFromAndTargets() error {
	var err error
	r.root, r.namespace, err = r.b.BindFrom(r.s.From)
	if err != nil {
		return err
	}
	r.b.Query.Namespace = &r.namespace
	r.b.Clause.AggregateClause, r.b.Grouping.Aggregates = "SELECT", nil
	r.b.Grouping.windowRaw = r.s.Windows
	for target, raw := range r.s.Targets {
		if err := r.b.Ctx.Err(); err != nil {
			return err
		}
		if star, ok := raw.(parser.StarExpr); ok {
			if r.b.Target.RuleNamespace != nil && len(star.Qualifier.Parts) == 1 && (star.Qualifier.Parts[0].Text == "old" || star.Qualifier.Parts[0].Text == "new") {
				path := ViewLiteralPath{Query: r.b.Query.FrameID(), Clause: ViewTargetLiteral, Target: target}
				if r.b.Capture.Stars == nil {
					r.b.Capture.Stars = make(map[ViewLiteralPath][]ViewColumn)
				}
				r.b.Capture.Stars[path] = nil
				for _, column := range r.b.Target.RuleNamespace.Relation.Columns {
					name := star.Qualifier
					name.Parts = []parser.Identifier{star.Qualifier.Parts[0], {Text: column.Name}}
					expression, _, err := r.b.RuleColumn(parser.ColumnExpr{Name: name, Pos: star.Pos})
					if err != nil {
						return err
					}
					pseudo := expression.(plan.ColumnExpr)
					r.projection = append(r.projection, expression)
					r.targetNames = append(r.targetNames, column.Name)
					r.literalTargets = append(r.literalTargets, -1)
					r.b.Capture.Stars[path] = append(r.b.Capture.Stars[path], ViewColumn{RuleRef: pseudo.Origin, RuleSide: pseudo.Frame})
				}
				continue
			}
			columns := r.namespace.Columns
			frame := r.b.Query.FrameID()
			starPath := ViewLiteralPath{Query: frame, Clause: ViewTargetLiteral, Target: target}
			var returningScope *queryBindingScope
			newValues := false
			var recordQualifier *QueryQualifier
			if len(star.Qualifier.Parts) != 0 {
				returningScope, newValues = r.b.Query.outerReturningScope(star.Qualifier)
				if returningScope != nil {
					columns = returningScope.namespace.Columns[:len(returningScope.relation.Columns)]
					frame = returningScope.frame
				} else {
					q, err := r.b.queryQualifier(star.Qualifier, star.Pos)
					if err != nil {
						return err
					}
					columns, frame = q.Columns, r.b.Query.resolvedQueryFrame
					recordQualifier = q
				}
			} else if r.s.From == nil {
				return expr.ErrorAt("42601", "SELECT * with no tables specified is not valid", star.Pos)
			}
			if returningScope == nil {
				frozenColumns, err := r.b.JSONBRecordStarColumns(columns, frame, star, recordQualifier)
				if err != nil {
					return err
				}
				columns = frozenColumns
			}
			if r.b.Params.NoParameters || r.b.Consumer.frozenDefinition {
				if r.b.Capture.Stars == nil {
					r.b.Capture.Stars = make(map[ViewLiteralPath][]ViewColumn)
				}
				r.b.Capture.Stars[starPath] = nil
			}
			for _, c := range columns {
				if c.HideStar {
					continue
				}
				var expr expr.Expr
				if returningScope != nil {
					expr = r.b.outerReturningColumnAt(returningScope, c.Physical, star.Pos, newValues, r.b.dependencyPurpose)
				} else {
					expr = r.b.queryColumnInFrame(c, star.Pos, frame, r.b.dependencyPurpose)
				}
				r.projection = append(r.projection, expr)
				r.targetNames = append(r.targetNames, c.Descriptor.Name)
				if r.b.Params.NoParameters || r.b.Consumer.frozenDefinition {
					r.b.Capture.Stars[starPath] = append(r.b.Capture.Stars[starPath], ViewColumn{Frame: frame, Slot: c.Slot})
					r.literalTargets = append(r.literalTargets, -1)
				}
			}
		} else if field, ok := raw.(parser.FieldExpr); ok && field.Expansion {
			expansion, err := r.b.ExpandComposite(field)
			if err != nil {
				return err
			}
			r.projection = append(r.projection, expansion.Fields...)
			r.targetNames = append(r.targetNames, expansion.Names...)
			if r.b.Params.NoParameters || r.b.Consumer.frozenDefinition {
				path := ViewLiteralPath{Query: r.b.Query.FrameID(), Clause: ViewTargetLiteral, Target: target}
				ordinal := 0
				if err := r.b.captureCompositeExpansion(field, expansion, path, &ordinal); err != nil {
					return err
				}
				for range expansion.Fields {
					r.literalTargets = append(r.literalTargets, -1)
				}
			}
		} else {
			expr, err := r.b.bindOutput(raw, r.contextual && !r.plainDistinct)
			if err != nil {
				return err
			}
			r.projection = append(r.projection, expr)
			if r.b.Params.NoParameters || r.b.Consumer.frozenDefinition {
				r.literalTargets = append(r.literalTargets, target)
			}
			name, _ := ExpressionName(raw, expr.ResultUsage(), expr)
			if target < len(r.s.Labels) && r.s.Labels[target].Text != "" {
				name = r.s.Labels[target].Text
			}
			r.targetNames = append(r.targetNames, name)
		}
	}
	return nil
}

// bindClauses binds WHERE, GROUP BY, HAVING, ORDER BY and DISTINCT ON, maps
// the ORDER BY keys of a plain DISTINCT to output slots, resolves the WINDOW
// definitions, freezes the stored ORDER BY and DISTINCT ON syntax and binds
// LIMIT and OFFSET.
func (r *selectBindRun) bindClauses() error {
	var err error
	r.width = len(r.projection)
	r.b.Clause.AggregateClause = "WHERE"
	if r.s.Where != nil {
		filter, err := r.b.BindBoolean(r.s.Where, FilterContext, "WHERE")
		if err != nil {
			return err
		}
		if r.b.capturesReleaseQuery() {
			state := r.b.releaseState()
			var failure error
			state.where, failure = r.b.releaseQueryScalar(filter)
			state.fail(failure)
		}
		if r.b.Params.NoParameters || r.b.Consumer.frozenDefinition {
			if err := r.b.CaptureViewLiterals(r.s.Where, filter, ViewWhereLiteral, 0); err != nil {
				return err
			}
		}
		if !r.contextual && !r.b.Params.NoParameters && !r.b.Consumer.frozenDefinition && len(r.s.Locking) == 0 {
			if source, ok := r.root.(*plan.SourceNode); ok && len(r.b.Query.Sources) == 1 && r.b.Query.Sources[0].Mark.Mode == 0 {
				r.b.Query.Sources[0].PartialCandidate = r.b.Query.PartialIndexCandidate(source.Ref, filter)
			}
		}
		r.root = &plan.FilterNode{QuerySchema: r.root.Schema(), Child: r.root, Predicate: filter}
	}
	r.b.Clause.AggregateClause = "GROUP BY"
	r.keys, r.comparisons, r.sets, err = r.b.BindGroupClause(r.s.GroupBy, r.projection, r.targetNames)
	if err != nil {
		return err
	}
	r.b.Grouping.GroupSets = r.sets
	r.b.Clause.AggregateClause = "HAVING"
	if r.s.Having != nil {
		var err error
		r.having, err = r.b.BindBoolean(r.s.Having, ProjectionContext, "HAVING")
		if err != nil {
			return err
		}
		if r.b.Params.NoParameters || r.b.Consumer.frozenDefinition {
			if err := r.b.CaptureViewLiterals(r.s.Having, r.having, ViewHavingLiteral, 0); err != nil {
				return err
			}
		}
	}
	if r.plainDistinct {
		for i, expression := range r.projection {
			r.projection[i], err = r.b.orderOutput(expression)
			if err != nil {
				return err
			}
		}
	}
	r.b.Clause.AggregateClause = "ORDER BY"
	r.order, err = r.b.BindOrder(r.s.Order, r.projection, r.targetNames, "ORDER BY")
	if err != nil {
		return err
	}
	if r.s.Distinct != nil && len(r.s.Distinct.On) != 0 {
		r.on, r.onFamilies, err = r.b.resolveDistinctOn(r.s, r.order, r.projection, r.targetNames)
		if err != nil {
			return err
		}
	}
	if r.plainDistinct {
		r.distinctOrder = make([]int, len(r.order))
		for i, key := range r.order {
			slot := key.OutputOrdinal - 1
			if slot < 0 {
				for j, expression := range r.projection {
					if r.b.SameGroupExpression(key.Expression, expression) {
						slot = j
						break
					}
				}
			}
			if slot < 0 {
				return expr.ErrorAt("42P10", "for SELECT DISTINCT, ORDER BY expressions must appear in select list", parser.ExpressionStart(r.s.Order.Keys[i].Expr))
			}
			r.distinctOrder[i] = slot
		}
	}
	r.b.registerReleaseWindows()
	if err := r.b.resolveWindows(); err != nil {
		return err
	}
	if (r.b.Params.NoParameters || r.b.Consumer.frozenDefinition) && r.s.Order != nil {
		frozen := *r.s.Order
		frozen.Keys = append([]parser.OrderKey(nil), r.s.Order.Keys...)
		for i, key := range frozen.Keys {
			if ordinal := r.order[i].OutputOrdinal; ordinal != 0 {
				// Freeze the exact resolved output occurrence, independently of
				// equivalent expression syntax or a view column-name override.
				frozen.Keys[i].Expr = parser.LiteralExpr{Value: parser.Value{Kind: parser.IntegerValue, Integer: int64(ordinal), Pos: key.Pos}}
				continue
			}
			if err := r.b.CaptureViewLiterals(key.Expr, r.order[i].Expression, ViewOrderLiteral, i); err != nil {
				return err
			}
		}
		r.s.Order = &frozen
	}
	if (r.b.Params.NoParameters || r.b.Consumer.frozenDefinition) && len(r.on) != 0 {
		frozen := *r.s.Distinct
		frozen.On = append([]parser.Expr(nil), r.s.Distinct.On...)
		for i, raw := range frozen.On {
			if ordinal := r.on[i].OutputOrdinal; ordinal != 0 {
				frozen.On[i] = parser.LiteralExpr{Value: parser.Value{Kind: parser.IntegerValue, Integer: int64(ordinal), Pos: parser.ExpressionStart(raw)}}
			} else if err := r.b.CaptureViewLiterals(raw, r.on[i].Expression, ViewDistinctOnLiteral, i); err != nil {
				return err
			}
		}
		r.s.Distinct = &frozen
	}
	r.bounds, err = r.b.bindQueryBounds(r.s.Bounds, true)
	if err != nil {
		return err
	}
	return nil
}

// describeResults finalizes the projection and describes each result column
// with its name and nullability, then binds the groupings of a plain DISTINCT.
func (r *selectBindRun) describeResults() error {
	var err error
	r.results = make([]catalog.Column, r.width)
	r.regclassOutput = false
	for i, expression := range r.projection {
		if !r.contextual || r.plainDistinct {
			var err error
			expression, err = r.b.FinalizeProjection(expression)
			if err != nil {
				return err
			}
			r.projection[i] = expression
		}
		if (r.b.Params.NoParameters || r.b.Consumer.frozenDefinition) && r.literalTargets[i] >= 0 && expression.ResultUsage().Type != nil {
			target := r.literalTargets[i]
			if err := r.b.CaptureViewLiterals(r.s.Targets[target], expression, ViewTargetLiteral, target); err != nil {
				return err
			}
		}
		result := catalog.Column{Name: "?column?", Usage: expression.ResultUsage()}
		r.regclassOutput = r.regclassOutput || result.Usage.Type.ContainsCatalogIdentifier()
		result.Name = r.targetNames[i]
		if c, ok := expression.(plan.ColumnExpr); ok && c.Scope == 1 && c.Frame == r.b.Query.FrameID() {
			result = r.namespace.Frame[c.Slot]
			result.Name = r.targetNames[i]
		}
		if operation, ok := expression.(plan.GroupingExpr); ok && operation.Frame == r.b.Query.FrameID() {
			result.Nullable, result.NullabilityKnown = false, true
		}
		for keyIndex, key := range r.keys {
			if !r.b.SameGroupExpression(expression, key) {
				continue
			}
			for _, set := range r.sets {
				present := false
				for _, slot := range set {
					if slot == keyIndex {
						present = true
						break
					}
				}
				if !present {
					result.Nullable, result.NullabilityKnown = true, true
					break
				}
			}
		}
		if aggregate, ok := expression.(plan.AggregateExpr); ok && aggregate.Frame == r.b.Query.FrameID() {
			call := &r.b.Grouping.Aggregates[aggregate.Slot]
			operation := call.Operation
			switch operation {
			case functions.AggregateTransition:
				result.Nullable, result.NullabilityKnown = true, true
				if call.Procedure.Aggregate.Definition.Functions[1] != 0 {
					// Final output is newly computed, not the transition state.
					result.Nullable, result.NullabilityKnown = false, false
				}
			case functions.AggregateJSON,
				functions.AggregateJSONStrict,
				functions.AggregateJSONArray,
				functions.AggregateJSONArrayAbsent,
				functions.AggregateJSONObject,
				functions.AggregateJSONObjectStrict:
				// JSON aggregate projections expose computed nullability,
				// including empty/grouped/filter output, not a source-column claim.
				result.Nullable, result.NullabilityKnown = false, false
			default:
				result.NullabilityKnown = true
				result.Nullable = operation != functions.AggregateCount && operation != functions.AggregateRegrCount && !operation.Hypothetical()
			}
		}
		if window, ok := expression.(*plan.WindowExpr); ok {
			result.Nullable, result.NullabilityKnown = window.Nullable, true
		}
		if metadata, ok := expression.(expr.ResultNullability); ok {
			if nullable, known := metadata.ResultNullability(expr.ResultSelect); known {
				result.Nullable, result.NullabilityKnown = nullable, true
			}
		}
		r.results[i] = result
	}
	if r.plainDistinct {
		if r.width == 0 {
			return sqlstate.New("42601", "SELECT DISTINCT must have at least one column")
		}
		r.distinctFamilies = make([]plan.Grouping, r.width)
		for i, expression := range r.projection {
			r.distinctFamilies[i], err = r.b.bindDistinctGrouping(expression)
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// checkRowLocking records whether the query is grouped and what the stored
// string analysis keeps, then rejects a row-locking clause that DISTINCT,
// GROUP BY, HAVING, aggregates, window or set-returning functions forbid.
func (r *selectBindRun) checkRowLocking() error {
	r.grouped = r.s.GroupBy != nil || r.b.Grouping.active || len(r.b.Grouping.Aggregates) > 0 || r.having != nil
	if r.b.Params.NoParameters || r.b.Consumer.frozenDefinition {
		r.stringAnalysis = append(r.stringAnalysis, r.projection...)
		r.stringAnalysis = append(r.stringAnalysis, r.keys...)
	}
	if r.b.Query.rowDiagnosticMode != 0 {
		suffix := ""
		for _, expression := range r.projection {
			if plan.QuerySetDepth(expression) != 0 {
				suffix = "set-returning functions in the target list"
				break
			}
		}
		switch {
		case r.s.Distinct != nil:
			suffix = "DISTINCT clause"
		case r.s.GroupBy != nil:
			suffix = "GROUP BY clause"
		case r.s.Having != nil:
			suffix = "HAVING clause"
		case len(r.b.Grouping.Aggregates) != 0:
			suffix = "aggregate functions"
		case len(r.b.Grouping.WindowCalls) != 0:
			suffix = "window functions"
		case r.b.Clause.QueryHasTargetSet:
			suffix = "set-returning functions in the target list"
		}
		if suffix != "" {
			mode := RowLockClause(r.b.Query.rowDiagnosticMode)
			if len(r.s.Locking) != 0 {
				mode = string(r.s.Locking[0].Mode)
			}
			return sqlstate.New("0A000", mode+" is not allowed with "+suffix)
		}
	}
	return nil
}

// lowerGrouping puts the aggregate node and the HAVING filter over the
// query tree of a grouped query, rewrites its expressions to the grouping
// keys, and prepares and places the window calls.
func (r *selectBindRun) lowerGrouping() error {
	var err error
	if r.b.capturesReleaseQuery() {
		r.release, err = r.b.captureSelectQuery(r.s, r.projection, r.targetNames, r.keys, r.order, r.on, r.having, r.bounds, r.definitions)
		if err != nil {
			return err
		}
	}
	if r.grouped {
		runtimeKeys := append([]expr.Expr(nil), r.keys...)
		r.root, err = r.b.LowerQuerySets(r.root, runtimeKeys, nil, false)
		if err != nil {
			return err
		}
		if r.s.GroupBy.Ordinary() {
			r.b.Grouping.dependency = &groupDependencyState{keys: r.keys}
		}
		for i, call := range r.b.Grouping.Aggregates {
			for j, expr := range call.Direct {
				direct, err := r.b.rewriteOrderedSetDirect(expr, r.keys)
				if err != nil {
					return err
				}
				r.b.Grouping.Aggregates[i].Direct[j] = direct
			}
		}
		for i, expr := range r.projection {
			var err error
			r.projection[i], err = r.b.RewriteGroup(expr, r.keys)
			if err != nil {
				return err
			}
		}
		if r.having != nil {
			var err error
			r.having, err = r.b.RewriteGroup(r.having, r.keys)
			if err != nil {
				return err
			}
		}
		for i := range r.order {
			r.order[i].Expression, err = r.b.RewriteGroup(r.order[i].Expression, r.keys)
			if err != nil {
				return err
			}
		}
		for i := range r.on {
			r.on[i].Expression, err = r.b.RewriteGroup(r.on[i].Expression, r.keys)
			if err != nil {
				return err
			}
		}
		r.preparedWindows, err = r.b.prepareWindows(r.keys, true)
		if err != nil {
			return err
		}
		schema := make([]catalog.Column, len(r.keys)+len(r.b.Grouping.Aggregates)+1)
		for i, key := range r.keys {
			schema[i] = catalog.Column{Usage: key.ResultUsage()}
		}
		for i, call := range r.b.Grouping.Aggregates {
			schema[len(r.keys)+i] = catalog.Column{Usage: call.Provider.ResultUsage()}
		}
		schema[len(r.keys)+len(r.b.Grouping.Aggregates)] = catalog.Column{Usage: r.b.Type(sqltype.Int4).Usage()}
		aggregate := &plan.AggregateNode{
			QuerySchema:    schema,
			Child:          r.root,
			Keys:           runtimeKeys,
			Grouping:       r.comparisons,
			Sets:           r.sets,
			GroupingActive: r.b.Grouping.active,
			Calls:          append([]plan.AggregateCall(nil), r.b.Grouping.Aggregates...),
		}
		if dependency := r.b.Grouping.dependency; dependency != nil {
			aggregate.Dependent = dependency.dependent
			aggregate.Dependencies = dependency.proofs
			if r.release != nil && r.release.grouped != nil && len(dependency.proofs) != 0 {
				r.release.fields.ConstraintDeps = r.b.releaseConstraintDeps(dependency.proofs, r.release.grouped.Ungrouped())
			}
			for _, expression := range aggregate.Dependent {
				aggregate.QuerySchema = append(aggregate.QuerySchema, catalog.Column{Usage: expression.ResultUsage()})
			}
		}
		r.root = aggregate
		if r.having != nil {
			r.root = &plan.FilterNode{QuerySchema: r.root.Schema(), Child: r.root, Predicate: r.having}
		}
	}
	if !r.grouped {
		r.preparedWindows, err = r.b.prepareWindows(r.keys, false)
		if err != nil {
			return err
		}
	}
	windowCompanions := append(stringSortExpressions(r.order), stringSortExpressions(r.on)...)
	r.root, err = r.b.finishWindows(r.root, r.preparedWindows, r.projection, r.order, r.on, r.projection, windowCompanions)
	replaceStringSortExpressions(r.order, windowCompanions[:len(r.order)])
	replaceStringSortExpressions(r.on, windowCompanions[len(r.order):])
	if err != nil {
		return err
	}
	return nil
}

// finishPlan completes the query tree: PL/pgSQL assignment projection,
// DISTINCT, set-returning lowering, ORDER BY or DISTINCT ON, ties,
// projection scheduling, row locking and LIMIT.
func (r *selectBindRun) finishPlan() error {
	var err error
	if r.b.plAssignmentDatum != nil && r.b.plAssignmentQuery == r.s {
		if len(r.projection) != 1 {
			return sqlstate.New("42601", "query returned more than one column")
		}
		r.projection[0], err = r.b.bindPLAssignmentProjection(r.projection[0])
		if err != nil {
			return err
		}
		r.results[0].Usage = r.projection[0].ResultUsage()
	}
	if r.plainDistinct {
		r.root, err = r.b.LowerQuerySets(r.root, r.projection, nil, true)
		if err != nil {
			return err
		}
		r.root = &plan.DistinctNode{QuerySchema: r.results, Child: r.root, Expressions: r.projection, Grouping: r.distinctFamilies}
		slots := make([]expr.Expr, len(r.projection))
		for i, expression := range r.projection {
			slots[i] = plan.ColumnExpr{Info: expr.InfoOf(expression), Scope: 1, Frame: r.b.Query.FrameID(), Slot: i}
		}
		for i := range r.order {
			r.order[i].Expression = slots[r.distinctOrder[i]]
		}
		r.projection = slots
	}
	earlySets := append(stringSortExpressions(r.order), stringSortExpressions(r.on)...)
	earlyWidth := len(earlySets)
	earlySets, earlyTemplates := QuerySetPeerClosure(earlySets, [][]expr.Expr{r.projection})
	r.root, err = r.b.LowerQuerySets(r.root, earlySets, [][]expr.Expr{r.projection}, false, earlyTemplates)
	if err != nil {
		return err
	}
	replaceStringSortExpressions(r.order, earlySets[:len(r.order)])
	replaceStringSortExpressions(r.on, earlySets[len(r.order):earlyWidth])
	if len(r.on) != 0 {
		r.root, err = r.b.FinishDistinctOn(r.root, r.order, r.on, r.onFamilies, r.projection)
	} else {
		r.root, err = r.b.FinishOrder(r.root, r.order, r.projection)
	}
	if err != nil {
		return err
	}
	if r.bounds != nil {
		r.bounds.FinishTies(r.root)
	}
	r.root, err = r.b.LowerQuerySets(r.root, r.projection, nil, true)
	if err != nil {
		return err
	}
	if len(r.on) == 0 {
		r.root = ScheduleQueryProjection(r.root, r.projection, r.bounds != nil)
	}
	if len(r.s.Locking) != 0 {
		admission := r.b.Query.lockAdmission.Queries[r.s]
		var local []plan.RowMark
		var err error
		if admission != nil {
			local, err = admission.Marks, admission.Err
		} else {
			local, err = RowLockTargets(r.s.From, r.s.Locking, r.b.Query.lockAdmission.VirtualCTE, r.b.Query.lockAdmission.NamedRelations)
		}
		if err != nil {
			return err
		}
		indices := make(map[*parser.TableReference]int)
		if admission != nil {
			indices = admission.Indices
		} else {
			_ = parser.VisitQuerySources(
				&parser.Select{From: r.s.From},
				nil,
				func(table *parser.TableReference, _ *parser.Select) error { indices[table] = len(indices); return nil },
			)
		}
		marks := make([]plan.RowMark, len(r.b.Query.Sources))
		for i, source := range r.b.Query.Sources {
			if index, ok := indices[source.Table]; ok && index < len(local) {
				marks[i] = local[index]
			}
		}
		r.root = &plan.RowLockNode{QuerySchema: r.root.Schema(), Child: r.root, Marks: marks, FirstMode: RowLockMode(string(r.s.Locking[0].Mode))}
	}
	if r.bounds != nil {
		r.bounds.QuerySchema, r.bounds.Child = r.root.Schema(), r.root
		r.root = r.bounds
	}
	return nil
}

// query builds the bound query: the projection over the finished tree with
// the analysis-only expressions that the plan does not evaluate.
func (r *selectBindRun) query() *plan.Query {
	if r.contextual && r.plainDistinct {
		// INSERT assignment mutates only the final output descriptors, never the
		// source-typed descriptors retained by DISTINCT and its ordering/bounds.
		r.results = append([]catalog.Column(nil), r.results...)
	}
	analysis := r.stringAnalysis
	for _, call := range r.b.Grouping.WindowCalls {
		if !call.AnalysisOnly {
			continue
		}
		analysis = append(analysis, call.Arguments...)
		if call.Argument != nil {
			analysis = append(analysis, call.Argument)
		}
		if call.Ordinal != nil {
			analysis = append(analysis, call.Ordinal)
		}
		if call.DefaultValue != nil {
			analysis = append(analysis, call.DefaultValue)
		}
		if call.Filter != nil {
			analysis = append(analysis, call.Filter)
		}
		analysis = append(analysis, call.Spec.Partition...)
		for _, key := range call.Spec.Order {
			analysis = append(analysis, key.Expression)
		}
		if call.Spec.Frame.Start.Offset != nil {
			analysis = append(analysis, call.Spec.Frame.Start.Offset)
		}
		if call.Spec.Frame.End.Offset != nil {
			analysis = append(analysis, call.Spec.Frame.End.Offset)
		}
	}
	if (r.b.Params.NoParameters || r.b.Consumer.frozenDefinition) && len(r.on) != 0 {
		// Raw captured occurrences can own independently analyzed subquery
		// frames even when SQL99 resolution shares their physical datum.
		for _, key := range r.order {
			analysis = append(analysis, key.Expression)
		}
		for _, key := range r.on {
			analysis = append(analysis, key.Expression)
		}
	}
	for _, definition := range r.b.Grouping.windowRaw {
		spec := r.b.Grouping.windowDefinitions[definition.Name.Text]
		analysis = append(analysis, spec.Partition...)
		for _, key := range spec.Order {
			analysis = append(analysis, key.Expression)
		}
		if spec.Frame.Start.Offset != nil {
			analysis = append(analysis, spec.Frame.Start.Offset)
		}
		if spec.Frame.End.Offset != nil {
			analysis = append(analysis, spec.Frame.End.Offset)
		}
	}
	return &plan.Query{
		Root: &plan.ProjectNode{
			QuerySchema:         r.results,
			Child:               r.root,
			Expressions:         r.projection,
			AnalysisExpressions: analysis,
			Frame:               r.b.Query.FrameID(),
			Syntax:              r.s,
			HasTargetSet:        r.b.Clause.QueryHasTargetSet,
		},
		RegclassOutput:     r.regclassOutput,
		VisibilitySnapshot: r.b.Consumer.VisibilitySnapshot,
		ExportRoots:        r.b.Consumer.ExportRoots,
	}
}
