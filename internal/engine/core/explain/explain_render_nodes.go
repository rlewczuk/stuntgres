package explain

import (
	"fmt"
	"strings"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/lock"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
)

func (r *Renderer) renderNode(tree *Tree, root plan.Node, in *nodeInputs) error {
	switch n := root.(type) {
	case *plan.NamedRelationScanNode:
		r.renderNamedRelationScan(tree, n)
	case *plan.SourceNode:
		return r.renderSource(tree, n, in)
	case *plan.SingletonNode:
		tree.label = "Singleton"
		tree.nodeType = "Singleton"
	case *plan.ValuesNode:
		return r.renderValues(tree, n)
	case *plan.FilterNode:
		return r.renderFilter(tree, n)
	case *plan.SortNode:
		return r.renderSort(tree, n)
	case *plan.ProjectNode:
		return r.renderProject(tree, n)
	case *plan.EvaluationNode:
		return r.renderEvaluation(tree, n)
	case *plan.AggregateNode:
		return r.renderAggregate(tree, n)
	case *plan.DistinctNode:
		return r.renderDistinct(tree, n)
	case *plan.DistinctOnNode:
		return r.renderDistinctOn(tree, n)
	case *plan.JoinNode:
		return r.renderJoin(tree, n)
	case *plan.DerivedNode:
		return r.renderDerived(tree, n, in)
	case *plan.WorktableScanNode:
		r.renderWorktableScan(tree, n, in)
	case *plan.SetNode:
		r.renderSet(tree, n)
	case *plan.RecursiveUnionNode:
		return r.renderRecursiveUnion(tree, n)
	case *plan.LimitNode:
		return r.renderLimit(tree, n)
	case *plan.RowLockNode:
		r.renderRowLock(tree, n)
	case *plan.WindowNode:
		return r.renderWindow(tree, n)
	case *plan.FunctionFromNode:
		return r.renderFunctionFrom(tree, n)
	case *plan.SetProjectNode:
		return r.renderSetProject(tree, n)
	default:
		return fmt.Errorf("stuntgres: invalid logical EXPLAIN node")
	}
	return nil
}

func (r *Renderer) renderNamedRelationScan(tree *Tree, n *plan.NamedRelationScanNode) {
	tree.label = "Named Tuplestore Scan on " + catalog.Identifier(n.RangeName)
	tree.nodeType = "Named Tuplestore Scan"
	r.property(tree, "Tuplestore Name", n.Name)
}

func (r *Renderer) renderSource(tree *Tree, n *plan.SourceNode, in *nodeInputs) error {
	r.scope.occurrences[n.Occurrence] = n
	relation, ok := r.scope.auth.Catalog.Relation(n.Ref.Address)
	if !ok {
		return ids.ErrCatalogReplaced
	}
	tree.scanTarget = r.objectName(relation.Namespace(), relation.Name())
	tree.nodeType = "Logical Scan"
	r.relationProperties(tree, relation, n.RangeName)
	if n.RangeName != "" && n.RangeName != relation.Name() {
		tree.scanTarget += " AS " + catalog.Identifier(n.RangeName)
	}
	tree.label = "Logical Scan on " + tree.scanTarget
	var err error
	var inheritedPopulation bool
	in.sourceRows, inheritedPopulation, err = r.sourceStatistics(tree, n, relation)
	if err != nil {
		return err
	}
	if err := r.sourceDetails(tree, n, relation); err != nil {
		return err
	}
	if relation.Foreign != nil {
		tree.label = "Foreign Scan on " + tree.scanTarget
		tree.nodeType = "Foreign Scan"
		if r.Observation == nil {
			var providerRows float64
			providerRows, err = r.foreignScanRelock(tree, n, relation)
			if err != nil {
				return err
			}
			// The provider plans this foreign relation's local contribution.
			// A retained inherited population already covers the whole source.
			if !inheritedPopulation {
				in.sourceRows = providerRows
			}
		} else {
			tree.unknownEstimate = true
		}
	}
	for _, child := range tree.children {
		in.estimates = append(in.estimates, child.estimate)
		in.sourceRows = child.estimate.Rows
	}
	return nil
}

