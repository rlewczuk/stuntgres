package stored

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/sqltype"
)

type scalarRoutineDefaultCoercion = func(expr.Expr, sqltype.Usage) (expr.Expr, []catalog.ExpressionDependency, error)

// RefreshStoredScalarRoutine is a publication operation, not historical remapping.
// The DDL owner supplies its immutable pre-mutation read and checked private
// successor. Returned descriptors must join that same stage or all be discarded.
// No executable value, row, physical index entry or retained source is changed.
// coerce selects an implicit conversion for a successor default whose Usage
// differs from the frozen invocation's selected input Usage.
func RefreshStoredScalarRoutine(
	source, target catalog.Read,
	before, after *catalog.Procedure,
	revision func() (ids.DefinitionRevision, error),
	coerce scalarRoutineDefaultCoercion,
) (*ScalarRoutinePublish, error) {
	if source.State() == nil || target.State() == nil || source.CatalogOwner() == nil || source.CatalogOwner() != target.CatalogOwner() ||
		source.CatalogOwner().Domain == nil || source.CatalogOwner().Principals == nil || source.Epoch() != target.Epoch() ||
		before == nil || after == nil || before == after || revision == nil {
		return nil, ids.ErrCatalogReplaced
	}
	if source.Get(before.Address()) != before || target.Get(after.Address()) != after ||
		before.Address() != after.Address() || before.Namespace() != after.Namespace() || before.Name() != after.Name() ||
		before.Signature != after.Signature || before.RoutineKind != catalog.FunctionRoutine || after.RoutineKind != before.RoutineKind ||
		before.Result != after.Result || before.Owner != after.Owner || before.Extension != after.Extension || !authorization.EqualACL(before.ACL, after.ACL) ||
		after.Revision() <= before.Revision() {
		return nil, fmt.Errorf("stuntgres: invalid routine replacement publication")
	}
	xml2Configuration := extension.StockXML2.SupportsRoutineConfiguration(before) && extension.StockXML2.SupportsRoutineConfiguration(after)
	if xml2Configuration {
		// Only this checked configuration transition may update installed
		// carriers. Ordinary remap and declaration comparison stay strict.
		expected := *before
		expected.Configuration = after.Configuration
		if before.Configuration == after.Configuration || !routine.SameRoutineDeclaration(after, &expected) {
			return nil, fmt.Errorf("stuntgres: invalid XML2 configuration publication")
		}
	} else if before.RoutineDefinition() == nil || after.RoutineDefinition() == nil {
		return nil, fmt.Errorf("stuntgres: invalid routine replacement publication")
	}
	if err := (ProcedureProvider{}).Validate(source, before); err != nil {
		return nil, err
	}
	if err := (ProcedureProvider{}).Validate(target, after); err != nil {
		return nil, err
	}
	op := scalarRoutineRefresh{source: source, target: target, before: before, after: after, xml2Configuration: xml2Configuration, coerce: coerce}
	var changed []catalog.Descriptor
	for _, original := range source.Descriptors() {
		var next catalog.Descriptor
		var err error
		switch old := original.(type) {
		case *catalog.Relation:
			next, err = op.relation(old)
		case *catalog.Type:
			if len(old.DomainChecks) == 0 || !old.SQLType.IsDomain() {
				continue
			}
			next, err = op.domain(old)
		default:
			continue
		}
		if err != nil {
			return nil, err
		}
		if next == original {
			continue
		}
		if target.Get(original.Address()) != original {
			return nil, ids.ErrCatalogReplaced
		}
		rev, err := revision()
		if err != nil {
			return nil, err
		}
		switch edited := next.(type) {
		case *catalog.Relation:
			edited.ObjectRevision = rev
		case *catalog.Type:
			edited.ObjectRevision = rev
			edited.DomainPlanStamp = 0
		}
		changed = append(changed, next)
	}
	// Validate the complete private result before returning any installable set.
	// The source and caller's target remain untouched on every failure.
	completed := target
	if len(changed) != 0 {
		state := catalog.CloneState(target.State())
		for _, descriptor := range changed {
			state.SetDescriptor(descriptor.Address(), descriptor)
		}
		view := target.WithState(state)
		completed = view
		for _, projection := range op.domainProjections {
			if err := op.projectDomainRecipe(view, projection); err != nil {
				return nil, err
			}
		}
		for _, descriptor := range changed {
			if err := validateScalarRoutineConsumer(view, descriptor); err != nil {
				return nil, err
			}
		}
	}
	publication := &ScalarRoutinePublish{source: source, completed: completed, descriptors: changed, before: before, after: after}
	for _, descriptor := range changed {
		if relation, ok := descriptor.(*catalog.Relation); ok {
			relation.ScalarPublish = publication
		}
	}
	return publication, nil
}

