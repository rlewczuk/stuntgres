package explain

import (
	"fmt"
	"maps"
	"strings"

	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/view"
	"stuntgres/internal/parser"
)

type mutationFrame struct {
	label           string
	target          *plan.SourceNode
	source          plan.Node
	candidateSource plan.Node
	predicate       expr.Expr
}

func (r *Renderer) mutationPolicyScope(statement parser.Statement, binding *analyze.Binding) {
	r.scope.policyReads, r.scope.policyReturning = binding.Returning != nil ||
		len(binding.UsedColumns) != 0 ||
		binding.SystemAttributeRead ||
		binding.WholeRowRead, binding.Returning != nil
	if binding.ViewWrite != nil {
		r.scope.policyReads = r.scope.policyReads ||
			len(view.ViewWriteOf(binding.ViewWrite).Logical.UsedColumns) != 0 ||
			view.ViewWriteOf(binding.ViewWrite).Logical.SystemAttributeRead ||
			view.ViewWriteOf(binding.ViewWrite).Logical.WholeRowRead
	}
	r.scope.policyPrincipal = access.RowSecurityPrincipal(r.scope.auth.State.CurrentUser, r.scope.auth.InvokerRole(), view.RowSecurityLayers(r.scope.auth.Catalog, *binding))
	r.scope.policyTarget = binding.Ref.Address
	r.scope.policyCommand = catalog.PolicySelect
	r.scope.targetOnly = false
	switch syntax := statement.(type) {
	case *parser.Update:
		r.scope.policyCommand, r.scope.targetOnly = catalog.PolicyUpdate, syntax.Only
	case *parser.Delete:
		r.scope.policyCommand, r.scope.targetOnly = catalog.PolicyDelete, syntax.Only
	}
}

func (r *Renderer) mutationFrameOf(statement parser.Statement, binding *analyze.Binding, target *plan.SourceNode, synthetic []plan.Node) (mutationFrame, []plan.Node, error) {
	var source plan.Node
	var predicate expr.Expr
	label := ""
	switch syntax := statement.(type) {
	case *parser.Insert:
		label = "Insert"
		if syntax.Alias.Text != "" {
			target.RangeName = syntax.Alias.Text
		}
		if binding.Query != nil {
			source = binding.Query.Root
		} else if len(binding.Expressions) != 0 {
			source = &plan.ValuesNode{Rows: binding.Expressions}
		} else {
			source = &plan.SingletonNode{}
		}
		if r.options.Debug && binding.Query == nil {
			synthetic = append(synthetic, source)
		}
		if syntax.DefaultValues {
			label += " DEFAULT VALUES"
		}
	case *parser.Update:
		label, source, predicate = "Update", target, binding.Predicate
		if r.options.Debug {
			synthetic = append(synthetic, target)
		}
		if syntax.Alias.Text != "" {
			target.RangeName = syntax.Alias.Text
		}
		if binding.Update != nil {
			predicate = binding.Update.Predicate
			source = explainCandidateJoin(target, binding.Update.From, nil, parser.JoinInner)
			if r.options.Debug && source != target {
				synthetic = append(synthetic, source)
			}
		}
	case *parser.Delete:
		label, predicate = "Delete", binding.Predicate
		if syntax.Alias.Text != "" {
			target.RangeName = syntax.Alias.Text
		}
		source = explainCandidateJoin(target, binding.Delete.Using, nil, parser.JoinInner)
		if r.options.Debug {
			synthetic = append(synthetic, target)
			if source != target {
				synthetic = append(synthetic, source)
			}
		}
	case *parser.Merge:
		label = "Merge"
		if syntax.Alias.Text != "" {
			target.RangeName = syntax.Alias.Text
		}
		if binding.Merge == nil {
			return mutationFrame{}, nil, fmt.Errorf("stuntgres: missing EXPLAIN MERGE binding")
		}
		kind := parser.JoinInner
		if binding.Merge.HasBySource && binding.Merge.HasByTarget {
			kind = parser.JoinFull
		} else if binding.Merge.HasBySource {
			kind = parser.JoinLeft
		} else if binding.Merge.HasByTarget {
			kind = parser.JoinRight
		}
		source = explainCandidateJoin(target, binding.Merge.Source, binding.Merge.On, kind)
		if r.options.Debug {
			synthetic = append(synthetic, target, source)
		}
	default:
		return mutationFrame{}, nil, fmt.Errorf("stuntgres: invalid EXPLAIN mutation binding")
	}
	candidateSource := source
	if predicate != nil {
		source = &plan.FilterNode{QuerySchema: plan.QuerySchema(source.Schema()), Child: source, Predicate: predicate}
		if r.options.Debug {
			synthetic = append(synthetic, source)
		}
	}
	return mutationFrame{label: label, target: target, source: source, candidateSource: candidateSource, predicate: predicate}, synthetic, nil
}

