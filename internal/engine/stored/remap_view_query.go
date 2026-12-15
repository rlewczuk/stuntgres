package stored

import (
	"context"
	"fmt"
	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/exec"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// Schema origins and alias datums contain projected addresses, not retained
// ObjectRef authority. Routine replacement supplies their distinct mapper so
// actual captures still pass the checked provenance boundary.
func remapAddress(address ids.ObjectAddress, ref func(ids.ObjectRef) ids.ObjectRef, addressMapper func(ids.ObjectAddress) ids.ObjectAddress) ids.ObjectAddress {
	if addressMapper != nil {
		return addressMapper(address)
	}
	if ref == nil {
		return address
	}
	return ref(ids.ObjectRef{Address: address}).Address
}

func RemapViewQuery(
	view catalog.Read,
	node plan.Node,
	ref func(ids.ObjectRef) ids.ObjectRef,
	typ func(*sqltype.Descriptor) *sqltype.Descriptor,
	collations ...typedef.CollationRemapper,
) (plan.Node, error) {
	typ = analyze.RecordTypeMapper(typ, collations...)
	return remapViewQueryMapped(context.Background(), view, node, ref, typ, collations...)
}

func remapViewQueryMapped(
	ctx context.Context,
	view catalog.Read,
	node plan.Node,
	ref func(ids.ObjectRef) ids.ObjectRef,
	typ func(*sqltype.Descriptor) *sqltype.Descriptor,
	collations ...typedef.CollationRemapper,
) (plan.Node, error) {
	var collation typedef.CollationRemapper
	if len(collations) != 0 {
		collation = collations[0]
	}
	mapper := &ViewQueryRemapper{Context: nonNilContext(ctx), Catalog: view, Ref: ref, Type: typ, Collation: collation}
	if _, ok := node.(*plan.ProjectNode); ok {
		return mapper.Nested(node)
	}
	return mapper.Query(node)
}

// ViewQueryRemapper owns one logical remapping operation, which may traverse
// several query and mutation roots. Keep its policy and source graph fixed for
// that operation; use Fresh before changing any policy or catalog snapshot.
type ViewQueryRemapper struct {
	Context             context.Context
	Ref                 func(ids.ObjectRef) ids.ObjectRef
	Type                func(*sqltype.Descriptor) *sqltype.Descriptor
	queries             map[*plan.ProjectNode]plan.Node
	queryDepth          int // Only the outermost failure discards the operation memo.
	Collation           typedef.CollationRemapper
	Catalog             catalog.Read
	Procedure           catalog.ProcedureRemapper
	referencesOnly      bool
	ctes                map[*plan.CTEDefinition]*plan.CTEDefinition
	Mutation            func(*plan.CTEDefinition) (analyze.Binding, error)
	routineFormals      int // Private provenance from a frozen routine presentation.
	addressMapper       func(ids.ObjectAddress) ids.ObjectAddress
	refreshDependency   dependencyRefresh   // Exact stamps only for explicit transform refresh.
	unreadLayout        unreadViewLayout    // Private pre-retag authority for original copied slots.
	retiredRoutineReads routineRetiredReads // Retired whole-row reads during checked action remapping.
	routineRows         bool                // Live synthesized members of a checked action.
	pendingConsts       map[*sqltype.NodeTreePayload]logicalConst
	releaseMemo         map[*sqltype.NodeTreePayload]*sqltype.NodeTreePayload
	varAttributes       map[*sqltype.NodeTreePayload][2]int32
}

// Fresh copies the mapping policy into a new operation without accepted roots.
// In particular, a changed destination must pass the ordinary source/current
// provider checks rather than inherit another operation's accepted graph.
func (m *ViewQueryRemapper) Fresh() ViewQueryRemapper {
	next := *m
	next.discard()
	next.queryDepth = 0
	return next
}

func (m *ViewQueryRemapper) Nested(node plan.Node) (result plan.Node, err error) {
	m.queryDepth++
	defer func() {
		m.queryDepth--
		if err == nil {
			err = m.ctx().Err()
		}
		if err != nil {
			result = nil
		}
		if m.queryDepth == 0 && err != nil {
			m.discard()
		}
	}()
	if err := m.ctx().Err(); err != nil {
		return nil, err
	}
	project, ok := node.(*plan.ProjectNode)
	if !ok {
		return nil, fmt.Errorf("stuntgres: missing remapped query frame")
	}
	if root := m.queries[project]; root != nil {
		return root, nil
	}
	if m.queries == nil {
		m.queries = make(map[*plan.ProjectNode]plan.Node)
	}
	// Register the query identity before recursive-definition remapping can
	// encounter its canonical project again. Self scans remain opaque leaves.
	copy := *project
	m.queries[project] = &copy
	root, err := m.Query(node)
	if err != nil {
		delete(m.queries, project)
		return nil, err
	}
	copy = *root.(*plan.ProjectNode)
	return &copy, nil
}

// queryRemapWalker is one ViewQueryRemapper.Query call: the remapper, its reference and type maps,
// and the sticky err of the children remapped so far.
type queryRemapWalker struct {
	m   *ViewQueryRemapper
	err error
	ref func(ids.ObjectRef) ids.ObjectRef
	typ func(*sqltype.Descriptor) *sqltype.Descriptor
}

func (m *ViewQueryRemapper) Query(node plan.Node) (result plan.Node, err error) {
	m.queryDepth++
	// walkerErr points at the walker's sticky err once the walker exists: a
	// panic after a child failure leaves the named err unset, and the cleanup
	// must still drop the memoized caches.
	var walkerErr *error
	defer func() {
		m.queryDepth--
		if err == nil {
			err = m.ctx().Err()
		}
		if err != nil {
			result = nil
		}
		if m.queryDepth == 0 && (err != nil || walkerErr != nil && *walkerErr != nil) {
			m.discard()
		}
	}()
	if err := m.ctx().Err(); err != nil {
		return nil, err
	}
	ref, typ := m.Ref, m.Type
	schema := append(plan.QuerySchema(nil), node.Schema()...)
	unread := m.unreadLayout[node]
	for i := range schema {
		if usage, ok := unread[i]; ok {
			schema[i].Usage = usage
		}
		schema[i].Usage.Type = typ(schema[i].Usage.Type)
		if m.Collation != nil {
			capability, err := m.Collation(schema[i].Usage.Collation)
			if err != nil {
				return nil, err
			}
			schema[i].Usage.Collation = capability
		}
		if schema[i].OriginTable != 0 {
			origin := remapAddress(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: ids.OID(schema[i].OriginTable)}, ref, m.addressMapper)
			schema[i].OriginTable = uint32(origin.ObjectID)
		}
	}
	w := queryRemapWalker{m: m, ref: ref, typ: typ}
	walkerErr = &w.err
	var next plan.Node
	switch n := node.(type) {
	case *plan.FunctionFromNode:
		copy := *n
		copy.QuerySchema = schema
		copy.Calls = append([]expr.Expr(nil), n.Calls...)
		for i, call := range copy.Calls {
			next := w.expression(call)
			if w.err == nil {
				copy.Calls[i] = next
			}
		}
		next = &copy
	case *plan.SetProjectNode:
		return w.setProjectNode(n, schema)
	case *plan.ValuesNode:
		rows := make([][]expr.Expr, len(n.Rows))
		for i, row := range n.Rows {
			rows[i] = w.expressions(row)
		}
		next = &plan.ValuesNode{
			QuerySchema:         schema,
			Rows:                rows,
			ViewOrdinal:         n.ViewOrdinal,
			IdentityOrderDemand: append([]bool(nil), n.IdentityOrderDemand...),
			PresenceSlot:        n.PresenceSlot,
		}
	case *plan.LimitNode:
		copy := &plan.LimitNode{
			QuerySchema:  schema,
			Child:        w.child(n.Child),
			Offset:       w.expression(n.Offset),
			Count:        w.expression(n.Count),
			WithTies:     n.WithTies,
			PresenceOnly: n.PresenceOnly,
		}
		if w.err == nil {
			copy.FinishTies(copy.Child)
		}
		next = copy
	case *plan.EvaluationNode:
		next = &plan.EvaluationNode{QuerySchema: schema, Child: w.child(n.Child), Expressions: w.expressions(n.Expressions), Base: n.Base}
	case *plan.RowLockNode:
		next = &plan.RowLockNode{QuerySchema: schema, Child: w.child(n.Child), Marks: n.Marks, FirstMode: n.FirstMode}
	case *plan.SourceNode:
		copy := *n
		copy.QuerySchema, copy.Ref = schema, ref(n.Ref)
		if n.Sample != nil {
			sample := *n.Sample
			sample.Handler, sample.Argument = ref(sample.Handler), w.expression(sample.Argument)
			if sample.Seed != nil {
				sample.Seed = w.expression(sample.Seed)
			}
			if w.err == nil {
				sample.Procedure, w.err = m.procedure(sample.Procedure)
			}
			copy.Sample = &sample
		}
		next = &copy
	case *plan.NamedRelationScanNode:
		copy := *n
		copy.QuerySchema = schema
		next = &copy
	case *plan.JoinNode:
		return w.joinNode(n, schema)
	case *plan.SingletonNode:
		next = &plan.SingletonNode{QuerySchema: schema}
	case *plan.WorktableScanNode:
		copy := *n
		copy.QuerySchema = schema
		copy.CTE, w.err = m.CTE(n.CTE)
		next = &copy
	case *plan.DerivedNode:
		copy := *n
		copy.QuerySchema = schema
		if n.CTE != nil {
			copy.CTE, w.err = m.CTE(n.CTE)
		}
		if w.err == nil && n.Query != nil {
			copy.Query, w.err = m.remapQueryOwner(n.Query)
		}
		next = &copy
	case *plan.ProjectNode:
		next = &plan.ProjectNode{
			QuerySchema:         schema,
			Child:               w.child(n.Child),
			Expressions:         w.expressions(n.Expressions),
			AnalysisExpressions: w.expressions(n.AnalysisExpressions),
			FrozenValues:        n.FrozenValues,
			Frame:               n.Frame,
			Syntax:              n.Syntax,
			CTEOwner:            n.CTEOwner,
			HasTargetSet:        n.HasTargetSet,
			RangeName:           n.RangeName,
			ColumnAliases:       n.ColumnAliases,
		}
	case *plan.SetNode, *plan.RecursiveUnionNode:
		return w.setNode(node, schema)
	case *plan.DistinctNode:
		copy := *n
		copy.QuerySchema = schema
		copy.Child = w.child(n.Child)
		copy.Expressions = w.expressions(n.Expressions)
		copy.Grouping = make([]plan.Grouping, len(copy.Expressions))
		for i, expression := range copy.Expressions {
			copy.Grouping[i] = w.grouping(n.Grouping[i])
			if w.err == nil {
				copy.Grouping[i].Grouping, w.err = m.remapGroupingKernel(n.Grouping[i].Grouping, expression.ResultUsage())
			}
		}
		next = &copy
	case *plan.DistinctOnNode:
		copy := *n
		copy.QuerySchema = schema
		copy.Child = w.child(n.Child)
		copy.Expressions = w.expressions(n.Expressions)
		copy.Grouping = make([]plan.Grouping, len(copy.Expressions))
		for i, expression := range copy.Expressions {
			copy.Grouping[i] = w.grouping(n.Grouping[i])
			if w.err == nil {
				copy.Grouping[i].Grouping, w.err = m.remapGroupingKernel(n.Grouping[i].Grouping, expression.ResultUsage())
			}
		}
		next = &copy
	case *plan.FilterNode:
		next = &plan.FilterNode{QuerySchema: schema, Child: w.child(n.Child), Predicate: w.expression(n.Predicate)}
	case *plan.SortNode:
		copy := *n
		copy.QuerySchema = schema
		copy.Child = w.child(n.Child)
		copy.Keys = append([]plan.SortKey(nil), n.Keys...)
		copy.Outputs = w.expressions(n.Outputs)
		for i, key := range copy.Keys {
			copy.Keys[i] = w.equality(key)
			copy.Keys[i].Expression = w.expression(key.Expression)
			if w.err == nil && !copy.Keys[i].Expression.CollationIndeterminate() {
				copy.Keys[i].Comparison, copy.Keys[i].Ordering, w.err = m.ordering(key, copy.Keys[i].Expression.ResultUsage())
			}
		}
		next = &copy
	case *plan.WindowNode:
		return w.windowNode(n, schema)
	case *plan.AggregateNode:
		return w.aggregateNode(n, schema)
	default:
		return nil, fmt.Errorf("stuntgres: unpersistable view query %T", node)
	}
	return next, w.err
}

