package stored

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/sqltype"
)

// ScalarRemap is one remap of a persisted scalar tree: the owner-row map, the column slots, the
// subquery mapper, the closed routine formals and the reg* address map. The object map stays a
// parameter of RemapScalar of its own: it escapes, these maps do not. The zero value keeps
// everything except the object references.
type ScalarRemap struct {
	// Context, when set, cancels the remap cooperatively. Nil means context.Background().
	Context context.Context
	// RowRef maps the owner rows of columns and system attributes; nil means the object map.
	// LIKE and partition inheritance supply a distinct owner-row mapper.
	RowRef func(ids.ObjectRef) ids.ObjectRef
	// Slots maps attribute numbers to row slots; nil keeps the slots.
	Slots map[int32]int
	// Query maps subquery roots; nil keeps them.
	Query func(plan.Node) (plan.Node, error)
	// RoutineFormals is the closed formal namespace of an immutable routine presentation.
	// Ordinary persisted expressions keep 0 and reject runtime parameters.
	RoutineFormals int
	// Address maps the addresses inside reg* literals; nil uses the object map.
	Address func(ids.ObjectAddress) ids.ObjectAddress
}

// Replacement copies the closed bound tree; source and expression identities
// are reminted together. Syntax and frozen layouts are immutable and shared.
func RemapExpression(node expr.Expr, ref func(ids.ObjectRef) ids.ObjectRef, slots map[int32]int) (expr.Expr, error) {
	mapper := newViewQueryRemapper(remapPolicy{ctx: context.Background(), ref: ref, typ: keepType}, remapOperationState{referencesOnly: true})
	return mapper.scalar(node, ScalarRemap{Slots: slots, Query: func(root plan.Node) (plan.Node, error) {
		if _, project := root.(*plan.ProjectNode); project {
			return mapper.Nested(root)
		}
		return mapper.Query(root)
	}})
}

// RemapScalar copies node with ref applied to its object references (nil keeps them) and the
// maps of m applied.
func RemapScalar(node expr.Expr, ref func(ids.ObjectRef) ids.ObjectRef, m ScalarRemap) (expr.Expr, error) {
	mapper := newViewQueryRemapper(remapPolicy{ctx: m.Context, ref: ref}, remapOperationState{addressMapper: m.Address, referencesOnly: true})
	return mapper.scalar(node, m)
}

// scalarRemapWalker is one remapScalar call: the reference map, the routine formals and the sticky
// err of the children remapped so far.
type scalarRemapWalker struct {
	m              *ViewQueryRemapper
	ref            func(ids.ObjectRef) ids.ObjectRef
	routineFormals int
	err            error
}

// scalarRemapChildren remaps the children of one node for remapScalar; its closures stay closures
// and the remap stays behind a pointer, so that the caller's maps are not moved to the heap.
type scalarRemapChildren struct {
	child func(old expr.Expr) expr.Expr
	args  func(old []expr.Expr) []expr.Expr
	m     *ScalarRemap
}

func remapScalar(m *ViewQueryRemapper, node expr.Expr, opts *ScalarRemap) (result expr.Expr, failure error) {
	ctx := m.ctx()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if node == nil {
		return nil, nil
	}
	result, failure = remapScalarNode(m, node, opts)
	if failure == nil && m.state.referencesOnly {
		result, failure = m.setRemappedRelease(result)
	}
	if failure == nil {
		failure = ctx.Err()
	}
	if failure != nil {
		return nil, failure
	}
	return result, nil
}