func (r *Renderer) renderValues(tree *Tree, n *plan.ValuesNode) error {
	tree.label = "Values"
	tree.nodeType = "Values"
	if r.options.Verbose {
		for _, row := range n.Rows {
			parts, err := r.valueParts(n, row)
			if err != nil {
				return err
			}
			tree.details = append(tree.details, "Output: "+strings.Join(parts, ", "))
			r.repeated(tree, "Values", parts)
		}
	}
	return nil
}

func (r *Renderer) renderFilter(tree *Tree, n *plan.FilterNode) error {
	tree.label = "Filter"
	tree.nodeType = "Filter"
	return r.detailProperty(tree, "Filter", n.Predicate, n.Child)
}

func (r *Renderer) renderSort(tree *Tree, n *plan.SortNode) error {
	tree.label = "Sort"
	tree.nodeType = "Sort"
	keys, err := r.sortKeyParts(n.Child, n.Keys)
	if err != nil {
		return err
	}
	tree.details = append(tree.details, "Sort Key: "+strings.Join(keys, ", "))
	r.property(tree, "Sort Key", keys)
	return nil
}

func (r *Renderer) renderProject(tree *Tree, n *plan.ProjectNode) error {
	tree.label = "Project"
	tree.nodeType = "Project"
	if r.options.Verbose {
		return r.listProperty(tree, "Output", n.Expressions, n.Child)
	}
	return nil
}

func (r *Renderer) renderEvaluation(tree *Tree, n *plan.EvaluationNode) error {
	tree.label = "Evaluate"
	tree.nodeType = "Evaluate"
	return r.listProperty(tree, "Expressions", n.Expressions, n.Child)
}

func (r *Renderer) renderAggregate(tree *Tree, n *plan.AggregateNode) error {
	tree.label = "Aggregate"
	tree.nodeType = "Aggregate"
	if len(n.Keys) > 0 {
		method := "hash grouping"
		if r.host.AdmittedPlannerMethods().NoHashAgg {
			method = "equality grouping"
		}
		tree.details = append(tree.details, "Method: "+method)
		r.property(tree, "Method", method)
	}
	if err := r.listProperty(tree, "Group Key", n.Keys, n.Child); err != nil {
		return err
	}
	if n.Sets != nil {
		sets := make([]string, len(n.Sets))
		for i, set := range n.Sets {
			keys := make([]expr.Expr, len(set))
			for j, key := range set {
				keys[j] = n.Keys[key]
			}
			parts, err := r.expressionParts(n.Child, keys)
			if err != nil {
				return err
			}
			sets[i] = "(" + strings.Join(parts, ", ") + ")"
			r.repeated(tree, "Grouping Sets", parts)
		}
		tree.details = append(tree.details, "Grouping Sets: "+strings.Join(sets, ", "))
	}
	for _, call := range n.Calls {
		text, err := r.aggregateCall(n.Child, call)
		if err != nil {
			return err
		}
		tree.details = append(tree.details, "Aggregate: "+text)
		r.repeated(tree, "Aggregate", text)
	}
	return nil
}

func (r *Renderer) renderDistinct(tree *Tree, n *plan.DistinctNode) error {
	tree.label = "Distinct"
	tree.nodeType = "Distinct"
	method := "hash deduplication"
	if r.host.AdmittedPlannerMethods().NoHashAgg {
		method = "equality deduplication"
	}
	tree.details = append(tree.details, "Method: "+method)
	r.property(tree, "Method", method)
	return r.listProperty(tree, "Distinct Key", n.Expressions, n.Child)
}

func (r *Renderer) renderDistinctOn(tree *Tree, n *plan.DistinctOnNode) error {
	tree.label = "Distinct On"
	tree.nodeType = "Distinct On"
	return r.listProperty(tree, "Distinct On Key", n.Expressions, n.Child)
}

