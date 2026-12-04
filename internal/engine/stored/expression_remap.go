package stored

import (
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/regobj"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// Replacement copies the closed bound tree; source and expression identities
// are reminted together. Syntax and frozen layouts are immutable and shared.
func RemapExpression(node expr.Expr, ref func(ids.ObjectRef) ids.ObjectRef, slots map[int32]int) (expr.Expr, error) {
	return RemapExpressionWithQuery(node, ref, slots, func(root plan.Node) (plan.Node, error) {
		return (&ViewQueryRemapper{Ref: ref, Type: func(typ *sqltype.Descriptor) *sqltype.Descriptor { return typ }, referencesOnly: true}).Query(root)
	}, nil)
}

func RemapExpressionWithQuery(
	node expr.Expr,
	ref func(ids.ObjectRef) ids.ObjectRef,
	slots map[int32]int,
	queryMapper func(plan.Node) (plan.Node, error),
	rowRef func(ids.ObjectRef) ids.ObjectRef,
) (expr.Expr, error) {
	if rowRef == nil {
		rowRef = ref
	}
	return RemapScalar(node, ref, rowRef, slots, queryMapper)
}

// Row copies retain explicit object constants and external calls. Replacement
// callers map both roles, whereas LIKE and partition inheritance supply a
// distinct owner-row mapper.
func RemapScalar(
	node expr.Expr,
	ref, rowRef func(ids.ObjectRef) ids.ObjectRef,
	slots map[int32]int,
	queryMapper func(plan.Node) (plan.Node, error),
) (expr.Expr, error) {
	return remapScalar(node, ref, rowRef, slots, queryMapper, 0, nil)
}

// scalarRemapWalker is one remapScalar call: the reference map, the routine formals and the sticky
// err of the children remapped so far.
type scalarRemapWalker struct {
	ref            func(ids.ObjectRef) ids.ObjectRef
	routineFormals int
	err            error
}

// scalarRemapChildren remaps the children of one node for remapScalar; its closures stay closures
// so that the caller's row, slot, query and address maps are not moved to the heap.
type scalarRemapChildren struct {
	child         func(old expr.Expr) expr.Expr
	args          func(old []expr.Expr) []expr.Expr
	rowRef        func(ids.ObjectRef) ids.ObjectRef
	slots         map[int32]int
	queryMapper   func(plan.Node) (plan.Node, error)
	addressMapper func(ids.ObjectAddress) ids.ObjectAddress
}

// Only immutable routine presentations supply a closed formal namespace.
// Ordinary persisted expressions must continue to reject runtime parameters.
func remapScalar(
	node expr.Expr,
	ref, rowRef func(ids.ObjectRef) ids.ObjectRef,
	slots map[int32]int,
	queryMapper func(plan.Node) (plan.Node, error),
	routineFormals int,
	addressMapper func(ids.ObjectAddress) ids.ObjectAddress,
) (expr.Expr, error) {
	if node == nil {
		return nil, nil
	}
	w := scalarRemapWalker{ref: ref, routineFormals: routineFormals}
	child := func(old expr.Expr) expr.Expr {
		if w.err != nil {
			return old
		}
		var next expr.Expr
		next, w.err = remapScalar(old, ref, rowRef, slots, queryMapper, routineFormals, addressMapper)
		return next
	}
	args := func(old []expr.Expr) []expr.Expr {
		next := make([]expr.Expr, len(old))
		for i, n := range old {
			next[i] = child(n)
		}
		return next
	}
	ch := scalarRemapChildren{
		child:         child,
		args:          args,
		rowRef:        rowRef,
		slots:         slots,
		queryMapper:   queryMapper,
		addressMapper: addressMapper,
	}
	var next expr.Expr
	switch n := node.(type) {
	case plan.ParameterExpr:
		if n.Number <= 0 || n.Number > routineFormals || n.Usage.Type == nil || !n.Usage.Valid() {
			return nil, fmt.Errorf("stuntgres: unpersistable scalar expression %T", node)
		}
		// Retagging belongs to the routine recipe's existing type mapper.
		next = n
	case functions.String:
		n.Args = args(n.Args)
		if n.Citext != nil && ref != nil {
			capture := *n.Citext
			capture.Ref = ref(capture.Ref)
			n.Citext = &capture
		}
		next = n
		if ref != nil {
			next = remapFoldOwner(next, ref)
		}
	case functions.Regexp:
		n.Args = args(n.Args)
		n.RegexpCall = remapCitextRegexpReference(n.RegexpCall, ref)
		next = n
	case functions.RegexpSet:
		n.Args = args(n.Args)
		n.RegexpCall = remapCitextRegexpReference(n.RegexpCall, ref)
		next = n
	case plan.AssignmentValueExpr:
		n.Base, n.Value = child(n.Base), child(n.Value)
		targets, failure := MapRuleAssignmentTargets([]*plan.ArrayAssignmentTarget{n.Target}, func(expr expr.Expr) (expr.Expr, bool, error) {
			if expr == nil {
				return nil, false, nil
			}
			return child(expr), true, w.err
		}, func(usage sqltype.Usage) (sqltype.Usage, error) { return usage, nil })
		if failure != nil {
			return nil, failure
		}
		n.Target = targets[0]
		next = n
	case plan.UnknownOutput:
		// Captured contextual analysis carries immutable literal syntax only;
		// it is not a persisted scalar value or a remappable object reference.
		literal, ok := n.Raw.(parser.LiteralExpr)
		if !ok || n.ResultUsage() != (sqltype.Usage{}) || literal.Value.Kind != parser.StringValue && literal.Value.Kind != parser.NullValue {
			return nil, fmt.Errorf("stuntgres: invalid contextual view output")
		}
		next = n
	case plan.RowExpr:
		n, _, w.err = plan.MapRowAnalysis(n, func(old expr.Expr) (expr.Expr, bool, error) { next := child(old); return next, true, w.err })
		next = n
	case plan.FieldExpr:
		n.Base = child(n.Base)
		next = n
	case plan.ArrayExpr:
		n.Elements = args(n.Elements)
		next = n
	case plan.SubscriptExpr:
		n, _, w.err = plan.MapSubscript(n, func(old expr.Expr) (expr.Expr, bool, error) {
			if old == nil {
				return nil, false, nil
			}
			next := child(old)
			return next, true, w.err
		})
		next = n
	case plan.SubqueryExpr:
		return w.subqueryExpr(ch, n)
	case plan.UpdateOutputExpr, plan.DomainValueExpr, plan.MergeActionExpr, plan.GroupExpr, plan.AggregateExpr, plan.CachedOrderExpr:
		// Leaves without references. A cache slot belongs to this immutable query plan.
		next = node
	case plan.EarthCheckExpr:
		return w.earthCheckExpr(ch, n)
	case plan.LiteralExpr:
		return w.literalExpr(ch, n)
	case plan.SystemAttributeExpr:
		n.Owner = rowRef(n.Owner)
		next = n
	case plan.ReturningColumnExpr:
		mapped := child(n.ColumnExpr)
		if w.err != nil {
			return nil, w.err
		}
		column, ok := mapped.(plan.ColumnExpr)
		if !ok {
			return nil, fmt.Errorf("stuntgres: invalid remapped RETURNING column")
		}
		n.ColumnExpr = column
		n.Value = child(n.Value)
		next = n
	case plan.ReturningWholeRowExpr:
		n.Members = args(n.Members)
		next = n
	case plan.ColumnExpr:
		return w.columnExpr(ch, n)
	case plan.GroupingExpr:
		n.Args = args(n.Args)
		next = n
	case *plan.WindowExpr:
		copy := *n
		next = &copy
	case plan.CollationExpr:
		n.Child = child(n.Child)
		next = n
	case plan.CoercionExpr:
		if n.XMLSerializeResult {
			if _, _, failure := plan.XMLSerialization(n); failure != nil {
				return nil, failure
			}
		}
		n.Child = child(n.Child)
		if n.XMLSerializeResult {
			if _, _, failure := plan.XMLSerialization(n); failure != nil {
				return nil, failure
			}
		}
		next = n
	case plan.BitwiseExpr:
		n.Left, n.Right = child(n.Left), child(n.Right)
		next = n
	case plan.SelectedOperatorExpr:
		n.Provider = child(n.Provider)
		if ref != nil {
			n.Ref = ref(n.Ref)
		}
		next = n
	case plan.ArithmeticExpr:
		n.Left, n.Right = child(n.Left), child(n.Right)
		next = n
	case plan.UnnestExpr:
		n.Args = args(n.Args)
		if ref != nil && n.Procedure != nil {
			n.Ref = ref(n.Ref)
		}
		next = n
	case plan.LikeExpr:
		n.Left, n.Right = child(n.Left), child(n.Right)
		next = n
	case plan.RowComparisonExpr:
		return w.rowComparisonExpr(ch, n)
	case plan.ScalarArrayComparisonExpr:
		n.Left = child(n.Left)
		if ref != nil && n.RoutineRef != (ids.ObjectRef{}) {
			n.RoutineRef = ref(n.RoutineRef)
		}
		if n.Array != nil {
			n.Array = child(n.Array)
		}
		n.Items = append([]expr.Expr(nil), n.Items...)
		for i := range n.Items {
			n.Items[i] = child(n.Items[i])
		}
		next = n
	case functions.IsnValidation:
		for i := range n.Count {
			n.Args[i] = child(n.Args[i])
		}
		if ref != nil && n.RoutineRef != (ids.ObjectRef{}) {
			n.RoutineRef = ref(n.RoutineRef)
		}
		next = n
	case plan.ComparisonExpr:
		n.Left, n.Right = child(n.Left), child(n.Right)
		if ref != nil && n.RoutineRef != (ids.ObjectRef{}) {
			n.RoutineRef = ref(n.RoutineRef)
		}
		next = n
	case plan.NullTestExpr:
		n.Child = child(n.Child)
		next = n
	case plan.TruthTestExpr:
		n.Child = child(n.Child)
		next = n
	case plan.DistinctExpr:
		n.Left, n.Right = child(n.Left), child(n.Right)
		if ref != nil && n.RoutineRef != (ids.ObjectRef{}) {
			n.RoutineRef = ref(n.RoutineRef)
		}
		next = n
	case plan.LogicalExpr:
		n.Left, n.Right = child(n.Left), child(n.Right)
		next = n
	case plan.ConditionalExpr:
		n.Args = args(n.Args)
		if ref != nil && n.RoutineRef != (ids.ObjectRef{}) {
			n.RoutineRef = ref(n.RoutineRef)
		}
		next = n
	case plan.ExtensionPathsExpr:
		n.Arg = child(n.Arg)
		next = n
	case plan.InstalledTextExpr:
		if n.Dictionary != nil {
			n.Dictionary = child(n.Dictionary)
		}
		n.Arg = child(n.Arg)
		if ref != nil {
			n.Ref = ref(n.Ref)
		}
		next = n
	case plan.CaseExpr:
		n.Test, n.Otherwise = child(n.Test), child(n.Otherwise)
		n.Arms = append([]plan.CaseBranch(nil), n.Arms...)
		for i := range n.Arms {
			n.Arms[i].Test = child(n.Arms[i].Test)
			n.Arms[i].Condition, n.Arms[i].Result = child(n.Arms[i].Condition), child(n.Arms[i].Result)
			if ref != nil && n.Arms[i].RoutineRef != (ids.ObjectRef{}) {
				n.Arms[i].RoutineRef = ref(n.Arms[i].RoutineRef)
			}
		}
		next = n
	case expr.Referencing:
		return w.referencingNode(ch, n)
	case expr.Composite:
		// Last, so the explicit engine wrappers above keep precedence. Remap
		// copies the whole tree, so every child counts as replaced.
		next, _, w.err = expr.Map(n, func(old expr.Expr) (expr.Expr, bool, error) {
			next, failure := remapScalar(old, ref, rowRef, slots, queryMapper, routineFormals, addressMapper)
			return next, true, failure
		})
		if w.err == nil && ref != nil {
			next = remapFoldOwner(next, ref)
		}
	default:
		return nil, fmt.Errorf("stuntgres: unpersistable scalar expression %T", node)
	}
	return next, w.err
}

// subqueryExpr is the plan.SubqueryExpr case of remapScalar.
func (w *scalarRemapWalker) subqueryExpr(ch scalarRemapChildren, n plan.SubqueryExpr) (expr.Expr, error) {
	var next expr.Expr
	if ch.queryMapper != nil {
		root, failure := ch.queryMapper(n.QueryPlan.Root)
		if failure != nil {
			return nil, failure
		}
		copy := *n.QueryPlan
		copy.Root = root
		n.QueryPlan = &copy
	}
	n.Comparisons = append([]plan.ComparisonExpr(nil), n.Comparisons...)
	for i, c := range n.Comparisons {
		mapped := ch.child(c)
		if w.err != nil {
			return nil, w.err
		}
		n.Comparisons[i] = mapped.(plan.ComparisonExpr)
	}
	if len(n.Membership) != 0 {
		groups := make([]plan.Grouping, len(n.Membership))
		mapper := ViewQueryRemapper{Ref: w.ref, Type: func(typ *sqltype.Descriptor) *sqltype.Descriptor { return typ }, referencesOnly: true}
		for i, group := range n.Membership {
			groups[i], w.err = mapper.remapRecipeGrouping(group, n.Comparisons[i].Left.ResultUsage())
			if w.err != nil {
				return nil, w.err
			}
		}
		n.Membership = groups
	}
	n.LeftExpansions, _, w.err = plan.MapRowComparisonExpansions(n.LeftExpansions, func(old expr.Expr) (expr.Expr, bool, error) {
		next := ch.child(old)
		return next, true, w.err
	})
	if n.LeftConstructor != nil {
		n.LeftConstructor = ch.child(n.LeftConstructor)
	}
	if n.Array != nil {
		rebuilt, failure := n.RebindArrayProvider(n.ResultUsage())
		if failure != nil {
			return nil, failure
		}
		n = rebuilt
	}
	next = n
	return next, w.err
}

// earthCheckExpr is the plan.EarthCheckExpr case of remapScalar.
func (w *scalarRemapWalker) earthCheckExpr(ch scalarRemapChildren, n plan.EarthCheckExpr) (expr.Expr, error) {
	var next expr.Expr
	if !n.Valid() {
		return nil, fmt.Errorf("stuntgres: invalid remapped earth CHECK")
	}
	mapped := ch.child(n.Value)
	if w.err != nil {
		return nil, w.err
	}
	value, ok := mapped.(plan.DomainValueExpr)
	if !ok {
		return nil, fmt.Errorf("stuntgres: foreign earth CHECK child")
	}
	n.Value = value
	if n.Kind == sqltype.EarthOnSurface {
		mapped := ch.child(n.Origin)
		if w.err != nil {
			return nil, w.err
		}
		origin, ok := mapped.(plan.LiteralExpr)
		if !ok {
			return nil, fmt.Errorf("stuntgres: foreign earth CHECK origin")
		}
		n.Origin = origin
	}
	next = n
	return next, w.err
}

// literalExpr is the plan.LiteralExpr case of remapScalar.
func (w *scalarRemapWalker) literalExpr(ch scalarRemapChildren, n plan.LiteralExpr) (expr.Expr, error) {
	var next expr.Expr
	if w.ref == nil {
		next = n
		return next, w.err
	}
	if n.RegclassRef != (ids.ObjectRef{}) {
		n.RegclassRef = w.ref(n.RegclassRef)
	}
	if n.Usage.Type.ContainsRegclass() && !n.Value.IsNull() {
		var failure error
		n.Value, failure = regobj.RemapClassDatum(n.Value, func(id ids.OID) ids.OID {
			return remapAddress(ids.ObjectAddress{ClassID: ids.RelationClassID, ObjectID: id}, w.ref, ch.addressMapper).ObjectID
		})
		if failure != nil {
			return nil, failure
		}
	}
	if (n.Usage.Type.ContainsRegtype() || n.Usage.Type.ContainsRegObject()) && !n.Value.IsNull() {
		var failure error
		n.Value, failure = regobj.RemapAliasDatum(n.Value, func(address ids.ObjectAddress) ids.ObjectAddress {
			return remapAddress(address, w.ref, ch.addressMapper)
		})
		if failure != nil {
			return nil, failure
		}
	}
	if n.Usage.Type.ContainsRegproc() && !n.Value.IsNull() {
		var failure error
		n.Value, failure = regobj.RemapRoutineDatum(n.Value, func(id ids.OID) ids.OID {
			return remapAddress(ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: id}, w.ref, ch.addressMapper).ObjectID
		})
		if failure != nil {
			return nil, failure
		}
	}
	if n.Usage.Type.ContainsOperatorAlias() && !n.Value.IsNull() {
		var failure error
		n.Value, failure = regobj.RemapOperatorDatum(n.Value, func(id ids.OID) ids.OID {
			return remapAddress(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: id}, w.ref, ch.addressMapper).ObjectID
		})
		if failure != nil {
			return nil, failure
		}
	}
	if n.Usage.Type.ContainsRegTS() && !n.Value.IsNull() {
		var failure error
		n.Value, failure = regobj.RemapTextSearchDatum(n.Value, func(address ids.ObjectAddress) ids.ObjectAddress {
			return remapAddress(address, w.ref, ch.addressMapper)
		})
		if failure != nil {
			return nil, failure
		}
	}
	next = n
	return next, w.err
}

