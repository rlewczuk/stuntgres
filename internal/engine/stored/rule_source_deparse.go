package stored

import (
	"context"
	"fmt"
	"strconv"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
)

// prepareNamespaces uses retained target aliases and the same frozen source
// namespace/slot authority as SELECT display. Replay allocates its positional
// source names separately from the catalog display range table.
func (a *ruleRendering) prepareNamespaces(ctx context.Context, view catalog.Read) error {
	a.sourceRoot, a.sourceSlots, a.sourceText = nil, nil, ""
	a.targetAlias, a.names = "", nil
	if !a.policy.Rule && (!a.binding.WholeRowRead || a.presentation == nil || a.presentation.parts.ActionSyntax == nil) {
		return nil
	}
	switch syntax := a.syntax.(type) {
	case *parser.Insert:
		a.targetAlias = syntax.Alias.Text
	case *parser.Update:
		a.targetAlias = syntax.Alias.Text
	case *parser.Delete:
		a.targetAlias = syntax.Alias.Text
	case *parser.Merge:
		a.targetAlias = syntax.Alias.Text
	}
	if !a.policy.Rule {
		return nil
	}
	r := a.renderer(a.presentation)
	var project *plan.ProjectNode
	if a.presentation != nil {
		project, _ = r.query.Root.(*plan.ProjectNode)
		if project == nil {
			return fmt.Errorf("stuntgres: missing mutation source frame")
		}
		if err := r.prepareRuleRangeTable(ctx, view, project); err != nil {
			return err
		}
		a.names = r.rule.rootNames
	} else {
		table, err := r.initialRuleRangeTable(ctx, view, 1)
		if err != nil {
			return err
		}
		a.names = &table
	}
	relation, ok := view.Relation(a.binding.Ref.Address)
	if !ok {
		return ids.ErrCatalogReplaced
	}
	if a.targetAlias != "" || a.names.target != relation.Name() {
		a.targetAlias = a.names.target
	}
	if a.binding.Update != nil {
		a.sourceRoot = a.binding.Update.From
	} else {
		a.sourceRoot = a.binding.Delete.Using
	}
	if a.sourceRoot == nil {
		return nil
	}
	if a.presentation == nil || a.presentation.parts.Syntax == nil || a.presentation.parts.Syntax.From == nil {
		return fmt.Errorf("stuntgres: missing retained mutation source presentation")
	}
	r.Frame = project.Frame
	r.namespace = r.renderFrames[r.Frame].namespace
	from, err := r.fromSQL(ctx, view, a.presentation.parts.Syntax.From)
	if err != nil {
		return err
	}
	a.sourceSlots, a.sourceText = from.slots, from.text
	for source, qualifier := range r.sourceQualifiers {
		if a.sourceQualifiers == nil {
			a.sourceQualifiers = make(map[int]string)
		}
		a.sourceQualifiers[source.Occurrence] = qualifier
	}
	return nil
}

// Relations have a stable occurrence shared by execution and frozen render
// frames. Other range items use the statement's FROM node itself.
type replayRange struct {
	node       plan.Node
	occurrence int
}

func replayRangeOf(root plan.Node) replayRange {
	if source, ok := root.(*plan.SourceNode); ok {
		return replayRange{occurrence: source.Occurrence}
	}
	return replayRange{node: root}
}

func (r replayRange) preferredName() string {
	switch n := r.node.(type) {
	case nil:
		return "_rule_source_" + strconv.Itoa(r.occurrence)
	case *plan.DerivedNode:
		if n.CTE != nil {
			return "_rule_source_" + strconv.Itoa(n.Ordinal)
		}
		if values, _ := viewValuesSource(n); values != nil {
			return "_rule_values_" + strconv.Itoa(values.ViewOrdinal)
		}
		return "_rule_source_" + strconv.Itoa(n.Ordinal)
	case *plan.FunctionFromNode:
		return "_rule_function_" + strconv.Itoa(n.ViewOrdinal)
	case *plan.ProjectNode, *plan.SortNode, *plan.LimitNode, *plan.EvaluationNode:
		if values, _ := viewValuesSource(n); values != nil {
			return "_rule_values_" + strconv.Itoa(values.ViewOrdinal)
		}
	case *plan.ValuesNode:
		return "_rule_values"
	}
	return ""
}

