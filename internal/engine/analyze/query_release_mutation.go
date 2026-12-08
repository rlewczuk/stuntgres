package analyze

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

const (
	releaseSelectPerm = 1 << 1
	releaseInsertPerm = 1 << 0
	releaseUpdatePerm = 1 << 2
	releaseDeletePerm = 1 << 3
)

func (b *Binder) prepareReleaseMutation(relation *catalog.Relation, ref ids.ObjectRef, alias string, inherit bool, permission uint64) {
	if !b.capturesReleaseQuery() {
		return
	}
	s := b.releaseState()
	if s.mutationTarget != 0 {
		return
	}
	name := relation.Name()
	if alias != "" {
		name = alias
	}
	rte := &queryReleaseRTE{kind: sqltype.NodeTreeRelationRTE, ref: ref, relation: relation, name: name, alias: alias, inh: inherit, lockMode: 3, permission: permission}
	rte.columns = releaseRelationNames(relation, nil)
	s.mutationTarget = s.appendRTE(rte, nil)
}

func (b *Binder) releaseMutationNamespace(namespace *QueryNamespace, excluded bool) {
	if !b.capturesReleaseQuery() || b.Query.Release == nil || b.Query.Release.mutationTarget == 0 {
		return
	}
	s := b.Query.Release
	index := s.mutationTarget
	if excluded {
		if s.excluded == 0 {
			target := s.rtable[index-1]
			s.excluded = s.appendRTE(&queryReleaseRTE{kind: sqltype.NodeTreeRelationRTE, ref: target.ref, relation: target.relation,
				name: "excluded", alias: "excluded", columns: target.columns, lockMode: 3, permission: releaseSelectPerm, composite: true}, nil)
		}
		index = s.excluded
	}
	setReleaseMutationVars(namespace, b.Target.Relation, index)
}

func setReleaseMutationVars(namespace *QueryNamespace, relation *catalog.Relation, index int) {
	for i := range namespace.Columns {
		att := int(relation.Attributes[i])
		namespace.Columns[i].ReleaseVar = QueryVar{VarNo: index, AttNo: att, VarNoSyn: index, AttNoSyn: att}
	}
	namespace.Qualifiers[0].ReleaseVarNo = index
	namespace.Qualifiers[0].Columns = namespace.Columns
}

func (b *Binder) captureReleaseReturningAliases(old, new string) {
	if b.capturesReleaseQuery() {
		b.releaseState().returningAliases = [2]string{old, new}
	}
}

func (b *Binder) releaseMutationVar(attnum int) QueryVar {
	if s := b.Query.Release; s != nil && s.mutationTarget != 0 {
		index := s.mutationTarget
		return QueryVar{VarNo: index, AttNo: attnum, VarNoSyn: index, AttNoSyn: attnum}
	}
	return QueryVar{VarNo: 1, AttNo: attnum, VarNoSyn: 1, AttNoSyn: attnum}
}

func releaseRangeVar(index int, att int, usage sqltype.Usage) (*sqltype.NodeTreePayload, error) {
	return QueryVarTree(QueryVar{VarNo: index, AttNo: att, VarNoSyn: index, AttNoSyn: att}, 0, usage)
}

func releaseOverride(override parser.InsertOverride) int64 {
	switch override {
	case parser.OverrideUser:
		return 1
	case parser.OverrideSystem:
		return 2
	default:
		return 0
	}
}