// columnExpr is the plan.ColumnExpr case of remapScalar.
func (w *scalarRemapWalker) columnExpr(ch scalarRemapChildren, n plan.ColumnExpr) (expr.Expr, error) {
	var next expr.Expr
	n.Origin = ch.rowRef(n.Origin)
	if w.ref == nil && ch.slots != nil {
		// Owner-row copies carry attribute identity only. CREATE attaches
		// the completed destination's recipe and full layout afterward.
		n.Virtual = nil
		n.RowStart, n.RowWidth, n.QueryOccurrence = 0, 0, 0
	} else {
		n.Virtual = ch.child(n.Virtual)
	}
	if ch.slots != nil {
		slot, ok := ch.slots[n.Origin.Address.SubID]
		if !ok {
			return nil, fmt.Errorf("stuntgres: missing remapped row attribute")
		}
		n.Slot = slot
		if n.Virtual != nil {
			n.RowStart = 0
			n.RowWidth = len(ch.slots)
		}
	}
	next = n
	return next, w.err
}

// rowComparisonExpr is the plan.RowComparisonExpr case of remapScalar.
func (w *scalarRemapWalker) rowComparisonExpr(ch scalarRemapChildren, n plan.RowComparisonExpr) (expr.Expr, error) {
	var next expr.Expr
	n.Comparisons = append([]plan.ComparisonExpr(nil), n.Comparisons...)
	for i, pair := range n.Comparisons {
		n.Comparisons[i] = ch.child(pair).(plan.ComparisonExpr)
	}
	if w.err != nil {
		return nil, w.err
	}
	for side, expansions := range n.Expansions {
		n.Expansions[side], _, w.err = plan.MapRowComparisonExpansions(expansions, func(old expr.Expr) (expr.Expr, bool, error) {
			next := ch.child(old)
			return next, true, w.err
		})
		if w.err != nil {
			return nil, w.err
		}
	}
	next = n
	return next, w.err
}

// referencingNode is the expr.Referencing case of remapScalar.
func (w *scalarRemapWalker) referencingNode(ch scalarRemapChildren, n expr.Referencing) (expr.Expr, error) {
	var next expr.Expr
	operands := n.ReferenceOperands()
	var reference ids.ObjectRef
	if operands.ReferenceFirst {
		reference = n.ObjectReference()
		if w.ref != nil {
			reference = w.ref(reference)
		}
	}
	if operands.Variadic {
		operands.Args = expr.MapEach(operands.Args, ch.child)
	} else {
		for i := range operands.Count {
			operands.Inline[i] = ch.child(operands.Inline[i])
		}
	}
	if !operands.ReferenceFirst {
		reference = n.ObjectReference()
		if w.ref != nil {
			reference = w.ref(reference)
		}
	}
	if call, ok := n.(plan.SQLRoutineExpr); ok && w.ref != nil {
		call.DefaultCaptures = call.DefaultCaptures.RemapReferences(w.ref)
		n = call
	}
	next, w.err = n.Rereference(operands, reference, w.err)
	return next, w.err
}
