package stored

import (
	"fmt"
	"slices"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// ValidateDefinition is a publication/replacement shape check, not an invocation
// lookup. Reached commands separately check their own statement association.
func (p *RoutineProgram) ValidateDefinition(d *catalog.Procedure) error {
	if d.SQL == nil || !d.SQL.Standard || len(p.actions) != len(d.SQL.Statements) {
		return fmt.Errorf("stuntgres: invalid SQL-standard routine program")
	}
	if p.releaseTree != nil && p.standardReturn != d.SQL.StandardReturn {
		return fmt.Errorf("stuntgres: mismatched stored SQL-standard body representation")
	}
	if d.SQL.StandardReturn {
		if len(d.SQL.Statements) != 1 {
			return fmt.Errorf("stuntgres: invalid SQL-standard RETURN wrapper")
		}
		statement, ok := d.SQL.Statements[0].(*parser.Select)
		if !ok || !statement.RoutineReturn {
			return fmt.Errorf("stuntgres: missing SQL-standard RETURN syntax")
		}
	}
	for i, statement := range d.SQL.Statements {
		if p.actions[i].syntax != statement || p.actions[i].presentation == nil {
			return fmt.Errorf("stuntgres: mismatched SQL-standard command capture")
		}
		if inputs := p.actions[i].presentation.parts.RoutineInputs; len(inputs) != len(d.SQL.Inputs) {
			return fmt.Errorf("stuntgres: mismatched frozen routine formal namespace")
		} else {
			for j, input := range inputs {
				if input != d.SQL.Inputs[j] {
					return fmt.Errorf("stuntgres: mismatched frozen routine formal usage")
				}
			}
		}
	}
	return nil
}

func validateRoutineActionShape(action RuleAction) error {
	if err := visitRoutineWriteTargets(action.syntax, &action.binding, nil); err != nil {
		return err
	}
	syntax, merging := action.syntax.(*parser.Merge)
	if !merging {
		if action.binding.Merge != nil {
			return fmt.Errorf("stuntgres: unexpected routine MERGE capture")
		}
		return nil
	}
	merge := action.binding.Merge
	if merge == nil || merge.Source == nil || merge.On == nil || action.binding.Relation == nil || len(merge.Arms) != len(syntax.Arms) {
		return fmt.Errorf("stuntgres: incomplete routine MERGE capture")
	}
	for i, arm := range merge.Arms {
		if arm.Match != syntax.Arms[i].Match ||
			arm.Action != syntax.Arms[i].Action ||
			arm.Match > parser.MergeNotMatchedBySource ||
			arm.Action > parser.MergeNothingAction {
			return fmt.Errorf("stuntgres: mismatched routine MERGE arm")
		}
		switch arm.Action {
		case parser.MergeUpdateAction:
			if arm.Input.Relation == nil || arm.Input.Update == nil || len(arm.Input.Targets) != len(arm.Input.Update.Assignments) {
				return fmt.Errorf("stuntgres: incomplete routine MERGE UPDATE capture")
			}
		case parser.MergeInsertAction:
			if arm.Input.Relation == nil ||
				!syntax.Arms[i].DefaultValues && (len(arm.Input.Expressions) != 1 || len(arm.Input.Expressions[0]) != len(arm.Input.Targets)) {
				return fmt.Errorf("stuntgres: incomplete routine MERGE INSERT capture")
			}
		}
		for _, slot := range arm.Input.Targets {
			if arm.Input.Relation == nil || slot < 0 || slot >= len(arm.Input.Relation.Attributes) {
				return fmt.Errorf("stuntgres: invalid routine MERGE assignment target")
			}
		}
	}
	return nil
}

func visitRoutineWriteTargets(syntax parser.Statement, binding *analyze.Binding, visit func(catalog.ExpressionDependency)) error {
	var defaultValues, excluded bool
	switch command := syntax.(type) {
	case *parser.Insert:
		if command == nil {
			return fmt.Errorf("stuntgres: missing routine INSERT syntax")
		}
		defaultValues = command.DefaultValues
		excluded = command.Conflict != nil && command.Conflict.Update
	case *parser.Update:
		if command == nil {
			return fmt.Errorf("stuntgres: missing routine UPDATE syntax")
		}
	default:
		// MERGE action target lists are not definition column dependencies.
		return nil
	}
	relation := binding.Relation
	if relation == nil || binding.Ref.Address != relation.Address() {
		return fmt.Errorf("stuntgres: mismatched routine mutation destination")
	}
	dependency := catalog.ExpressionDependency{Ref: binding.Ref, Revision: relation.Revision(), Purpose: catalog.DefinitionDependency}
	capture := func(attribute int32) {
		dependency.Ref.Address.SubID = attribute
		visit(dependency)
	}
	targets := binding.Targets
	if excluded {
		conflict := binding.Insert.Conflict
		if conflict == nil || conflict.Update == nil || len(conflict.UpdateTargets) != len(conflict.Update.Assignments) {
			return fmt.Errorf("stuntgres: mismatched routine conflict update targets")
		}
		for _, slot := range conflict.UpdateTargets {
			if slot < 0 || slot >= len(relation.Attributes) || relation.Attributes[slot] <= 0 {
				return fmt.Errorf("stuntgres: invalid routine mutation target")
			}
		}
	}
	for _, slot := range targets {
		if slot < 0 || slot >= len(relation.Attributes) || relation.Attributes[slot] <= 0 {
			return fmt.Errorf("stuntgres: invalid routine mutation target")
		}
		if visit != nil && !defaultValues && !excluded {
			capture(relation.Attributes[slot])
		}
	}
	if excluded {
		// The checked DO UPDATE action owns an excluded row with every
		// attribute of the original destination, even if it never reads it.
		for _, attribute := range relation.Attributes {
			if attribute <= 0 {
				return fmt.Errorf("stuntgres: invalid routine mutation target")
			}
			if visit != nil {
				capture(attribute)
			}
		}
	}
	return nil
}

func validateRoutineModifiers(action RuleAction, read catalog.Read) error {
	var statements map[parser.Statement]bool
	err := VisitRuleModifiers(action.binding, func(definition *plan.CTEDefinition, mutation *analyze.Binding) error {
		presentation := action.modifierPresentations[definition.Statement]
		if presentation == nil || presentation.parts.ActionSyntax != definition.Statement || statements[definition.Statement] {
			return fmt.Errorf("stuntgres: mismatched routine modifier presentation")
		}
		if statements == nil {
			statements = make(map[parser.Statement]bool)
		}
		statements[definition.Statement] = true
		child := RuleAction{syntax: definition.Statement, binding: *mutation, presentation: presentation}
		if err := validateRoutineActionShape(child); err != nil {
			return err
		}
		if err := validateRoutineActionScalars(child, read); err != nil {
			return err
		}
		if read.State() == nil {
			return validateRoutineScalars(presentation, read)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(statements) != len(action.modifierPresentations) {
		return fmt.Errorf("stuntgres: extra routine modifier presentation")
	}
	var coverage *viewSourceCoverage
	if len(statements) != 0 && read.State() != nil {
		if err := validateRoutineSourceManifest(action); err != nil {
			return err
		}
		coverage = &viewSourceCoverage{leaves: action.presentation.parts.Sources, seen: make([]bool, len(action.presentation.parts.Sources))}
	}
	modifier := func(definition *plan.CTEDefinition) error {
		if !statements[definition.Statement] {
			return fmt.Errorf("stuntgres: orphan routine modifier scan")
		}
		return nil
	}
	check := func(presentation *View) error {
		if read.State() == nil {
			return nil // Full leaf/identity validation follows remapping.
		}
		return validateRoutinePresentation(read, presentation, modifier, coverage)
	}
	if err := check(action.presentation); err != nil {
		return err
	}
	for _, presentation := range action.modifierPresentations {
		if err := check(presentation); err != nil {
			return err
		}
	}
	if coverage != nil {
		for _, seen := range coverage.seen {
			if !seen {
				return fmt.Errorf("stuntgres: invalid routine source manifest")
			}
		}
	}
	return nil
}

func validateRoutineActionScalars(action RuleAction, read catalog.Read) error {
	if action.presentation == nil || action.presentation.parts.Query == nil {
		return fmt.Errorf("stuntgres: missing routine command presentation")
	}
	if _, selecting := action.syntax.(*parser.Select); selecting {
		if action.binding.Query == nil {
			return fmt.Errorf("stuntgres: missing routine SELECT capture")
		}
		return validateRoutineQueryScalars(action.binding.Query.Root, action.presentation.parts.RoutineInputs, read)
	}
	if insert, ok := action.syntax.(*parser.Insert); ok && insert.Source != nil && action.binding.Query != nil {
		return validateRoutineQueryScalars(action.binding.Query.Root, action.presentation.parts.RoutineInputs, read)
	}
	project, ok := action.presentation.parts.Query.Root.(*plan.ProjectNode)
	if !ok {
		return fmt.Errorf("stuntgres: missing routine mutation frame")
	}
	var defaultCells map[int]bool
	if insert, ok := action.syntax.(*parser.Insert); ok && insert.Source == nil && !insert.DefaultValues {
		insertWidth := len(action.binding.Targets)
		retained := action.binding.Insert.Rows
		if len(action.binding.Expressions) != len(insert.Rows) || len(retained) != len(insert.Rows) {
			return fmt.Errorf("stuntgres: mismatched routine INSERT rows")
		}
		for i, row := range action.binding.Expressions {
			if len(row) != insertWidth || len(retained[i]) != insertWidth {
				return fmt.Errorf("stuntgres: mismatched routine INSERT row width")
			}
		}
		for row := range retained {
			for col := range retained[row] {
				if routineInsertDefaultInRow(insert.Rows[row], retained[row], col) {
					if defaultCells == nil {
						defaultCells = make(map[int]bool)
					}
					defaultCells[row*insertWidth+col] = true
				}
			}
		}
	} else if update, ok := action.syntax.(*parser.Update); ok && action.binding.Update != nil {
		defaultCells = routineUpdateDefaultCells(action.binding.Relation, action.binding.Targets, action.binding.Update, update.Assignments, 0, nil)
	} else if merge, ok := action.syntax.(*parser.Merge); ok && action.binding.Merge != nil {
		var err error
		defaultCells, err = routineMergeDefaultCells(merge, action.binding)
		if err != nil {
			return err
		}
	}
	count := 0
	var failure error
	VisitRuleActionExpressions(action.binding, func(bound expr.Expr) {
		if failure != nil {
			return
		}
		if count >= len(project.Expressions) {
			failure = fmt.Errorf("stuntgres: mismatched routine mutation scalar capture")
			return
		}
		presented := project.Expressions[count]
		defaultValue := defaultCells[count]
		if (bound == nil) != defaultValue || (presented == nil) != defaultValue ||
			!defaultValue && bound.ResultUsage() != presented.ResultUsage() {
			failure = fmt.Errorf("stuntgres: mismatched routine mutation scalar capture")
			return
		}
		count++
		if defaultValue {
			return
		}
		failure = validateRoutineScalar(bound, action.presentation.parts.RoutineInputs, read)
	})
	if failure != nil {
		return failure
	}
	if count != len(project.Expressions) {
		return fmt.Errorf("stuntgres: extra routine mutation scalar capture")
	}
	return nil
}

func routineMergeDefaultCells(merge *parser.Merge, binding analyze.Binding) (map[int]bool, error) {
	if len(binding.Merge.Arms) != len(merge.Arms) {
		return nil, fmt.Errorf("stuntgres: mismatched routine MERGE arms")
	}
	index := 0
	for _, row := range binding.Expressions {
		index += len(row)
	}
	if binding.Update != nil {
		index += len(binding.Update.Assignments)
		if binding.Update.Predicate != nil {
			index++
		}
	}
	if binding.Predicate != nil {
		index++
	}
	index++ // binding.Merge.On
	var defaultCells map[int]bool
	for i, arm := range binding.Merge.Arms {
		if arm.Condition != nil {
			index++
		}
		if arm.Action == parser.MergeInsertAction && !merge.Arms[i].DefaultValues {
			retained := arm.Input.Insert.Rows
			if len(arm.Input.Expressions) != 1 || len(retained) != 1 || len(retained[0]) != len(arm.Input.Expressions[0]) {
				return nil, fmt.Errorf("stuntgres: mismatched routine MERGE INSERT rows")
			}
			for col := range retained[0] {
				if routineInsertDefaultInRow(merge.Arms[i].Values, retained[0], col) {
					if defaultCells == nil {
						defaultCells = make(map[int]bool)
					}
					defaultCells[index+col] = true
				}
			}
		}
		for _, row := range arm.Input.Expressions {
			index += len(row)
		}
		if arm.Action == parser.MergeUpdateAction && arm.Input.Update != nil {
			defaultCells = routineUpdateDefaultCells(arm.Input.Relation, arm.Input.Targets, arm.Input.Update, merge.Arms[i].Assignments, index, defaultCells)
		}
		if arm.Input.Update != nil {
			index += len(arm.Input.Update.Assignments)
		}
	}
	return defaultCells, nil
}

func routineUpdateDefaultCells(
	relation *catalog.Relation,
	targets []int,
	update *analyze.UpdateBinding,
	written []parser.UpdateAssignment,
	start int,
	defaultCells map[int]bool,
) map[int]bool {
	if relation == nil || update == nil || len(targets) != len(update.Assignments) || len(written) == 0 {
		return defaultCells
	}
	width := 0
	for _, a := range written {
		if len(a.Targets) == 0 {
			width++
		} else {
			width += len(a.Targets)
		}
	}
	if width != len(update.Assignments) {
		return defaultCells
	}
	offset := 0
	for _, a := range written {
		if len(a.Targets) == 0 {
			if _, requested := a.Value.(parser.DefaultExpr); requested && routineUpdateDefaultOmitted(relation, targets[offset]) {
				if defaultCells == nil {
					defaultCells = make(map[int]bool)
				}
				defaultCells[start+offset] = true
			}
			offset++
			continue
		}
		if row, ok := a.Value.(parser.RowExpr); ok {
			for j := range a.Targets {
				if routineUpdateRowDefaultAt(row, update.Origins, offset+j, j, len(a.Targets)) && routineUpdateDefaultOmitted(relation, targets[offset+j]) {
					if defaultCells == nil {
						defaultCells = make(map[int]bool)
					}
					defaultCells[start+offset+j] = true
				}
			}
		}
		offset += len(a.Targets)
	}
	return defaultCells
}

func routineUpdateRowDefaultAt(row parser.RowExpr, origins []parser.Position, index, member, width int) bool {
	if len(row.Fields) == width {
		_, ok := row.Fields[member].(parser.DefaultExpr)
		return ok
	}
	if index >= len(origins) {
		return false
	}
	origin := origins[index]
	for _, field := range row.Fields {
		if _, ok := field.(parser.DefaultExpr); ok && parser.ExpressionStart(field) == origin {
			return true
		}
	}
	return false
}

// bindUpdateAssignmentSource omits the bound expression (returns nil) only for
// generated columns and non-domain view columns assigned DEFAULT.
func routineUpdateDefaultOmitted(relation *catalog.Relation, slot int) bool {
	if relation == nil || slot < 0 || slot >= len(relation.Attributes) || slot >= len(relation.Columns) {
		return false
	}
	if _, generated := relation.ColumnMeta.Generations[relation.Attributes[slot]]; generated {
		return true
	}
	return relation.RelationKind == catalog.ViewRelation && !relation.Columns[slot].Usage.Type.IsDomain()
}

// INSERT and MERGE INSERT represent a written DEFAULT as a nil cell in both
// the executable values and its synthetic projection. An arbitrary absent
// scalar is not DEFAULT.
func routineInsertDefaultInRow(written, retained []parser.Expr, column int) bool {
	if column >= len(retained) {
		return false
	}
	placeholder, ok := retained[column].(parser.DefaultExpr)
	if !ok {
		return false
	}
	if len(written) == len(retained) && len(written) != 0 && &written[0] == &retained[0] {
		return true
	}
	// Expansion can change the retained column ordinal, not the written
	// DEFAULT occurrence's source position.
	for _, value := range written {
		if original, ok := value.(parser.DefaultExpr); ok && original == placeholder {
			return true
		}
	}
	return false
}

func validateRoutinePresentation(read catalog.Read, presentation *View, modifier func(*plan.CTEDefinition) error, coverage *viewSourceCoverage) error {
	if presentation == nil || presentation.parts.Query == nil || presentation.parts.Query.Root == nil {
		return fmt.Errorf("stuntgres: missing routine query capture")
	}
	if err := presentation.ValidateLiterals(read); err != nil {
		return err
	}
	if err := validateViewLeaves(read, presentation, modifier, coverage); err != nil {
		return err
	}
	return validateRoutineScalars(presentation, read)
}

func validateRoutineSourceManifest(action RuleAction) error {
	if len(action.presentation.parts.Sources) != len(action.binding.QuerySources) {
		return fmt.Errorf("stuntgres: mismatched routine source manifest")
	}
	for occurrence, source := range action.binding.QuerySources {
		leaf := action.presentation.parts.Sources[occurrence]
		if source.Relation == nil {
			return fmt.Errorf("stuntgres: missing routine source descriptor")
		}
		attributes := source.FrozenAttributes
		if attributes == nil {
			attributes = source.Relation.Attributes
		}
		if leaf.Ref != source.Ref || leaf.Only != source.Only || leaf.AnalysisOnly != source.AnalysisOnly ||
			leaf.SystemAttributeRead != source.SystemAttributeRead || leaf.WholeRowRead != source.WholeRowRead || leaf.Mark != source.Mark ||
			!slices.Equal(leaf.SystemColumns, source.SystemColumns) ||
			!slices.Equal(leaf.Attributes, attributes) || len(leaf.Reads) != len(source.Uses) {
			return fmt.Errorf("stuntgres: mismatched routine source provenance")
		}
		for i, slot := range source.Uses {
			if slot < 0 || slot >= len(source.Relation.Attributes) || leaf.Reads[i] != source.Relation.Attributes[slot] {
				return fmt.Errorf("stuntgres: mismatched routine source reads")
			}
		}
	}
	return nil
}

// Rebind uses the zero read only for pre-remap structural validation: original
// captures belong to the old catalog. Current identity is checked after remap.
func validateRoutineScalars(presentation *View, read catalog.Read) error {
	if presentation == nil || presentation.parts.Query == nil {
		return fmt.Errorf("stuntgres: missing routine query capture")
	}
	return validateRoutineQueryScalars(presentation.parts.Query.Root, presentation.parts.RoutineInputs, read)
}

func validateRoutineQueryScalars(root plan.Node, inputs []sqltype.Usage, read catalog.Read) error {
	if root == nil {
		return fmt.Errorf("stuntgres: missing routine query node")
	}
	var failure error
	plan.QueryExpressions(root, func(bound expr.Expr) {
		if failure == nil {
			failure = validateRoutineScalar(bound, inputs, read)
		}
	})
	if failure != nil {
		return failure
	}
	left, right := plan.QueryInputs(root)
	if left != nil {
		if err := validateRoutineQueryScalars(left, inputs, read); err != nil {
			return err
		}
	}
	if right != nil {
		return validateRoutineQueryScalars(right, inputs, read)
	}
	return nil
}

func validateRoutineScalar(bound expr.Expr, inputs []sqltype.Usage, read catalog.Read) error {
	var failure error
	plan.WalkExpression(bound, func(node expr.Expr) {
		if failure != nil {
			return
		}
		switch n := node.(type) {
		case plan.ParameterExpr:
			if n.Number <= 0 || n.Number > len(inputs) || n.ResultUsage() != inputs[n.Number-1] {
				failure = fmt.Errorf("stuntgres: invalid frozen routine formal")
			}
		case plan.RangeConstructorExpr:
			failure = n.ValidateStoredProvider()
			if failure == nil && read.State() != nil {
				current, ok := read.Procedure(n.Ref.Address)
				if !ok || current.RangeConstructor != n.Procedure.RangeConstructor {
					failure = fmt.Errorf("invalid current range constructor capture")
				} else {
					failure = catalog.ValidateRangeConstructor(read, current)
				}
			}
		case plan.SQLRoutineExpr:
			failure = n.ValidateStoredProvider()
			if failure == nil && read.State() != nil {
				_, failure = currentRoutineCall(read, n)
			}
		case plan.SubqueryExpr:
			if n.QueryPlan == nil {
				failure = fmt.Errorf("stuntgres: missing routine subquery capture")
			} else {
				failure = validateRoutineQueryScalars(n.QueryPlan.Root, inputs, read)
			}
		}
	})
	return failure
}

type routineDependencyCoverage struct {
	ref     ids.ObjectRef
	purpose catalog.DependencyPurpose
}

// The complete manifest retains original stamps and independent support captures.
// Exact Definition captures subsume Operand captures at the same Ref/Revision.
// Column coverage suppresses whole-relation captures only within one purpose.
func routineDependencySet(dependencies []catalog.ExpressionDependency) []catalog.ExpressionDependency {
	attributes := make(map[routineDependencyCoverage]bool)
	for _, dependency := range dependencies {
		ref := dependency.Ref
		if ref.Address.ClassID == ids.RelationClassID && ref.Address.SubID != 0 {
			ref.Address.SubID = 0
			attributes[routineDependencyCoverage{ref, dependency.Purpose}] = true
		}
	}
	seen := make(map[catalog.ExpressionDependency]int)
	next := dependencies[:0]
	for _, dependency := range dependencies {
		if dependency.Ref.Address.SubID == 0 && attributes[routineDependencyCoverage{dependency.Ref, dependency.Purpose}] {
			continue
		}
		if _, exists := seen[dependency]; exists {
			continue
		}
		other := dependency
		if dependency.Purpose == catalog.OperandDependency {
			other.Purpose = catalog.DefinitionDependency
			if _, exists := seen[other]; exists {
				continue
			}
		} else if dependency.Purpose == catalog.DefinitionDependency {
			other.Purpose = catalog.OperandDependency
			if index, exists := seen[other]; exists {
				next[index] = dependency
				delete(seen, other)
				seen[dependency] = index
				continue
			}
		}
		seen[dependency] = len(next)
		next = append(next, dependency)
	}
	return next
}

func (p *RoutineProgram) validateDependencySet() error {
	if len(p.actionDependencies) != len(p.actions) {
		return fmt.Errorf("stuntgres: incomplete routine dependency capture")
	}
	dependencyCount := 0
	for i, captures := range p.actionDependencies {
		expected := make(map[catalog.ExpressionDependency]int)
		visitRoutineActionDependencies(p.actions[i], func(dependency catalog.ExpressionDependency) { expected[dependency]++ })
		for _, dependency := range captures {
			if expected[dependency] == 0 {
				return fmt.Errorf("stuntgres: extra action dependency capture")
			}
			expected[dependency]--
		}
		for _, count := range expected {
			if count != 0 {
				return fmt.Errorf("stuntgres: missing action dependency capture")
			}
		}
		dependencyCount += len(captures)
	}
	// Normalize a private union, never the exact original per-action captures.
	// Construction and validation must agree on purpose dominance, independent
	// support stamps and purpose-local relation-column coverage.
	dependencies := make([]catalog.ExpressionDependency, 0, dependencyCount)
	for _, actionDependencies := range p.actionDependencies {
		dependencies = append(dependencies, actionDependencies...)
	}
	dependencies = routineDependencySet(dependencies)
	expected := make(map[catalog.ExpressionDependency]bool, len(dependencies))
	for _, dependency := range dependencies {
		expected[dependency] = true
	}
	if len(expected) != len(p.dependencies) {
		return fmt.Errorf("stuntgres: mismatched routine dependency capture")
	}
	for _, dependency := range p.dependencies {
		if !dependency.Purpose.Valid() || dependency.Revision == 0 {
			return fmt.Errorf("stuntgres: invalid routine dependency capture")
		}
		if !expected[dependency] {
			return fmt.Errorf("stuntgres: extra routine dependency capture")
		}
		delete(expected, dependency)
	}
	return nil
}
