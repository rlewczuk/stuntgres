package view

import (
	"fmt"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/stored"
	"stuntgres/internal/engine/table"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"

	"stuntgres/internal/engine/routine"
	"stuntgres/internal/sqlstate"
)

// Planning-only restrictions run on execution-owned parameters, never Prepare.
// Inherited marks cross view boundaries; a stored local mark does not mark its
// enclosing join or siblings.
func ValidateQueryJoinExecution(c *exec.Context, node plan.Node, catalog catalog.Read, inherited lock.Mode) error {
	reads := analyze.QueryExecutionSourceReads(node, nil)
	if source, ok := node.(*plan.SourceNode); ok {
		reads[source.Occurrence] = nil
	}
	return ValidateMarkedQueryJoin(c, node, catalog, nil, plan.RowMark{Mode: inherited}, false, nil, reads)
}

// Mutation targets and RETURNING are planned even when their input selects no
// rows. Walk only the execution-owned expressions that the binding consumes.
func ValidateMutationJoinExecution(c *exec.Context, b *analyze.Binding, expressions [][]expr.Expr, catalog catalog.Read) error {
	owner := *c
	owner.Scope, owner.Frame = 1, 1
	validateTargets := func(targets []*plan.ArrayAssignmentTarget) error {
		for _, target := range targets {
			for path := target; path != nil; path = path.Next {
				var storage [13]expr.Expr
				for _, child := range plan.SubscriptChildren(path.Node, &storage) {
					if err := ValidateExpressionJoinExecution(&owner, child, catalog); err != nil {
						return err
					}
				}
			}
		}
		return nil
	}
	if err := validateTargets(b.ArrayTargets); err != nil {
		return err
	}
	action := b.Update
	if b.Insert.Conflict != nil && b.Insert.Conflict.Update != nil {
		action = b.Insert.Conflict.Update
	}
	if action != nil {
		if err := validateTargets(action.ArrayTargets); err != nil {
			return err
		}
		for i, expression := range action.Assignments {
			assignmentOwner := owner
			if len(action.DefaultOrigins) != 0 && action.DefaultOrigins[i].Requested {
				analyze.ApplyDefaultOrigin(action.DefaultOrigins[i], &assignmentOwner)
			}
			if err := ValidateExpressionJoinExecution(&assignmentOwner, expression, catalog); err != nil {
				return err
			}
		}
		if err := ValidateExpressionJoinExecution(&owner, action.Predicate, catalog); err != nil {
			return err
		}
	} else if err := ValidateExpressionJoinExecution(&owner, b.Predicate, catalog); err != nil {
		return err
	}
	for _, row := range expressions {
		for j, expression := range row {
			if len(expressions) == 1 && len(b.Insert.IdentityDiscard) != 0 && b.Insert.IdentityDiscard[b.Targets[j]] {
				continue
			}
			if err := ValidateExpressionJoinExecution(&owner, expression, catalog); err != nil {
				return err
			}
		}
	}
	if b.Returning != nil {
		for _, expression := range b.Returning.Expressions {
			if err := ValidateExpressionJoinExecution(&owner, expression, catalog); err != nil {
				return err
			}
		}
	}
	return nil
}