func (r *Renderer) foreignDirect(modificationTree *Tree, statement parser.Statement, binding *analyze.Binding) (bool, error) {
	directForeign := false
	if binding.Relation.Foreign != nil {
		var operation catalog.ForeignModifyOperation
		supported := true
		switch statement.(type) {
		case *parser.Insert:
			operation = catalog.ForeignInsert
		case *parser.Update:
			operation = catalog.ForeignUpdate
		case *parser.Delete:
			operation = catalog.ForeignDelete
		default:
			supported = false
		}
		if supported {
			if r.Observation == nil {
				if err := r.foreignModifyRelock(modificationTree, binding, operation); err != nil {
					return false, err
				}
				directForeign = r.scope.postgresModify != nil && r.scope.postgresModify.Spec.Direct != nil
			} else if operation == catalog.ForeignUpdate || operation == catalog.ForeignDelete {
				var err error
				directForeign, err = r.foreignModifyDirectAnalyze(binding, operation)
				if err != nil {
					return false, err
				}
			}
		}
	}
	return directForeign, nil
}

func (r *Renderer) mutationChild(statement parser.Statement, binding *analyze.Binding, frame mutationFrame, directForeign bool, synthetic []plan.Node) (*Tree, error) {
	var child *Tree
	var err error
	if directForeign {
		// Direct stock UPDATE/DELETE sends one remote command with no local scan or filter node.
	} else if binding.CurrentOf != "" {
		child = &Tree{
			label:    "Cursor Locator on " + r.objectName(binding.Relation.Namespace(), binding.Relation.Name()),
			nodeType: "Cursor Locator",
			estimate: plan.ExplainEstimate{Rows: 1, Cost: 1},
		}
		r.relationProperties(child, binding.Relation, frame.target.RangeName)
		if err = r.sourceDetails(child, frame.target, binding.Relation); err != nil {
			return nil, err
		}
		if child.restriction != nil {
			child.estimate, err = plan.EstimateExplainNode(&plan.FilterNode{Predicate: child.restriction}, []plan.ExplainEstimate{child.estimate}, 0)
		}
	} else {
		child, err = r.node(frame.source, synthetic...)
	}
	if err != nil {
		return nil, err
	}
	if child != nil {
		switch statement.(type) {
		case *parser.Insert:
			if binding.Query == nil {
				child.dml = r.DML.Role(exec.DMLInsertInput)
			}
		case *parser.Update, *parser.Delete:
			if binding.CurrentOf != "" {
				child.dml = r.DML.Role(exec.DMLCursorLocator)
			} else {
				child.measureDML(frame.target, r.DML.Role(exec.DMLTargetScan))
				if frame.candidateSource != frame.target {
					child.measureDML(frame.candidateSource, r.DML.Role(exec.DMLCandidateJoin))
				}
				if frame.predicate != nil {
					child.dml = r.DML.Role(exec.DMLPredicate)
				}
			}
		case *parser.Merge:
			child.dml = r.DML.Role(exec.DMLMergeCandidates)
			child.measureDML(frame.target, r.DML.Role(exec.DMLMergeTarget))
		}
	}
	return child, nil
}

func (r *Renderer) mutationCommandTree(statement parser.Statement, binding *analyze.Binding, frame mutationFrame, child, modificationTree *Tree, directForeign bool) *Tree {
	var tree *Tree
	if directForeign {
		tree = &Tree{
			label:    "Foreign " + frame.label + " on " + r.objectName(binding.Relation.Namespace(), binding.Relation.Name()),
			nodeType: "Foreign " + frame.label,
			estimate: plan.ExplainEstimate{Rows: 0, Cost: 1},
			Actual:   r.DML.CommandActual(),
		}
	} else {
		tree = &Tree{
			label:    frame.label + " on " + r.objectName(binding.Relation.Namespace(), binding.Relation.Name()),
			children: []*Tree{child},
			estimate: plan.ExplainMutationEstimate(child.estimate, binding.Returning != nil),
			Actual:   r.DML.CommandActual(),
		}
	}
	tree.properties = modificationTree.properties
	if r.options.Debug {
		tree.commandDebug = map[string]any{"Relation OID": uint32(binding.Ref.Address.ObjectID), "Returning Target List": []string{}}
	}
	if !directForeign {
		switch syntax := statement.(type) {
		case *parser.Insert:
			tree.nodeType = "Insert"
			if syntax.DefaultValues {
				r.property(tree, "Default Values", true)
			}
		case *parser.Update:
			tree.nodeType = "Update"
		case *parser.Delete:
			tree.nodeType = "Delete"
		case *parser.Merge:
			tree.nodeType = "Merge"
		}
	}
	r.relationProperties(tree, binding.Relation, frame.target.RangeName)
	tree.details = append(tree.details, modificationTree.details...)
	return tree
}

