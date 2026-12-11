package stored

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/sqltype"
)

func RemapRuleBinding(
	view catalog.Read,
	b analyze.Binding,
	ref func(ids.ObjectRef) ids.ObjectRef,
	typ func(*sqltype.Descriptor) *sqltype.Descriptor,
	collation typedef.CollationRemapper,
	procedure catalog.ProcedureRemapper,
) (analyze.Binding, error) {
	typ = analyze.RecordTypeMapper(typ, collation)
	return remapRuleBinding(context.Background(), view, b, ref, typ, collation, 0, nil, procedure, nil)
}

func remapRuleBinding(
	ctx context.Context,
	view catalog.Read,
	b analyze.Binding,
	ref func(ids.ObjectRef) ids.ObjectRef,
	typ func(*sqltype.Descriptor) *sqltype.Descriptor,
	collation typedef.CollationRemapper,
	routineFormals int,
	addressMapper func(ids.ObjectAddress) ids.ObjectAddress,
	procedure catalog.ProcedureRemapper,
	refresh dependencyRefresh,
	retiredReads ...routineRetiredReads,
) (analyze.Binding, error) {
	mapper := newRuleRemapper(ctx, view, ref, typ, collation, routineFormals, addressMapper, procedure, refresh)
	if len(retiredReads) != 0 {
		mapper.retiredRoutineReads = retiredReads[0]
		mapper.routineRows = true
	}
	return remapRuleBindingMapped(view, b, ref, typ, collation, mapper)
}

func newRuleRemapper(ctx context.Context, view catalog.Read, ref func(ids.ObjectRef) ids.ObjectRef, typ func(*sqltype.Descriptor) *sqltype.Descriptor, collation typedef.CollationRemapper, routineFormals int, addressMapper func(ids.ObjectAddress) ids.ObjectAddress, procedure catalog.ProcedureRemapper, refresh dependencyRefresh) *ViewQueryRemapper {
	ctx = nonNilContext(ctx)
	mapper := &ViewQueryRemapper{Context: ctx, Catalog: view, Ref: ref, Type: typ, Collation: collation, Procedure: originalProcedureMapper(ctx, view, nil, procedure), routineFormals: routineFormals, addressMapper: addressMapper, refreshDependency: refresh}
	mapper.Mutation = func(definition *plan.CTEDefinition) (analyze.Binding, error) {
		mutation, ok := analyze.MutationBinding(definition)
		if !ok {
			return analyze.Binding{}, fmt.Errorf("stuntgres: missing checked modifying CTE binding")
		}
		return remapRuleBindingMapped(view, *mutation, ref, typ, collation, mapper)
	}
	return mapper
}

