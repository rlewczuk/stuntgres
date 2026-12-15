package explain

import (
	"database/sql/driver"
	"fmt"
	"maps"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// Bound graphs are borrowed only by this Describe/Execute activation. They are
// deliberately not part of Description, a portal, or the prepared fold owner.
type Bound struct {
	Binding analyze.Binding
	Rules   *view.RuleProgram
}

func (r *Renderer) Command(statement parser.Statement, bound Bound) ([]string, error) {
	var trees []*Tree
	if bound.Rules != nil {
		if err := analyze.CheckBinding(r.scope.auth.full, bound.Binding, statement); err != nil {
			return nil, err
		}
		if len(bound.Rules.Commands) == 0 {
			tree := &Tree{label: "Rewrite: nothing", nodeType: "Rewrite"}
			r.property(tree, "Action", "nothing")
			trees = append(trees, tree)
		}
		for _, command := range bound.Rules.Commands {
			saved := r.scope
			r.scope.auth = authorityOf(ruleAuthority(command.Auth))
			tree, err := r.binding(command.Syntax, command.Binding)
			r.scope = saved
			if err != nil {
				return nil, err
			}
			tree.details = append([]string{"Rule rewrite command"}, tree.details...)
			r.property(tree, "Rule Rewrite Command", true)
			trees = append(trees, tree)
		}
		if len(bound.Rules.Commands) != 0 {
			rewrite := &Tree{label: "Rule Rewrite", nodeType: "Rule Rewrite", children: trees}
			for i, command := range trees {
				rewrite.estimate.Cost = min(plan.ExplainEstimateLimit, rewrite.estimate.Cost+command.estimate.Cost)
				if i == bound.Rules.Returning {
					rewrite.estimate.Rows = command.estimate.Rows
				}
			}
			trees = []*Tree{rewrite}
		}
	} else {
		tree, err := r.binding(statement, bound.Binding)
		if err != nil {
			return nil, err
		}
		trees = append(trees, tree)
	}
	// Expressions discover subplans in lexical presentation order. Processing
	// may discover nested subplans; the dynamic length deliberately includes them.
	for i := 0; i < len(r.subplans); i++ {
		subplan := r.subplans[i]
		saved := r.scope
		r.scope.foreignOwners = maps.Clone(subplan.foreignOwners)
		r.scope.foreign, r.scope.rowMarked, r.scope.inheritedMark = subplan.foreign, subplan.rowMarked, subplan.inheritedMark
		r.scope.image, r.scope.policyTarget = subplan.image, subplan.policyTarget
		r.scope.frames, r.scope.occurrences, r.scope.auth, r.scope.leaves = maps.Clone(subplan.frames), maps.Clone(subplan.occurrences), subplan.auth, subplan.leaves
		tree, err := r.query(subplan.query)
		r.scope = saved
		if err != nil {
			return nil, err
		}
		wrapper := &Tree{label: subplan.label, nodeType: "SubPlan", children: []*Tree{tree}, estimate: tree.estimate}
		r.property(wrapper, "Subplan Name", subplan.label)
		trees = append(trees, wrapper)
	}
	trees = append(trees, r.producers...)
	if len(trees) != 0 {
		total := trees[0].estimate
		for _, auxiliary := range trees[1:] {
			total.Cost = min(plan.ExplainEstimateLimit, total.Cost+auxiliary.estimate.Cost)
		}
		trees[0].estimate = total
	}
	if r.options.Debug {
		numberDebug(trees)
	}
	if err := r.captureRanges(statement, bound); err != nil {
		return nil, err
	}
	r.trees = trees
	if r.Observation != nil || r.options.Structured() {
		return nil, nil
	}
	return r.Render(), nil
}

// SetForeignParameters supplies the statement's typed parameter frame and its
// provider export for foreign planning.
func (r *Renderer) SetForeignParameters(export exec.ForeignValueExporter, typed []sqltype.Value, values []driver.Value) {
	r.exportValue, r.typedParameters, r.parameters.Values = export, typed, values
}

// CommandTree is the command's presentation root, or nil when it has none.
func (r *Renderer) CommandTree() *Tree {
	if len(r.trees) == 0 {
		return nil
	}
	return r.trees[0]
}

// MarkRuleRewrite labels the command as a rule's rewritten action.
func (r *Renderer) MarkRuleRewrite() {
	if len(r.trees) == 0 {
		return
	}
	r.trees[0].details = append([]string{"Rule rewrite command"}, r.trees[0].details...)
	r.property(r.trees[0], "Rule Rewrite Command", true)
}

// PresentedNodes lists borrowed plan identities in presentation order for core's
// actual-owner tests and ExplainObservationForTest (the recorded T6 seam).
func (r *Renderer) PresentedNodes() []plan.Node {
	var nodes []plan.Node
	var visit func(*Tree)
	visit = func(tree *Tree) {
		if tree.node != nil {
			nodes = append(nodes, tree.node)
		}
		for _, child := range tree.children {
			visit(child)
		}
	}
	for _, tree := range r.trees {
		visit(tree)
	}
	return nodes
}

// measureDML attaches a real producer role only to its designated adapter.
// Accepted source identities continue to use their ordinary stage records.
func (tree *Tree) measureDML(adapter plan.Node, measurement *exec.DMLMeasurement) {
	if tree.node == adapter {
		tree.dml = measurement
		return
	}
	for _, child := range tree.children {
		child.measureDML(adapter, measurement)
	}
}

// Render returns the TEXT lines of the presentation.
func (r *Renderer) Render() []string {
	var lines []string
	for _, tree := range r.trees {
		r.lines(tree, 0, &lines)
	}
	if r.rangeTable != nil {
		lines = append(lines, "Embedded Range Table:")
		rangeLines(r.rangeTable, "  ", "", &lines)
	}
	if r.options.Costs {
		lines = append(lines, "Estimates: logical heuristics; not execution measurements")
	}
	if r.Observation != nil && !r.SuppressActual {
		lines = append(lines, "Measurements: emitted rows and active elapsed milliseconds per loop; elapsed includes child work, sums parallel worker plus leader work, excludes consumer idle time and transaction publication")
	}
	return lines
}

func (r *Renderer) cte(definition *plan.CTEDefinition, query *plan.Query) (*Tree, error) {
	if tree, ok := r.ctes[definition]; ok {
		return tree, nil
	}
	if query == nil {
		query = definition.Query
	}
	previousDML := r.DML
	r.DML = nil
	var commandOwner *exec.CTEInvocation
	if definition.Mutation != nil {
		owner := r.CTEs
		for owner != nil && owner.Frame != definition.Owner {
			owner = owner.Parent
		}
		r.DML = owner.DMLFor(definition)
		commandOwner = owner
	}
	defer func() { r.DML = previousDML }()
	tree := &Tree{label: "CTE " + catalog.Identifier(definition.Name), nodeType: "CTE"}
	r.property(tree, "CTE Name", definition.Name)
	r.ctes[definition] = tree
	saved := r.scope
	defer func() { r.scope = saved }()
	if owner, ok := r.scope.foreignOwners[definition.Owner]; ok {
		r.scope.foreign = owner
	}
	r.scope.frames, r.scope.occurrences = maps.Clone(saved.frames), maps.Clone(saved.occurrences)
	var child *Tree
	var err error
	if rewrite := r.rewrites[definition]; rewrite != nil {
		if mutation, ok := analyze.MutationBinding(definition); ok {
			if err := analyze.CheckBinding(ruleAuthority(rewrite.Caller), *mutation, definition.Statement); err != nil {
				return nil, err
			}
		}
		r.scope.auth = authorityOf(ruleAuthority(rewrite.Command.Auth))
		child, err = r.binding(rewrite.Command.Syntax, rewrite.Command.Binding)
	} else if mutation, ok := definition.Mutation.(*analyze.Binding); ok {
		child, err = r.binding(definition.Statement, *mutation)
	} else {
		child, err = r.query(query)
	}
	if err != nil {
		return nil, err
	}
	if definition.Mutation != nil && r.Observation != nil {
		child.cteOwner, child.cteDefinition = commandOwner, definition
	}
	tree.children, tree.estimate = []*Tree{child}, child.estimate
	tree.Actual = child.Actual
	if definition.Mutation == nil && r.Observation != nil && !r.SuppressActual {
		tree.actualChild = child
	}
	r.producers = append(r.producers, tree)
	return tree, nil
}

func (r *Renderer) binding(statement parser.Statement, binding analyze.Binding) (*Tree, error) {
	if err := analyze.CheckBinding(r.scope.auth.full, binding, statement); err != nil {
		return nil, err
	}
	saved := r.scope
	defer func() { r.scope = saved }()
	r.scope.leaves = binding.QuerySources
	if rewrites := view.RuleCTEsOf(binding.Rule.CTEs); len(rewrites) != 0 {
		if r.rewrites == nil {
			r.rewrites = make(view.RuleCTECommands)
		}
		maps.Copy(r.rewrites, rewrites)
	}
	for _, definition := range binding.CTEs {
		if definition.Mutation != nil {
			if _, err := r.cte(definition, nil); err != nil {
				return nil, err
			}
		}
	}
	if _, selectStatement := statement.(*parser.Select); selectStatement {
		return r.query(binding.Query)
	}
	original := binding.Relation
	binding = view.PhysicalBinding(binding)
	if binding.Relation == nil {
		return nil, fmt.Errorf("stuntgres: missing EXPLAIN mutation target")
	}
	target := &plan.SourceNode{QuerySchema: plan.QuerySchema(binding.Relation.Columns), Ref: binding.Ref, Occurrence: -1, RangeName: binding.Relation.Name()}
	r.mutationPolicyScope(statement, &binding)
	// These adapters describe DML candidate frames; they are not bound nodes.
	// Keep their identities out of DEBUG without a graph registry/allocation.
	var adapters [3]plan.Node // target, candidate join, predicate; INSERT needs only its literal adapter.
	frame, synthetic, err := r.mutationFrameOf(statement, &binding, target, adapters[:0])
	if err != nil {
		return nil, err
	}
	source := frame.source
	r.register(source)
	// Mutation expressions use the same target-plus-FROM candidate frame as
	// their binder, not a fabricated independent SELECT projection.
	r.scope.frames[1] = source
	r.scope.modifyIdentity, r.scope.postgresModify = nil, nil
	modificationTree := &Tree{}
	directForeign, err := r.foreignDirect(modificationTree, statement, &binding)
	if err != nil {
		return nil, err
	}
	child, err := r.mutationChild(statement, &binding, frame, directForeign, synthetic)
	if err != nil {
		return nil, err
	}
	tree := r.mutationCommandTree(statement, &binding, frame, child, modificationTree, directForeign)
	if err := r.mutationHeaderDetails(tree, &binding, frame, child, original, directForeign); err != nil {
		return nil, err
	}
	r.targetColumnsDetails(tree, &binding)
	if err := r.insertDefaultsDetails(tree, &binding, source); err != nil {
		return nil, err
	}
	if binding.Update != nil {
		if err := r.assignments(tree, source, binding.Relation, binding.Targets, binding.Update); err != nil {
			return nil, err
		}
	}
	if err := r.insertConflictTree(tree, statement, &binding, target); err != nil {
		return nil, err
	}
	if binding.Merge != nil {
		if err := r.mergeActionsTree(tree, &binding, source, target); err != nil {
			return nil, err
		}
	}
	switch statement.(type) {
	case *parser.Insert:
		if err := r.rowSecurityCheck(tree, target, binding.Relation, catalog.PolicyInsert); err != nil {
			return nil, err
		}
	case *parser.Update:
		if err := r.rowSecurityCheck(tree, target, binding.Relation, catalog.PolicyUpdate); err != nil {
			return nil, err
		}
	}
	if err := r.returningTree(tree, statement, &binding, frame); err != nil {
		return nil, err
	}
	return tree, nil
}

func explainCandidateJoin(target, source plan.Node, predicate expr.Expr, kind parser.JoinKind) plan.Node {
	if source == nil {
		return target
	}
	schema := append(append(plan.QuerySchema(nil), target.Schema()...), source.Schema()...)
	return &plan.JoinNode{
		QuerySchema: schema,
		Kind:        kind,
		Left:        target,
		Right:       source,
		Predicate:   predicate,
		LeftWidth:   len(target.Schema()),
		RightWidth:  len(source.Schema()),
		Frame:       1,
	}
}

func storedAttribute(relation *catalog.Relation, attribute int32) (string, error) {
	for i, current := range relation.Attributes {
		if current == attribute {
			return catalog.Identifier(relation.Columns[i].Name), nil
		}
	}
	return "", fmt.Errorf("stuntgres: missing EXPLAIN attribute")
}

func (r *Renderer) assignments(tree *Tree, source plan.Node, relation *catalog.Relation, targets []int, update *analyze.UpdateBinding) error {
	saved := r.scope
	r.scope.assignmentRoots = update.Assignments
	defer func() { r.scope = saved }()
	for i, expression := range update.Assignments {
		if i >= len(targets) || targets[i] < 0 || targets[i] >= len(relation.Columns) {
			return fmt.Errorf("stuntgres: invalid EXPLAIN assignment target")
		}
		name := catalog.Identifier(relation.Columns[targets[i]].Name)
		if i < len(update.ArrayTargets) && update.ArrayTargets[i] != nil {
			text, err := r.assignmentTarget(source, name, update.ArrayTargets[i])
			if err != nil {
				return err
			}
			name = text
		}
		text := "DEFAULT"
		if expression != nil {
			var err error
			text, err = r.expression(source, expression)
			if err != nil {
				return err
			}
			// Domain defaults are already bound assignment recipes, not nil
			// DEFAULT requests. Preserve their origin without deparsing twice.
			if r.options.Structured() && i < len(update.DefaultOrigins) && update.DefaultOrigins[i].Requested {
				r.repeated(tree, "Defaults", map[string]any{"Column": relation.Columns[targets[i]].Name, "Target": name, "Expression": text})
			}
		} else {
			defaultExpression, _ := analyze.ColumnDefault(r.scope.auth.Catalog, relation, targets[i])
			if generation, ok := relation.ColumnMeta.Generations[relation.Attributes[targets[i]]]; ok {
				defaultExpression = generation.Planned
			}
			if defaultExpression != nil {
				defaultSQL, err := r.expression(source, defaultExpression)
				if err != nil {
					return err
				}
				tree.details = append(tree.details, "DEFAULT "+name+": "+defaultSQL)
				if r.options.Structured() {
					r.repeated(tree, "Defaults", map[string]any{"Column": relation.Columns[targets[i]].Name, "Target": name, "Expression": defaultSQL})
				}
			}
		}
		tree.details = append(tree.details, "Assignment: "+name+" = "+text)
		if r.options.Structured() {
			r.repeated(tree, "Assignments", map[string]any{"Column": relation.Columns[targets[i]].Name, "Target": name, "Expression": text})
		}
	}
	if update.Predicate != nil {
		text, err := r.expression(source, update.Predicate)
		if err != nil {
			return err
		}
		tree.details = append(tree.details, "Action Filter: "+text)
		r.property(tree, "Action Filter", text)
	}
	return nil
}

func (r *Renderer) rowSecurityCheck(tree *Tree, target plan.Node, relation *catalog.Relation, command catalog.PolicyCommand) error {
	reads := r.scope.policyReads
	if command == catalog.PolicyInsert {
		reads = r.scope.policyReturning
	}
	condition, err := r.rowSecurity(relation, command, true, reads, r.scope.policyPrincipal)
	if err != nil || condition == nil {
		return err
	}
	saved := r.scope
	r.scope.frames = maps.Clone(saved.frames)
	r.scope.frames[1] = target
	text, err := r.expression(target, condition)
	r.scope = saved
	if err == nil {
		tree.details = append(tree.details, "Row Security Check: "+text)
		r.repeated(tree, "Row Security Checks", text)
	}
	return err
}

func (r *Renderer) assignmentTarget(source plan.Node, name string, target *plan.ArrayAssignmentTarget) (string, error) {
	for partial := target; partial != nil; partial = partial.Next {
		if partial.Attribute != 0 {
			name += "." + catalog.Identifier(partial.Name)
		}
		for _, subscript := range partial.Node.Subscripts {
			lower, upper := "", ""
			var err error
			if subscript.Lower != nil {
				lower, err = r.expression(source, subscript.Lower)
				if err != nil {
					return "", err
				}
			}
			if subscript.Upper != nil {
				upper, err = r.expression(source, subscript.Upper)
				if err != nil {
					return "", err
				}
			}
			if subscript.Slice {
				name += "[" + lower + ":" + upper + "]"
			} else {
				name += "[" + upper + "]"
			}
		}
	}
	return name, nil
}