func ValidateExpressionJoinExecution(c *exec.Context, expression expr.Expr, catalog catalog.Read) error {
	if expression == nil {
		return nil
	}
	if handled, err := exec.AdmitAcceptedDefault(c, expression, func(local *exec.Context, node expr.Expr) error {
		return ValidateExpressionJoinExecution(local, node, catalog)
	}); handled {
		return err
	}
	recipe, err := routine.ExpressionRecipeDescriptor(expression)
	if err != nil {
		return err
	}
	if recipe != nil && (!c.RoutineGraft || c.RoutineGraftSource != recipe) || recipe == nil && c.RoutineGraft {
		local := *c
		if err := exec.SelectExpressionRecipe(&local, recipe); err != nil {
			return err
		}
		c = &local
	}
	if err := c.Context.Err(); err != nil {
		return err
	}
	if err := exec.AdmitRoutineCall(c, expression, true, false); err != nil {
		return err
	}
	if column, ok := expression.(plan.ColumnExpr); ok && column.Virtual != nil {
		// A virtual column is a recipe boundary, not a lexical child in the
		// enclosing query's frame or routine dependency manifest.
		return table.AdmitColumnVirtualGeneration(c, column, catalog)
	}
	if subquery, ok := expression.(plan.SubqueryExpr); ok {
		// Retained definitions preserve analysis and lifetime identities, not
		// invocation demand. Referenced CTEs admit their preflighted DerivedNode
		// root below; recursing here would revive its eliminated expressions.
		if subquery.CTEEdge {
			return nil
		}
		project := subquery.QueryPlan.Root.(*plan.ProjectNode)
		child := *c
		child.Scope, child.Frame = 1, project.Frame
		child.Row, child.OrderValues, child.Outer = nil, nil, c
		var ignored *plan.ProjectNode
		if subquery.PresenceOnly {
			ignored = project
		}
		if err := ValidateMarkedQueryJoin(
			&child,
			project,
			catalog,
			nil,
			plan.RowMark{},
			false,
			ignored,
			analyze.QueryExecutionSourceReads(project, ignored),
		); err != nil {
			return err
		}
		if err := admitRecipeGroupings(c, subquery.Membership); err != nil {
			return err
		}
		for _, comparison := range subquery.Ordering {
			if err := initializeComparisonSupports(c, comparison); err != nil {
				return err
			}
		}
	}
	if conditional, ok := expression.(plan.ConditionalExpr); ok {
		if err := initializeComparisonSupports(c, conditional.Comparison); err != nil {
			return err
		}
	}
	if logical, ok := expression.(plan.LogicalExpr); ok {
		if err := ValidateExpressionJoinExecution(c, logical.Left, catalog); err != nil {
			return err
		}
		if logical.QueryRight {
			_, decisive, err := plan.DecisiveLogicalValue(&logical)
			if err != nil || decisive {
				return err
			}
		}
		return ValidateExpressionJoinExecution(c, logical.Right, catalog)
	}
	if call, ok := expression.(plan.SQLRoutineExpr); ok {
		for i, child := range call.Args {
			if i < call.WrittenCount {
				if err := ValidateExpressionJoinExecution(c, child, catalog); err != nil {
					return err
				}
				continue
			}
			local := *c
			slot := call.ChildSlots[i]
			local.SelectRoutineDefault(call.Ref, slot, call.DefaultDependencies(slot), call.Info)
			if err := ValidateExpressionJoinExecution(&local, child, catalog); err != nil {
				return err
			}
		}
		return nil
	}
	var failure error
	plan.ExpressionChildren(expression, func(child expr.Expr) {
		if failure == nil {
			failure = ValidateExpressionJoinExecution(c, child, catalog)
		}
	})
	return failure
}
func ValidateMarkedQueryJoin(
	c *exec.Context,
	node plan.Node,
	view catalog.Read,
	marks []plan.RowMark,
	inherited plan.RowMark,
	emptyInput bool,
	ignoredProject *plan.ProjectNode,
	reads map[int][]int32,
) error {

	if node == nil {
		return nil
	}
	if err := c.Context.Err(); err != nil {
		return err
	}
	// Target subplans are planned even when their enclosing input is empty.
	// Eligible EXISTS retains their graph, but does not plan ignored output.
	if node != ignoredProject && !analyze.QueryIgnoresOwnExpressions(node) {
		var failure error
		validate := func(expression expr.Expr) {
			if failure == nil {
				failure = ValidateExpressionJoinExecution(c, expression, view)
			}
		}
		if source, ok := node.(*plan.FunctionFromNode); ok {
			// Preflight preserves the analyzed call and schema. A proven dead
			// FROM path, like a scalar-NULL invocation, has no runtime call or
			// argument demand. Enclosing target expressions remain planned.
			if !emptyInput {
				for i, call := range source.Calls {
					if source.ScalarNull == nil || !source.ScalarNull[i] {
						validate(call)
					}
				}
			}
		} else {
			plan.QueryExpressions(node, validate)
		}
		if failure != nil {
			return failure
		}
	}
	switch n := node.(type) {
	case *plan.SortNode:
		if !n.PresenceOnly {
			if err := initializeSortSupports(c, n.Keys); err != nil {
				return err
			}
		}
	case *plan.LimitNode:
		if !n.PresenceOnly {
			if err := initializeSortSupports(c, n.PeerKeys); err != nil {
				return err
			}
		}
	case *plan.AggregateNode:
		if !n.PresenceOnly {
			if err := admitQueryGroupings(c, n.Grouping, n.Keys); err != nil {
				return err
			}
			for _, call := range n.Calls {
				local := *c
				recipe, err := routine.ExpressionRecipeDescriptor(call)
				if err != nil {
					return err
				}
				if recipe != nil && (!local.RoutineGraft || local.RoutineGraftSource != recipe) || recipe == nil && local.RoutineGraft {
					if err := exec.SelectExpressionRecipe(&local, recipe); err != nil {
						return err
					}
				}
				if err := exec.AdmitRoutineReference(&local, call.Routine, call.Procedure, "aggregate"); err != nil {
					return err
				}
				if err := exec.AdmitAggregateSupport(&local, &call); err != nil {
					return err
				}
				if err := initializeAggregateSupports(&local, call.Provider); err != nil {
					return err
				}
				if err := initializeSortSupports(&local, call.Order); err != nil {
					return err
				}
				if len(call.Distinct) > 1 {
					if err := admitQueryGroupings(&local, call.Distinct, call.Arguments); err != nil {
						return err
					}
				}
			}
		}
	case *plan.WindowNode:
		for _, call := range n.Calls {
			if call.AnalysisOnly {
				continue
			}
			local := *c
			recipe, err := routine.ExpressionRecipeDescriptor(call.Expression)
			if err != nil {
				return err
			}
			if recipe != nil && (!local.RoutineGraft || local.RoutineGraftSource != recipe) || recipe == nil && local.RoutineGraft {
				if err := exec.SelectExpressionRecipe(&local, recipe); err != nil {
					return err
				}
			}
			if err := exec.AdmitRoutineReference(&local, call.Routine, call.Procedure, "function"); err != nil {
				return err
			}
			if call.Operation == plan.WindowAggregate {
				aggregate := plan.AggregateCall{Provider: call.Provider, Procedure: call.Procedure, RoutineRecipe: recipe}
				if _, stringState := call.Provider.(functions.StringAggregateProvider); stringState {
					aggregate.Operation = functions.AggregateString
					copy(aggregate.PrimaryStringSupport[:], call.PrimaryStringSupport[:])
				}
				if err := exec.AdmitAggregateSupport(&local, &aggregate); err != nil {
					return err
				}
				if err := initializeAggregateSupports(&local, call.Provider); err != nil {
					return err
				}
			}
		}
		for i, spec := range n.Specs {
			if !n.SpecActive(i) {
				continue
			}
			if err := admitQueryGroupings(c, spec.Grouping, spec.Partition); err != nil {
				return err
			}
			if err := initializeSortSupports(c, spec.Order); err != nil {
				return err
			}
			for _, key := range spec.Order {
				if analyze.PrivateTreeGrouping(key.Expression.ResultUsage().Type) {
					if key.EqualityRoutine != (ids.ObjectRef{}) || key.EqualityProcedure != nil || key.EqualityRecipe != nil {
						return fmt.Errorf("stuntgres: native tree ordering has a callable equality identity")
					}
					continue
				}
				if err := exec.InitializeQueryEqualityRoutine(
					c,
					key.EqualityRoutine,
					key.EqualityProcedure,
					key.EqualityRecipe,
					expr.InfoOf(key.Expression),
					exec.WindowEqualityInitialization,
				); err != nil {
					return err
				}
			}
		}
	case *plan.FunctionFromNode:
		if !emptyInput {
			for i, call := range n.Calls {
				if n.ScalarNull != nil && n.ScalarNull[i] {
					continue
				}
				if err := exec.AdmitRoutineCall(c, call, false, false); err != nil {
					return err
				}
			}
		}
	case *plan.SetProjectNode:
		// Target calls initialize even when the child's FROM input is dead.
		for _, call := range n.Calls {
			if err := exec.AdmitRoutineCall(c, call, false, false); err != nil {
				return err
			}
		}
	case *plan.SetNode, *plan.RecursiveUnionNode:
		// Inline inherited sets were rejected at analysis. A stored set
		// source is opaque to an outer row mark, but all arms still plan.
		set := stored.QuerySetNode(node)
		if recursive, ok := node.(*plan.RecursiveUnionNode); ok {
			// CYCLE ancestry compares even for UNION ALL. SEARCH equality/hash
			// is consumed only by UNION DISTINCT, not by path construction.
			if recursive.Cycle != nil {
				if err := admitRecipeGroupings(c, recursive.Cycle.Grouping); err != nil {
					return err
				}
			}
			if recursive.Search != nil && !recursive.All {
				if err := admitRecipeGroupings(c, recursive.Search.Grouping); err != nil {
					return err
				}
			}
		}
		if len(set.Grouping) != 0 {
			groups := set.Grouping
			var cycleMark expr.Expr
			if recursive, ok := node.(*plan.RecursiveUnionNode); ok && recursive.Cycle != nil {
				// Seed expressions retain only user columns. CYCLE appends
				// its mark grouping separately; ancestry uses its own executor.
				cycleMark = recursive.Cycle.Mark
				groups = groups[:len(groups)-1]
			}
			if err := admitQueryGroupings(c, groups, set.LeftExpressions); err != nil {
				return err
			}
			if cycleMark != nil {
				keys := [1]expr.Expr{cycleMark}
				if err := admitQueryGroupings(c, set.Grouping[len(groups):], keys[:]); err != nil {
					return err
				}
			}
		}
		if err := ValidateMarkedQueryJoin(c, set.Left, view, nil, plan.RowMark{}, emptyInput, nil, reads); err != nil {
			return err
		}
		return ValidateMarkedQueryJoin(c, set.Right, view, nil, plan.RowMark{}, emptyInput, nil, reads)
	case *plan.WorktableScanNode:
		return nil
	case *plan.SourceNode:
		mark := analyze.QueryOccurrenceMark(marks, n.Occurrence, inherited)
		if d, ok := view.Relation(n.Ref.Address); ok && d.RelationKind == catalog.ViewRelation {
			if err := stored.ViewRowLockLegality(stored.ViewOf(d), analyze.RowLockDiagnostic(mark)); err != nil {
				return err
			}
			outputUses, err := analyze.QuerySourceReadUses(reads[n.Occurrence], d.Attributes)
			if err != nil {
				return err
			}
			child := *c
			child.FoldOrigin = exec.FoldOrigin{Owner: n.Ref, Definition: stored.ViewOf(d).RuleOID(), Revision: stored.ViewOf(d).DefinitionRevision()}
			child.RoutineChecks, child.RoutineReferences, child.RoutineConsumer = stored.ViewOf(d).Dependencies(), nil, d
			child.RoutineRecipe, child.RoutineGraft = true, false
			root, storedReads, err := PrepareStoredExecutionRoot(&child, stored.ViewOf(d), outputUses)
			if err != nil {
				return err
			}
			// Static preparation still precedes executor ACLs. Before admitting
			// invoker routines in the view, admit this named relation under its
			// enclosing relation actor, not under the new view's owner.
			if err := authorizePreflightViewRead(c, n, d, outputUses); err != nil {
				return err
			}
			return ValidateMarkedQueryJoin(&child, root, view, nil, mark, emptyInput, nil, storedReads)
		}
		return nil
	case *plan.DerivedNode:
		if n.CTE != nil && n.CTE.Mutation != nil {
			return nil
		}
		if n.CTE != nil {
			marks = nil
			inherited = plan.RowMark{}
		}
		project, ok := n.Query.Root.(*plan.ProjectNode)
		if !ok {
			return fmt.Errorf("stuntgres: missing derived query frame")
		}
		child := *c
		child.Scope, child.Frame = 1, project.Frame
		child.Row, child.OrderValues, child.Outer = nil, nil, c.Outer
		root, err := PreflightQuery(&child, project)
		if err != nil {
			return err
		}
		return ValidateMarkedQueryJoin(&child, root, view, marks, inherited, emptyInput, nil, reads)
	case *plan.JoinNode:
		mark := plan.RowMark{}
		if n.Kind == parser.JoinLeft || n.Kind == parser.JoinFull {
			mark = analyze.NullableQueryRowMark(n.Right, marks, inherited)
		}
		if n.Kind == parser.JoinRight || n.Kind == parser.JoinFull {
			mark = analyze.FirstNullableQueryMark(mark, analyze.NullableQueryRowMark(n.Left, marks, inherited))
		}
		if mark.Mode != 0 {
			return sqlstate.New("0A000", analyze.RowLockClause(mark.Mode)+" cannot be applied to the nullable side of an outer join")
		}
		// A wholly proven hash condition needs no legacy side classification:
		// that classifier cannot walk a scalar subquery's lexical frames.
		if n.Kind == parser.JoinFull && !emptyInput && !exec.HashJoinEligible(n, n.Frame, view) {
			facts, err := analyze.FullJoinCondition(c, n, n.Predicate, false)
			if err != nil {
				return err
			}
			if !facts.Constant && len(facts.Keys) == 0 {
				return sqlstate.New("0A000", "FULL JOIN is only supported with merge-joinable or hash-joinable join conditions")
			}
		}
	case *plan.RowLockNode:
		if len(marks) == 0 {
			marks = n.Marks
		} else {
			width := len(n.Marks)
			if len(marks) > width {
				width = len(marks)
			}
			local := make([]plan.RowMark, width)
			copy(local, marks)
			for i, mark := range n.Marks {
				local[i] = plan.MergeQueryRowMark(local[i], mark)
			}
			marks = local
		}
	case *plan.FilterNode:
		// Prune only this input's proven dead FROM path, using this execution's
		// parameter frame. Nullable rowmark legality still applies.
		if !emptyInput {
			rejects, err := exec.QueryPredicateRejectsAll(c, n.Predicate)
			if err != nil {
				return err
			}
			emptyInput = rejects
		}
	case *plan.DistinctNode:
		if inherited.Mode != 0 {
			return sqlstate.New("0A000", analyze.RowLockClause(analyze.RowLockDiagnostic(inherited))+" is not allowed with DISTINCT clause")
		}
		if !n.PresenceOnly {
			if err := admitQueryGroupings(c, n.Grouping, n.Expressions); err != nil {
				return err
			}
		}
	case *plan.DistinctOnNode:
		if inherited.Mode != 0 {
			return sqlstate.New("0A000", analyze.RowLockClause(analyze.RowLockDiagnostic(inherited))+" is not allowed with DISTINCT clause")
		}
		if !n.PresenceOnly {
			if err := admitQueryGroupings(c, n.Grouping, n.Expressions); err != nil {
				return err
			}
		}
	}
	left, right := plan.QueryInputs(node)
	if err := ValidateMarkedQueryJoin(c, left, view, marks, inherited, emptyInput, ignoredProject, reads); err != nil {
		return err
	}
	return ValidateMarkedQueryJoin(c, right, view, marks, inherited, emptyInput, ignoredProject, reads)
}