func validateScalarRoutineConsumer(view catalog.Read, descriptor catalog.Descriptor) error {
	provider := view.CatalogOwner().Provider(descriptor.Address().ClassID)
	if provider == nil {
		return ids.ErrCatalogReplaced
	}
	return provider.Validate(view, descriptor)
}

type scalarRoutineRefresh struct {
	source, target    catalog.Read
	before, after     *catalog.Procedure
	xml2Configuration bool

	coerce            scalarRoutineDefaultCoercion
	domainProjections []scalarRoutineDomainProjection
}

func (r *scalarRoutineRefresh) expression(
	node expr.Expr,
	refs []ids.ObjectRef,
	dependencies []catalog.ExpressionDependency,
	indexDefinition expr.Expr,
	domain *scalarRoutineDomainRecipe,
) (expr.Expr, bool, error) {
	indexExecution := indexDefinition != nil
	// Only an actual index execution recipe may contain a cooked inline call.
	// Its definition remains strict stored authority. Authenticate every other
	// source field and original kernel through a local noninline view, then
	// publish conservative execution: the index owner's definition-first
	// PrepareIndexRecipe performs live admission and recomputes the route.
	xml2Source := func(call plan.InstalledXML2Expr) (plan.InstalledXML2Expr, error) {
		if call.Inline {
			if !indexExecution || call.Procedure == nil || call.Procedure.Configuration != nil ||
				!extension.StockXML2.SupportsRoutineConfiguration(call.Procedure) {
				return call, ids.ErrCatalogReplaced
			}
			call.Inline = false
		}
		return call, ValidateInstalledXML2(call, r.source)
	}
	needed := false
	executionXML2 := false
	var invalid error
	var capturedRevisions [1]ids.DefinitionRevision
	matchedDomainRevisions := capturedRevisions[:0]
	plan.WalkExpression(node, func(node expr.Expr) {
		if invalid != nil {
			return
		}
		var ref ids.ObjectRef
		var captured *catalog.Procedure
		switch call := node.(type) {
		case plan.SQLRoutineExpr:
			if call.Ref.Address != r.before.Address() {
				return
			}
			ref, captured = call.Ref, call.Procedure
			invalid = call.ValidateStoredProvider()
			if invalid == nil {
				_, invalid = currentRoutineCall(r.source, call)
			}
		case plan.InstalledXML2Expr:
			if call.Ref.Address != r.before.Address() && !(r.xml2Configuration && indexExecution) {
				return
			}
			executionXML2 = true
			ref, captured = call.Ref, call.Procedure
			if !r.xml2Configuration {
				invalid = ids.ErrCatalogReplaced
				return
			}
			_, invalid = xml2Source(call)
			if invalid == nil && call.Kernel != nil {
				invalid = (ScalarRenderer{CapturedManifest: refs, CapturedChecks: dependencies}).recordStoredRoutineDescriptor(r.source, call.Kernel)
			}
			if invalid == nil && indexExecution && call.Kernel != nil {
				inner := call.Ref
				inner.Address = call.Kernel.Address()
				if !slices.Contains(refs, inner) {
					invalid = fmt.Errorf("stuntgres: missing original index XML2 kernel capture")
				}
			}
		default:
			return
		}
		selected := ref.Address == r.before.Address()
		needed = needed || selected
		if invalid != nil {
			return
		}
		if selected && !routine.SameRoutineDeclaration(r.before, captured) {
			invalid = ids.ErrCatalogReplaced
			return
		}
		found := false
		for _, original := range refs {
			found = found || original == ref
		}
		for _, dep := range dependencies {
			if dep.Ref == ref {
				if dep.Revision != captured.Revision() || dep.Purpose != catalog.DefinitionDependency {
					if domain == nil {
						invalid = fmt.Errorf("stuntgres: mismatched routine replacement dependency")
						return
					}
					continue
				}
				if domain != nil && !slices.Contains(matchedDomainRevisions, dep.Revision) {
					matchedDomainRevisions = append(matchedDomainRevisions, dep.Revision)
				}
				found = true
			}
		}
		if !found {
			invalid = fmt.Errorf("stuntgres: missing routine replacement dependency")
		}
	})
	if invalid != nil {
		return nil, false, invalid
	}
	if domain != nil && needed {
		selected := r.source.Domain().Ref(r.source.Epoch(), r.before.Address())
		for _, dep := range dependencies {
			if dep.Ref.Address == selected.Address && (dep.Ref != selected || dep.Purpose != catalog.DefinitionDependency || !slices.Contains(matchedDomainRevisions, dep.Revision)) {
				return nil, false, fmt.Errorf("stuntgres: mismatched routine replacement dependency")
			}
		}
	}
	validatePair := indexExecution && r.xml2Configuration && executionXML2
	if validatePair && !needed {
		// A selected constant may have folded out of execution without
		// removing the need to authenticate its remaining sibling calls.
		validatePair = false
		plan.WalkExpression(indexDefinition, func(node expr.Expr) {
			if call, ok := node.(plan.InstalledXML2Expr); ok && call.Ref.Address == r.before.Address() {
				validatePair = true
			}
		})
	}
	if validatePair {
		// Revision-insensitive current declaration validation is not original
		// occurrence authority. Pair each execution with its own frozen
		// Definition, never with a current or canonical kernel substitute.
		type occurrence struct {
			ref     ids.ObjectRef
			source  expr.FoldSourceOccurrence
			ordinal uint32
		}
		type capture struct {
			call      plan.InstalledXML2Expr
			remaining int
		}
		key := func(call plan.InstalledXML2Expr) occurrence {
			return occurrence{call.Ref, call.Source, call.Occurrence}
		}
		sameOriginal := func(a, b *catalog.Procedure) bool {
			if a == nil || b == nil {
				return a == b
			}
			return a.Revision() != 0 && a.Revision() == b.Revision() && routine.SameRoutineDeclaration(a, b)
		}
		var originals map[occurrence]capture
		plan.WalkExpression(indexDefinition, func(node expr.Expr) {
			call, ok := node.(plan.InstalledXML2Expr)
			if !ok || invalid != nil {
				return
			}
			if invalid = ValidateInstalledXML2(call, r.source); invalid != nil {
				return
			}
			if originals == nil {
				originals = make(map[occurrence]capture)
			}
			identity := key(call)
			original, exists := originals[identity]
			if exists && (!sameOriginal(original.call.Procedure, call.Procedure) || !sameOriginal(original.call.Kernel, call.Kernel)) {
				invalid = fmt.Errorf("stuntgres: conflicting original index XML2 occurrence")
				return
			}
			original.call = call
			original.remaining++
			originals[identity] = original
		})
		plan.WalkExpression(node, func(node expr.Expr) {
			call, ok := node.(plan.InstalledXML2Expr)
			if !ok || invalid != nil {
				return
			}
			identity := key(call)
			original, exists := originals[identity]
			if !exists || original.remaining == 0 ||
				!sameOriginal(original.call.Procedure, call.Procedure) || !sameOriginal(original.call.Kernel, call.Kernel) {
				invalid = fmt.Errorf("stuntgres: mismatched original index XML2 occurrence")
				return
			}
			original.remaining--
			originals[identity] = original
		})
		if invalid != nil {
			return nil, false, invalid
		}
	}
	if !needed {
		return node, false, nil
	}
	identity := func(t *sqltype.Descriptor) *sqltype.Descriptor { return t }
	original := func(p *catalog.Procedure) (*catalog.Procedure, error) {
		if _, err := routine.ValidateStoredRoutineDescriptor(r.source, p); err != nil {
			return nil, err
		}
		if _, err := routine.ValidateStoredRoutineDescriptor(r.target, p); err != nil {
			return nil, err
		}
		return p, nil
	}
	var mapNode func(expr.Expr) (expr.Expr, bool, error)
	leaf := func(node expr.Expr) (expr.Expr, bool, error) {
		if call, ok := node.(plan.InstalledXML2Expr); ok && (call.Ref.Address == r.before.Address() || r.xml2Configuration && indexExecution) {
			if !r.xml2Configuration {
				return nil, false, ids.ErrCatalogReplaced
			}
			var err error
			call, err = xml2Source(call)
			if err != nil {
				return nil, false, err
			}
			var args []expr.Expr
			for i, arg := range call.Args {
				next, changed, err := mapNode(arg)
				if err != nil {
					return nil, false, err
				}
				if changed {
					if args == nil {
						args = slices.Clone(call.Args)
					}
					args[i] = next
				}
			}
			if args == nil {
				args = call.Args
			}
			properties := RewrittenIntrinsicProperties(call)
			for _, arg := range args {
				properties = expr.MergeProperties(properties, arg.Properties())
			}
			if call.Ref.Address == r.before.Address() {
				call.Procedure, call.RoutineReference = r.after, r.after
			}
			call.Args = args
			call.Property = properties
			next, err := call.Rebuild(call.Info, args)
			if err != nil {
				return nil, false, err
			}
			if err := ValidateInstalledXML2(next.(plan.InstalledXML2Expr), r.target); err != nil {
				return nil, false, err
			}
			return next, true, nil
		}
		call, ok := node.(plan.SQLRoutineExpr)
		if !ok || call.Ref.Address != r.before.Address() {
			return node, false, nil
		}
		if err := call.ValidateStoredProvider(); err != nil {
			return nil, false, err
		}
		if _, err := currentRoutineCall(r.source, call); err != nil {
			return nil, false, err
		}
		if !routine.SameRoutineDeclaration(r.before, call.Procedure) || !call.Signature.ValidFor(r.after.RoutineDefinition()) {
			return nil, false, ids.ErrCatalogReplaced
		}
		written := call.Args
		if domain != nil {
			written = written[:call.WrittenCount]
		}
		var args []expr.Expr
		for i, arg := range written {
			next, changed, err := mapNode(arg)
			if err != nil {
				return nil, false, err
			}
			if changed {
				if args == nil {
					args = slices.Clone(call.Args)
				}
				args[i] = next
			}
		}
		if len(written) != len(call.Args) {
			var err error
			args, err = r.domainDefaultArguments(&call, args, domain)
			if err != nil {
				return nil, false, err
			}
		}
		changedInputs := args != nil
		if changedInputs {
			call.Args = args
		}
		call.Procedure, call.RoutineReference = r.after, r.after
		if domain != nil {
			shapeChanged, err := r.projectDomainVariadic(&call)
			if err != nil {
				return nil, false, err
			}
			domain.shapeChanged = domain.shapeChanged || shapeChanged
			changedInputs = changedInputs || shapeChanged
		}
		call.Property = call.GroupProperties(call.Args)
		if domain != nil && changedInputs {
			var err error
			call, err = call.Collate(func(info expr.Info, inputs ...expr.Expr) (expr.Info, error) {
				return analyze.CollatedInfo(r.target, info, inputs...)
			})
			if err != nil {
				return nil, false, err
			}
		}
		next, err := call.Rebuild(call.Info, call.Args)
		if err != nil {
			return nil, false, err
		}
		call = next.(plan.SQLRoutineExpr)
		if err := call.ValidateStoredProvider(); err != nil {
			return nil, false, err
		}
		if _, err := currentRoutineCall(r.target, call); err != nil {
			return nil, false, err
		}
		return call, true, nil
	}
	mapNode = func(node expr.Expr) (expr.Expr, bool, error) {
		return MapExpression(r.target, node, ScalarRetag{Type: identity, Procedure: original}, nil, leaf)
	}
	return mapNode(node)
}