func (r *Renderer) mutationHeaderDetails(tree *Tree, binding *analyze.Binding, frame mutationFrame, child *Tree, original *catalog.Relation, directForeign bool) error {
	if directForeign && frame.predicate != nil {
		text, err := r.expression(frame.source, frame.predicate)
		if err != nil {
			return err
		}
		tree.details = append(tree.details, "Filter: "+text)
		r.property(tree, "Filter", text)
	}
	if original != binding.Relation {
		tree.details = append(tree.details, "Writable View: "+r.objectName(original.Namespace(), original.Name()))
		if r.options.Structured() {
			writable := &Tree{}
			r.relationProperties(writable, original, original.Name())
			r.property(tree, "Writable View", writable.properties)
		}
	}
	if r.options.Costs && child != nil {
		tree.details = append(tree.details, fmt.Sprintf("Estimated candidates: %.0f", child.estimate.RoundedRows()))
		r.property(tree, "Estimated Candidates", child.estimate.RoundedRows())
	}
	if binding.CurrentOf != "" {
		tree.details = append(tree.details, "CURRENT OF: "+catalog.Identifier(binding.CurrentOf))
		r.property(tree, "Current Of", binding.CurrentOf)
	}
	return nil
}

func (r *Renderer) targetColumnsDetails(tree *Tree, binding *analyze.Binding) {
	if len(binding.Targets) == 0 {
		return
	}
	var targets []string
	var rawTargets []string
	for _, index := range binding.Targets {
		targets = append(targets, catalog.Identifier(binding.Relation.Columns[index].Name))
		if r.options.Structured() {
			rawTargets = append(rawTargets, binding.Relation.Columns[index].Name)
		}
	}
	tree.details = append(tree.details, "Target Columns: "+strings.Join(targets, ", "))
	r.property(tree, "Target Columns", rawTargets)
}

func (r *Renderer) insertDefaultsDetails(tree *Tree, binding *analyze.Binding, source plan.Node) error {
	for i, expression := range binding.Insert.Defaults {
		if expression == nil {
			continue
		}
		text, err := r.expression(source, expression)
		if err != nil {
			return err
		}
		name := fmt.Sprintf("column %d", i+1)
		if i < len(binding.Relation.Columns) {
			name = catalog.Identifier(binding.Relation.Columns[i].Name)
		}
		tree.details = append(tree.details, "DEFAULT "+name+": "+text)
		if r.options.Structured() {
			column := fmt.Sprintf("column %d", i+1)
			if i < len(binding.Relation.Columns) {
				column = binding.Relation.Columns[i].Name
			}
			r.repeated(tree, "Defaults", map[string]any{"Column": column, "Expression": text})
		}
	}
	return nil
}

func (r *Renderer) insertConflictTree(tree *Tree, statement parser.Statement, binding *analyze.Binding, target *plan.SourceNode) error {
	conflict := binding.Insert.Conflict
	if conflict == nil {
		return nil
	}
	tree.details = append(tree.details, "On Conflict: DO NOTHING")
	r.property(tree, "Conflict Action", "DO NOTHING")
	if conflict.Update != nil {
		tree.details[len(tree.details)-1] = "On Conflict: DO UPDATE"
		r.property(tree, "Conflict Action", "DO UPDATE")
		conflictSource := explainCandidateJoin(
			target,
			&plan.SourceNode{QuerySchema: target.QuerySchema, Ref: binding.Ref, Occurrence: -1, RangeName: "excluded"},
			nil,
			parser.JoinInner,
		)
		saved := r.scope
		r.scope.frames = maps.Clone(saved.frames)
		r.scope.frames[1] = conflictSource
		err := r.assignments(tree, conflictSource, binding.Relation, conflict.UpdateTargets, conflict.Update)
		r.scope = saved
		if err != nil {
			return err
		}
	}
	var err error
	for _, key := range conflict.Keys {
		text := ""
		if key.Expression != nil {
			text, err = r.expression(target, key.Expression)
		} else {
			text, err = storedAttribute(binding.Relation, key.Attribute)
		}
		if err != nil {
			return err
		}
		tree.details = append(tree.details, "Conflict Arbiter: "+text)
		r.repeated(tree, "Conflict Arbiter", text)
	}
	if conflict.Constraint.ObjectID != 0 {
		// Relation-local constraints are not catalog Descriptor entries.
		// The binder resolved this raw name to Constraint before rendering.
		syntax, ok := statement.(*parser.Insert)
		if !ok || syntax.Conflict == nil || syntax.Conflict.Constraint.Text == "" {
			return fmt.Errorf("stuntgres: missing EXPLAIN conflict constraint syntax")
		}
		name := syntax.Conflict.Constraint.Text
		tree.details = append(tree.details, "Conflict Constraint: "+catalog.Identifier(name))
		r.property(tree, "Conflict Constraint", name)
	}
	if conflict.Predicate != nil {
		text, err := r.expression(target, conflict.Predicate)
		if err != nil {
			return err
		}
		tree.details = append(tree.details, "Conflict Predicate: "+text)
		r.property(tree, "Conflict Predicate", text)
	}
	return nil
}