func (b *Binder) captureReleaseMutation(out *Binding, statement parser.Statement, definitions []*plan.CTEDefinition) (*sqltype.NodeTreePayload, error) {
	s := b.releaseState()
	if s.failure != nil {
		return nil, s.failure
	}
	if s.mutationTarget == 0 {
		return nil, fmt.Errorf("stuntgres: missing analyzed mutation target")
	}
	target := s.rtable[s.mutationTarget-1]
	q := sqltype.NodeTreeQueryFields{
		CanSetTag: !s.mutationCTE, ResultRelation: int64(s.mutationTarget),
		HasRecursive: parser.StatementWithRecursive(statement), HasSubLinks: s.hasSubLinks,
		HasTargetSRFs: b.Clause.QueryHasTargetSet,
	}
	for _, cte := range definitions {
		q.HasModifyingCTE = q.HasModifyingCTE || cte.Mutation != nil
	}
	var from []*sqltype.NodeTreePayload
	var predicate *sqltype.NodeTreePayload
	var err error
	switch raw := statement.(type) {
	case *parser.Insert:
		q.CommandType, q.Override = 3, releaseOverride(raw.Override)
		q.TargetList, from = s.insertTargets, s.insertFrom
		if out.Insert.Conflict != nil {
			q.OnConflict, err = b.releaseOnConflict(out, target)
			if err != nil {
				return nil, err
			}
		}
	case *parser.Update:
		q.CommandType = 2
		from, err = b.releaseMutationFrom(raw.From)
		if err != nil {
			return nil, err
		}
		predicate, err = b.releaseQueryScalar(out.Update.Predicate)
		if err != nil {
			return nil, err
		}
		q.TargetList, err = b.releaseUpdateTargets(out.Relation, out.Targets, out.Update, target)
		if err != nil {
			return nil, err
		}
	case *parser.Delete:
		q.CommandType = 4
		from, err = b.releaseMutationFrom(raw.Using)
		if err != nil {
			return nil, err
		}
		predicate, err = b.releaseQueryScalar(out.Predicate)
		if err != nil {
			return nil, err
		}
	case *parser.Merge:
		q.CommandType = 5
		from = s.fromItems[raw.Source]
		q.MergeTargetRelation = q.ResultRelation
		q.MergeJoinCondition, err = b.releaseQueryScalar(out.Merge.On)
		if err != nil {
			return nil, err
		}
		q.MergeActionList, err = b.releaseMergeArms(out, raw, target)
		if err != nil {
			return nil, err
		}
	}
	q.HasSubLinks = q.HasSubLinks || s.hasSubLinks
	if out.CurrentOf != "" {
		predicate, err = sqltype.NewNodeTreeNode(sqltype.NodeTreeCurrentOfExpr, sqltype.NodeTreeInt(q.ResultRelation), sqltype.NodeTreeToken(out.CurrentOf), sqltype.NodeTreeInt(0))
		if err != nil {
			return nil, err
		}
	}
	if out.Returning != nil {
		q.ReturningOldAlias, q.ReturningNewAlias = s.returningAliases[0], s.returningAliases[1]
		outputs := make([]releaseTarget, len(out.Returning.Expressions))
		for i, expression := range out.Returning.Expressions {
			outputs[i] = b.releaseTarget(expression, out.Returning.Schema[i].Name)
		}
		q.ReturningList, err = freezeReleaseTargets(outputs)
		if err != nil {
			return nil, err
		}
	}
	if len(target.selected) != 0 {
		target.permission |= releaseSelectPerm
	}
	from, err = b.releaseRuleFrom(from)
	if err != nil {
		return nil, err
	}
	q.JoinTree, err = releaseFromExpr(from, predicate)
	if err != nil {
		return nil, err
	}
	q.RTable, q.RTEPermInfos, err = s.freezeRangeTable()
	if err != nil {
		return nil, err
	}
	q.CTEList, err = b.releaseCTEs(definitions)
	if err != nil {
		return nil, err
	}
	return q.Freeze()
}

func (b *Binder) releaseMutationFrom(raw parser.FromItem) ([]*sqltype.NodeTreePayload, error) {
	s := b.releaseState()
	ref, err := releaseRangeRef(s.mutationTarget)
	if err != nil {
		return nil, err
	}
	return append([]*sqltype.NodeTreePayload{ref}, s.fromItems[raw]...), nil
}

func releaseDefault(usage sqltype.Usage) (*sqltype.NodeTreePayload, error) {
	return sqltype.NewNodeTreeNode(sqltype.NodeTreeSetToDefault, sqltype.NodeTreeType(usage.Type), sqltype.NodeTreeInt(int64(usage.Typmod)), sqltype.NodeTreeUint(uint64(usage.Collation.ID)), sqltype.NodeTreeLocation())
}

func releaseAssignmentTarget(relation *catalog.Relation, slot int, root *sqltype.NodeTreePayload) releaseTarget {
	return releaseTarget{root: root, name: relation.Columns[slot].Name, number: int64(relation.Attributes[slot]), explicitNumber: true}
}