// Only the checked XML2 configuration publication uses this frozen-query
// transition. Source captures authenticate both actual declaration lanes before
// the selected wrapper stamp changes; its original kernel is never replaced.
func (r *scalarRoutineRefresh) xml2View(original *View) (*View, error) {
	if err := validateRoutineCapture(RuleAction{presentation: original}, original.parts.Dependencies, r.source); err != nil {
		return nil, err
	}
	procedure := func(captured *catalog.Procedure) (*catalog.Procedure, error) {
		if _, err := routine.ValidateStoredRoutineDescriptor(r.source, captured); err != nil {
			return nil, err
		}
		if captured.Address() == r.before.Address() {
			if !routine.SameRoutineDeclaration(r.before, captured) {
				return nil, ids.ErrCatalogReplaced
			}
			return r.after, nil
		}
		if _, err := routine.ValidateStoredRoutineDescriptor(r.target, captured); err != nil {
			return nil, err
		}
		return captured, nil
	}
	refresh := func(dependency catalog.ExpressionDependency) (catalog.ExpressionDependency, error) {
		if dependency.Ref.Address != r.before.Address() {
			return dependency, nil
		}
		switch dependency.Purpose {
		case catalog.DefinitionDependency, catalog.AggregateSupportDependency:
			if dependency.Ref.Domain() != r.source.Domain() || dependency.Ref.Epoch != r.source.Epoch() || dependency.Revision == 0 {
				return dependency, ids.ErrCatalogReplaced
			}
			dependency.Revision = r.after.Revision()
		}
		return dependency, nil
	}
	policy := remapPolicy{
		ctx: context.Background(), read: r.target,
		ref:       func(ref ids.ObjectRef) ids.ObjectRef { return ref },
		typ:       func(t *sqltype.Descriptor) *sqltype.Descriptor { return t },
		procedure: procedure, refresh: refresh,
	}
	mapped, err := policy.frozenView(original)
	if err != nil {
		return nil, err
	}
	referencesCopied := false
	for ref, descriptor := range original.parts.References {
		if descriptor.Address() == r.before.Address() {
			if !referencesCopied {
				mapped.parts.References = maps.Clone(original.parts.References)
				referencesCopied = true
			}
			mapped.parts.References[ref] = r.after
		}
	}
	return mapped, nil
}

