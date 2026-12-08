package stored

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/engine/routine"
)

// A collection is one PostgreSQL dependency-recording pass. Whole-relation
// references are redundant with attributes only within that pass.
type DependRefs struct {
	Context        context.Context
	Catalog        catalog.Read
	definition     catalog.DefinitionReader
	validationOnly bool
	Addresses      map[ids.ObjectAddress]struct{}
	Err            error
}

// cancellation keeps context-free catalog validation explicit and private.
// Acquisition collectors always borrow their caller's mandatory Context.
func (r *DependRefs) cancellation() error {
	if r.validationOnly {
		return nil
	}
	return r.Context.Err()
}

func (r *DependRefs) Add(address ids.ObjectAddress) {
	if r.Err != nil {
		return
	}
	if r.Err = r.cancellation(); r.Err != nil {
		return
	}
	if address.ObjectID == 0 || DependPinned(r.Catalog, r.definition, address) {
		return
	}
	whole := address
	whole.SubID = 0
	d, ok := catalog.DescriptorAt(r.Catalog, r.definition, whole)
	if address.ClassID == 2606 {
		if address.SubID != 0 || ConstraintParent(r.Catalog, address) == nil {
			r.Err = fmt.Errorf("stuntgres: missing dependency constraint")
			return
		}
	} else {
		if !ok {
			r.Err = fmt.Errorf("stuntgres: missing dependency provider")
			return
		}
		if address.SubID != 0 {
			relation, ok := d.(*catalog.Relation)
			if !ok || !relation.HasSupportedAttribute(address.SubID) {
				r.Err = fmt.Errorf("stuntgres: missing dependency attribute")
				return
			}
		}
	}
	if r.Addresses == nil {
		r.Addresses = make(map[ids.ObjectAddress]struct{})
	}
	r.Addresses[address] = struct{}{}
}