func (b *Binder) releaseIndirection(target *plan.ArrayAssignmentTarget, base, value *sqltype.NodeTreePayload) (*sqltype.NodeTreePayload, error) {
	if target == nil {
		return value, nil
	}
	usage := target.Container.BaseUsage()
	if target.Next != nil {
		inner := target.Next.Container
		placeholder, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeCaseTestExpr, sqltype.NodeTreeType(inner.Type), sqltype.NodeTreeInt(int64(inner.Typmod)), sqltype.NodeTreeUint(uint64(inner.Collation.ID)))
		if err != nil {
			return nil, err
		}
		value, err = b.releaseIndirection(target.Next, placeholder, value)
		if err != nil {
			return nil, err
		}
	}
	var root *sqltype.NodeTreePayload
	var err error
	if target.Attribute != 0 {
		values, listErr := sqltype.NewNodeTreeList(value)
		if listErr != nil {
			return nil, listErr
		}
		root, err = sqltype.NewNodeTreeNode(sqltype.NodeTreeFieldStore, sqltype.NodeTreeChild(base), sqltype.NodeTreeChild(values), sqltype.NodeTreeChild(sqltype.NewNodeTreeIntList(target.Attribute)), sqltype.NodeTreeType(usage.Type))
	} else {
		root, err = b.releaseSubscript(usage, usage, base, value, target.Node.Subscripts, target.Node.Slice)
	}
	if err != nil || root == nil || !target.Container.Type.IsDomain() {
		return root, err
	}
	return b.releaseNativeCast(root, usage, target.Container, target.Reapply, sqltype.Implicit)
}

func (b *Binder) releaseUpdateTargets(relation *catalog.Relation, slots []int, u *UpdateBinding, rte *queryReleaseRTE) (*sqltype.NodeTreePayload, error) {
	targets := make([]releaseTarget, 0, len(slots)+len(u.Groups))
	groupIndex := 0
	var group AssignmentGroup
	var groupSchema []catalog.Column
	var junk []releaseTarget
	for i, slot := range slots {
		assignment := u.Assignments[i]
		root := releaseExpression(assignment)
		usage := relation.Columns[slot].Usage
		var err error
		if assignment == nil || u.DefaultOrigins != nil && u.DefaultOrigins[i].Requested {
			root, err = releaseDefault(usage)
		} else if groupIndex < len(u.Groups) && u.Groups[groupIndex].Start == i {
			group = u.Groups[groupIndex]
			groupIndex++
			b.releaseState().hasSubLinks = true
			owner, ok := releaseUpdateSubquery(assignment)
			if !ok || owner.QueryPlan.ReleaseTree == nil {
				return nil, fmt.Errorf("stuntgres: missing analyzed UPDATE group source")
			}
			groupSchema = owner.QueryPlan.Root.Schema()
			sublink, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeSubLink, sqltype.NodeTreeInt(5), sqltype.NodeTreeInt(int64(groupIndex)), sqltype.NodeTreeChild(nil), sqltype.NodeTreeChild(nil), sqltype.NodeTreeChild(owner.QueryPlan.ReleaseTree), sqltype.NodeTreeLocation())
			if err != nil {
				return nil, err
			}
			junk = append(junk, releaseTarget{root: sublink, junk: true})
		}
		if err != nil {
			return nil, err
		}
		if group.Width != 0 && i >= group.Start && i < group.Start+group.Width {
			column := i - group.Start + 1
			actual := groupSchema[column-1].Usage
			param, err := sqltype.NewNodeTreeNode(sqltype.NodeTreeParam, sqltype.NodeTreeInt(3), sqltype.NodeTreeInt(int64(groupIndex<<16|column)), sqltype.NodeTreeType(actual.Type), sqltype.NodeTreeInt(int64(actual.Typmod)), sqltype.NodeTreeUint(uint64(actual.Collation.ID)), sqltype.NodeTreeLocation())
			if err != nil {
				return nil, err
			}
			root, err = b.releaseAssignmentCoercion(assignment, actual, param)
			if err != nil {
				return nil, err
			}
		} else if root == nil && assignment != nil {
			root, err = b.releaseQueryScalar(assignment)
			if err != nil {
				return nil, err
			}
		}
		att := relation.Attributes[slot]
		if u.ArrayTargets != nil && u.ArrayTargets[i] != nil {
			base, err := QueryVarTree(b.releaseMutationVar(int(att)), 0, usage)
			if err != nil {
				return nil, err
			}
			root, err = b.releaseIndirection(u.ArrayTargets[i], base, root)
			if err != nil {
				return nil, err
			}
		}
		targets = append(targets, releaseAssignmentTarget(relation, slot, root))
		rte.updated = append(rte.updated, uint32(att+7))
	}
	number := len(targets) + 1
	for _, attribute := range relation.Attributes {
		number = max(number, int(attribute)+1)
	}
	for i := range junk {
		junk[i].number, junk[i].explicitNumber = int64(number+i), true
	}
	return freezeReleaseTargets(append(targets, junk...))
}