// setProjectNode is the *plan.SetProjectNode case of ViewQueryRemapper.Query.
func (w *queryRemapWalker) setProjectNode(n *plan.SetProjectNode, schema plan.QuerySchema) (plan.Node, error) {
	var next plan.Node
	copy := *n
	copy.QuerySchema = schema
	copy.Child = w.child(n.Child)
	copy.Scalars = w.expressions(n.Scalars)
	if n.Template != nil {
		template := *n.Template
		template.Expressions, template.Origins, template.Scalars = w.expressions(
			n.Template.Expressions,
		), w.expressions(n.Template.Origins), w.expressions(n.Template.Scalars)
		copy.Template = &template
	}
	copy.Calls = append([]expr.Expr(nil), n.Calls...)
	for i, call := range copy.Calls {
		next := w.expression(call)
		if w.err == nil {
			copy.Calls[i] = next
		}
	}
	next = &copy
	return next, w.err
}

// joinNode is the *plan.JoinNode case of ViewQueryRemapper.Query.
func (w *queryRemapWalker) joinNode(n *plan.JoinNode, schema plan.QuerySchema) (plan.Node, error) {
	var next plan.Node
	next = &plan.JoinNode{
		QuerySchema:               schema,
		RangeName:                 n.RangeName,
		ColumnAliases:             n.ColumnAliases,
		Kind:                      n.Kind,
		Comma:                     n.Comma,
		Left:                      w.child(n.Left),
		Right:                     w.child(n.Right),
		Predicate:                 w.expression(n.Predicate),
		LeftWidth:                 n.LeftWidth,
		RightWidth:                n.RightWidth,
		Merges:                    w.expressions(n.Merges),
		ViewOrdinal:               n.ViewOrdinal,
		CorrelatedRight:           n.CorrelatedRight,
		Frame:                     n.Frame,
		CorrelationPrefix:         n.CorrelationPrefix,
		CorrelationIdentityPrefix: n.CorrelationIdentityPrefix,
		Correlations:              n.Correlations,
		PresenceSlot:              n.PresenceSlot,
	}
	return next, w.err
}

