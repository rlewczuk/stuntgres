package stored

import (
	"fmt"
	"slices"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
)

// RuleTreeMapper moves a stored rule binding into a target query: it renumbers query frames and
// occurrences, attaches the rule's routine recipe and maps CTE definitions. Its memo maps one
// mapped copy to every original definition and query node, so shared providers stay shared.
type RuleTreeMapper struct {
	view        catalog.Read
	frame       func(uint32) uint32
	ownerFrame  func(uint32) uint32
	offset      int
	retained    []*plan.CTEDefinition
	mapping     RuleTreeMapping
	definitions map[*plan.CTEDefinition]*plan.CTEDefinition
	nodes       map[plan.Node]plan.Node
}

type RuleTreeMapping struct {
	Recipe     expr.RoutineRecipeReference
	OwnerFrame func(uint32) uint32
	Leaf       func(expr.Expr) (expr.Expr, bool, error)
	Boundary   func(plan.Node) (plan.Node, bool)
	Finish     func(plan.Node) (plan.Node, error)
	Mutation   func(*plan.CTEDefinition) (analyze.Binding, error)
}

// NewRuleTreeMapper returns the mapper of one binding. A nil frame keeps every frame; mapping's
// zero value adds no recipe, leaf, boundary, finish or mutation step.
func NewRuleTreeMapper(view catalog.Read, frame func(uint32) uint32, offset int, retained []*plan.CTEDefinition, mapping RuleTreeMapping) *RuleTreeMapper {
	if frame == nil {
		frame = func(value uint32) uint32 { return value }
	}
	ownerFrame := frame
	if mapping.OwnerFrame != nil {
		ownerFrame = mapping.OwnerFrame
	}
	return &RuleTreeMapper{view: view, frame: frame, ownerFrame: ownerFrame, offset: offset, retained: retained, mapping: mapping}
}

// protected reports whether definition is a statement provider that stays exact.
func (m *RuleTreeMapper) protected(definition *plan.CTEDefinition) bool {
	return definition != nil && (slices.Contains(m.retained, definition) || definition.Mutation != nil && m.mapping.Mutation == nil)
}

// Definition maps one CTE definition once; later calls return the same copy.
func (m *RuleTreeMapper) Definition(original *plan.CTEDefinition) (*plan.CTEDefinition, error) {
	if original == nil || m.protected(original) {
		return original, nil
	}
	if mapped := m.definitions[original]; mapped != nil {
		return mapped, nil
	}
	copy := *original
	copy.Owner = m.ownerFrame(original.Owner)
	if m.definitions == nil {
		m.definitions = make(map[*plan.CTEDefinition]*plan.CTEDefinition)
	}
	m.definitions[original] = &copy
	if original.Query != nil {
		root, err := m.Query(original.Query.Root)
		if err != nil {
			return nil, err
		}
		if root != original.Query.Root {
			query := *original.Query
			query.Root = root
			copy.Query = &query
		}
	}
	if original.Mutation != nil {
		body, err := m.mapping.Mutation(original)
		if err != nil {
			return nil, err
		}
		body, err = MapRuleBindingRecipes(body, m)
		if err != nil {
			return nil, err
		}
		copy.Mutation = &body
	}
	if copy.Owner == original.Owner && copy.Query == original.Query && copy.Mutation == original.Mutation {
		m.definitions[original] = original
		return original, nil
	}
	return &copy, nil
}

// Expression maps one bound expression and the queries it owns.
func (m *RuleTreeMapper) Expression(bound expr.Expr) (expr.Expr, bool, error) {
	return RewriteViewExpression(m.view, bound, m.mapping.Recipe, m.leaf, m.subquery)
}

// subquery maps a query owned by an expression with this mapper's memo.
func (m *RuleTreeMapper) subquery(root plan.Node, _ func(expr.Expr) (expr.Expr, bool, error)) (plan.Node, error) {
	return m.Query(root)
}