// A manifest is a discovery hint, never proof that an executable occurrence is
// absent. A missing shared SFUNC/COMBINE capture must still reach validation.
func (r *scalarRoutineRefresh) xml2ViewUses(original *View) bool {
	for _, dependency := range original.parts.Dependencies {
		if dependency.Ref.Address == r.before.Address() {
			switch dependency.Purpose {
			case catalog.DefinitionDependency, catalog.AggregateSupportDependency:
				return true
			}
		}
	}
	needed := false
	scalar := func(bound expr.Expr) {
		plan.WalkExpression(bound, func(node expr.Expr) {
			if call, ok := node.(plan.InstalledXML2Expr); ok && call.Ref.Address == r.before.Address() {
				needed = true
			}
		})
	}
	aggregate := func(provider *exec.TransitionAggregate) {
		if provider == nil {
			return
		}
		for _, frame := range [2]*exec.TransitionAggregate{provider, provider.CombinePlan} {
			if frame == nil {
				continue
			}
			for _, support := range [3]*catalog.Procedure{frame.Support, frame.InverseSupport, frame.Final} {
				if support != nil && support.Address() == r.before.Address() {
					needed = true
				}
			}
			for _, call := range [3]expr.Expr{frame.Call, frame.InverseCall, frame.FinalCall} {
				if call != nil {
					scalar(call)
				}
			}
		}
	}
	if original.parts.Query != nil {
		plan.VisitCTEQuery(original.parts.Query.Root, func(node plan.Node) {
			switch node := node.(type) {
			case *plan.AggregateNode:
				for _, call := range node.Calls {
					if provider, ok := call.Provider.(*exec.TransitionAggregate); ok {
						aggregate(provider)
					}
				}
			case *plan.WindowNode:
				for _, call := range node.Calls {
					if provider, ok := call.Provider.(*exec.TransitionAggregate); ok {
						aggregate(provider)
					}
				}
			}
		}, scalar, true)
	}
	return needed
}

