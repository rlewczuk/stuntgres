package stored

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/sqltype"
)

// ReownExpressions remaps and retags every stored expression of next after
// its objects were renumbered by mapping (or, with typesOnly, after only
// their types changed). view is the catalog view of next; its owner supplies
// the reference domain.
func ReownExpressions(
	view catalog.Read,
	next *catalog.State,
	mapping map[ids.ObjectAddress]ids.ObjectAddress,
	typesOnly bool,
	routineRemap *catalog.RoutineRemap,
) error {
	return reownExpressions(view, next, mapping, typesOnly, routineRemap, true, catalog.Read{})
}

// Transform refresh already stabilized its routine declarations and payloads.
// Reuse the same expression owner without allocating another seed revision pass.
func reownExpressions(
	view catalog.Read,
	next *catalog.State,
	mapping map[ids.ObjectAddress]ids.ObjectAddress,
	typesOnly bool,
	routineRemap *catalog.RoutineRemap,
	refreshRoutines bool,
	original catalog.Read,
) error {
	ref := func(old ids.ObjectRef) ids.ObjectRef {
		return reownExpressionReference(view, next, mapping, typesOnly, old)
	}
	createdRemap := routineRemap == nil
	if routineRemap == nil {
		leaf := func(old *sqltype.Descriptor) *sqltype.Descriptor {
			if old == nil {
				return nil
			}
			address := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(old.ID())}
			if target, ok := mapping[address]; ok {
				address = target
			}
			if d, ok := next.Type(address); ok {
				return d.SQLType
			}
			return old
		}
		routineRemap = NewRoutineRemap(view, mapping, leaf, nil, typesOnly)
	}
	if err := ReownInstalledDomainChecks(view, next, mapping, typesOnly, routineRemap); err != nil {
		return err
	}
	if createdRemap && !typesOnly {
		if err := routine.RebindRoutineDefinitions(next, routineRemap); err != nil {
			return err
		}
	}
	typ, collation, procedure := routineRemap.Type, routineRemap.Collation, routineRemap.Procedure
	refresh := dependencyRefresh(routineRemap.RefreshDependency)
	mapper := &ViewQueryRemapper{
		Catalog:           view,
		Ref:               func(ref ids.ObjectRef) ids.ObjectRef { return ref },
		Type:              typ,
		Collation:         collation,
		Procedure:         procedure,
		refreshDependency: refresh,
	}
	retag := func(node expr.Expr) (expr.Expr, bool, error) {
		return MapExpression(view, node, ScalarRetag{Type: typ, Procedure: procedure, Collation: collation}, mapper.Nested, nil)
	}
	statisticsRetag := func(node expr.Expr) (expr.Expr, bool, error) {
		if typesOnly && !routineExpressionChanged(view, node, typ) {
			// The operation's routine remapper clones even unchanged declarations.
			// Keep their genuine original identity when the existing declaration
			// preflight proves it unchanged; the full mapper still checks hidden
			// type/collation/provider fields and reports actual retag changes.
			identity := func(p *catalog.Procedure) (*catalog.Procedure, error) { return p, nil }
			return MapExpression(view, node, ScalarRetag{Type: typ, Procedure: identity, Collation: collation}, mapper.Nested, nil)
		}
		return retag(node)
	}
	if typesOnly && refreshRoutines {
		if err := reownRoutineTypes(view, next, typ, routineRemap); err != nil {
			return err
		}
	}
	typeEvolution := typesOnly && createdRemap && refreshRoutines && original.State() == nil && len(mapping) == 0 && next.ACLItemImport() == nil
	// Retagging resolves captured provider descriptors in the destination.
	// Remap source references first, exactly once, before that lookup.
	for address, descriptor := range next.Descriptors() {
		if original.State() != nil {
			validate := false
			switch d := descriptor.(type) {
			case *catalog.Relation:
				validate = d.HasTriggers() || len(RulesOf(d)) != 0 || ExpressionDescriptorsChanged(view, d, typ)
			case *catalog.Type:
				validate = d.DomainDefault != nil || len(d.DomainChecks) != 0
			case *catalog.Statistics:
				validate = true
			case *catalog.PublicationRelation:
				validate = d.Filter != nil
			}
			if validate {
				provider, old := original.CatalogOwner().Provider(address.ClassID), original.Get(address)
				if provider == nil || old == nil {
					return ids.ErrCatalogReplaced
				}
				if err := provider.Validate(original, old); err != nil {
					return err
				}
			}
		}
		if publication, ok := descriptor.(*catalog.PublicationRelation); ok {
			if condition := PolicyOf(publication.Filter); condition != nil {
				frozen, err := remapView(view, condition.Presentation(), mapping, ref, typ, collation, nil, procedure, refresh)
				if err != nil {
					return err
				}
				copy := *publication
				copy.Filter = NewPolicy(condition.Syntax(), frozen.Query().Root.(*plan.ProjectNode).Expressions[0], frozen)
				next.SetDescriptor(address, &copy)
			}
			continue
		}
		if statistics, ok := descriptor.(*catalog.Statistics); ok {
			copy, err := reownStatisticsExpressions(statistics, ref, statisticsRetag)
			if err != nil {
				return err
			}
			if copy != statistics {
				next.SetDescriptor(address, copy)
				if err := (catalog.StatisticsProvider{}).Validate(view.WithState(next), copy); err != nil {
					return err
				}
			}
			continue
		}
		if trigger, ok := descriptor.(*catalog.EventTrigger); ok {
			if typesOnly {
				continue
			}
			mapped := ref(trigger.Function)
			if mapped != trigger.Function {
				copy := *trigger
				copy.Function = mapped
				next.SetDescriptor(address, &copy)
				if err := (catalog.EventTriggerProvider{}).Validate(view.WithState(next), &copy); err != nil {
					return err
				}
			}
			continue
		}
		if domain, ok := descriptor.(*catalog.Type); ok && (len(domain.DomainChecks) != 0 || domain.DomainDefault != nil) {
			if installedDomainCheckRecipes(domain) && domain.DomainDefault == nil {
				continue
			}
			if typesOnly {
				changed := false
				for _, check := range domain.DomainChecks {
					changed = changed || routineExpressionChanged(view, check.Expression, typ)
				}
				if domain.DomainDefault != nil {
					changed = changed || routineExpressionChanged(view, domain.DomainDefault.Expression, typ)
				}
				if !changed {
					continue
				}
			}
			copy := *domain
			if !installedDomainCheckRecipes(domain) {
				var err error
				copy.DomainChecks, err = reownDomainCheckDefinitions(view, domain.DomainChecks, ref, retag, refresh)
				if err != nil {
					return err
				}
			}
			if domain.DomainDefault != nil {
				definition := *domain.DomainDefault
				node, err := RemapExpression(definition.Expression, ref, nil)
				if err != nil {
					return err
				}
				node, _, err = retag(node)
				if err != nil {
					return err
				}
				definition.Expression = node
				definition.Dependencies = append([]ids.ObjectRef(nil), definition.Dependencies...)
				for i := range definition.Dependencies {
					definition.Dependencies[i] = ref(definition.Dependencies[i])
				}
				copy.DomainDefault = &definition
			}
			next.SetDescriptor(address, &copy)
			continue
		}
		d, ok := descriptor.(*catalog.Relation)
		if !ok {
			continue
		}
		if d.HasTriggers() {
			previous := d
			var err error
			d, err = remapTriggers(view, d, mapping, ref, typ, collation, procedure, refresh, typeEvolution)
			if err != nil {
				return err
			}
			if d != previous {
				next.SetDescriptor(address, d)
			}
		}
		if len(RulesOf(d)) != 0 {
			var err error
			d, err = remapRules(view, d, mapping, ref, typ, collation, procedure, refresh)
			if err != nil {
				return err
			}
			next.SetDescriptor(address, d)
		}
		var unreadLayout unreadViewLayout
		if typeEvolution && d.View != nil {
			var err error
			unreadLayout, err = analyzeUnreadViewLayout(view, d)
			if err != nil {
				return err
			}
		}
		if typesOnly && next.ACLItemImport() == nil && len(unreadLayout) == 0 && !ExpressionDescriptorsChanged(view, d, typ) {
			continue
		}
		if len(d.ColumnMeta.Defaults) != 0 {
			copy := *d
			copy.ColumnMeta.Defaults = make(map[int32]catalog.ColumnDefault, len(d.ColumnMeta.Defaults))
			for attribute, definition := range d.ColumnMeta.Defaults {
				node, err := RemapExpression(definition.Expression, ref, nil)
				if err != nil {
					return err
				}
				node, _, err = retag(node)
				if err != nil {
					return err
				}
				definition.Expression = node
				definition.Dependencies = append([]ids.ObjectRef(nil), definition.Dependencies...)
				for i := range definition.Dependencies {
					definition.Dependencies[i] = ref(definition.Dependencies[i])
				}
				copy.ColumnMeta.Defaults[attribute] = definition
			}
			d = &copy
			next.SetDescriptor(address, d)
		}
		if len(d.ColumnMeta.Generations) != 0 {
			copy := *d
			copy.ColumnMeta.Generations = make(map[int32]catalog.ColumnGeneration, len(d.ColumnMeta.Generations))
			for attribute, definition := range d.ColumnMeta.Generations {
				node, err := RemapExpression(definition.Expression, ref, nil)
				if err != nil {
					return err
				}
				node, _, err = retag(node)
				if err != nil {
					return err
				}
				definition.Expression = node
				planned, err := RemapExpression(definition.Planned, ref, nil)
				if err != nil {
					return err
				}
				planned, _, err = retag(planned)
				if err != nil {
					return err
				}
				definition.Planned = planned
				definition.Dependencies = append([]ids.ObjectRef(nil), definition.Dependencies...)
				for i := range definition.Dependencies {
					definition.Dependencies[i] = ref(definition.Dependencies[i])
				}
				copy.ColumnMeta.Generations[attribute] = definition
			}
			d = &copy
			next.SetDescriptor(address, d)
		}
		if len(d.Constraints.Check) != 0 {
			copy := *d
			copy.Constraints.Check = append([]catalog.CheckConstraint(nil), d.Constraints.Check...)
			for i := range copy.Constraints.Check {
				c := &copy.Constraints.Check[i]
				node, err := RemapExpression(c.Expression, ref, nil)
				if err != nil {
					return err
				}
				node, _, err = retag(node)
				if err != nil {
					return err
				}
				c.Expression = node
				c.Dependencies = append([]catalog.ExpressionDependency(nil), c.Dependencies...)
				for j := range c.Dependencies {
					c.Dependencies[j].Ref = ref(c.Dependencies[j].Ref)
				}
				if err := refresh.apply(c.Dependencies); err != nil {
					return err
				}
			}
			if err := RefreshGenerationChecks(&copy, view); err != nil {
				return err
			}
			d = &copy
			next.SetDescriptor(address, d)
		}
		if d.SQLIndex != nil {
			copy := *d
			definition := *d.SQLIndex
			definition.Keys = append([]catalog.IndexKey(nil), definition.Keys...)
			for i, key := range definition.Keys {
				if collation != nil {
					capability, err := collation(key.CollationRef)
					if err != nil {
						return err
					}
					definition.Keys[i].CollationRef = capability
					if target, ok := mapping[ids.ObjectAddress{ClassID: ids.CollationClassID, ObjectID: ids.OID(key.Collation)}]; ok {
						definition.Keys[i].Collation = uint32(target.ObjectID)
					}
				}
				if key.Derived == nil {
					continue
				}
				derived := *key.Derived
				node, err := RemapExpression(derived.Definition, ref, nil)
				if err != nil {
					return err
				}
				node, _, err = retag(node)
				if err != nil {
					return err
				}
				derived.Definition = node
				node, err = RemapExpression(derived.Execution, ref, nil)
				if err != nil {
					return err
				}
				node, _, err = retag(node)
				if err != nil {
					return err
				}
				derived.Execution = node
				derived.Dependencies = append([]ids.ObjectRef(nil), derived.Dependencies...)
				for j := range derived.Dependencies {
					derived.Dependencies[j] = ref(derived.Dependencies[j])
				}
				definition.Keys[i].Derived = &derived
			}
			if predicate := definition.Predicate; predicate != nil {
				p := *predicate
				node, err := RemapExpression(p.Definition, ref, nil)
				if err != nil {
					return err
				}
				p.Definition, _, err = retag(node)
				if err != nil {
					return err
				}
				node, err = RemapExpression(p.Execution, ref, nil)
				if err != nil {
					return err
				}
				p.Execution, _, err = retag(node)
				if err != nil {
					return err
				}
				p.Dependencies = append([]ids.ObjectRef(nil), p.Dependencies...)
				for j := range p.Dependencies {
					p.Dependencies[j] = ref(p.Dependencies[j])
				}
				definition.Predicate = &p
			}
			copy.SQLIndex = &definition
			d = &copy
			next.SetDescriptor(address, d)
		}
		if catalog.HierarchyRelation(d) {
			var err error
			d, err = RemapPartitionDescriptor(view, d, ref, typ, mapping, typesOnly, collation, procedure)
			if err != nil {
				return err
			}
			next.SetDescriptor(address, d)
		}
		if len(d.Security.Policies) != 0 {
			var err error
			d, err = remapPolicies(view, d, mapping, ref, typ, collation, procedure, refresh)
			if err != nil {
				return err
			}
			next.SetDescriptor(address, d)
		}
		if d.View == nil {
			continue
		}
		definition, err := remapViewWithUnreadLayout(remapViewWithUnreadLayoutInput{
			View:          view,
			Original:      ViewOf(d),
			Mapping:       mapping,
			Ref:           ref,
			Typ:           typ,
			Collation:     collation,
			AddressMapper: nil,
			Procedure:     procedure,
			Refresh:       refresh,
			UnreadLayout:  unreadLayout,
		})
		if err != nil {
			return err
		}
		copy := *d
		copy.View = ViewPayload(definition)
		next.SetDescriptor(address, &copy)
	}
	if routineRemap != nil {
		return routineRemap.Finish()
	}
	return nil
}