func remapRuleBindingMapped(
	view catalog.Read,
	b analyze.Binding,
	ref func(ids.ObjectRef) ids.ObjectRef,
	typ func(*sqltype.Descriptor) *sqltype.Descriptor,
	collation typedef.CollationRemapper,
	mapper *ViewQueryRemapper,
) (result analyze.Binding, failure error) {
	mapper.queryDepth++
	defer func() {
		mapper.queryDepth--
		if failure == nil {
			failure = mapper.ctx().Err()
		}
		if failure != nil {
			result = analyze.Binding{}
			if mapper.queryDepth == 0 {
				mapper.discard()
			}
		}
	}()
	originalRef := b.Ref
	originalReturning := b.Returning
	mapExpr := func(expr expr.Expr) (expr.Expr, error) {
		if expr == nil {
			return nil, nil
		}
		return mapper.scalar(expr, ScalarRemap{RowRef: ref, Query: mapper.Nested, RoutineFormals: mapper.routineFormals})
	}
	mapTargetExpr := func(expr expr.Expr) (expr.Expr, bool, error) {
		if expr == nil {
			return nil, false, nil
		}
		next, err := mapExpr(expr)
		return next, true, err // Import remints the complete scalar identity tree.
	}
	mapList := func(list []expr.Expr) ([]expr.Expr, error) {
		if len(list) == 0 {
			return list, nil
		}
		next := slices.Clone(list)
		for i, expr := range next {
			var err error
			next[i], err = mapExpr(expr)
			if err != nil {
				return nil, err
			}
		}
		return next, nil
	}
	mapQuery := func(root plan.Node) (plan.Node, error) {
		if root == nil {
			return nil, nil
		}
		if _, project := root.(*plan.ProjectNode); project {
			return mapper.Nested(root)
		}
		return mapper.Query(root)
	}
	mapSources := func(sources []exec.Leaf) ([]exec.Leaf, error) {
		next := slices.Clone(sources)
		for i := range next {
			old := next[i].Relation
			originalRef := next[i].Ref
			next[i].Ref = ref(next[i].Ref)
			next[i].Relation, _ = view.Relation(next[i].Ref.Address)
			next[i].Storage = nil
			if old != nil && next[i].Relation != nil && !slices.Equal(old.Attributes, next[i].Relation.Attributes) {
				uses := make([]int, 0, len(next[i].Relation.Attributes))
				for _, slot := range next[i].Uses {
					if slot < 0 || slot >= len(old.Attributes) {
						return nil, ids.ErrCatalogReplaced
					}
					attribute := old.Attributes[slot]
					live := next[i].Relation.IndexForAttribute(attribute)
					if live < 0 {
						if next[i].WholeRowRead && mapper.retiredRoutineReads.contains(originalRef, attribute) {
							continue
						}
						return nil, ids.ErrCatalogReplaced
					}
					uses = append(uses, live)
				}
				if mapper.routineRows && next[i].WholeRowRead {
					uses = appendNewWholeRowUses(uses, old, next[i].Relation)
				}
				next[i].Uses = uses
			}
		}
		return next, nil
	}
	mapUsage := func(usage sqltype.Usage) (sqltype.Usage, error) {
		usage.Type = typ(usage.Type)
		var err error
		if collation != nil {
			usage.Collation, err = collation(usage.Collation)
		}
		return usage, err
	}
	var mapUpdate func(*analyze.UpdateBinding) (*analyze.UpdateBinding, error)
	mapUpdate = func(update *analyze.UpdateBinding) (*analyze.UpdateBinding, error) {
		if update == nil {
			return nil, nil
		}
		next := *update
		var err error
		next.Assignments, err = mapList(update.Assignments)
		if err != nil {
			return nil, err
		}
		next.ArrayTargets, err = MapRuleAssignmentTargets(update.ArrayTargets, mapTargetExpr, mapUsage)
		if err != nil {
			return nil, err
		}
		next.Predicate, err = mapExpr(update.Predicate)
		if err != nil {
			return nil, err
		}
		next.From, err = mapQuery(update.From)
		if err != nil {
			return nil, err
		}
		return &next, nil
	}
	mapReturning := func(returning *analyze.Returning) (*analyze.Returning, error) {
		if returning == nil {
			return nil, nil
		}
		next := *returning
		var err error
		next.Expressions, err = mapList(returning.Expressions)
		if err != nil {
			return nil, err
		}
		next.Schema = slices.Clone(returning.Schema)
		for i := range next.Schema {
			next.Schema[i].Usage.Type = typ(next.Schema[i].Usage.Type)
			if collation != nil {
				next.Schema[i].Usage.Collation, err = collation(next.Schema[i].Usage.Collation)
				if err != nil {
					return nil, err
				}
			}
		}
		return &next, nil
	}
	b.Ref = ref(b.Ref)
	var current *catalog.Relation
	if b.Relation != nil {
		current, _ = view.Relation(b.Ref.Address)
		if current == nil {
			return b, ids.ErrCatalogReplaced
		}
		b.Storage = nil
	}
	var err error
	b.Parameters.Types = slices.Clone(b.Parameters.Types)
	for i, usage := range b.Parameters.Types {
		b.Parameters.Types[i], err = mapUsage(usage)
		if err != nil {
			return b, err
		}
	}
	b.QuerySources, err = mapSources(b.QuerySources)
	if err != nil {
		return b, err
	}
	b.ArrayTargets, err = MapRuleAssignmentTargets(b.ArrayTargets, mapTargetExpr, mapUsage)
	if err != nil {
		return b, err
	}
	if b.Query != nil {
		b.Query, err = mapper.remapQueryOwner(b.Query)
		if err != nil {
			return b, err
		}
	}
	b.Expressions = slices.Clone(b.Expressions)
	for i, row := range b.Expressions {
		b.Expressions[i], err = mapList(row)
		if err != nil {
			return b, err
		}
	}
	b.Insert.Defaults, err = mapList(b.Insert.Defaults)
	if err != nil {
		return b, err
	}
	b.Predicate, err = mapExpr(b.Predicate)
	if err != nil {
		return b, err
	}
	b.Delete.Using, err = mapQuery(b.Delete.Using)
	if err != nil {
		return b, err
	}
	b.Update, err = mapUpdate(b.Update)
	if err != nil {
		return b, err
	}
	if b.Merge != nil {
		merge := *b.Merge
		merge.Source, err = mapQuery(merge.Source)
		if err != nil {
			return b, err
		}
		merge.On, err = mapExpr(merge.On)
		if err != nil {
			return b, err
		}
		merge.Arms = slices.Clone(merge.Arms)
		for i := range merge.Arms {
			merge.Arms[i].Condition, err = mapExpr(merge.Arms[i].Condition)
			if err != nil {
				return b, err
			}
			merge.Arms[i].Input, err = remapRuleBindingMapped(view, merge.Arms[i].Input, ref, typ, collation, mapper)
			if err != nil {
				return b, err
			}
		}
		b.Merge = &merge
	}
	b.Returning, err = mapReturning(b.Returning)
	if err != nil {
		return b, err
	}
	b.Dependencies = slices.Clone(b.Dependencies)
	if len(mapper.retiredRoutineReads) != 0 {
		b.Dependencies = mapper.retiredRoutineReads.prune(b.Dependencies)
	}
	for i := range b.Dependencies {
		b.Dependencies[i].Ref = ref(b.Dependencies[i].Ref)
	}
	if err := mapper.refreshDependency.apply(b.Dependencies); err != nil {
		return b, err
	}
	b.Prepared.SequenceConstants = slices.Clone(b.Prepared.SequenceConstants)
	for i := range b.Prepared.SequenceConstants {
		b.Prepared.SequenceConstants[i].Ref = ref(b.Prepared.SequenceConstants[i].Ref)
	}
	if b.Insert.Conflict != nil {
		next := *b.Insert.Conflict.Clone()
		if next.Constraint != (ids.ObjectAddress{}) {
			constraintRef := originalRef
			constraintRef.Address = next.Constraint
			next.Constraint = ref(constraintRef).Address
		}
		if next.NamedIndex != (ids.ObjectAddress{}) {
			indexRef := originalRef
			indexRef.Address = next.NamedIndex
			next.NamedIndex = ref(indexRef).Address
		}
		next.Keys = slices.Clone(next.Keys)
		for i := range next.Keys {
			next.Keys[i].Expression, err = mapExpr(next.Keys[i].Expression)
			if err != nil {
				return b, err
			}
			if collation != nil && next.Keys[i].Collation != 0 {
				mapped, err := collation(sqltype.CollationRef{ID: next.Keys[i].Collation})
				if err != nil {
					return b, err
				}
				next.Keys[i].Collation = mapped.ID
			}
		}
		next.Predicate, err = mapExpr(next.Predicate)
		if err != nil {
			return b, err
		}
		next.Update, err = mapUpdate(next.Update)
		if err != nil {
			return b, err
		}
		if next.Returning == originalReturning {
			next.Returning = b.Returning
		} else {
			next.Returning, err = mapReturning(next.Returning)
			if err != nil {
				return b, err
			}
		}
		next.Sources, err = mapSources(next.Sources)
		if err != nil {
			return b, err
		}
		b.Insert.Conflict = &next
	}
	b.CTEs = slices.Clone(b.CTEs)
	for i, definition := range b.CTEs {
		mapped, err := mapper.CTE(definition)
		if err != nil {
			return b, err
		}
		b.CTEs[i] = mapped
	}
	b.Rule.CTEs = nil
	if current != nil {
		b, err = refreshRuleBinding(view, b, current, mapper.retiredRoutineReads, mapper.routineRows)
		if err != nil {
			return b, err
		}
	}
	b.ReleaseTree, err = mapper.remapRelease(b.ReleaseTree)
	if err != nil {
		return b, err
	}
	return b, nil
}