func (r *scalarRoutineRefresh) check(node expr.Expr, dependencies []catalog.ExpressionDependency, domain *scalarRoutineDomainRecipe) (expr.Expr, []catalog.ExpressionDependency, bool, error) {
	next, changed, err := r.expression(node, nil, dependencies, nil, domain)
	if err != nil || !changed {
		return next, dependencies, changed, err
	}
	selected := r.source.Domain().Ref(r.source.Epoch(), r.before.Address())
	dependencies = slices.Clone(dependencies)
	reminted := false
	updated := dependencies[:0]
	for _, dep := range dependencies {
		if dep.Ref == selected {
			if domain != nil && reminted {
				continue
			}
			dep.Revision = r.after.Revision()
			reminted = true
		}
		updated = append(updated, dep)
	}
	return next, updated, true, nil
}

func (r *scalarRoutineRefresh) domain(old *catalog.Type) (*catalog.Type, error) {
	var next *catalog.Type
	copyOwner := func() error {
		if next != nil {
			return nil
		}
		if err := validateScalarRoutineConsumer(r.source, old); err != nil {
			return err
		}
		copy := *old
		next = &copy
		return nil
	}
	base := old.SQLType.DomainBase()
	checksCopied := false
	for i, check := range old.DomainChecks {
		var recipe scalarRoutineDomainRecipe
		node, dependencies, changed, err := r.check(check.Expression, check.Dependencies, &recipe)
		if err != nil {
			return nil, err
		}
		if !changed {
			continue
		}
		if err := copyOwner(); err != nil {
			return nil, err
		}
		if !checksCopied {
			next.DomainChecks = slices.Clone(old.DomainChecks)
			checksCopied = true
		}
		if recipe.hiddenChanged || recipe.shapeChanged {
			// Authenticate the original executable captures even for children
			// that will be discarded, before projecting the successor recipe.
			if err := validateDomainRoutineCaptures(r.source, base, check); err != nil {
				return nil, err
			}
			r.domainProjections = append(r.domainProjections, scalarRoutineDomainProjection{base: base, check: &next.DomainChecks[i]})
		}
		check.Expression, check.Dependencies = node, dependencies
		next.DomainChecks[i] = check
	}
	if definition := old.DomainDefault; definition != nil {
		var recipe scalarRoutineDomainRecipe
		node, changed, err := r.expression(definition.Expression, definition.Dependencies, nil, nil, &recipe)
		if err != nil {
			return nil, err
		}
		if changed {
			if err := copyOwner(); err != nil {
				return nil, err
			}
			copy := *definition
			copy.Expression = node
			next.DomainDefault = &copy
			if recipe.hiddenChanged || recipe.shapeChanged {
				r.domainProjections = append(r.domainProjections, scalarRoutineDomainProjection{definition: &copy})
			}
		}
	}
	if next == nil {
		return old, nil
	}
	return next, nil
}