// setNode is the *plan.SetNode, *plan.RecursiveUnionNode case of ViewQueryRemapper.Query.
func (w *queryRemapWalker) setNode(node plan.Node, schema plan.QuerySchema) (plan.Node, error) {
	var next plan.Node
	set := QuerySetNode(node)
	copy := *set
	copy.QuerySchema = schema
	var definition *plan.CTEDefinition
	if recursive, ok := node.(*plan.RecursiveUnionNode); ok {
		definition, w.err = w.m.CTE(recursive.Definition)
	}
	if w.err == nil {
		var left plan.Node
		left, w.err = w.m.Nested(set.Left)
		if w.err == nil {
			copy.Left = left.(*plan.ProjectNode)
		}
	}
	if w.err == nil {
		var right plan.Node
		right, w.err = w.m.Nested(set.Right)
		if w.err == nil {
			copy.Right = right.(*plan.ProjectNode)
		}
	}
	copy.LeftExpressions = w.expressions(set.LeftExpressions)
	copy.RightExpressions = w.expressions(set.RightExpressions)
	copy.Grouping = nil
	if !(copy.Operation == "union" && copy.All) {
		width := len(set.Grouping)
		copy.Grouping = make([]plan.Grouping, width)
		for i := range copy.Grouping {
			slot := i
			if definition != nil && definition.Cycle != nil && i == definition.UserWidth {
				slot = definition.Cycle.MarkSlot
			}
			copy.Grouping[i] = w.grouping(set.Grouping[i])
			if w.err == nil {
				copy.Grouping[i].Grouping, w.err = w.m.remapGroupingKernel(set.Grouping[i].Grouping, schema[slot].Usage)
			}
		}
	}
	if definition != nil {
		cycle := definition.Cycle
		if original := node.(*plan.RecursiveUnionNode).Cycle; original != nil && original != node.(*plan.RecursiveUnionNode).Definition.Cycle {
			cycle, w.err = w.m.cycle(original)
		}
		next = &plan.RecursiveUnionNode{SetNode: copy, Definition: definition, Search: definition.Search, Cycle: cycle}
	} else {
		next = &copy
	}
	return next, w.err
}