func (r *Renderer) renderJoin(tree *Tree, n *plan.JoinNode) error {
	kind := "Inner"
	switch n.Kind {
	case parser.JoinLeft:
		kind = "Left"
	case parser.JoinRight:
		kind = "Right"
	case parser.JoinFull:
		kind = "Full"
	default:
		if n.Predicate == nil {
			kind = "Cross"
		}
	}
	tree.label = kind + " Join"
	tree.nodeType = "Join"
	r.property(tree, "Join Type", kind)
	method := "nested-loop"
	if !r.host.AdmittedPlannerMethods().NoHashJoin && exec.HashJoinEligible(n, r.scope.frame, r.scope.auth.Catalog) {
		method = "hash-assisted"
	}
	tree.details = append(tree.details, "Method: "+method)
	r.property(tree, "Method", method)
	if n.CorrelatedRight {
		tree.details = append(tree.details, "Lateral: correlated right input")
		r.property(tree, "Lateral", "correlated right input")
	}
	return r.detailProperty(tree, "Join Condition", n.Predicate, n)
}

func (r *Renderer) renderDerived(tree *Tree, n *plan.DerivedNode, in *nodeInputs) error {
	tree.label = "Derived Scan"
	tree.nodeType = "Derived Scan"
	if n.CTE != nil {
		tree.label = "CTE Scan on " + catalog.Identifier(n.CTE.Name)
		tree.nodeType = "CTE Scan"
		r.property(tree, "CTE Name", n.CTE.Name)
		if !n.CTE.Folded() {
			producer, err := r.cte(n.CTE, n.Query)
			if err != nil {
				return err
			}
			// Producer work contributes once at command level.
			in.estimates = append(in.estimates[:0], plan.ExplainEstimate{Rows: producer.estimate.Rows})
		}
	}
	if alias := explainDerivedAlias(n); alias != "" {
		tree.details = append(tree.details, "Alias: "+catalog.Identifier(alias))
		r.property(tree, "Alias", alias)
	}
	return nil
}

func (r *Renderer) renderWorktableScan(tree *Tree, n *plan.WorktableScanNode, in *nodeInputs) {
	tree.label = "Worktable Scan on " + catalog.Identifier(explainDerivedAlias(&n.DerivedNode))
	tree.nodeType = "Worktable Scan"
	r.property(tree, "CTE Name", n.CTE.Name)
	r.property(tree, "Alias", explainDerivedAlias(&n.DerivedNode))
	if rows, ok := r.scope.worktables[n.CTE]; ok {
		in.sourceRows = rows
	}
}

func (r *Renderer) renderSet(tree *Tree, n *plan.SetNode) {
	tree.label = strings.ToUpper(n.Operation)
	tree.nodeType = "Set"
	r.property(tree, "Operation", strings.ToUpper(n.Operation))
	r.property(tree, "All", n.All)
	if n.All {
		tree.label += " ALL"
	}
}

func (r *Renderer) renderRecursiveUnion(tree *Tree, n *plan.RecursiveUnionNode) error {
	tree.label = "Recursive Union"
	tree.nodeType = "Recursive Union"
	r.property(tree, "All", n.All)
	if n.All {
		tree.label += " ALL"
	}
	if err := r.recursiveSearchDetails(tree, n); err != nil {
		return err
	}
	return r.recursiveCycleDetails(tree, n)
}

func (r *Renderer) recursiveSearchDetails(tree *Tree, n *plan.RecursiveUnionNode) error {
	if n.Search != nil {
		if n.Search.Syntax == nil {
			return fmt.Errorf("stuntgres: missing EXPLAIN search recipe")
		}
		direction := "DEPTH FIRST"
		if n.Search.Syntax.Breadth {
			direction = "BREADTH FIRST"
		}
		tree.details = append(
			tree.details,
			"SEARCH: "+direction+" BY "+explainIdentifiers(n.Search.Syntax.Keys)+" SET "+catalog.Identifier(n.Search.Syntax.Sequence.Text),
		)
		if r.options.Structured() {
			keys := make([]string, len(n.Search.Syntax.Keys))
			for i, key := range n.Search.Syntax.Keys {
				keys[i] = key.Text
			}
			r.property(tree, "Search", map[string]any{"Direction": direction, "Keys": keys, "Sequence": n.Search.Syntax.Sequence.Text})
		}
	}
	return nil
}