// leaf renumbers the frame and occurrence of one frame-bearing expression.
func (m *RuleTreeMapper) leaf(value expr.Expr) (expr.Expr, bool, error) {
	if m.mapping.Leaf != nil {
		next, changed, err := m.mapping.Leaf(value)
		if changed || err != nil {
			return next, changed, err
		}
	}
	switch node := value.(type) {
	case plan.SystemAttributeExpr:
		if node.Scope == 0 {
			return node, false, nil
		}
		next := m.frame(node.Frame)
		changed := next != node.Frame
		node.Frame = next
		if m.offset != 0 && node.QueryOccurrence != 0 {
			node.QueryOccurrence += m.offset
			changed = true
		}
		return node, changed, nil
	case plan.ColumnExpr:
		if node.Scope == analyze.RulePseudoScope {
			return value, false, nil
		}
		changed := false
		if node.Frame != 0 {
			next := m.frame(node.Frame)
			changed = next != node.Frame
			node.Frame = next
		}
		if m.offset != 0 && node.QueryOccurrence != 0 {
			node.QueryOccurrence += m.offset
			changed = true
		}
		return node, changed, nil
	case plan.RowExpr:
		presence, source := node.PresenceFrame, node.WholeSource.Frame
		if presence != 0 {
			presence = m.frame(presence)
		}
		if source != 0 {
			source = m.frame(source)
		}
		if presence != node.PresenceFrame || source != node.WholeSource.Frame {
			// Whole-row presence and its fields belong to the same
			// transplanted query frame. A leaf replacement is complete,
			// so map the original children here before returning it.
			properties := RewrittenIntrinsicProperties(node)
			mapped, _, err := plan.MapRowAnalysis(node, func(old expr.Expr) (expr.Expr, bool, error) {
				next, changed, err := m.Expression(old)
				if next != nil {
					properties = expr.MergeProperties(properties, next.Properties())
				}
				return next, changed, err
			})
			if err != nil {
				return nil, false, err
			}
			mapped, _, err = mapped.RetagFieldProjection(node.Usage.Type.BaseType())
			if err != nil {
				return nil, false, err
			}
			mapped.Property = properties
			mapped.PresenceFrame, mapped.WholeSource.Frame = presence, source
			return mapped, true, nil
		}
	case plan.AggregateExpr:
		next := m.frame(node.Frame)
		if next != node.Frame {
			node.Frame = next
			return node, true, nil
		}
	case plan.GroupExpr:
		next := m.frame(node.Frame)
		if next != node.Frame {
			node.Frame = next
			return node, true, nil
		}
	case plan.GroupingExpr:
		next := m.frame(node.Frame)
		if next != node.Frame {
			node.Frame = next
			return node, true, nil
		}
	case plan.ReturningWholeRowExpr:
		next := m.frame(node.Frame)
		if next != node.Frame {
			node.Frame = next
			return node, true, nil
		}
	case *plan.WindowExpr:
		next := m.frame(node.Frame)
		if next != node.Frame {
			copy := *node
			copy.Frame = next
			return &copy, true, nil
		}
	}
	return value, false, nil
}

func (m *RuleTreeMapper) groupings(original []plan.Grouping) []plan.Grouping {
	if m.mapping.Recipe == nil || len(original) == 0 {
		return original
	}
	copy := slices.Clone(original)
	for i := range copy {
		if !copy[i].PrivateTree {
			copy[i].RoutineRecipe = m.mapping.Recipe
		}
	}
	return copy
}

func (m *RuleTreeMapper) order(original []plan.SortKey) []plan.SortKey {
	if m.mapping.Recipe == nil || len(original) == 0 {
		return original
	}
	var copy []plan.SortKey
	for i, key := range original {
		if key.EqualityProcedure != nil && key.EqualityRecipe != m.mapping.Recipe {
			if copy == nil {
				copy = slices.Clone(original)
			}
			copy[i].EqualityRecipe = m.mapping.Recipe
		}
	}
	if copy == nil {
		return original
	}
	return copy
}