func releaseUpdateSubquery(expression expr.Expr) (plan.SubqueryExpr, bool) {
	for {
		switch e := expression.(type) {
		case plan.SubqueryExpr:
			return e, true
		case plan.CoercionExpr:
			expression = e.Child
		case plan.DatumCastExpr:
			expression = e.Child
		default:
			return plan.SubqueryExpr{}, false
		}
	}
}

func (b *Binder) releaseAssignmentCoercion(assigned expr.Expr, source sqltype.Usage, child *sqltype.NodeTreePayload) (*sqltype.NodeTreePayload, error) {
	if assigned.ResultUsage() == source {
		return child, nil
	}
	switch n := assigned.(type) {
	case plan.CoercionExpr:
		input, err := b.releaseAssignmentCoercion(n.Child, source, child)
		if err != nil {
			return nil, err
		}
		return b.releaseNativeCast(input, n.Child.ResultUsage(), n.ResultUsage(), n.Plan, n.Mode)
	case plan.DatumCastExpr:
		input, err := b.releaseAssignmentCoercion(n.Child, source, child)
		if err != nil {
			return nil, err
		}
		return releaseDatumCast(input, n.ResultUsage(), releaseCastFormat(n.Mode), n.Method[0])
	default:
		return nil, fmt.Errorf("stuntgres: missing analyzed assignment coercion for %T", assigned)
	}
}

func (b *Binder) releaseMergeArms(out *Binding, raw *parser.Merge, rte *queryReleaseRTE) (*sqltype.NodeTreePayload, error) {
	arms := make([]*sqltype.NodeTreePayload, len(out.Merge.Arms))
	for i, arm := range out.Merge.Arms {
		match, command := int64(0), int64(7)
		var targets *sqltype.NodeTreePayload
		var err error
		switch arm.Match {
		case parser.MergeNotMatchedBySource:
			match = 1
		case parser.MergeNotMatched:
			match = 2
		}
		switch arm.Action {
		case parser.MergeUpdateAction:
			command = 2
			rte.permission |= releaseUpdatePerm
			targets, err = b.releaseUpdateTargets(out.Relation, arm.Input.Targets, arm.Input.Update, rte)
		case parser.MergeInsertAction:
			command = 3
			rte.permission |= releaseInsertPerm
			targets, _, err = b.releaseInsertTargets(&arm.Input, raw.Arms[i].DefaultValues)
		case parser.MergeDeleteAction:
			command = 4
			rte.permission |= releaseDeletePerm
		}
		if err != nil {
			return nil, err
		}
		condition, err := b.releaseQueryScalar(arm.Condition)
		if err != nil {
			return nil, err
		}
		arms[i], err = sqltype.NewNodeTreeNode(sqltype.NodeTreeMergeAction, sqltype.NodeTreeInt(match), sqltype.NodeTreeInt(command), sqltype.NodeTreeInt(releaseOverride(raw.Arms[i].Override)), sqltype.NodeTreeChild(condition), sqltype.NodeTreeChild(targets), sqltype.NodeTreeChild(nil))
		if err != nil {
			return nil, err
		}
	}
	return sqltype.NewNodeTreeList(arms...)
}