// remapScalarNode maps one node's references and children, not its payload.
func remapScalarNode(m *ViewQueryRemapper, node expr.Expr, opts *ScalarRemap) (expr.Expr, error) {
	ref := m.Ref
	w := scalarRemapWalker{m: m, ref: ref, routineFormals: opts.RoutineFormals}
	child := func(old expr.Expr) expr.Expr {
		if w.err != nil {
			return old
		}
		var next expr.Expr
		next, w.err = remapScalar(m, old, opts)
		return next
	}
	// Remap copies the whole tree, so every child counts as replaced, nil slots included.
	mapChild := func(old expr.Expr) (expr.Expr, bool, error) {
		next, err := remapScalar(m, old, opts)
		return next, true, err
	}
	args := func(old []expr.Expr) []expr.Expr {
		next := make([]expr.Expr, len(old))
		for i, n := range old {
			next[i] = child(n)
		}
		return next
	}
	ch := scalarRemapChildren{child: child, args: args, m: opts}
	var next expr.Expr
	switch n := node.(type) {
	case plan.ParameterExpr:
		if n.Number <= 0 || n.Number > w.routineFormals || n.Usage.Type == nil || !n.Usage.Valid() {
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
		if err := checkContextualOutput(n); err != nil {
			return nil, err
		}
		next = n
	case plan.RowExpr:
		n, _, w.err = plan.MapRowAnalysis(n, mapChild)
		if n.WholeSource.Target != (ids.ObjectRef{}) {
			n.WholeSource.Target = opts.RowRef(n.WholeSource.Target)
		}
		next = n
	case plan.FieldExpr, plan.SubscriptExpr, plan.CollationExpr, plan.BitwiseExpr, plan.ArithmeticExpr, plan.LikeExpr,
		plan.NullTestExpr, plan.TruthTestExpr, plan.LogicalExpr, plan.ExtensionPathsExpr:
		next, _, w.err = plan.MapLexicalChildren(node, nil, mapChild)
	case plan.ArrayExpr:
		n.Elements = args(n.Elements)
		next = n
	case plan.SubqueryExpr:
		return w.subqueryExpr(ch, n)
	case plan.UpdateOutputExpr, plan.DomainValueExpr, plan.MergeActionExpr, plan.GroupExpr, plan.AggregateExpr, plan.CachedOrderExpr:
		// Leaves without references. A cache slot belongs to this immutable query plan.
		next = node
	case plan.EarthCheckExpr:
		if !n.Valid() {
			return nil, fmt.Errorf("stuntgres: invalid remapped earth CHECK")
		}
		if n, w.err = mapEarthCheckChildren(n, mapChild); w.err != nil {
			return nil, w.err
		}
		next = n
	case plan.LiteralExpr:
		return w.literalExpr(ch, n)
	case plan.SystemAttributeExpr:
		n.Owner = opts.RowRef(n.Owner)
		next = n
	case plan.ReturningColumnExpr:
		old := n.Origin.Address.SubID
		mapped := child(n.ColumnExpr)
		if w.err != nil {
			return nil, w.err
		}
		column, ok := mapped.(plan.ColumnExpr)
		if !ok {
			return nil, fmt.Errorf("stuntgres: invalid remapped RETURNING column")
		}
		n.ColumnExpr = column
		m.projectVar(n.ReleaseTree, old, column.Origin.Address.SubID)
		n.Value = child(n.Value)
		next = n
	case plan.ReturningWholeRowExpr:
		n.Members = args(n.Members)
		if n.WholeSource.Target != (ids.ObjectRef{}) {
			n.WholeSource.Target = opts.RowRef(n.WholeSource.Target)
		}
		next = n
	case plan.ColumnExpr:
		return w.columnExpr(ch, n)
	case plan.GroupingExpr:
		n.Args = args(n.Args)
		next = n
	case *plan.WindowExpr:
		copy := *n
		next = &copy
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
	case plan.SelectedOperatorExpr:
		n.Provider = child(n.Provider)
		if ref != nil {
			n.Ref = ref(n.Ref)
		}
		next = n
	case plan.UnnestExpr:
		n.Args = args(n.Args)
		if ref != nil && n.Procedure != nil {
			n.Ref = ref(n.Ref)
		}
		next = n
	case plan.RowComparisonExpr:
		if n, _, w.err = mapRowComparisonChildren(n, mapChild); w.err != nil {
			return nil, w.err
		}
		next = n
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
	case plan.DistinctExpr:
		n.Left, n.Right = child(n.Left), child(n.Right)
		if ref != nil && n.RoutineRef != (ids.ObjectRef{}) {
			n.RoutineRef = ref(n.RoutineRef)
		}
		next = n
	case plan.ConditionalExpr:
		n.Args = args(n.Args)
		if ref != nil && n.RoutineRef != (ids.ObjectRef{}) {
			n.RoutineRef = ref(n.RoutineRef)
		}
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
		// Last, so the explicit engine wrappers above keep precedence.
		next, _, w.err = expr.Map(n, mapChild)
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
	if ch.m.Query != nil {
		root, failure := ch.m.Query(n.QueryPlan.Root)
		if failure != nil {
			return nil, failure
		}
		copy := *n.QueryPlan
		copy.Root = root
		copy.ReleaseTree, failure = w.m.remapRelease(copy.ReleaseTree)
		if failure != nil {
			return nil, failure
		}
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
		mapper := newViewQueryRemapper(remapPolicy{ctx: w.m.ctx(), ref: w.ref, typ: keepType}, remapOperationState{referencesOnly: true})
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

// literalExpr is the plan.LiteralExpr case of remapScalar.
func (w *scalarRemapWalker) literalExpr(ch scalarRemapChildren, n plan.LiteralExpr) (expr.Expr, error) {
	if w.ref != nil && n.RegclassRef != (ids.ObjectRef{}) {
		n.RegclassRef = w.ref(n.RegclassRef)
	}
	addressMapper := ch.m.Address
	if addressMapper == nil {
		addressMapper = w.m.state.addressMapper
	}
	if w.ref != nil || addressMapper != nil {
		if logical, ok := w.m.state.pendingConsts[n.ReleaseTree]; ok && sqltype.SameDatum(n.Value, logical.source) {
			n.Value = logical.value
		} else {
			mapped, alias, err := remapLiteralAddresses(n.Value, n.ReleaseTree, w.ref, addressMapper)
			if err != nil {
				return nil, err
			}
			if n.ReleaseTree != nil && alias {
				w.m.rememberConst(n.ReleaseTree, n.Value, mapped)
			}
			n.Value = mapped
		}
	}
	return n, w.err
}

// columnExpr is the plan.ColumnExpr case of remapScalar.
func (w *scalarRemapWalker) columnExpr(ch scalarRemapChildren, n plan.ColumnExpr) (expr.Expr, error) {
	var next expr.Expr
	old := n.Origin.Address.SubID
	n.Origin = ch.m.RowRef(n.Origin)
	w.m.projectVar(n.ReleaseTree, old, n.Origin.Address.SubID)
	if w.ref == nil && ch.m.Slots != nil {
		// Owner-row copies carry attribute identity only. CREATE attaches
		// the completed destination's recipe and full layout afterward.
		n.Virtual = nil
		n.RowStart, n.RowWidth, n.QueryOccurrence = 0, 0, 0
	} else {
		n.Virtual = ch.child(n.Virtual)
	}
	if ch.m.Slots != nil {
		slot, ok := ch.m.Slots[n.Origin.Address.SubID]
		if !ok {
			return nil, fmt.Errorf("stuntgres: missing remapped row attribute")
		}
		n.Slot = slot
		if n.Virtual != nil {
			n.RowStart = 0
			n.RowWidth = len(ch.m.Slots)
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