func (r *DependRefs) Expression(node expr.Expr) {
	if node == nil || r.Err != nil {
		return
	}
	if r.Err = r.cancellation(); r.Err != nil {
		return
	}
	if selected, ok := node.(plan.SelectedOperatorExpr); ok {
		r.Add(selected.Ref.Address)
		// The provider is implementation authority, not another written call.
		// Its operands can still contain genuine selected routine calls.
		plan.ExpressionChildren(selected.Provider, r.Expression)
		return
	}
	procedure, err := routine.ExpressionRoutineDescriptor(node)
	if err != nil {
		r.Err = err
		return
	}
	if procedure != nil {
		r.Add(procedure.Address())
	}
	switch n := node.(type) {
	case functions.String:
		if n.Citext != nil {
			r.Add(n.Citext.Ref.Address)
		}
	case functions.Regexp:
		if n.Citext != nil {
			r.Add(n.Citext.Ref.Address)
		}
	case functions.RegexpSet:
		if n.Citext != nil {
			r.Add(n.Citext.Ref.Address)
		}
	case functions.IsnValidation:
		r.Add(n.RoutineRef.Address)
	case plan.ComparisonExpr:
		r.Add(n.RoutineRef.Address)
	case plan.DistinctExpr:
		r.Add(n.RoutineRef.Address)
	case plan.ScalarArrayComparisonExpr:
		r.Add(n.RoutineRef.Address)
	case plan.ConditionalExpr:
		r.Add(n.RoutineRef.Address)
	case plan.CaseExpr:
		for _, arm := range n.Arms {
			r.Add(arm.RoutineRef.Address)
		}
	case plan.RowComparisonExpr:
		// Lexical traversal visits pair operands, not the comparison carriers.
		for _, pair := range n.Comparisons {
			r.Add(pair.RoutineRef.Address)
		}
	case plan.UnnestExpr:
		if n.Procedure != nil {
			r.Add(n.Ref.Address)
		}
	case plan.InstalledTextExpr:
		if r.Err = ValidateInstalledText(n, r.Catalog); r.Err != nil {
			return
		}
		r.Add(n.Ref.Address)
	case plan.InstalledDblinkGetPkeyExpr:
		r.Add(n.Ref.Address)
		if n.Usage.Type != nil {
			r.Add(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(n.Usage.Type.ID())})
		}
	case plan.LiteralExpr:
		if source := n.UnknownInput; source != nil {
			if err := source.Validate(n.Usage, n.Value); err != nil {
				r.Err = err
				return
			}
			if err := regobj.ValidateUnknownInputTargets(r.Catalog, r.definition, source.CastType, source.Chain); err != nil {
				r.Err = err
				return
			}
		}
		if typ := n.ResultUsage().Type; typ != nil {
			r.Add(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(typ.ID())})
		}
		if source := n.UnknownInput; source != nil && source.CastType != nil {
			r.Add(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(source.CastType.ID())})
			for _, step := range source.Chain {
				r.Add(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(step.Target.ID())})
			}
		}
		r.Add(n.RegclassRef.Address)
		if r.Err == nil {
			r.Err = catalog.WalkAliasDependenciesAt(r.Catalog, r.definition, n.Value, func(address ids.ObjectAddress) error {
				r.Add(address)
				return r.Err
			})
		}
		if r.Err == nil {
			r.Err = regobj.WalkRoutineReferencesAt(r.Catalog, r.definition, n.Value, func(address ids.ObjectAddress) error {
				r.Add(address)
				return r.Err
			})
		}
		if r.Err == nil {
			r.Err = regobj.WalkOperatorReferencesAt(r.Catalog, r.definition, n.Value, func(address ids.ObjectAddress) error {
				r.Add(address)
				return r.Err
			})
		}
		if r.Err == nil {
			r.Err = regobj.WalkTextSearchReferencesAt(r.Catalog, r.definition, n.Value, func(address ids.ObjectAddress) error {
				r.Add(address)
				return r.Err
			})
		}
	case plan.FieldExpr:
		if row, ok := n.Base.(plan.RowExpr); ok && (row.WholeName != "" || row.WholeSource.Namespace != 0) {
			// Selecting a field from a whole-row source is a genuine column
			// reference. Its resolved child carries the actual source origin,
			// including aliased or derived sources; the other synthesized
			// members and the whole-row type are not written operands.
			if n.Index < 0 || n.Index >= len(row.Fields) {
				r.Err = fmt.Errorf("stuntgres: invalid whole-row dependency field")
				return
			}
			r.Expression(row.Fields[n.Index])
			return
		}
	case plan.RowExpr:
		if typ := n.ResultUsage().Type; typ != nil && typ.ID() != 0 {
			r.Add(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(typ.ID())})
		}
		if n.WholeName != "" || n.WholeSource.Namespace != 0 {
			// A whole-row Var's Fields are an executable projection, not
			// separately written column references. Keep its named row type
			// and owning relation, without manufacturing per-column edges.
			if typ := n.ResultUsage().Type; typ != nil {
				address := ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(typ.ID())}
				if descriptor, ok := catalog.DescriptorAt(r.Catalog, r.definition, address); ok {
					if rowType, ok := descriptor.(*catalog.Type); ok && rowType.OwningRelation.ObjectID != 0 {
						r.Add(rowType.OwningRelation)
					}
				}
			}
			return
		}
	case plan.CoercionExpr:
		logical, err := n.LogicalInputCast()
		if err != nil {
			r.Err = err
			return
		}
		if err := regobj.ValidateUnknownInputTargets(r.Catalog, r.definition, logical.Target.Type, logical.Transparent); err != nil {
			r.Err = err
			return
		}
		if logical.Target.Type != nil {
			r.Add(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(logical.Target.Type.ID())})
		}
		for _, step := range logical.Transparent {
			r.Add(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(step.Target.ID())})
		}
		if typ := n.ResultUsage().Type; typ != nil {
			r.Add(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(typ.ID())})
		}
	case plan.CollationExpr:
		r.Add(ids.ObjectAddress{ClassID: ids.CollationClassID, ObjectID: ids.OID(n.ResultUsage().Collation.ID)})
	case plan.ColumnExpr:
		r.Add(n.Origin.Address)
	case plan.SystemAttributeExpr:
		address := n.Owner.Address
		address.SubID = n.SubID
		r.Add(address)
	case plan.SubqueryExpr:
		for _, pair := range n.Comparisons {
			r.Add(pair.RoutineRef.Address)
		}
		r.Query(n.QueryPlan.Root)
	case expr.Referencing:
		// Call nodes bound to one catalog object; the cases above keep precedence.
		r.Add(n.ObjectReference().Address)
	}
	// Fixed builtin providers are pinned. Selected calls record their actual
	// procedure regardless of the concrete carrier; selected operators above
	// retain a separate SQL edge. Visit every analyzed arm, not only demanded ones.
	plan.ExpressionChildren(node, r.Expression)
}