// windowNode is the *plan.WindowNode case of ViewQueryRemapper.Query.
func (w *queryRemapWalker) windowNode(n *plan.WindowNode, schema plan.QuerySchema) (plan.Node, error) {
	var next plan.Node
	copy := *n
	copy.QuerySchema = schema
	copy.Child = w.child(n.Child)
	copy.Specs = append([]plan.WindowSpec(nil), n.Specs...)
	for i, spec := range copy.Specs {
		spec.Partition = w.expressions(spec.Partition)
		spec.Grouping = make([]plan.Grouping, len(spec.Partition))
		for j, key := range spec.Partition {
			spec.Grouping[j] = w.grouping(n.Specs[i].Grouping[j])
			if w.err == nil {
				spec.Grouping[j].Grouping, w.err = w.m.remapGroupingKernel(n.Specs[i].Grouping[j].Grouping, key.ResultUsage())
			}
		}
		spec.Order = append([]plan.SortKey(nil), spec.Order...)
		for j, key := range spec.Order {
			spec.Order[j] = w.equality(key)
			spec.Order[j].Expression = w.expression(key.Expression)
			if w.err == nil {
				spec.Order[j].Comparison, spec.Order[j].Ordering, w.err = w.m.ordering(key, spec.Order[j].Expression.ResultUsage())
			}
		}
		for _, bound := range []*plan.WindowBound{&spec.Frame.Start, &spec.Frame.End} {
			bound.Offset = w.expression(bound.Offset)
			if w.err == nil && spec.Frame.Unit == parser.FrameRange {
				bound.Support, w.err = bound.Support.Remap(w.m.Type)
			}
		}
		copy.Specs[i] = spec
	}
	copy.Calls = append([]plan.WindowCall(nil), n.Calls...)
	for i, call := range copy.Calls {
		copy.Calls[i].Routine = w.ref(call.Routine)
		if w.err == nil {
			copy.Calls[i].Procedure, w.err = w.m.procedure(call.Procedure)
		}
		for slot, support := range call.PrimaryStringSupport {
			if w.err == nil {
				copy.Calls[i].PrimaryStringSupport[slot], w.err = w.m.procedure(support)
			}
		}
		copy.Calls[i].Expression = w.expression(call.Expression).(*plan.WindowExpr)
		copy.Calls[i].Argument = w.expression(call.Argument)
		copy.Calls[i].Arguments = w.expressions(call.Arguments)
		copy.Calls[i].Ordinal = w.expression(call.Ordinal)
		copy.Calls[i].DefaultValue = w.expression(call.DefaultValue)
		copy.Calls[i].Filter = w.expression(call.Filter)
		if call.Provider != nil && w.err == nil {
			provider, ok := call.Provider.(functions.RemappableProvider)
			if !ok {
				return nil, fmt.Errorf("stuntgres: unpersistable view window aggregate")
			}
			first := call.Argument
			if len(call.Arguments) > 0 {
				first = call.Arguments[0]
			}
			w.err = w.m.provider(&copy.Calls[i].Provider, provider, first)
		}
		if w.err == nil {
			_, w.err = windowAggregateSupportDeclarations(&copy.Calls[i])
		}
		if selected, ok := copy.Calls[i].Provider.(*exec.TransitionAggregate); ok && w.err == nil {
			if i >= len(copy.SpecIndices) || copy.SpecIndices[i] < 0 || copy.SpecIndices[i] >= len(copy.Specs) {
				w.err = fmt.Errorf("stuntgres: invalid owned window specification")
			} else if selected.Moving != analyze.MovingAggregateSelected(
				selected.Aggregate.Aggregate.Definition,
				copy.Specs[copy.SpecIndices[i]].Frame,
				copy.Calls[i].Arguments,
				copy.Calls[i].Filter,
			) ||
				len(selected.Inputs) != len(copy.Calls[i].Arguments)+1 ||
				!routine.SameRoutineDeclaration(selected.Aggregate, copy.Calls[i].Procedure) ||
				selected.Result != copy.Calls[i].Expression.ResultUsage() {
				w.err = fmt.Errorf("stuntgres: mismatched owned window implementation")
			} else {
				for j, argument := range copy.Calls[i].Arguments {
					if argument.ResultUsage().Type != selected.Inputs[j+1].Type {
						w.err = fmt.Errorf("stuntgres: mismatched owned window argument")
						break
					}
				}
			}
		}
	}
	next = &copy
	return next, w.err
}