func (r *Renderer) mergeActionsTree(tree *Tree, binding *analyze.Binding, source plan.Node, target *plan.SourceNode) error {
	for _, arm := range binding.Merge.Arms {
		if err := r.mergeArmTree(tree, binding, arm, source, target); err != nil {
			return err
		}
	}
	return nil
}

func (r *Renderer) mergeArmTree(tree *Tree, binding *analyze.Binding, arm analyze.MergeArm, source plan.Node, target *plan.SourceNode) error {
	match := "NOT MATCHED BY TARGET"
	if arm.Match == parser.MergeMatched {
		match = "MATCHED"
	} else if arm.Match == parser.MergeNotMatchedBySource {
		match = "NOT MATCHED BY SOURCE"
	}
	armTree := tree
	if r.options.Structured() {
		armTree = &Tree{}
	}
	r.property(armTree, "Match", match)
	if arm.Condition != nil {
		condition, err := r.expression(source, arm.Condition)
		if err != nil {
			return err
		}
		match += " AND " + condition
		r.property(armTree, "Condition", condition)
	}
	action := map[parser.MergeAction]string{
		parser.MergeInsertAction:  "INSERT",
		parser.MergeUpdateAction:  "UPDATE",
		parser.MergeDeleteAction:  "DELETE",
		parser.MergeNothingAction: "DO NOTHING",
	}[arm.Action]
	tree.details = append(tree.details, "When "+match+" THEN "+action)
	r.property(armTree, "Action", action)
	if arm.Input.Update != nil {
		if err := r.assignments(armTree, source, binding.Relation, arm.Input.Targets, arm.Input.Update); err != nil {
			return err
		}
		if armTree != tree {
			tree.details = append(tree.details, armTree.details...)
		}
	}
	for _, row := range arm.Input.Expressions {
		parts, err := r.valueParts(source, row)
		if err != nil {
			return err
		}
		tree.details = append(tree.details, "Insert Values: "+strings.Join(parts, ", "))
		r.repeated(armTree, "Insert Values", parts)
	}
	if arm.Action == parser.MergeInsertAction || arm.Action == parser.MergeUpdateAction {
		command := catalog.PolicyInsert
		if arm.Action == parser.MergeUpdateAction {
			command = catalog.PolicyUpdate
		}
		before := len(armTree.details)
		if err := r.rowSecurityCheck(armTree, target, binding.Relation, command); err != nil {
			return err
		}
		if armTree != tree {
			tree.details = append(tree.details, armTree.details[before:]...)
		}
	}
	if r.options.Structured() {
		columns := make([]string, len(arm.Input.Targets))
		for i, target := range arm.Input.Targets {
			columns[i] = binding.Relation.Columns[target].Name
		}
		r.property(armTree, "Target Columns", columns)
		r.repeated(tree, "Merge Arms", armTree.properties)
	}
	return nil
}

func (r *Renderer) returningTree(tree *Tree, statement parser.Statement, binding *analyze.Binding, frame mutationFrame) error {
	if binding.Returning == nil {
		return nil
	}
	returningSource := frame.source
	if _, insert := statement.(*parser.Insert); insert {
		// INSERT's input query is not its produced target row.
		returningSource = frame.target
	}
	// UPDATE/DELETE/MERGE retain the candidate's combined source frame,
	// including the lexical owner captured by RETURNING subplans.
	r.scope.frames[1] = returningSource
	parts, err := r.expressionParts(returningSource, binding.Returning.Expressions)
	if err != nil {
		return err
	}
	tree.details = append(tree.details, "RETURNING: "+strings.Join(parts, ", "))
	r.property(tree, "Returning", parts)
	if r.options.Debug {
		tree.commandDebug["Returning Target List"] = parts
	}
	return nil
}