func RemapRules(
	view catalog.Read,
	d *catalog.Relation,
	mapping map[ids.ObjectAddress]ids.ObjectAddress,
	ref func(ids.ObjectRef) ids.ObjectRef,
	typ func(*sqltype.Descriptor) *sqltype.Descriptor,
	collation typedef.CollationRemapper,
	supplied catalog.ProcedureRemapper,
) (*catalog.Relation, error) {
	typ = analyze.RecordTypeMapper(typ, collation)
	return remapRules(context.Background(), view, d, mapping, ref, typ, collation, supplied, nil)
}

func remapRules(
	ctx context.Context,
	view catalog.Read,
	d *catalog.Relation,
	mapping map[ids.ObjectAddress]ids.ObjectAddress,
	ref func(ids.ObjectRef) ids.ObjectRef,
	typ func(*sqltype.Descriptor) *sqltype.Descriptor,
	collation typedef.CollationRemapper,
	supplied catalog.ProcedureRemapper,
	refresh dependencyRefresh,
) (*catalog.Relation, error) {
	ctx = nonNilContext(ctx)
	if ns, ok := view.Namespace(d.Namespace()); ok && ns.Temporary != (ids.SessionToken{}) {
		mapping = nil
		ref = func(old ids.ObjectRef) ids.ObjectRef {
			if old == (ids.ObjectRef{}) {
				return old
			}
			old = view.CatalogOwner().Domain.Ref(old.Epoch, old.Address)
			old.Epoch = view.Epoch()
			return old
		}
		// This is the distinct retained-target lane: import address mapping
		// must not reach its types. Preserve its occurrence records as well.
		typ = analyze.RecordTypeMapper(func(old *sqltype.Descriptor) *sqltype.Descriptor {
			if old == nil {
				return nil
			}
			if d, ok := view.Type(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(old.ID())}); ok {
				return d.SQLType
			}
			return old
		})
	}
	procedure := originalProcedureMapper(ctx, view, mapping, supplied)
	copy := *d
	copy.Rules = RulesPayload(slices.Clone(RulesOf(d)))
	for i := range RulesOf(&copy) {
		r := &RulesOf(&copy)[i]
		mapper := newRuleRemapper(ctx, view, ref, typ, collation, 0, objectAddressMapper(mapping), procedure, refresh)
		var err error
		if r.condition != nil {
			r.condition, err = mapper.scalar(r.condition, ScalarRemap{RowRef: ref, Query: mapper.Nested})
			if err != nil {
				return nil, err
			}
		}
		if r.conditionPresentation != nil {
			r.conditionPresentation, err = remapViewMapped(ctx, view, r.conditionPresentation, mapping, ref, typ, collation, refresh, mapper)
			if err != nil {
				return nil, err
			}
		}
		if r.conditionBinding != nil {
			next, err := remapRuleBindingMapped(view, *r.conditionBinding, ref, typ, collation, mapper)
			if err != nil {
				return nil, err
			}
			r.conditionBinding = &next
		}
		r.actions = slices.Clone(r.actions)
		for j := range r.actions {
			action := &r.actions[j]
			action.binding, err = remapRuleBindingMapped(view, action.binding, ref, typ, collation, mapper)
			if err != nil {
				return nil, err
			}
			if action.presentation != nil {
				action.presentation, err = remapViewMapped(ctx, view, action.presentation, mapping, ref, typ, collation, refresh, mapper)
				if err != nil {
					return nil, err
				}
			}
			action.modifierPresentations = maps.Clone(action.modifierPresentations)
			for statement, presentation := range action.modifierPresentations {
				mapped, err := remapViewMapped(ctx, view, presentation, mapping, ref, typ, collation, refresh, mapper)
				if err != nil {
					return nil, err
				}
				action.modifierPresentations[statement] = mapped
			}
		}
		r.releaseTree, err = mapper.remapRelease(r.releaseTree)
		if err != nil {
			return nil, err
		}
		r.references = slices.Clone(r.references)
		for j, a := range r.references {
			r.references[j] = mapper.addressMapper(a)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &copy, nil
}

// Definition OID reminting follows descriptor/expression import. Only named
// constraint identities change here; canonical recipe mapping keeps modifying
// WITH definitions and their scans coherent without remapping scalar types again.
func RemapRuleConstraintIdentities(view catalog.Read, d *catalog.Relation, mapping map[ids.ObjectAddress]ids.ObjectAddress) (*catalog.Relation, error) {
	ctx := context.Background()
	var replacement *catalog.Relation
	var shared *ViewQueryRemapper
	for i, r := range RulesOf(d) {
		var references []ids.ObjectAddress
		for j, address := range r.references {
			if next, ok := mapping[address]; ok && next != address {
				if references == nil {
					references = slices.Clone(r.references)
				}
				references[j] = next
			}
		}
		if references == nil {
			continue
		}
		if replacement == nil {
			addressMapper := objectAddressMapper(mapping)
			shared = &ViewQueryRemapper{Context: ctx, referencesOnly: true, addressMapper: func(old ids.ObjectAddress) ids.ObjectAddress {
				if old.ClassID != 2606 {
					return old
				}
				return addressMapper(old)
			}}
			copy := *d
			copy.Rules = RulesPayload(slices.Clone(RulesOf(d)))
			replacement = &copy
		}
		// The closures below capture this copy, so an unchanged owner allocates nothing.
		release := shared
		r.references = references
		r.actions = slices.Clone(r.actions)
		conflict := func(b analyze.Binding) (analyze.Binding, error) {
			if b.Insert.Conflict != nil {
				if address, ok := mapping[b.Insert.Conflict.Constraint]; ok && address != b.Insert.Conflict.Constraint {
					copy := *b.Insert.Conflict
					copy.Constraint = address
					b.Insert.Conflict = &copy
				}
			}
			var err error
			b.ReleaseTree, err = release.remapRelease(b.ReleaseTree)
			if err != nil {
				return analyze.Binding{}, err
			}
			if b.Query != nil {
				root, err := release.remapRelease(b.Query.ReleaseTree)
				if err != nil {
					return analyze.Binding{}, err
				}
				if root != b.Query.ReleaseTree {
					copy := *b.Query
					copy.ReleaseTree = root
					b.Query = &copy
				}
			}
			return b, nil
		}
		for j := range r.actions {
			next, err := conflict(r.actions[j].binding)
			if err != nil {
				return nil, err
			}
			if len(r.actions[j].binding.CTEs) == 0 {
				r.actions[j].binding = next
				continue
			}
			mapper := NewRuleTreeMapper(view, nil, 0, nil, RuleTreeMapping{
				Mutation: func(definition *plan.CTEDefinition) (analyze.Binding, error) {
					mutation, _ := analyze.MutationBinding(definition)
					return conflict(*mutation)
				},
			})
			next, err = MapRuleBindingRecipes(next, mapper)
			if err != nil {
				return nil, err
			}
			r.actions[j].binding = next
		}
		var err error
		r.releaseTree, err = release.remapRelease(r.releaseTree)
		if err != nil {
			return nil, err
		}
		RulesOf(replacement)[i] = r
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if replacement == nil {
		return d, nil
	}
	return replacement, nil
}