func (r *scalarRoutineRefresh) relation(old *catalog.Relation) (*catalog.Relation, error) {
	var next *catalog.Relation
	copyRelation := func() error {
		if next != nil {
			return nil
		}
		if err := validateScalarRoutineConsumer(r.source, old); err != nil {
			return err
		}
		copy := *old
		next = &copy
		return nil
	}
	defaultsCopied := false
	for attribute, definition := range old.ColumnMeta.Defaults {
		node, changed, err := r.expression(definition.Expression, definition.Dependencies, nil, nil, nil)
		if err != nil {
			return nil, err
		}
		if !changed {
			continue
		}
		if err := copyRelation(); err != nil {
			return nil, err
		}
		if !defaultsCopied {
			defaults := make(map[int32]catalog.ColumnDefault, len(old.ColumnMeta.Defaults))
			for key, value := range next.ColumnMeta.Defaults {
				defaults[key] = value
			}
			next.ColumnMeta.Defaults = defaults
			defaultsCopied = true
		}
		definition.Expression = node
		next.ColumnMeta.Defaults[attribute] = definition
	}
	checksCopied := false
	for i, check := range old.Constraints.Check {
		node, dependencies, changed, err := r.check(check.Expression, check.Dependencies, nil)
		if err != nil {
			return nil, err
		}
		if !changed {
			continue
		}
		if err := copyRelation(); err != nil {
			return nil, err
		}
		if !checksCopied {
			next.Constraints.Check = slices.Clone(old.Constraints.Check)
			checksCopied = true
		}
		check.Expression, check.Dependencies = node, dependencies
		next.Constraints.Check[i] = check
	}
	if old.SQLIndex != nil {
		var index *catalog.IndexDefinition
		copyIndex := func() error {
			if index != nil {
				return nil
			}
			if err := copyRelation(); err != nil {
				return err
			}
			copy := *old.SQLIndex
			index = &copy
			next.SQLIndex = index
			return nil
		}
		keysCopied := false
		for i, key := range old.SQLIndex.Keys {
			if key.Derived == nil {
				continue
			}
			definition, a, err := r.expression(key.Derived.Definition, key.Derived.Dependencies, nil, nil, nil)
			if err != nil {
				return nil, err
			}
			execution, b, err := r.expression(key.Derived.Execution, key.Derived.Dependencies, nil, key.Derived.Definition, nil)
			if err != nil {
				return nil, err
			}
			if r.xml2Configuration && b && !a {
				return nil, ids.ErrCatalogReplaced
			}
			if r.xml2Configuration && a {
				// The whole original execution has been authenticated above.
				// Reuse the updated strict definition rather than retaining any
				// sibling's cooked route; tuple preparation selects it afresh.
				execution = definition
			}
			if !a && !b {
				continue
			}
			if err := copyIndex(); err != nil {
				return nil, err
			}
			if !keysCopied {
				index.Keys = slices.Clone(old.SQLIndex.Keys)
				keysCopied = true
			}
			derived := *key.Derived
			derived.Definition, derived.Execution = definition, execution
			index.Keys[i].Derived = &derived
		}
		if predicate := old.SQLIndex.Predicate; predicate != nil {
			definition, a, err := r.expression(predicate.Definition, predicate.Dependencies, nil, nil, nil)
			if err != nil {
				return nil, err
			}
			execution, b, err := r.expression(predicate.Execution, predicate.Dependencies, nil, predicate.Definition, nil)
			if err != nil {
				return nil, err
			}
			if r.xml2Configuration && b && !a {
				return nil, ids.ErrCatalogReplaced
			}
			if r.xml2Configuration && a {
				execution = definition
			}
			if a || b {
				if err := copyIndex(); err != nil {
					return nil, err
				}
				copy := *predicate
				copy.Definition, copy.Execution = definition, execution
				index.Predicate = &copy
			}
		}
	}
	if original := ViewOf(old); r.xml2Configuration && original != nil {
		if r.xml2ViewUses(original) {
			if err := copyRelation(); err != nil {
				return nil, err
			}
			mapped, err := r.xml2View(original)
			if err != nil {
				return nil, err
			}
			next.View = ViewPayload(mapped)
		}
	}
	if next == nil {
		return old, nil
	}
	return next, nil
}