func (a ruleRendering) mutationSource() plan.Node {
	if a.binding.Update != nil {
		return a.binding.Update.From
	}
	if a.binding.Merge != nil {
		return a.binding.Merge.Source
	}
	return a.binding.Delete.Using
}

func (a *ruleRendering) prepareReplayAliases(target string) {
	a.replayAliases = nil
	root := a.mutationSource()
	if root == nil {
		return
	}
	if a.targetAlias != "" {
		target = a.targetAlias
	}
	used := map[string]int{target: 0}
	if a.binding.Returning != nil && a.presentation != nil && a.presentation.parts.ActionSyntax != nil {
		if returning := a.returningSyntax(); returning != nil {
			for _, option := range returning.Aliases {
				used[option.Alias.Text] = 0
			}
		}
	}
	a.allocateReplayAliases(root, used)
}

func (a *ruleRendering) allocateReplayAliases(root plan.Node, used map[string]int) {
	if join, ok := root.(*plan.JoinNode); ok {
		a.allocateReplayAliases(join.Left, used)
		a.allocateReplayAliases(join.Right, used)
		return
	}
	key := replayRangeOf(root)
	base := key.preferredName()
	if base == "" {
		return
	}
	name := base
	if suffix, conflict := used[base]; conflict {
		for {
			suffix++
			// Do not take another range's preferred numeric alias.
			name = base + "_r" + strconv.Itoa(suffix)
			if _, taken := used[name]; !taken {
				break
			}
		}
		used[base] = suffix
		if a.replayAliases == nil {
			a.replayAliases = make(map[replayRange]string)
		}
		a.replayAliases[key] = name
	}
	used[name] = 0
}

func (a ruleRendering) replayQualifier(key replayRange) string {
	name := a.replayAliases[key]
	if name == "" {
		name = key.preferredName()
	}
	return a.policy.identifier(name)
}

func (a ruleRendering) targetDeclaration(name string) string {
	if a.policy.Rule {
		only := false
		switch syntax := a.syntax.(type) {
		case *parser.Update:
			only = syntax.Only
		case *parser.Delete:
			only = syntax.Only
		}
		if only {
			name = "ONLY " + name
		}
	}
	if a.targetAlias == "" {
		return name
	}
	separator := " "
	if _, insert := a.syntax.(*parser.Insert); insert {
		separator = " AS "
	}
	return name + separator + a.policy.identifier(a.targetAlias)
}

func (a ruleRendering) targetQualifier(relation *catalog.Relation) string {
	if a.targetAlias != "" {
		return a.policy.identifier(a.targetAlias)
	}
	return a.policy.identifier(relation.Name())
}

func (a ruleRendering) mutationWholeRowSQL(view catalog.Read, source plan.WholeRowSource) (string, error) {
	relation, ok := view.Relation(source.Target.Address)
	if !ok || source.Target != a.binding.Ref || !ViewReferenceValid(view, nil, source.Target) {
		return "", ids.ErrCatalogReplaced
	}
	if source.Transition {
		return a.policy.identifier(source.TargetName), nil
	}
	return a.targetQualifier(relation), nil
}

func ruleReturningNatural(view catalog.Read, expression expr.Expr, action ruleRendering) (string, error) {
	var column plan.ColumnExpr
	switch value := expression.(type) {
	case plan.ColumnExpr:
		column = value
	case plan.ReturningColumnExpr:
		column = value.ColumnExpr
	default:
		return "", nil
	}
	address := column.Origin.Address
	address.SubID = 0
	relation, ok := view.Relation(address)
	if !ok {
		return "", ids.ErrCatalogReplaced
	}
	return action.attribute(relation, column.Origin.Address.SubID)
}