func (r *Renderer) recursiveCycleDetails(tree *Tree, n *plan.RecursiveUnionNode) error {
	if n.Cycle != nil {
		if n.Cycle.Syntax == nil {
			return fmt.Errorf("stuntgres: missing EXPLAIN cycle recipe")
		}
		mark, err := r.expression(n, n.Cycle.Mark)
		if err != nil {
			return err
		}
		fallback, err := r.expression(n, n.Cycle.Fallback)
		if err != nil {
			return err
		}
		tree.details = append(
			tree.details,
			"CYCLE: "+explainIdentifiers(n.Cycle.Syntax.Keys)+" SET "+catalog.Identifier(
				n.Cycle.Syntax.Mark.Text,
			)+" TO "+mark+" DEFAULT "+fallback+" USING "+catalog.Identifier(
				n.Cycle.Syntax.Path.Text,
			),
		)
		if r.options.Structured() {
			keys := make([]string, len(n.Cycle.Syntax.Keys))
			for i, key := range n.Cycle.Syntax.Keys {
				keys[i] = key.Text
			}
			r.property(
				tree,
				"Cycle",
				map[string]any{"Keys": keys, "Mark": n.Cycle.Syntax.Mark.Text, "Value": mark, "Default": fallback, "Path": n.Cycle.Syntax.Path.Text},
			)
		}
	}
	return nil
}

func (r *Renderer) renderLimit(tree *Tree, n *plan.LimitNode) error {
	tree.label = "Limit"
	tree.nodeType = "Limit"
	r.property(tree, "With Ties", n.WithTies)
	if n.WithTies {
		tree.label += " WITH TIES"
	}
	if err := r.detailProperty(tree, "Offset", n.Offset, n.Child); err != nil {
		return err
	}
	return r.detailProperty(tree, "Count", n.Count, n.Child)
}

func (r *Renderer) renderRowLock(tree *Tree, n *plan.RowLockNode) {
	tree.label = "Row Lock"
	tree.nodeType = "Row Lock"
	for i, mark := range n.Marks {
		if mark.Mode == 0 {
			continue
		}
		mode := map[lock.Mode]string{
			lock.ForUpdate:      "FOR UPDATE",
			lock.ForNoKeyUpdate: "FOR NO KEY UPDATE",
			lock.ForShare:       "FOR SHARE",
			lock.ForKeyShare:    "FOR KEY SHARE",
		}[mark.Mode]
		wait := "WAIT"
		if mark.Wait == parser.RowLockNowait {
			wait = "NOWAIT"
		} else if mark.Wait == parser.RowLockSkip {
			wait = "SKIP LOCKED"
		}
		target := fmt.Sprintf("source %d", i+1)
		if source := r.scope.occurrences[i]; source != nil {
			target = catalog.Identifier(source.RangeName)
		}
		tree.details = append(tree.details, mode+" OF "+target+" "+wait)
		if r.options.Structured() {
			rawTarget := ""
			if source := r.scope.occurrences[i]; source != nil {
				rawTarget = source.RangeName
			}
			r.repeated(tree, "Row Marks", map[string]any{"Mode": mode, "Source": i + 1, "Alias": rawTarget, "Wait": wait})
		}
	}
}

func (r *Renderer) renderWindow(tree *Tree, n *plan.WindowNode) error {
	tree.label = "Window"
	tree.nodeType = "Window"
	for i, call := range n.Calls {
		if call.AnalysisOnly {
			continue
		}
		text, err := r.windowCall(n, i)
		if err != nil {
			return err
		}
		tree.details = append(tree.details, "Window: "+text)
		r.repeated(tree, "Window", text)
	}
	return nil
}

func (r *Renderer) renderFunctionFrom(tree *Tree, n *plan.FunctionFromNode) error {
	tree.label = "Function Scan"
	tree.nodeType = "Function Scan"
	if n.Ordinality {
		tree.details = append(tree.details, "Ordinality: true")
		r.property(tree, "Ordinality", true)
	}
	if n.Correlated {
		tree.details = append(tree.details, "Lateral: correlated function input")
		r.property(tree, "Lateral", "correlated function input")
	}
	context := plan.Node(n)
	if n.Correlated && r.scope.frames[n.Frame] != nil {
		context = r.scope.frames[n.Frame]
	}
	return r.listProperty(tree, "Functions", n.Calls, context)
}

func (r *Renderer) renderSetProject(tree *Tree, n *plan.SetProjectNode) error {
	tree.label = "Set Project"
	tree.nodeType = "Set Project"
	return r.listProperty(tree, "Functions", n.Calls, n.Child)
}
