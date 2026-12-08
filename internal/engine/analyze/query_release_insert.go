package analyze

import (
	"fmt"
	"slices"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

func (b *Binder) captureInsertProducer(out *Binding, query *plan.Query, source, assigned []expr.Expr) error {
	s := b.releaseState()
	rte := &queryReleaseRTE{kind: sqltype.NodeTreeSubqueryRTE, name: "*SELECT*", alias: "*SELECT*", subquery: query.ReleaseTree}
	if rte.subquery == nil {
		return fmt.Errorf("stuntgres: missing analyzed INSERT source")
	}
	for _, column := range query.Root.Schema() {
		rte.columns = append(rte.columns, column.Name)
	}
	s.insertSource = s.appendRTE(rte, nil)
	s.insertExpressions = make([]*sqltype.NodeTreePayload, len(source))
	for i, e := range source {
		var err error
		if _, unknown := e.(plan.UnknownOutput); unknown {
			s.insertExpressions[i] = releaseExpression(assigned[i])
		} else {
			v, err := releaseRangeVar(s.insertSource, i+1, e.ResultUsage())
			if err != nil {
				return err
			}
			if e.ResultUsage() == assigned[i].ResultUsage() {
				s.insertExpressions[i] = v
			} else {
				root, replaced, err := sqltype.ReplaceNodeTree(releaseExpression(assigned[i]), releaseExpression(e), v)
				if err != nil {
					return err
				}
				if !replaced {
					root, err = b.releaseAssignmentCoercion(assigned[i], e.ResultUsage(), v)
				}
				if err != nil {
					return err
				}
				s.insertExpressions[i] = root
			}
		}
		if s.insertExpressions[i] == nil {
			return fmt.Errorf("stuntgres: missing analyzed INSERT target %d", i+1)
		}
		if len(out.ArrayTargets) != 0 {
			s.insertExpressions[i], err = b.releaseInsertIndirection(out, i, s.insertExpressions[i])
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func (b *Binder) releaseInsertValue(relation *catalog.Relation, slot int, expression expr.Expr) (*sqltype.NodeTreePayload, error) {
	if expression == nil {
		return releaseDefault(relation.Columns[slot].Usage)
	}
	return b.releaseQueryScalar(expression)
}

func (b *Binder) releaseInsertIndirection(out *Binding, i int, root *sqltype.NodeTreePayload) (*sqltype.NodeTreePayload, error) {
	if len(out.ArrayTargets) == 0 || out.ArrayTargets[i] == nil {
		return root, nil
	}
	usage := out.Relation.Columns[out.Targets[i]].Usage
	base, err := sqltype.NewNodeTreeConst(b.Ctx, usage, sqltype.Null(usage.Type))
	if err != nil {
		return nil, err
	}
	return b.releaseIndirection(out.ArrayTargets[i], base, root)
}

func (b *Binder) releaseInsertTargets(out *Binding, defaultValues bool) (*sqltype.NodeTreePayload, []*sqltype.NodeTreePayload, error) {
	if defaultValues {
		return nil, nil, nil
	}
	s := b.releaseState()
	target := s.rtable[s.mutationTarget-1]
	index := 0
	var nodes []*sqltype.NodeTreePayload
	var err error
	switch {
	case out.Query != nil:
		index, nodes = s.insertSource, s.insertExpressions
	case len(out.Expressions) > 1:
		rows := make([][]*sqltype.NodeTreePayload, len(out.Expressions))
		schema := make([]catalog.Column, len(out.Targets))
		for i, slot := range out.Targets {
			usage := out.Relation.Columns[slot].Usage
			if out.ArrayTargets != nil && out.ArrayTargets[i] != nil {
				usage = out.ArrayTargets[i].Destination
			}
			usage.Collation = sqltype.CollationRef{}
			schema[i] = catalog.Column{Name: fmt.Sprintf("column%d", i+1), Usage: usage}
		}
		for i, row := range out.Expressions {
			rows[i] = make([]*sqltype.NodeTreePayload, len(row))
			for j, expression := range row {
				rows[i][j], err = b.releaseInsertValue(out.Relation, out.Targets[j], expression)
				if err != nil {
					return nil, nil, err
				}
			}
		}
		rte, err := releaseValuesRTE(schema, rows)
		if err != nil {
			return nil, nil, err
		}
		rte.lateral = s.ruleOwner && (len(s.rtable[0].selected) != 0 || len(s.rtable[1].selected) != 0)
		index = s.appendRTE(rte, nil)
		nodes = make([]*sqltype.NodeTreePayload, len(schema))
		for i, column := range schema {
			nodes[i], err = releaseRangeVar(index, i+1, column.Usage)
			if err != nil {
				return nil, nil, err
			}
			nodes[i], err = b.releaseInsertIndirection(out, i, nodes[i])
			if err != nil {
				return nil, nil, err
			}
		}
	case len(out.Expressions) == 1:
		nodes = make([]*sqltype.NodeTreePayload, len(out.Expressions[0]))
		for i, expression := range out.Expressions[0] {
			nodes[i], err = b.releaseInsertValue(out.Relation, out.Targets[i], expression)
			if err != nil {
				return nil, nil, err
			}
			nodes[i], err = b.releaseInsertIndirection(out, i, nodes[i])
			if err != nil {
				return nil, nil, err
			}
		}
	}
	var from []*sqltype.NodeTreePayload
	if index != 0 {
		ref, err := releaseRangeRef(index)
		if err != nil {
			return nil, nil, err
		}
		from = []*sqltype.NodeTreePayload{ref}
	}
	targets := make([]releaseTarget, len(nodes))
	for i, root := range nodes {
		slot := out.Targets[i]
		targets[i] = releaseAssignmentTarget(out.Relation, slot, root)
		target.inserted = append(target.inserted, uint32(out.Relation.Attributes[slot]+7))
	}
	list, err := freezeReleaseTargets(targets)
	return list, from, err
}

func (b *Binder) releaseOnConflict(out *Binding, target *queryReleaseRTE) (*sqltype.NodeTreePayload, error) {
	c := out.Insert.Conflict
	s := b.releaseState()
	keys := make([]*sqltype.NodeTreePayload, len(c.Keys))
	for i, key := range c.Keys {
		root, err := b.releaseQueryScalar(key.Expression)
		if err != nil {
			return nil, err
		}
		if key.Attribute != 0 {
			slot := slices.Index(out.Relation.Attributes, key.Attribute)
			root, err = releaseRangeVar(s.mutationTarget, int(key.Attribute), out.Relation.Columns[slot].Usage)
			if err != nil {
				return nil, err
			}
		}
		if root == nil {
			return nil, fmt.Errorf("stuntgres: missing analyzed ON CONFLICT inference expression")
		}
		keys[i], err = sqltype.NewNodeTreeNode(sqltype.NodeTreeInferenceElem, sqltype.NodeTreeChild(root), sqltype.NodeTreeUint(uint64(key.Collation)), sqltype.NodeTreeUint(uint64(key.Class.OID())))
		if err != nil {
			return nil, err
		}
	}
	inference, err := sqltype.NewNodeTreeList(keys...)
	if err != nil {
		return nil, err
	}
	if c.Constraint.ObjectID != 0 {
		// Naming a constraint reads its columns.
		attributes, err := b.releaseConstraintAttributes(out, c.Constraint.ObjectID)
		if err != nil {
			return nil, err
		}
		target.permission |= releaseSelectPerm
		for _, attribute := range attributes {
			target.selected = append(target.selected, uint32(attribute+7))
		}
	}
	var updates, where, excluded *sqltype.NodeTreePayload
	action := int64(1)
	if c.Update != nil {
		action = 2
		target.permission |= releaseUpdatePerm
		updates, err = b.releaseUpdateTargets(out.Relation, c.UpdateTargets, c.Update, target)
		if err != nil {
			return nil, err
		}
		where, err = b.releaseQueryScalar(c.Update.Predicate)
		if err != nil {
			return nil, err
		}
		targets := make([]releaseTarget, len(out.Relation.Columns)+1)
		for i, column := range out.Relation.Columns {
			root, err := releaseRangeVar(s.excluded, int(out.Relation.Attributes[i]), column.Usage)
			if err != nil {
				return nil, err
			}
			targets[i] = releaseAssignmentTarget(out.Relation, i, root)
		}
		root, err := releaseRangeVar(s.excluded, 0, b.Type(out.Relation.RowType).Usage())
		if err != nil {
			return nil, err
		}
		targets[len(targets)-1] = releaseTarget{root: root, explicitNumber: true, junk: true}
		excluded, err = freezeReleaseTargets(targets)
		if err != nil {
			return nil, err
		}
	}
	predicate, err := b.releaseQueryScalar(c.Predicate)
	if err != nil {
		return nil, err
	}
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeOnConflictExpr, sqltype.NodeTreeInt(action), sqltype.NodeTreeChild(inference), sqltype.NodeTreeChild(predicate), sqltype.NodeTreeUint(uint64(c.Constraint.ObjectID)), sqltype.NodeTreeChild(updates), sqltype.NodeTreeChild(where), sqltype.NodeTreeInt(int64(s.excluded)), sqltype.NodeTreeChild(excluded))
}

// releaseConstraintAttributes lists the key attributes of one constraint. An
// expression of an exclusion constraint counts as attribute zero.
func (b *Binder) releaseConstraintAttributes(out *Binding, constraint ids.OID) ([]int32, error) {
	constraints := out.Relation.Constraints
	for _, unique := range constraints.Unique {
		if unique.OID == constraint {
			return unique.Attributes, nil
		}
	}
	for _, exclusion := range constraints.Exclusion {
		if exclusion.OID != constraint {
			continue
		}
		index, ok := b.BindingCatalog().Relation(exclusion.Index)
		if !ok {
			return nil, fmt.Errorf("stuntgres: missing named exclusion index")
		}
		attributes := make([]int32, len(index.SQLIndex.Keys))
		for i, key := range index.SQLIndex.Keys {
			attributes[i] = key.Attribute
		}
		return attributes, nil
	}
	for _, check := range constraints.Check {
		if check.OID != constraint {
			continue
		}
		var attributes []int32
		for _, dependency := range check.Dependencies {
			address := dependency.Ref.Address
			if address.SubID != 0 && address.ClassID == out.Ref.Address.ClassID && address.ObjectID == out.Ref.Address.ObjectID {
				attributes = append(attributes, address.SubID)
			}
		}
		return attributes, nil
	}
	for _, notNull := range constraints.NotNull {
		if notNull.OID == constraint {
			return []int32{notNull.Attribute}, nil
		}
	}
	return nil, fmt.Errorf("stuntgres: missing named conflict constraint")
}