// aggregateNode is the *plan.AggregateNode case of ViewQueryRemapper.Query.
func (w *queryRemapWalker) aggregateNode(n *plan.AggregateNode, schema plan.QuerySchema) (plan.Node, error) {
	var next plan.Node
	copy := *n
	copy.QuerySchema = schema
	copy.Child = w.child(n.Child)
	copy.Keys = w.expressions(n.Keys)
	for i, old := range n.Dependent {
		next := w.expression(old)
		if !analyze.SameGroupExpression(old, next) {
			if len(copy.Dependent) != 0 && &copy.Dependent[0] == &n.Dependent[0] {
				copy.Dependent = append([]expr.Expr(nil), n.Dependent...)
			}
			copy.Dependent[i] = next
		}
	}
	for i, proof := range n.Dependencies {
		next := proof
		next.Parent = w.ref(proof.Parent)
		next.Constraint = remapAddress(proof.Constraint, w.ref, w.m.addressMapper)
		if w.err == nil && (next.Parent.Epoch != w.m.Catalog.Epoch() || next.Parent.Domain() != w.m.Catalog.Domain()) {
			w.err = fmt.Errorf("stuntgres: foreign remapped grouping parent")
		}
		if w.err == nil {
			w.err = validateGroupConstraint(w.m.Catalog, next)
		}
		if next.Parent != proof.Parent || next.Constraint != proof.Constraint {
			if &copy.Dependencies[0] == &n.Dependencies[0] {
				copy.Dependencies = append([]plan.GroupDependency(nil), n.Dependencies...)
			}
			copy.Dependencies[i] = next
		}
	}
	copy.Grouping = make([]plan.Grouping, len(copy.Keys))
	for i, key := range copy.Keys {
		copy.Grouping[i] = w.grouping(n.Grouping[i])
		if w.err == nil {
			copy.Grouping[i].Grouping, w.err = w.m.remapGroupingKernel(n.Grouping[i].Grouping, key.ResultUsage())
		}
	}
	copy.Calls = make([]plan.AggregateCall, len(n.Calls))
	for i, call := range n.Calls {
		copy.Calls[i] = call
		if call.Ref != (ids.ObjectRef{}) && w.ref != nil {
			copy.Calls[i].Ref = w.ref(call.Ref)
		}
		if w.err == nil {
			copy.Calls[i].Procedure, w.err = w.m.procedure(call.Procedure)
		}
		for slot, support := range call.PrimaryStringSupport {
			if w.err == nil {
				copy.Calls[i].PrimaryStringSupport[slot], w.err = w.m.procedure(support)
			}
		}
		copy.Calls[i].Routine = w.ref(call.Routine)
		provider, ok := call.Provider.(functions.RemappableProvider)
		if !ok {
			return nil, fmt.Errorf("stuntgres: unpersistable view aggregate")
		}
		if w.err == nil {
			var first expr.Expr
			if len(call.Arguments) > 0 {
				first = call.Arguments[0]
			}
			w.err = w.m.provider(&copy.Calls[i].Provider, provider, first)
		}
		copy.Calls[i].Arguments = w.expressions(call.Arguments)
		copy.Calls[i].Direct = w.expressions(call.Direct)
		if call.Filter != nil {
			copy.Calls[i].Filter = w.expression(call.Filter)
		}
		copy.Calls[i].Distinct = make([]plan.Grouping, len(call.Distinct))
		for k := range call.Distinct {
			copy.Calls[i].Distinct[k] = w.grouping(call.Distinct[k])
			arg := copy.Calls[i].Arguments[k]
			if w.err == nil {
				copy.Calls[i].Distinct[k].Grouping, w.err = w.m.remapGroupingKernel(n.Calls[i].Distinct[k].Grouping, arg.ResultUsage())
			}
			if w.err == nil {
				_, w.err = functions.AggregateOrdering(arg.ResultUsage(), arg.SourcePosition(), true)
			}
		}
		copy.Calls[i].Order = append([]plan.SortKey(nil), call.Order...)
		for k, key := range call.Order {
			copy.Calls[i].Order[k] = w.equality(key)
			copy.Calls[i].Order[k].Expression = w.expression(key.Expression)
			if w.err == nil {
				usage := copy.Calls[i].Order[k].Expression.ResultUsage()
				if key.Slot >= 0 && key.Slot < len(call.Arguments) {
					usage = copy.Calls[i].Arguments[key.Slot].ResultUsage()
				} else if key.Slot >= len(call.Arguments) {
					usage = copy.Calls[i].Order[key.Slot-len(call.Arguments)].Expression.ResultUsage()
				}
				copy.Calls[i].Order[k].Comparison, w.err = functions.AggregateOrdering(usage, key.Expression.SourcePosition(), false)
			}
		}
	}
	next = &copy
	return next, w.err
}