// Query equality has a retained execute initialization; selected callback
// certificates are separate and never execute an unused support function.
func admitQueryGroupings(c *exec.Context, groups []plan.Grouping, keys []expr.Expr) error {
	if len(groups) != len(keys) {
		return fmt.Errorf("stuntgres: missing query grouping identity")
	}
	for i, group := range groups {
		private := analyze.PrivateTreeGrouping(keys[i].ResultUsage().Type)
		if private != group.PrivateTree {
			return fmt.Errorf("stuntgres: changed query grouping capability")
		}
		if private {
			if group.Routine != (ids.ObjectRef{}) || group.Procedure != nil || group.RoutineRecipe != nil {
				return fmt.Errorf("stuntgres: native tree grouping has a callable identity")
			}
			continue
		}
		if err := exec.InitializeQueryEqualityRoutine(
			c,
			group.Routine,
			group.Procedure,
			group.RoutineRecipe,
			group.Source,
			exec.GroupingEqualityInitialization,
		); err != nil {
			return err
		}
		if err := exec.InitializeGroupingCallbacks(c, group); err != nil {
			return err
		}
	}
	return nil
}

func admitRecipeGroupings(c *exec.Context, groups []plan.Grouping) error {
	for _, group := range groups {
		if group.PrivateTree {
			if group.Routine != (ids.ObjectRef{}) || group.Procedure != nil || group.RoutineRecipe != nil {
				return fmt.Errorf("stuntgres: native tree grouping has a callable identity")
			}
			continue
		}
		if err := exec.InitializeQueryEqualityRoutine(
			c,
			group.Routine,
			group.Procedure,
			group.RoutineRecipe,
			group.Source,
			exec.GroupingEqualityInitialization,
		); err != nil {
			return err
		}
		if err := exec.InitializeGroupingCallbacks(c, group); err != nil {
			return err
		}
	}
	return nil
}

func initializeComparisonSupports(c *exec.Context, comparison sqltype.Comparison) error {
	return comparison.VisitIndexSupports(func(support sqltype.IndexSupport, slot uint16) error {
		return exec.InitializeIndexSupport(c, support, slot)
	})
}

func initializeSortSupports(c *exec.Context, keys []plan.SortKey) error {
	for _, key := range keys {
		if err := initializeComparisonSupports(c, key.Comparison); err != nil {
			return err
		}
	}
	return nil
}

func initializeAggregateSupports(c *exec.Context, provider functions.AggregateProvider) error {
	if selected, ok := provider.(interface {
		VisitIndexSupports(func(sqltype.IndexSupport, uint16) error) error
	}); ok {
		return selected.VisitIndexSupports(func(support sqltype.IndexSupport, slot uint16) error {
			return exec.InitializeIndexSupport(c, support, slot)
		})
	}
	return nil
}
