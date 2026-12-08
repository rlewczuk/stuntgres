package analyze

import (
	"fmt"

	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func releaseIdentifiers(identifiers []parser.Identifier) (*sqltype.NodeTreePayload, error) {
	names := make([]string, len(identifiers))
	for i, name := range identifiers {
		names[i] = name.Text
	}
	return releaseStrings(names)
}

func (b *Binder) releaseCTEs(definitions []*plan.CTEDefinition) (*sqltype.NodeTreePayload, error) {
	if len(definitions) == 0 {
		return nil, nil
	}
	nodes := make([]*sqltype.NodeTreePayload, 0, len(definitions))
	state := b.releaseState()
	// The binder appends declarations in the dependency-checked order.
	// Execution retains its own input-ordered definition array.
	ordered := definitions
	if len(definitions) > 1 {
		members := make(map[*plan.CTEDefinition]bool, len(definitions))
		for _, d := range definitions {
			members[d] = true
		}
		ordered = make([]*plan.CTEDefinition, 0, len(definitions))
		for _, binding := range b.cte.bindings {
			if members[binding.definition] {
				ordered = append(ordered, binding.definition)
			}
		}
		if len(ordered) != len(definitions) {
			return nil, fmt.Errorf("stuntgres: missing analyzed WITH declaration order")
		}
	}
	for _, definition := range ordered {
		var root *sqltype.NodeTreePayload
		if definition.Query != nil {
			root = definition.Query.ReleaseTree
		}
		if mutation, ok := MutationBinding(definition); ok {
			root = mutation.ReleaseTree
		}
		if root == nil {
			return nil, fmt.Errorf("stuntgres: missing analyzed WITH query for %s", definition.Name)
		}
		aliases, err := releaseIdentifiers(definition.Columns)
		if err != nil {
			return nil, err
		}
		schema := definition.OutputSchema()
		if definition.Search != nil || definition.Cycle != nil {
			schema = schema[:definition.UserWidth]
		}
		names := make([]string, len(schema))
		types := make([]*sqltype.Descriptor, len(schema))
		mods := make([]int32, len(schema))
		collations := make([]uint32, len(schema))
		for i, column := range schema {
			names[i], types[i], mods[i], collations[i] = column.Name, column.Usage.Type, column.Usage.Typmod, column.Usage.Collation.ID
		}
		columnNames, err := releaseStrings(names)
		if err != nil {
			return nil, err
		}
		columnTypes, err := sqltype.NewNodeTreeTypeList(types...)
		if err != nil {
			return nil, err
		}
		search, cycle, err := b.releaseCTESearchCycle(definition)
		if err != nil {
			return nil, err
		}
		node, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeCommonTableExpr,
			sqltype.NodeTreeToken(definition.Name), sqltype.NodeTreeChild(aliases), sqltype.NodeTreeInt(int64(definition.Hint)), sqltype.NodeTreeChild(root), sqltype.NodeTreeChild(search), sqltype.NodeTreeChild(cycle), sqltype.NodeTreeLocation(), sqltype.NodeTreeBool(definition.Recursive), sqltype.NodeTreeInt(int64(definition.References-state.cteSelfs[definition])), sqltype.NodeTreeChild(columnNames), sqltype.NodeTreeChild(columnTypes), sqltype.NodeTreeChild(sqltype.NewNodeTreeIntList(mods...)), sqltype.NodeTreeChild(sqltype.NewNodeTreeOidList(collations...)))
		if err != nil {
			return nil, err
		}
		nodes = append(nodes, node)
	}
	return sqltype.NewNodeTreeList(nodes...)
}

func (b *Binder) releaseCTESelf(definition *plan.CTEDefinition) {
	for i := len(b.Query.Scopes) - 1; i >= 0; i-- {
		scope := b.Query.Scopes[i]
		if scope.frame == definition.Owner && scope.release != nil {
			if scope.release.cteSelfs == nil {
				scope.release.cteSelfs = make(map[*plan.CTEDefinition]int)
			}
			scope.release.cteSelfs[definition]++
			return
		}
	}
}

func (b *Binder) releaseCTESearchCycle(definition *plan.CTEDefinition) (*sqltype.NodeTreePayload, *sqltype.NodeTreePayload, error) {
	var search, cycle *sqltype.NodeTreePayload
	if definition.Search != nil {
		raw := definition.Search.Syntax
		columns, err := releaseIdentifiers(raw.Keys)
		if err != nil {
			return nil, nil, err
		}
		search, err = sqltype.NewNodeTreeNode(sqltype.NodeTreeCTESearchClause, sqltype.NodeTreeChild(columns), sqltype.NodeTreeBool(raw.Breadth), sqltype.NodeTreeToken(raw.Sequence.Text), sqltype.NodeTreeLocation())
		if err != nil {
			return nil, nil, err
		}
	}
	if definition.Cycle != nil {
		recipe := definition.Cycle
		raw := recipe.Syntax
		columns, err := releaseIdentifiers(raw.Keys)
		if err != nil {
			return nil, nil, err
		}
		usage := recipe.Mark.ResultUsage()
		equality, _, err := b.releaseSortOperators(usage, false)
		if err != nil {
			return nil, nil, err
		}
		if equality.Negator == 0 {
			return nil, nil, fmt.Errorf("stuntgres: missing analyzed CYCLE mark inequality")
		}
		mark, err := b.releaseQueryScalar(recipe.Mark)
		if err != nil {
			return nil, nil, err
		}
		fallback, err := b.releaseQueryScalar(recipe.Fallback)
		if err != nil {
			return nil, nil, err
		}
		cycle, err = sqltype.NewNodeTreeNode(sqltype.NodeTreeCTECycleClause, sqltype.NodeTreeChild(columns), sqltype.NodeTreeToken(raw.Mark.Text), sqltype.NodeTreeChild(mark), sqltype.NodeTreeChild(fallback), sqltype.NodeTreeToken(raw.Path.Text), sqltype.NodeTreeLocation(), sqltype.NodeTreeType(usage.Type), sqltype.NodeTreeInt(int64(usage.Typmod)), sqltype.NodeTreeUint(uint64(usage.Collation.ID)), sqltype.NodeTreeUint(uint64(equality.Negator)))
		if err != nil {
			return nil, nil, err
		}
	}
	return search, cycle, nil
}