func (w *queryRemapWalker) child(old plan.Node) plan.Node {
	if w.err != nil {
		return old
	}
	var next plan.Node
	next, w.err = w.m.Query(old)
	return next
}

func (w *queryRemapWalker) expression(old expr.Expr) expr.Expr {
	if w.err != nil {
		return old
	}
	next, failure := w.m.scalar(old, ScalarRemap{RowRef: w.ref, Query: w.m.Nested, RoutineFormals: w.m.routineFormals, Address: w.m.addressMapper})
	if failure != nil {
		w.err = failure
		return old
	}
	return next
}

func (w *queryRemapWalker) expressions(old []expr.Expr) []expr.Expr {
	next := make([]expr.Expr, len(old))
	for i, n := range old {
		next[i] = w.expression(n)
	}
	return next
}

func (w *queryRemapWalker) grouping(old plan.Grouping) plan.Grouping {
	if w.err != nil {
		return old
	}
	next := old
	next.Routine = w.ref(old.Routine)
	next.Procedure, w.err = w.m.procedure(old.Procedure)
	return next
}

func (w *queryRemapWalker) equality(old plan.SortKey) plan.SortKey {
	if w.err != nil || old.EqualityRoutine == (ids.ObjectRef{}) {
		return old
	}
	next := old
	next.EqualityRoutine = w.ref(old.EqualityRoutine)
	next.EqualityProcedure, w.err = w.m.procedure(old.EqualityProcedure)
	return next
}