// Windows retain only their serial string supports, or the two genuine
// installed intagg supports held by its array provider.
func windowAggregateSupportDeclarations(call *plan.WindowCall) ([2]*catalog.Procedure, error) {
	var supports [2]*catalog.Procedure
	var stringDefinition catalog.AggregateDefinition
	if call.Procedure != nil && call.Procedure.Builtin != nil {
		stringDefinition = catalog.StringAggregateDefinition(call.Procedure.Builtin.Identity.ID)
	}
	if _, ok := call.Provider.(functions.StringAggregateProvider); ok {
		if stringDefinition.Function == 0 || call.Operation != plan.WindowAggregate {
			return supports, fmt.Errorf("stuntgres: invalid string aggregate window owner")
		}
		for i, support := range call.PrimaryStringSupport {
			address := ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: stringDefinition.Functions[i]}
			if support == nil || support.Address() != address || support.Builtin == nil || support.Builtin != routine.BuiltinRoutine(address.ObjectID) {
				return supports, fmt.Errorf("stuntgres: invalid string aggregate window support")
			}
		}
		return call.PrimaryStringSupport, nil
	}
	if stringDefinition.Function != 0 || call.PrimaryStringSupport != supports {
		return supports, fmt.Errorf("stuntgres: mismatched string aggregate window provider")
	}
	intagg := call.Procedure != nil && extension.IntaggProviderOf(call.Procedure) == extension.StockIntagg
	if provider, ok := call.Provider.(*functions.ArrayAggregateProvider); ok && provider != nil {
		owner, refs := provider.AggregateSupports()
		if owner == nil && !intagg {
			return supports, nil
		}
		aggregate, valid := owner.(*catalog.Procedure)
		if !valid || !intagg || call.Operation != plan.WindowAggregate ||
			!routine.SameRoutineDeclaration(aggregate, call.Procedure) ||
			aggregate.Aggregate == nil || !aggregate.Origin.Valid(aggregate.Address()) {
			return supports, fmt.Errorf("stuntgres: invalid intagg window owner")
		}
		for i, ref := range refs {
			support, valid := ref.(*catalog.Procedure)
			address := ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: aggregate.Aggregate.Helpers[i].ID}
			if !valid || support == nil || support.Address() != address ||
				extension.IntaggProviderOf(support) != extension.StockIntagg ||
				!support.Origin.Valid(address) || support.Origin.Installation != aggregate.Origin.Installation ||
				support.Origin.Declaration != i {
				return supports, fmt.Errorf("stuntgres: invalid intagg window support")
			}
			supports[i] = support
		}
	} else if intagg {
		return supports, fmt.Errorf("stuntgres: missing intagg window provider")
	}
	return supports, nil
}

func (r *DependRefs) Query(node plan.Node) {
	if node == nil || r.Err != nil {
		return
	}
	if r.Err = r.cancellation(); r.Err != nil {
		return
	}
	if source, ok := node.(*plan.SourceNode); ok {
		r.Add(source.Ref.Address)
	}
	switch n := node.(type) {
	case *plan.SortNode:
		for _, key := range n.Keys {
			if key.Ordering != nil {
				for _, ref := range key.Ordering.References() {
					r.Add(ref.Address)
				}
			}
		}
	case *plan.WindowNode:
		for _, call := range n.Calls {
			if call.Procedure != nil {
				if call.Procedure.Address() != call.Routine.Address {
					r.Err = fmt.Errorf("stuntgres: mismatched selected window declaration")
					return
				}
				r.Add(call.Routine.Address)
			}
			supports, err := windowAggregateSupportDeclarations(&call)
			if err != nil {
				r.Err = err
				return
			}
			for _, support := range supports {
				if support != nil {
					r.Add(support.Address())
				}
			}
		}
		for _, spec := range n.Specs {
			for _, key := range spec.Order {
				if key.Ordering != nil {
					for _, ref := range key.Ordering.References() {
						r.Add(ref.Address)
					}
				}
			}
		}
	}
	if aggregate, ok := node.(*plan.AggregateNode); ok {
		for _, proof := range aggregate.Dependencies {
			if err := validateGroupConstraint(r.Catalog, proof); err != nil {
				r.Err = err
				return
			}
			r.Add(proof.Constraint)
		}
		for _, call := range aggregate.Calls {
			if call.Procedure != nil {
				r.Add(call.Ref.Address)
			}
			for _, support := range call.PrimaryStringSupport {
				if support != nil {
					r.Add(support.Address())
				}
			}
		}
	}
	if _, set := node.(*plan.SetNode); set {
		plan.QueryExpressions(node, func(expr expr.Expr) {
			// The set binder always installs an outer adaptation wrapper.
			// An unchanged usage is not an analyzed cast dependency; genuine
			// casts remain in its child and still take the ordinary path.
			if wrapper, ok := expr.(plan.CoercionExpr); ok && wrapper.Child.ResultUsage() == wrapper.ResultUsage() {
				r.Expression(wrapper.Child)
			} else {
				r.Expression(expr)
			}
		})
	} else {
		plan.QueryExpressions(node, r.Expression)
	}
	left, right := plan.QueryInputs(node)
	r.Query(left)
	r.Query(right)
}