// node maps the frame, occurrence, recipe and definition fields of one query node, then its
// expressions and children through plan.RewriteQueryExpressions.
func (m *RuleTreeMapper) node(original plan.Node) (plan.Node, error) {
	if m.mapping.Boundary != nil {
		if next, opaque := m.mapping.Boundary(original); opaque {
			return next, nil
		}
	}
	if mapped := m.nodes[original]; mapped != nil {
		if mapped == original && m.mapping.Finish != nil {
			if project, ok := mapped.(*plan.ProjectNode); ok {
				copy := *project
				return &copy, nil
			}
		}
		return mapped, nil
	}
	mapped := original
	switch node := original.(type) {
	case *plan.AggregateNode:
		copyProofs := *node
		for i, proof := range node.Dependencies {
			next := m.frame(proof.Frame)
			if next != proof.Frame || m.offset != 0 {
				if &copyProofs.Dependencies[0] == &node.Dependencies[0] {
					copyProofs.Dependencies = slices.Clone(node.Dependencies)
				}
				copyProofs.Dependencies[i].Frame = next
				copyProofs.Dependencies[i].Occurrence += m.offset
				mapped = &copyProofs
			}
		}
		if m.mapping.Recipe != nil {
			copy := copyProofs
			copy.Grouping = m.groupings(node.Grouping)
			copy.Calls = slices.Clone(node.Calls)
			for i, call := range copy.Calls {
				call.RoutineRecipe = m.mapping.Recipe
				call.Distinct = m.groupings(call.Distinct)
				call.Order = m.order(call.Order)
				copy.Calls[i] = call
			}
			mapped = &copy
		}
	case *plan.WindowNode:
		if m.mapping.Recipe != nil {
			copy := *node
			copy.Specs = slices.Clone(node.Specs)
			for i, spec := range copy.Specs {
				spec.Grouping = m.groupings(spec.Grouping)
				spec.Order = m.order(spec.Order)
				copy.Specs[i] = spec
			}
			copy.Calls = slices.Clone(node.Calls)
			for i, call := range copy.Calls {
				if call.Expression == nil {
					return nil, fmt.Errorf("stuntgres: missing stored window occurrence")
				}
				occurrence, _, err := m.Expression(call.Expression)
				if err != nil {
					return nil, err
				}
				copy.Calls[i].Expression = occurrence.(*plan.WindowExpr)
			}
			mapped = &copy
		}
	case *plan.DistinctNode:
		if m.mapping.Recipe != nil {
			copy := *node
			copy.Grouping = m.groupings(node.Grouping)
			mapped = &copy
		}
	case *plan.DistinctOnNode:
		if m.mapping.Recipe != nil {
			copy := *node
			copy.Grouping = m.groupings(node.Grouping)
			mapped = &copy
		}
	case *plan.SetNode:
		if m.mapping.Recipe != nil {
			copy := *node
			copy.Grouping = m.groupings(node.Grouping)
			mapped = &copy
		}
	case *plan.SortNode:
		if m.mapping.Recipe != nil {
			copy := *node
			copy.Keys = m.order(node.Keys)
			mapped = &copy
		}
	case *plan.SourceNode:
		copy := *node
		copy.Occurrence += m.offset
		if node.Sample != nil {
			sample := *node.Sample
			if len(sample.Correlations) != 0 {
				sample.Correlations = slices.Clone(sample.Correlations)
				for i := range sample.Correlations {
					sample.Correlations[i].Frame = m.frame(sample.Correlations[i].Frame)
					if sample.Correlations[i].QueryOccurrence != 0 {
						sample.Correlations[i].QueryOccurrence += m.offset
					}
				}
			}
			copy.Sample = &sample
		}
		if m.offset != 0 || node.Sample != nil {
			mapped = &copy
		}
	case *plan.ProjectNode:
		next := m.frame(node.Frame)
		if node.CTEOwner {
			next = m.ownerFrame(node.Frame)
		}
		if next != node.Frame {
			copy := *node
			copy.Frame = next
			mapped = &copy
		}
	case *plan.JoinNode:
		copy := *node
		changed := false
		if next := m.frame(node.Frame); next != node.Frame {
			copy.Frame = next
			changed = true
		}
		for i, capture := range node.Correlations {
			next, occurrence := m.frame(capture.Frame), capture.QueryOccurrence
			if occurrence != 0 {
				occurrence += m.offset
			}
			if next != capture.Frame || occurrence != capture.QueryOccurrence {
				if len(copy.Correlations) != 0 && &copy.Correlations[0] == &node.Correlations[0] {
					copy.Correlations = slices.Clone(node.Correlations)
				}
				copy.Correlations[i].Frame, copy.Correlations[i].QueryOccurrence = next, occurrence
				changed = true
			}
		}
		if changed {
			mapped = &copy
		}
	case *plan.FunctionFromNode:
		copy := *node
		changed := false
		if next := m.frame(node.Frame); next != node.Frame {
			copy.Frame = next
			changed = true
		}
		for i, capture := range node.Correlations {
			next, occurrence := m.frame(capture.Frame), capture.QueryOccurrence
			if occurrence != 0 {
				occurrence += m.offset
			}
			if next != capture.Frame || occurrence != capture.QueryOccurrence {
				if len(copy.Correlations) != 0 && &copy.Correlations[0] == &node.Correlations[0] {
					copy.Correlations = slices.Clone(node.Correlations)
				}
				copy.Correlations[i].Frame, copy.Correlations[i].QueryOccurrence = next, occurrence
				changed = true
			}
		}
		if m.mapping.Recipe != nil {
			// Generic query rewrites only substitute source arguments, so
			// attach the stored rule recipe to the actual source call here.
			var calls []expr.Expr
			for i, call := range node.Calls {
				next, different, err := m.Expression(call)
				if err != nil {
					return nil, err
				}
				if different {
					if calls == nil {
						calls = slices.Clone(node.Calls)
					}
					calls[i] = next
				}
			}
			if calls != nil {
				copy.Calls = calls
				changed = true
			}
			if changed {
				if m.nodes == nil {
					m.nodes = make(map[plan.Node]plan.Node)
				}
				m.nodes[original] = &copy
				return &copy, nil
			}
			return original, nil
		}
		if changed {
			mapped = &copy
		}
	case *plan.SetProjectNode:
		if next := m.frame(node.Frame); next != node.Frame {
			copy := *node
			copy.Frame = next
			mapped = &copy
		}
	case *plan.DerivedNode:
		copy := *node
		copy.ScanFrame = m.frame(node.ScanFrame)
		capturesChanged := false
		for i, capture := range node.Correlations {
			next, occurrence := m.frame(capture.Frame), capture.QueryOccurrence
			if occurrence != 0 {
				occurrence += m.offset
			}
			if next != capture.Frame || occurrence != capture.QueryOccurrence {
				if !capturesChanged {
					copy.Correlations = slices.Clone(node.Correlations)
					capturesChanged = true
				}
				copy.Correlations[i].Frame, copy.Correlations[i].QueryOccurrence = next, occurrence
			}
		}
		if m.protected(node.CTE) {
			if copy.ScanFrame == node.ScanFrame && !capturesChanged && node.Query == nil {
				return node, nil
			}
			return &copy, nil
		}
		if node.CTE != nil {
			var err error
			copy.CTE, err = m.Definition(node.CTE)
			if err != nil {
				return nil, err
			}
			if node.Query == node.CTE.Query {
				copy.Query = copy.CTE.Query
			}
		}
		if node.Query != nil && (node.CTE == nil || node.Query != node.CTE.Query) {
			root, err := m.Query(node.Query.Root)
			if err != nil {
				return nil, err
			}
			if root != node.Query.Root {
				query := *node.Query
				query.Root = root
				copy.Query = &query
			}
		}
		if copy.ScanFrame == node.ScanFrame && !capturesChanged && copy.CTE == node.CTE && copy.Query == node.Query && node.Query == nil {
			return node, nil
		}
		if m.nodes == nil {
			m.nodes = make(map[plan.Node]plan.Node)
		}
		m.nodes[original] = &copy
		return &copy, nil
	case *plan.WorktableScanNode:
		copy := *node
		copy.ScanFrame = m.frame(node.ScanFrame)
		var err error
		copy.CTE, err = m.Definition(node.CTE)
		if err != nil {
			return nil, err
		}
		mapped = &copy
	case *plan.RecursiveUnionNode:
		copy := *node
		copy.Grouping = m.groupings(node.Grouping)
		var err error
		copy.Definition, err = m.Definition(node.Definition)
		if err != nil {
			return nil, err
		}
		mapped = &copy
	}
	if mapped == original {
		return original, nil
	}
	result, err := plan.RewriteQueryExpressions(mapped, m.Expression, func(child plan.Node) (plan.Node, error) {
		if child == mapped {
			return child, nil
		}
		return m.node(child)
	})
	if err != nil {
		return nil, err
	}
	if m.nodes == nil {
		m.nodes = make(map[plan.Node]plan.Node)
	}
	m.nodes[original] = result
	return result, nil
}

// Query maps one query tree once; later calls return the same copy.
func (m *RuleTreeMapper) Query(root plan.Node) (plan.Node, error) {
	if root == nil {
		return nil, nil
	}
	if mapped := m.nodes[root]; mapped != nil {
		return mapped, nil
	}
	mapped, err := plan.RewriteQueryExpressions(root, m.Expression, m.node)
	if err != nil {
		return nil, err
	}
	if mapped != root && m.mapping.Finish != nil {
		mapped, err = m.mapping.Finish(mapped)
		if err != nil {
			return nil, err
		}
	}
	if m.nodes == nil {
		m.nodes = make(map[plan.Node]plan.Node)
	}
	m.nodes[root] = mapped
	if m.mapping.Finish != nil {
		if _, project := mapped.(*plan.ProjectNode); project {
			m.nodes[mapped] = mapped
		}
	}
	return mapped, nil
}