func (r *DependRefs) Finish() ([]ids.ObjectAddress, error) {
	if r.Err != nil {
		return nil, r.Err
	}
	if err := r.cancellation(); err != nil {
		return nil, err
	}
	// Remove whole-object references in linear time, not a pairwise scan.
	for address := range r.Addresses {
		if err := r.cancellation(); err != nil {
			return nil, err
		}
		if address.SubID != 0 {
			address.SubID = 0
			delete(r.Addresses, address)
		}
	}
	out := make([]ids.ObjectAddress, 0, len(r.Addresses))
	for address := range r.Addresses {
		if err := r.cancellation(); err != nil {
			return nil, err
		}
		out = append(out, address)
	}
	return out, nil
}

func ExpressionDependRefs(ctx context.Context, catalog catalog.Read, expression expr.Expr) ([]ids.ObjectAddress, error) {
	r := DependRefs{Context: ctx, Catalog: catalog}
	r.Expression(expression)
	return r.Finish()
}

// validateExpressionDependencyCoverage only checks the unchanged carrier. It
// cannot return captured metadata or provide an uncancelled acquisition path.
func validateExpressionDependencyCoverage(view catalog.Read, node expr.Expr, expected []ids.ObjectAddress) error {
	r := DependRefs{Catalog: view, validationOnly: true}
	r.Expression(node)
	references, err := r.Finish()
	if err != nil {
		return err
	}
	for _, address := range references {
		found := false
		for _, retained := range expected {
			if retained == address {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("stuntgres: missing trigger WHEN expression dependency")
		}
	}
	return nil
}

func QueryDependRefs(ctx context.Context, catalog catalog.Read, reader catalog.DefinitionReader, query *plan.Query) ([]ids.ObjectAddress, error) {
	r := DependRefs{Context: ctx, Catalog: catalog, definition: reader}
	if query != nil {
		r.Query(query.Root)
	}
	return r.Finish()
}

// IndexDependRefs records an index definition's pg_depend references: its
// key expressions, key collations and actual operator classes.
func IndexDependRefs(ctx context.Context, view catalog.Read, definition *catalog.IndexDefinition) ([]ids.ObjectAddress, error) {
	refs := DependRefs{Context: ctx, Catalog: view}
	for _, key := range definition.Keys {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if key.Derived != nil {
			refs.Expression(key.Derived.Definition)
		}
		refs.Add(ids.ObjectAddress{ClassID: ids.CollationClassID, ObjectID: ids.OID(key.Collation)})
		refs.Add(ids.ObjectAddress{ClassID: ids.OperatorClassCatalogID, ObjectID: ids.OID(key.Class.OID())})
	}
	return refs.Finish()
}

// PartitionDependRefs records a partitioned relation's pg_depend references:
// key columns, key expressions, key types and collations.
func PartitionDependRefs(ctx context.Context, view catalog.Read, relation *catalog.Relation) ([]ids.ObjectAddress, error) {
	refs := DependRefs{Context: ctx, Catalog: view}
	for _, key := range relation.Partition.Keys {
		if key.Attribute != 0 {
			address := relation.Address()
			address.SubID = key.Attribute
			refs.Add(address)
		}
		if key.Derived != nil {
			refs.Expression(key.Derived.Definition)
		}
		refs.Add(ids.ObjectAddress{ClassID: ids.TypeClassID, ObjectID: ids.OID(key.Usage.Type.ID())})
		refs.Add(ids.ObjectAddress{ClassID: ids.CollationClassID, ObjectID: ids.OID(key.Collation)})
		refs.Add(ids.ObjectAddress{ClassID: ids.CollationClassID, ObjectID: ids.OID(key.Usage.Collation.ID)})
		refs.Add(ids.ObjectAddress{ClassID: ids.OperatorClassCatalogID, ObjectID: ids.OID(key.Class.OID())})
	}
	return refs.Finish()
}
