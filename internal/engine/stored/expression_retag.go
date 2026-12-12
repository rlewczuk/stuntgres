package stored

import (
	"context"
	"errors"
	"fmt"
	"reflect"

	"stuntgres/internal/engine/analyze"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/typedef"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// Replacement can retain TEMP sequence builtin generations. Rebind persisted
// scalar trees to those types without evaluating them or changing captured
// values, positions or expression properties.
func RetagTypes(
	view catalog.Read,
	node expr.Expr,
	retainedType func(*sqltype.Descriptor) *sqltype.Descriptor,
	collations ...typedef.CollationRemapper,
) (expr.Expr, bool, error) {
	retainedType = analyze.RecordTypeMapper(retainedType, collations...)
	m := ScalarRetag{Type: retainedType}
	if len(collations) != 0 {
		m.Collation = collations[0]
	}
	return MapExpression(view, node, m, func(root plan.Node) (plan.Node, error) {
		if (view.State() == nil || view.State().ACLItemImport() == nil) &&
			(len(collations) == 0 || collations[0] == nil) &&
			!analyze.QueryDescriptorsChanged(root, retainedType) &&
			!analyze.QueryRoutineCarriersChanged(view, root) {
			return root, nil
		}
		return remapViewQueryMapped(context.Background(), view, root, func(ref ids.ObjectRef) ids.ObjectRef { return ref }, retainedType, collations...)
	}, nil)
}

// ScalarRetag is one retag of a persisted scalar tree: the definition reader, the type, routine
// and collation maps and the recipe it applies. The subquery mapper and the leaf rewrite stay
// parameters of MapExpression of their own: these maps escape, the borrowed callbacks do not.
// A nil map keeps what it would map.
type ScalarRetag struct {
	// Context, when set, cancels the traversal cooperatively.
	Context context.Context
	// Reader reads routine definitions; nil reads none.
	Reader catalog.DefinitionReader
	// Type maps descriptors; nil keeps every type.
	Type func(*sqltype.Descriptor) *sqltype.Descriptor
	// Recipe, when set, becomes the routine recipe reference of every node.
	Recipe expr.RoutineRecipeReference
	// SubstituteSources rebuilds source call nodes by substitution. It is only for
	// equivalent-child query-stage rewrites; catalog generation remapping keeps
	// Rebuild/Retag and their provider validation.
	SubstituteSources bool
	// Procedure maps captured routines; nil keeps them, for a structural type rewrite
	// that is not catalog reprovenance.
	Procedure catalog.ProcedureRemapper
	// Collation maps collations; nil keeps them.
	Collation typedef.CollationRemapper
}

// MapExpression shares the complete copy-on-change traversal with catalog
// retagging. query maps subquery roots (nil keeps them); leaf rewrites a node
// before its children, without evaluating expressions, and a reported change
// replaces the node. Runtime rewrites with nil Type and Collation leave
// retained node-tree payloads untouched.
func MapExpression(
	view catalog.Read,
	node expr.Expr,
	m ScalarRetag,
	query func(plan.Node) (plan.Node, error),
	leaf func(expr.Expr) (expr.Expr, bool, error),
) (expr.Expr, bool, error) {
	var mapper *ViewQueryRemapper
	if m.Type != nil || m.Collation != nil {
		typ := m.Type
		if typ == nil {
			typ = keepType
		}
		mapper = &ViewQueryRemapper{Context: nonNilContext(m.Context), Catalog: view, Type: typ, Collation: m.Collation}
	}
	if m.Type == nil {
		m.Type = keepType
	}
	if m.Procedure == nil {
		m.Procedure = keepProcedure
	}
	return mapExpressionRelease(mapper, view, node, &m, query, leaf, nil)
}

// MapExpressionChildren uses the same stored mapper's direct-child slots,
// including nil slots, without descending into a child handled by the caller.
// The callback is borrowed only for this synchronous structural operation.
func MapExpressionChildren(view catalog.Read, node expr.Expr, child func(expr.Expr) (expr.Expr, bool, error)) (expr.Expr, bool, error) {
	return mapExpressionRelease(nil, view, node, &ScalarRetag{Type: keepType, Procedure: keepProcedure}, nil, nil, child)
}

// ValidateExpressionProviders runs the per-carrier gates of the retag traversal
// over an original retained tree. Without a release mapper the traversal has no
// request context, remaps no payload and captures no physical Const; identity
// projections leave every carrier as it is.
func ValidateExpressionProviders(view catalog.Read, node expr.Expr) error {
	_, _, err := mapExpressionRelease(nil, view, node, &ScalarRetag{Type: keepType, Procedure: keepProcedure}, nil, nil, nil)
	return err
}

// keepType is the type map of a retag that keeps every type.
func keepType(t *sqltype.Descriptor) *sqltype.Descriptor { return t }

// keepProcedure is the routine map of a retag that keeps every captured routine.
func keepProcedure(original *catalog.Procedure) (*catalog.Procedure, error) { return original, nil }

// retagWalker is one mapExpressionRelease call: the catalog read and type and procedure maps
// it applies, the node's info being rebuilt, and the sticky err and changed flag its children
// share.
type retagWalker struct {
	view              catalog.Read
	reader            catalog.DefinitionReader
	retainedType      func(*sqltype.Descriptor) *sqltype.Descriptor
	recipe            expr.RoutineRecipeReference
	substituteSources bool
	procedure         catalog.ProcedureRemapper
	info              expr.Info
	typ               *sqltype.Descriptor
	changed           bool
	err               error
	mapper            *ViewQueryRemapper // Nil for runtime rewrites and pure provider validation.
}

// retagChildren maps the children of one node for mapExpressionRelease; its closures stay
// closures so that the caller's leaf, child and query callbacks are not moved to the heap.
type retagChildren struct {
	comparisonCollation func(ref sqltype.CollationRef) sqltype.CollationRef
	mapChild            func(old expr.Expr) (expr.Expr, bool, error)
	child               func(old expr.Expr) expr.Expr
	children            func(old []expr.Expr) []expr.Expr
	leaf                func(expr.Expr) (expr.Expr, bool, error)
	queryMapper         func(plan.Node) (plan.Node, error)
}

func mapExpressionRelease(
	mapper *ViewQueryRemapper,
	view catalog.Read,
	node expr.Expr,
	m *ScalarRetag,
	queryMapper func(plan.Node) (plan.Node, error),
	leaf func(expr.Expr) (expr.Expr, bool, error),
	directChild func(expr.Expr) (expr.Expr, bool, error),
) (result expr.Expr, replaced bool, failure error) {
	ctx := m.Context
	if mapper != nil {
		ctx = mapper.ctx()
	}
	if ctx != nil {
		defer func() {
			if failure == nil {
				failure = ctx.Err()
			}
			if failure != nil {
				result, replaced = nil, false
			}
		}()
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
	}
	reader, retainedType, recipe, substituteSources, procedure := m.Reader, m.Type, m.Recipe, m.SubstituteSources, m.Procedure
	var collations []typedef.CollationRemapper
	if m.Collation != nil {
		collations = []typedef.CollationRemapper{m.Collation}
	}
	if node == nil {
		return nil, false, nil
	}
	if leaf != nil {
		next, changed, err := leaf(node)
		if changed || err != nil {
			return next, changed, err
		}
	}
	if unresolved, ok := node.(plan.UnknownOutput); ok {
		if err := checkContextualOutput(unresolved); err != nil {
			return nil, false, err
		}
		return node, false, nil
	}
	info := expr.InfoOf(node)
	if call, ok := node.(functions.StatisticsMCVItems); ok {
		if err := checkMCVItemsDeclaration(view, reader, call); err != nil {
			return nil, false, err
		}
	}
	if leaf != nil || directChild != nil {
		info.Property = RewrittenIntrinsicProperties(node)
	}
	typ := retainedType(info.Usage.Type)
	if typ == nil && info.Usage.Type != nil {
		return nil, false, fmt.Errorf("stuntgres: invalid remapped expression type")
	}
	changed := typ != info.Usage.Type
	info.Usage.Type = typ
	if original := info.ReleaseTree; original != nil && mapper != nil {
		var err error
		info.ReleaseTree, err = mapper.remapRelease(original)
		if err != nil {
			return nil, false, err
		}
		changed = changed || info.ReleaseTree != original
	}
	if _, failure := routine.ExpressionRecipeDescriptor(node); failure != nil {
		return nil, false, failure
	}
	if recipe != nil && info.RoutineRecipeReference != recipe {
		info.RoutineRecipeReference = recipe
		changed = true
	}
	w := retagWalker{
		view:              view,
		reader:            reader,
		retainedType:      retainedType,
		recipe:            recipe,
		substituteSources: substituteSources,
		procedure:         procedure,
		info:              info,
		typ:               typ,
		changed:           changed,
		mapper:            mapper,
	}
	if w.info.RoutineReference != nil {
		if err := w.remapRoutineReference(node, collations); err != nil {
			return nil, false, err
		}
	}
	if len(collations) != 0 && collations[0] != nil {
		if err := w.remapInfoCollations(node, collations); err != nil {
			return nil, false, err
		}
	}
	comparisonCollation := func(ref sqltype.CollationRef) sqltype.CollationRef {
		if w.err != nil || len(collations) == 0 || collations[0] == nil {
			return ref
		}
		next, failure := collations[0](ref)
		w.err = failure
		w.changed = w.changed || next != ref
		return next
	}
	mapChild := func(old expr.Expr) (expr.Expr, bool, error) {
		var next expr.Expr
		var replaced bool
		var failure error
		if directChild != nil {
			next, replaced, failure = directChild(old)
		} else {
			next, replaced, failure = mapExpressionRelease(mapper, view, old, m, queryMapper, leaf, nil)
		}
		w.changed = w.changed || replaced
		if next != nil && (leaf != nil || directChild != nil || replaced) {
			w.info.Property = expr.MergeProperties(w.info.Property, next.Properties())
		}
		return next, replaced, failure
	}
	child := func(old expr.Expr) expr.Expr {
		if w.err != nil {
			return old
		}
		var next expr.Expr
		next, _, w.err = mapChild(old)
		return next
	}
	children := func(old []expr.Expr) []expr.Expr {
		var args []expr.Expr
		for i, arg := range old {
			next, replaced, failure := mapChild(arg)
			if failure != nil {
				w.err = failure
				return old
			}
			if replaced {
				if args == nil {
					args = append([]expr.Expr(nil), old...)
				}
				args[i] = next
			}
		}
		if args != nil {
			return args
		}
		return old
	}
	ch := retagChildren{
		comparisonCollation: comparisonCollation,
		mapChild:            mapChild,
		child:               child,
		children:            children,
		leaf:                leaf,
		queryMapper:         queryMapper,
	}
	var rebound expr.Expr
	switch n := node.(type) {
	case plan.SQLRoutineExpr:
		return w.sqlRoutineExpr(ch, n, node)
	case plan.AssignmentValueExpr:
		return w.assignmentValueExpr(ch, n, node)
	case plan.UnnestExpr:
		return w.unnestExpr(ch, n, node)
	case plan.InsertUsernameExpr:
		return w.insertUsernameExpr(n, node)
	case plan.CitextComparisonExpr:
		return w.citextComparisonExpr(ch, n, node, collations)
	case plan.CitextPatternExpr:
		return w.citextPatternExpr(ch, n, node, collations)
	case plan.HstoreComparisonExpr:
		return w.hstoreComparisonExpr(ch, n, node)
	case plan.CubeComparisonExpr:
		n.Args = [2]expr.Expr{child(n.Args[0]), child(n.Args[1])}
		if w.err != nil {
			return node, false, w.err
		}
		if w.changed {
			rebound, w.err = n.Rebuild(w.info, n.Args[:])
		}
	case plan.GinEnumCompareExpr:
		n.Args = [2]expr.Expr{child(n.Args[0]), child(n.Args[1])}
		if w.err != nil {
			return node, false, w.err
		}
		if w.changed {
			rebound, w.err = n.Rebuild(w.info, n.Args[:])
		}
	case plan.PostgresFDWConnectionExpr:
		n.Args = children(n.Args)
		if w.err != nil {
			return nil, false, w.err
		}
		n.Info = w.info
		if view.State() != nil {
			_, w.err = currentPostgresFDWConnectionProcedure(n, view)
		} else {
			w.err = n.ValidateStoredProvider()
		}
		rebound = n
	case plan.InstalledBtreeGiSTExpr:
		for i, arg := range n.Args {
			if arg != nil {
				n.Args[i] = child(arg)
			}
		}
		n.Info = w.info
		if w.err == nil && view.State() != nil {
			w.err = ValidateInstalledBtreeGiST(n, view)
		}
		rebound = n
	case plan.InstalledWrapper, plan.InstalledTextExpr:
		return w.installedWrapper(ch, node)
	case plan.ViewQualificationExpr:
		mapped, replaced, failure := plan.MapLexicalChildren(n, nil, mapChild)
		if failure != nil {
			return nil, false, failure
		}
		w.changed = w.changed || replaced
		n = mapped.(plan.ViewQualificationExpr)
		n.Info = w.info
		rebound = n
	case plan.RowExpr:
		return w.rowExpr(ch, n, node)
	case plan.FieldExpr:
		return w.fieldExpr(ch, n, node)
	case plan.ArrayExpr:
		return w.arrayExpr(ch, n, node)
	case plan.SubscriptExpr:
		var replaced bool
		n, replaced, w.err = plan.MapSubscript(n, mapChild)
		if w.err != nil {
			return nil, false, w.err
		}
		w.changed = w.changed || replaced
		n.Info = w.info
		rebound = n
	case plan.SystemAttributeExpr:
		n.Info = w.info
		rebound = n
	case plan.SubqueryExpr:
		return w.subqueryExpr(ch, n, node)
	case plan.UpdateOutputExpr:
		n.Info = w.info
		rebound = n
	case plan.ParameterExpr:
		if !w.changed {
			return node, false, nil
		}
		n.Info = w.info
		rebound = n
	case plan.ColumnExpr:
		n.Virtual = child(n.Virtual)
		n.Info = w.info
		rebound = n
	case plan.ReturningColumnExpr:
		return w.returningColumnExpr(ch, n, node)
	case plan.ReturningWholeRowExpr:
		return w.returningWholeRowExpr(ch, n, node)
	case plan.MergeActionExpr:
		n.Info = w.info
		rebound = n
	case plan.GroupExpr:
		n.Info = w.info
		rebound = n
	case plan.AggregateExpr:
		n.Info = w.info
		rebound = n
	case plan.GroupingExpr:
		return w.groupingExpr(ch, n, node)
	case *plan.WindowExpr:
		if !w.changed {
			return node, false, nil
		}
		copy := *n
		copy.Info = w.info
		rebound = &copy
	case plan.CachedOrderExpr:
		n.Info = w.info
		rebound = n
	case plan.ExtensionPathsExpr:
		return w.extensionPathsExpr(ch, n, node)
	case plan.CaseExpr:
		return w.caseExpr(ch, n, node, collations)
	case plan.ConditionalExpr:
		return w.conditionalExpr(ch, n, node)
	case plan.EarthCheckExpr:
		return w.earthCheckExpr(ch, n, node)
	case plan.DomainValueExpr:
		if !w.changed {
			return node, false, nil
		}
		n.Info = w.info
		rebound = n
	case plan.LiteralExpr:
		return w.literalExpr(n, node, collations)
	case plan.CollationExpr:
		n.Child = child(n.Child)
		if !w.changed {
			return node, false, w.err
		}
		n.Info = w.info
		rebound = n
	case plan.CoercionExpr:
		return w.coercionExpr(ch, n, node)
	case plan.BitwiseExpr:
		return w.bitwiseExpr(ch, n, node)
	case plan.SelectedOperatorExpr:
		return w.selectedOperatorExpr(ch, n, node)
	case plan.ArithmeticExpr:
		return w.arithmeticExpr(ch, n, node)
	case plan.LikeExpr:
		return w.likeExpr(ch, n, node)
	case plan.RowComparisonExpr:
		return w.rowComparisonExpr(ch, n, node)
	case plan.ScalarArrayComparisonExpr:
		return w.scalarArrayComparisonExpr(ch, n, node)
	case plan.ComparisonExpr:
		return w.comparisonExpr(ch, n, node)
	case plan.NullTestExpr:
		n.Child = child(n.Child)
		if !w.changed {
			return node, false, w.err
		}
		n.Info = w.info
		rebound = n
	case plan.TruthTestExpr:
		n.Child = child(n.Child)
		if !w.changed {
			return node, false, w.err
		}
		n.Info = w.info
		rebound = n
	case plan.DistinctExpr:
		return w.distinctExpr(ch, n, node)
	case plan.LogicalExpr:
		n.Left, n.Right = child(n.Left), child(n.Right)
		if !w.changed {
			return node, false, w.err
		}
		n.Info = w.info
		rebound = n
	case functions.IsnValidation:
		mapped := children(n.Children())
		if w.err != nil {
			return nil, false, w.err
		}
		if w.changed {
			rebound, w.err = functions.NewIsnValidation(w.info, n.Operation, n.Name, n.Namespace, n.RoutineRef, mapped)
		}
	case functions.CastRoutine:
		return w.castRoutine(ch, n, node)
	case expr.Composite:
		return w.callNode(ch, n, node, collations)
	default:
		return nil, false, fmt.Errorf("stuntgres: unsupported stored default node")
	}
	return w.result(node, rebound)
}

// sqlRoutineExpr is the plan.SQLRoutineExpr case of mapExpressionWithProcedure.
func (w *retagWalker) sqlRoutineExpr(ch retagChildren, n plan.SQLRoutineExpr, node expr.Expr) (expr.Expr, bool, error) {
	var rebound expr.Expr
	n.Args = ch.children(n.Args)
	inputs := make([]sqltype.Usage, len(n.Signature.Inputs))
	for i, usage := range n.Signature.Inputs {
		inputs[i] = usage
		inputs[i].Type = w.retainedType(usage.Type)
		inputs[i].Collation = ch.comparisonCollation(usage.Collation)
		w.changed = w.changed || inputs[i] != usage
	}
	n.Signature.Inputs, n.Signature.Result = inputs, w.info.Usage
	n.InputCollation = ch.comparisonCollation(n.InputCollation)
	if w.err != nil {
		return nil, false, w.err
	}
	rebound, w.err = n.Rebuild(w.info, n.Args)
	if w.err == nil {
		call := rebound.(plan.SQLRoutineExpr)
		call.DefaultCaptures, w.err = retagRoutineDefaultCaptures(node.(plan.SQLRoutineExpr), call)
		w.changed = w.changed || call.DefaultCaptures != n.DefaultCaptures
		rebound = call
	}
	return w.result(node, rebound)
}

// assignmentValueExpr is the plan.AssignmentValueExpr case of mapExpressionWithProcedure.
func (w *retagWalker) assignmentValueExpr(
	ch retagChildren,
	n plan.AssignmentValueExpr,
	node expr.Expr,
) (expr.Expr, bool, error) {
	var rebound expr.Expr
	n.Base, n.Value = ch.child(n.Base), ch.child(n.Value)
	targets, failure := MapRuleAssignmentTargets([]*plan.ArrayAssignmentTarget{n.Target}, ch.mapChild, func(usage sqltype.Usage) (sqltype.Usage, error) {
		usage.Type = w.retainedType(usage.Type)
		usage.Collation = ch.comparisonCollation(usage.Collation)
		return usage, w.err
	})
	if failure != nil {
		return nil, false, failure
	}
	w.changed = w.changed || targets[0] != n.Target
	n.Target = targets[0]
	n.Info = w.info
	rebound = n
	return w.result(node, rebound)
}

// unnestExpr is the plan.UnnestExpr case of mapExpressionWithProcedure.
func (w *retagWalker) unnestExpr(ch retagChildren, n plan.UnnestExpr, node expr.Expr) (expr.Expr, bool, error) {
	var rebound expr.Expr
	n.Args = ch.children(n.Args)
	if w.err != nil {
		return node, false, w.err
	}
	n.Info = w.info
	if n.Procedure != nil {
		proc, ok := w.originalProcedure(n.Procedure)
		if w.err != nil {
			return nil, false, w.err
		}
		if !ok || extension.IntaggProviderOf(proc) != extension.StockIntagg {
			return nil, false, fmt.Errorf("stuntgres: missing remapped intagg enumerator")
		}
		w.changed = w.changed || n.Procedure != proc
		n.Procedure = proc
		if _, err := currentIntaggEnumerator(w.view, n); err != nil {
			return nil, false, err
		}
	}
	rebound = n
	return w.result(node, rebound)
}

// insertUsernameExpr is the plan.InsertUsernameExpr case of mapExpressionWithProcedure.
func (w *retagWalker) insertUsernameExpr(n plan.InsertUsernameExpr, node expr.Expr) (expr.Expr, bool, error) {
	var rebound expr.Expr
	n.Info = w.info
	if p, ok := w.info.RoutineReference.(*catalog.Procedure); ok && w.view.State() != nil {
		namespace, found := w.view.Namespace(p.Namespace())
		if !found {
			return nil, false, fmt.Errorf("stuntgres: missing remapped insert_username namespace")
		}
		w.changed = w.changed || n.Namespace != namespace.Name()
		n.Namespace = namespace.Name()
	}
	if err := n.ValidateStoredProvider(); err != nil {
		return nil, false, err
	}
	if w.view.State() != nil {
		if err := ValidateInsertUsername(n, w.view); err != nil {
			return nil, false, err
		}
	}
	rebound = n
	return w.result(node, rebound)
}

// citextComparisonExpr is the plan.CitextComparisonExpr case of mapExpressionWithProcedure.
func (w *retagWalker) citextComparisonExpr(
	ch retagChildren,
	n plan.CitextComparisonExpr,
	node expr.Expr,
	collations []typedef.CollationRemapper,
) (expr.Expr, bool, error) {
	var rebound expr.Expr
	n.Args = [2]expr.Expr{ch.child(n.Args[0]), ch.child(n.Args[1])}
	if w.err != nil {
		return node, false, w.err
	}
	if len(collations) != 0 && collations[0] != nil && n.Collation.ID != 0 {
		mapped, failure := collations[0](n.Collation)
		if failure != nil {
			return nil, false, failure
		}
		w.changed = w.changed || mapped != n.Collation
		n.Collation = mapped
	}
	if w.changed {
		rebound, w.err = n.Rebuild(w.info, n.Args[:])
	}
	return w.result(node, rebound)
}

// citextPatternExpr is the plan.CitextPatternExpr case of mapExpressionWithProcedure.
func (w *retagWalker) citextPatternExpr(
	ch retagChildren,
	n plan.CitextPatternExpr,
	node expr.Expr,
	collations []typedef.CollationRemapper,
) (expr.Expr, bool, error) {
	var rebound expr.Expr
	n.Args = [2]expr.Expr{ch.child(n.Args[0]), ch.child(n.Args[1])}
	if w.err != nil {
		return node, false, w.err
	}
	if len(collations) != 0 && collations[0] != nil && n.Collation.ID != 0 {
		mapped, failure := collations[0](n.Collation)
		if failure != nil {
			return nil, false, failure
		}
		w.changed = w.changed || mapped != n.Collation
		n.Collation = mapped
	}
	text := w.retainedType(n.Text.Type)
	w.changed = w.changed || text != n.Text.Type
	n.Text.Type = text
	if w.changed {
		rebound, w.err = n.Rebuild(w.info, n.Args[:])
	}
	return w.result(node, rebound)
}

// hstoreComparisonExpr is the plan.HstoreComparisonExpr case of mapExpressionWithProcedure.
func (w *retagWalker) hstoreComparisonExpr(
	ch retagChildren,
	n plan.HstoreComparisonExpr,
	node expr.Expr,
) (expr.Expr, bool, error) {
	var rebound expr.Expr
	source := n
	if captured, ok := n.RoutineReference.(*catalog.Procedure); ok && captured != nil {
		// Reference relocation precedes declaration/type remapping.
		source.Ref.Address = captured.Address()
	}
	if err := source.ValidateStoredProvider(); err != nil {
		return node, false, err
	}
	capture, _ := hstoreComparisonCaptureOf(n)
	result, ok := w.view.LookupType(capture.result)
	if !ok || w.info.Usage.Type != result {
		return node, false, fmt.Errorf("stuntgres: foreign hstore comparison result")
	}
	n.Args = ch.children(n.Args)
	if w.err != nil {
		return node, false, w.err
	}
	if w.changed {
		rebound, w.err = n.Rebuild(w.info, n.Args)
	}
	return w.result(node, rebound)
}

const (
	retagSyncRef uint8 = 1 << iota
	retagFromInfoRef
	retagPropagateProcErr
)

type installedRetagSpec struct {
	stock   func(*catalog.Procedure) bool
	missing string
	flags   uint8
}

func stockProvider[T comparable](of func(*catalog.Procedure) T, stock T) func(*catalog.Procedure) bool {
	return func(p *catalog.Procedure) bool { return of(p) == stock }
}

var installedRetagSpecs = map[reflect.Type]installedRetagSpec{
	reflect.TypeFor[plan.InstalledPgPrewarmExpr]():              {stock: stockProvider(extension.PgPrewarmProviderOf, extension.StockPgPrewarm), missing: "stuntgres: missing remapped pg_prewarm function", flags: retagSyncRef},
	reflect.TypeFor[plan.InstalledAutoprewarmExpr]():            {stock: stockProvider(extension.PgPrewarmProviderOf, extension.StockPgPrewarm), missing: "stuntgres: missing remapped autoprewarm function", flags: retagSyncRef},
	reflect.TypeFor[plan.InstalledPgFreespaceExpr]():            {stock: stockProvider(extension.PgFreespaceProviderOf, extension.StockPgFreespace), missing: "stuntgres: missing remapped pg_freespace function", flags: retagSyncRef},
	reflect.TypeFor[plan.InstalledPgBuffercacheEvictionExpr]():  {stock: stockProvider(extension.PgBuffercacheProviderOf, extension.StockPgBuffercache), missing: "stuntgres: missing remapped pg_buffercache eviction function", flags: retagSyncRef},
	reflect.TypeFor[plan.InstalledPgBuffercacheAggregateExpr](): {stock: stockProvider(extension.PgBuffercacheProviderOf, extension.StockPgBuffercache), missing: "stuntgres: missing remapped pg_buffercache aggregate function", flags: retagSyncRef},
	reflect.TypeFor[plan.InstalledPgvisibilityExpr]():           {stock: stockProvider(extension.PgvisibilityProviderOf, extension.StockPgvisibility), missing: "stuntgres: missing remapped pg_visibility function", flags: retagSyncRef},
	reflect.TypeFor[plan.InstalledPgsurgeryExpr]():              {stock: stockProvider(extension.PgsurgeryProviderOf, extension.StockPgsurgery), missing: "stuntgres: missing remapped pg_surgery function", flags: retagSyncRef},
	reflect.TypeFor[plan.InstalledDblinkGetResultExpr]():        {stock: stockProvider(extension.DblinkProviderOf, extension.StockDblink), missing: "stuntgres: missing remapped dblink_get_result function", flags: retagSyncRef},
	reflect.TypeFor[plan.InstalledDblinkFetchExpr]():            {stock: stockProvider(extension.DblinkProviderOf, extension.StockDblink), missing: "stuntgres: missing remapped dblink_fetch function", flags: retagSyncRef},
	reflect.TypeFor[plan.InstalledDblinkCursorExpr]():           {stock: stockProvider(extension.DblinkProviderOf, extension.StockDblink), missing: "stuntgres: missing remapped dblink function", flags: retagSyncRef},
	reflect.TypeFor[plan.InstalledDblinkAsyncExpr]():            {stock: stockProvider(extension.DblinkProviderOf, extension.StockDblink), missing: "stuntgres: missing remapped dblink function", flags: retagSyncRef},
	reflect.TypeFor[plan.InstalledDblinkQueryExpr]():            {stock: stockProvider(extension.DblinkProviderOf, extension.StockDblink), missing: "stuntgres: missing remapped dblink query function", flags: retagSyncRef},
	reflect.TypeFor[plan.InstalledDblinkConnectionExpr]():       {stock: stockProvider(extension.DblinkProviderOf, extension.StockDblink), missing: "stuntgres: missing remapped dblink function", flags: retagSyncRef},
	reflect.TypeFor[plan.InstalledDblinkBuildSQLDeleteExpr]():   {stock: stockProvider(extension.DblinkProviderOf, extension.StockDblink), missing: "stuntgres: missing remapped dblink function", flags: retagSyncRef},
	reflect.TypeFor[plan.InstalledDblinkBuildSQLInsertExpr]():   {stock: stockProvider(extension.DblinkProviderOf, extension.StockDblink), missing: "stuntgres: missing remapped dblink function", flags: retagSyncRef},
	reflect.TypeFor[plan.InstalledDblinkBuildSQLUpdateExpr]():   {stock: stockProvider(extension.DblinkProviderOf, extension.StockDblink), missing: "stuntgres: missing remapped dblink function", flags: retagSyncRef},
	reflect.TypeFor[plan.InstalledPgstattupleExpr]():            {stock: stockProvider(extension.PgstattupleProviderOf, extension.StockPgstattuple), missing: "stuntgres: missing remapped pgstattuple function", flags: retagSyncRef},
	reflect.TypeFor[plan.InstalledPgstattupleStatsExpr]():       {stock: stockProvider(extension.PgstattupleProviderOf, extension.StockPgstattuple), missing: "stuntgres: missing remapped pgstatindex function", flags: retagSyncRef},
	reflect.TypeFor[plan.InstalledPageinspectExpr]():            {stock: stockProvider(extension.PageinspectProviderOf, extension.StockPageinspect), missing: "stuntgres: missing remapped pageinspect function", flags: retagSyncRef},
	reflect.TypeFor[plan.InstalledAmcheckExpr]():                {stock: stockProvider(extension.AmcheckProviderOf, extension.StockAmcheck), missing: "stuntgres: missing remapped amcheck function", flags: retagSyncRef},
	reflect.TypeFor[plan.InstalledCubeExpr]():                   {stock: stockProvider(extension.CubeProviderOf, extension.StockCube), missing: "stuntgres: missing remapped cube function", flags: retagPropagateProcErr},
	reflect.TypeFor[plan.InstalledEarthPointExpr]():             {stock: stockProvider(extension.EarthdistanceProviderOf, extension.StockEarthdistance), missing: "stuntgres: missing remapped earth point function", flags: retagPropagateProcErr},
	reflect.TypeFor[plan.InstalledCubeSpatialExpr]():            {stock: stockProvider(extension.CubeProviderOf, extension.StockCube), missing: "stuntgres: missing remapped cube spatial function", flags: retagPropagateProcErr},
	reflect.TypeFor[plan.InstalledSegIntervalExpr]():            {stock: stockProvider(extension.SegProviderOf, extension.StockSeg), missing: "stuntgres: missing remapped seg interval function", flags: retagPropagateProcErr},
	reflect.TypeFor[plan.InstalledEarthExpr]():                  {stock: stockProvider(extension.EarthdistanceProviderOf, extension.StockEarthdistance), missing: "missing remapped earth function"},
	reflect.TypeFor[plan.InstalledSoundexExpr]():                {stock: stockProvider(extension.FuzzystrmatchProviderOf, extension.StockFuzzystrmatch), missing: "stuntgres: missing remapped Soundex function"},
	reflect.TypeFor[plan.InstalledMetaphoneExpr]():              {stock: stockProvider(extension.FuzzystrmatchProviderOf, extension.StockFuzzystrmatch), missing: "stuntgres: missing remapped Metaphone function"},
	reflect.TypeFor[plan.InstalledLevenshteinExpr]():            {stock: stockProvider(extension.FuzzystrmatchProviderOf, extension.StockFuzzystrmatch), missing: "stuntgres: missing remapped Levenshtein function"},
	reflect.TypeFor[plan.InstalledXML2Expr]():                   {stock: stockProvider(extension.XML2ProviderOf, extension.StockXML2), missing: "stuntgres: missing remapped xml2 function"},
	reflect.TypeFor[plan.InstalledSSLInfoExpr]():                {stock: stockProvider(extension.SSLInfoProviderOf, extension.StockSSLInfo), missing: "stuntgres: missing remapped sslinfo function"},
	reflect.TypeFor[plan.InstalledUUIDOsspExpr]():               {stock: stockProvider(extension.UUIDOsspProviderOf, extension.StockUUIDOssp), missing: "stuntgres: missing remapped uuid-ossp function"},
	reflect.TypeFor[plan.InstalledCryptoExpr]():                 {stock: stockProvider(extension.PgcryptoProviderOf, extension.StockPgcrypto), missing: "stuntgres: missing remapped crypto function"},
	reflect.TypeFor[plan.InstalledAutoincExpr]():                {missing: "stuntgres: missing remapped autoinc declaration", flags: retagFromInfoRef},
	reflect.TypeFor[plan.InstalledPgStatStatementsResetExpr]():  {missing: "stuntgres: missing remapped statement statistics reset function", flags: retagFromInfoRef},
	reflect.TypeFor[plan.InstalledDblinkNotifyExpr]():           {missing: "stuntgres: missing remapped dblink_get_notify function", flags: retagFromInfoRef},
	reflect.TypeFor[plan.InstalledTextExpr]():                   {missing: "stuntgres: missing remapped installed function"},
	reflect.TypeFor[plan.InstalledConnectbyExpr]():              {missing: "stuntgres: missing remapped connectby function"},
	reflect.TypeFor[plan.InstalledTablefuncNormalExpr]():        {missing: "stuntgres: missing remapped normal_rand function"},
	reflect.TypeFor[plan.InstalledPgrowlocksExpr]():             {missing: "stuntgres: missing remapped pgrowlocks function"},
	reflect.TypeFor[plan.InstalledDblinkGetPkeyExpr]():          {missing: "stuntgres: missing remapped dblink_get_pkey function"},
	reflect.TypeFor[plan.InstalledPgStatStatementsExpr]():       {missing: "stuntgres: missing remapped statement statistics function"},
	reflect.TypeFor[plan.InstalledPgpArmorHeadersExpr]():        {missing: "stuntgres: missing remapped pgp_armor_headers function"},
	reflect.TypeFor[plan.InstalledTablefuncCrosstabExpr]():      {missing: "stuntgres: missing remapped crosstab function"},
	reflect.TypeFor[plan.InstalledXML2XPathTableExpr]():         {missing: "missing remapped xpath_table function"},
	reflect.TypeFor[plan.InstalledPgBuffercacheExpr]():          {missing: "stuntgres: missing remapped pg_buffercache function"},
	reflect.TypeFor[plan.InstalledVerifyHeapamExpr]():           {missing: "stuntgres: missing remapped verify_heapam function"},
}

func (w *retagWalker) installedWrapper(ch retagChildren, node expr.Expr) (expr.Expr, bool, error) {
	spec, ok := installedRetagSpecs[reflect.TypeOf(node)]
	if !ok {
		return nil, false, errors.New("stuntgres: unsupported installed expression")
	}
	switch n := node.(type) {
	case plan.InstalledAutoprewarmExpr:
		if n.Procedure == nil || n.RoutineReference != n.Procedure {
			return nil, false, errors.New("stuntgres: invalid installed autoprewarm carrier")
		}
	case plan.InstalledTextExpr:
		if !n.ValidTypes() {
			return nil, false, errors.New("stuntgres: invalid installed function type capture")
		}
	case plan.InstalledPgStatStatementsResetExpr:
		if n.Procedure == nil || n.RoutineReference != n.Procedure {
			return nil, false, errors.New("stuntgres: invalid statement statistics reset expression")
		}
	case plan.InstalledDblinkNotifyExpr:
		if n.Procedure == nil || n.RoutineReference != n.Procedure {
			return nil, false, errors.New("stuntgres: invalid dblink_get_notify expression")
		}
	}
	kids, _ := plan.InstalledChildren(node)
	mapped := ch.children(kids)
	if w.err != nil {
		return node, false, w.err
	}
	capture, _ := plan.InstalledCapture(node)
	var proc *catalog.Procedure
	if spec.flags&retagFromInfoRef != 0 {
		proc, ok = w.info.RoutineReference.(*catalog.Procedure)
		ok = ok && proc != nil
	} else {
		proc, ok = w.originalProcedure(capture.Procedure)
		if spec.flags&retagPropagateProcErr != 0 && w.err != nil {
			return nil, false, w.err
		}
		ok = ok && (spec.stock == nil || spec.stock(proc))
	}
	if !ok {
		return nil, false, errors.New(spec.missing)
	}
	w.changed = w.changed || capture.Procedure != proc
	if spec.flags&retagSyncRef != 0 {
		w.info.RoutineReference = proc
	}
	rebound, err := w.applyInstalledRetag(node, proc, mapped)
	if err != nil {
		return nil, false, err
	}
	w.err = validateInstalledRetag(rebound, w.view)
	return w.result(node, rebound)
}

func (w *retagWalker) applyInstalledRetag(node expr.Expr, proc *catalog.Procedure, args []expr.Expr) (rebound expr.Expr, err error) {
	switch n := node.(type) {
	case plan.InstalledEarthExpr:
		earth := n.Plan.Earth()
		if earth != nil {
			earth = w.retainedType(earth)
		}
		w.changed = w.changed || earth != n.Plan.Earth()
		n.EarthCoordinate, err = functions.NewEarthCoordinate(w.info, n.Plan.Operation(), earth, args)
		n.Procedure = proc
		return n, err
	case plan.InstalledCubeExpr:
		cubeType := w.retainedType(n.CubeType)
		w.changed = w.changed || n.CubeType != cubeType
		n.Args, n.Procedure, n.CubeType, n.Info = args, proc, cubeType, w.info
		return n, nil
	case plan.InstalledXML2Expr:
		n.Args, n.Procedure, n.Info = args, proc, w.info
		if n.Kernel != nil {
			kernel, ok := w.originalProcedure(n.Kernel)
			if !ok || extension.XML2ProviderOf(kernel) != extension.StockXML2 {
				return nil, errors.New("stuntgres: missing remapped xml2 kernel")
			}
			w.changed = w.changed || n.Kernel != kernel
			n.Kernel = kernel
		}
		return n, nil
	case plan.InstalledTextExpr:
		if n.Dictionary != nil {
			n.Dictionary, n.Arg = args[0], args[1]
		} else {
			n.Arg = args[0]
		}
		n.Procedure, n.Info = proc, w.info
		return n.CaptureTypes(w.view), nil
	case plan.InstalledSoundexExpr:
		n.Soundex, err = n.Reconstruct(w.info, args)
		n.Procedure = proc
		return n, err
	case plan.InstalledMetaphoneExpr:
		n.Metaphone, err = n.Reconstruct(w.info, args)
		n.Procedure = proc
		return n, err
	case plan.InstalledLevenshteinExpr:
		n.Levenshtein, err = n.Reconstruct(w.info, args)
		n.Procedure = proc
		return n, err
	case plan.InstalledUUIDOsspExpr:
		n.UUIDGeneration, err = n.Reconstruct(w.info, args, nil)
		n.Procedure = proc
		return n, err
	case plan.InstalledCryptoExpr:
		n.Pgcrypto, err = n.Reconstruct(w.info, args)
		n.Procedure = proc
		return n, err
	case plan.InstalledEarthPointExpr:
		n.EarthPoint, err = functions.NewEarthPoint(w.info, [2]expr.Expr{args[0], args[1]})
		n.Procedure = proc
		return n, err
	case plan.InstalledCubeSpatialExpr:
		n.CubeSpatial, err = functions.NewCubeSpatial(w.info, n.Plan.Operation(), [2]expr.Expr{args[0], args[1]})
		n.Procedure = proc
		return n, err
	case plan.InstalledSegIntervalExpr:
		n.SegInterval, err = functions.NewSegInterval(w.info, n.Plan.Operation(), [2]expr.Expr{args[0], args[1]})
		n.Procedure = proc
		return n, err
	case plan.InstalledPgPrewarmExpr:
		n.Args, n.Procedure, n.Info = args, proc, w.info
		return n, nil
	case plan.InstalledAutoprewarmExpr:
		n.Procedure = proc
		n.Autoprewarm, err = n.Autoprewarm.RetagInfo(w.info)
		return n, err
	case plan.InstalledPgFreespaceExpr:
		n.Args, n.Procedure, n.Info = args, proc, w.info
		return n, nil
	case plan.InstalledPgBuffercacheEvictionExpr:
		n.Args, n.Procedure, n.Info = args, proc, w.info
		return n, nil
	case plan.InstalledPgvisibilityExpr:
		n.Args, n.Procedure, n.Info = args, proc, w.info
		return n, nil
	case plan.InstalledPgsurgeryExpr:
		n.Args, n.Procedure, n.Info = args, proc, w.info
		return n, nil
	case plan.InstalledPgstattupleExpr:
		n.Args, n.Procedure, n.Info = args, proc, w.info
		return n, nil
	case plan.InstalledPgstattupleStatsExpr:
		n.Args, n.Procedure, n.Info = args, proc, w.info
		return n, nil
	case plan.InstalledPageinspectExpr:
		n.Args, n.Procedure, n.Info = args, proc, w.info
		return n, nil
	case plan.InstalledAmcheckExpr:
		n.Args, n.Procedure, n.Info = args, proc, w.info
		return n, nil
	case plan.InstalledConnectbyExpr:
		n.Args, n.Procedure, n.Info = args, proc, w.info
		return n, nil
	case plan.InstalledTablefuncCrosstabExpr:
		n.Args, n.Procedure, n.Info = args, proc, w.info
		return n, nil
	case plan.InstalledXML2XPathTableExpr:
		n.Args, n.Procedure, n.Info = args, proc, w.info
		return n, nil
	case plan.InstalledDblinkGetResultExpr:
		copy(n.Args[:], args)
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledDblinkFetchExpr:
		copy(n.Args[:], args)
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledDblinkCursorExpr:
		copy(n.Args[:], args)
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledDblinkAsyncExpr:
		copy(n.Args[:], args)
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledDblinkQueryExpr:
		copy(n.Args[:], args)
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledDblinkConnectionExpr:
		copy(n.Args[:], args)
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledDblinkBuildSQLDeleteExpr:
		copy(n.Args[:], args)
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledDblinkBuildSQLInsertExpr:
		copy(n.Args[:], args)
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledDblinkBuildSQLUpdateExpr:
		copy(n.Args[:], args)
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledTablefuncNormalExpr:
		copy(n.Args[:], args)
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledPgStatStatementsResetExpr:
		copy(n.Args[:], args)
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledVerifyHeapamExpr:
		copy(n.Args[:], args)
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledPgrowlocksExpr:
		n.Arg, n.Procedure, n.Info = args[0], proc, w.info
		return n, nil
	case plan.InstalledDblinkGetPkeyExpr:
		n.Arg, n.Procedure, n.Info = args[0], proc, w.info
		return n, nil
	case plan.InstalledDblinkNotifyExpr:
		if len(args) == 1 {
			n.Arg = args[0]
		}
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledPgpArmorHeadersExpr:
		n.Arg, n.Procedure, n.Info = args[0], proc, w.info
		return n, nil
	case plan.InstalledSSLInfoExpr:
		if len(args) == 1 {
			n.Arg = args[0]
		}
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledPgStatStatementsExpr:
		if len(args) == 1 {
			n.ShowText = args[0]
		}
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledPgBuffercacheAggregateExpr:
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledAutoincExpr:
		n.Procedure, n.Info = proc, w.info
		return n, nil
	case plan.InstalledPgBuffercacheExpr:
		n.Procedure, n.Info = proc, w.info
		return n, nil
	default:
		return nil, errors.New("stuntgres: unsupported installed expression")
	}
}

func validateInstalledRetag(node expr.Expr, view catalog.Read) error {
	switch n := node.(type) {
	case plan.InstalledAutoincExpr:
		if view.State() != nil {
			return ValidateInstalledAutoinc(n, view)
		}
		return n.ValidateStoredProvider()
	case plan.InstalledXML2Expr:
		return ValidateInstalledXML2(n, view)
	case plan.InstalledTextExpr:
		if ValidateInstalledText(n, view) != nil {
			return errors.New("stuntgres: invalid remapped installed function")
		}
		return nil
	}
	return installedFormOf(node).validate(node, view)
}

// The mutation frame uses current dense slots. Keep a surviving member's
// original recipe by stable attribute and let the binding move its slot.
// Only a newly synthesized member is already in the destination layout.
func (w *retagWalker) mutationRowMembers(
	ch retagChildren, source plan.WholeRowSource, old *sqltype.Descriptor,
	fields []expr.Expr, names []string, wrap func(plan.ColumnExpr) expr.Expr,
) ([]expr.Expr, []string, bool) {
	current := w.info.Usage.Type.BaseType()
	if old == current || !old.IsComposite() || !current.IsComposite() {
		return fields, names, false
	}
	if old.CompositeLen() == current.CompositeLen() {
		same := true
		for i := range old.CompositeLen() {
			if old.CompositeMember(i).Attribute != current.CompositeMember(i).Attribute {
				same = false
				break
			}
		}
		if same {
			return fields, names, false
		}
	}
	relation, ok := w.view.Relation(source.Target.Address)
	if !ok || source.Target.Domain() != w.view.Domain() || source.Target.Epoch != w.view.Epoch() ||
		source.Target.Address != relation.Address() || relation.RowType != current.ID() ||
		old.ID() != current.ID() || len(relation.Columns) != current.CompositeLen() ||
		len(fields) != old.CompositeLen() || names != nil && len(names) != len(fields) {
		w.err = fmt.Errorf("stuntgres: invalid retained mutation row shape")
		return nil, nil, false
	}
	next := make([]expr.Expr, current.CompositeLen())
	var labels []string
	if names != nil {
		labels = make([]string, len(next))
	}
	for i := range next {
		member := current.CompositeMember(i)
		if slot, ok := old.CompositeAttributeIndex(member.Attribute); ok {
			next[i] = ch.child(fields[slot])
			if labels != nil {
				labels[i] = names[slot]
			}
			if w.err != nil {
				return nil, nil, false
			}
			continue
		}
		if relation.Attributes[i] != member.Attribute || relation.Columns[i].Usage != member.Usage {
			w.err = fmt.Errorf("stuntgres: incompatible retained mutation row attribute")
			return nil, nil, false
		}
		origin := source.Target
		origin.Address.SubID = member.Attribute
		column := plan.ColumnExpr{
			Info:   expr.Info{Usage: member.Usage, Pos: w.info.Pos, Property: expr.Properties{RowDependent: true}},
			Origin: origin, Scope: 1, Frame: source.Frame, Slot: i, WholeRowExtra: true,
		}.WithGeneration(relation, i, 0)
		next[i] = wrap(column)
		if labels != nil {
			labels[i] = member.Name
		}
	}
	return next, labels, true
}

// rowExpr is the plan.RowExpr case of mapExpressionWithProcedure.
func (w *retagWalker) rowExpr(ch retagChildren, n plan.RowExpr, node expr.Expr) (expr.Expr, bool, error) {
	var rebound expr.Expr
	target := n.WholeSource.Target != (ids.ObjectRef{})
	if target {
		var layout bool
		n.Fields, n.WholeNames, layout = w.mutationRowMembers(ch, n.WholeSource, n.Usage.Type.BaseType(), n.Fields, n.WholeNames,
			func(column plan.ColumnExpr) expr.Expr {
				if n.ReturningOld || n.ReturningNull {
					return plan.ReturningColumnExpr{ColumnExpr: column, Old: n.ReturningOld, Absent: n.ReturningNull}
				}
				return column
			})
		if w.err != nil {
			return nil, false, w.err
		}
		if layout {
			w.changed = true
			n.Info = w.info
			return w.result(node, n)
		}
	}
	var replaced bool
	n, replaced, w.err = plan.MapRowAnalysis(n, ch.mapChild)
	w.changed = w.changed || replaced
	if w.err == nil && !target {
		var projected bool
		n, projected, w.err = n.RetagFieldProjection(w.info.Usage.Type.BaseType())
		w.changed = w.changed || projected
	}
	n.Info = w.info
	rebound = n
	return w.result(node, rebound)
}

// fieldExpr is the plan.FieldExpr case of mapExpressionWithProcedure.
func (w *retagWalker) fieldExpr(ch retagChildren, n plan.FieldExpr, node expr.Expr) (expr.Expr, bool, error) {
	var rebound expr.Expr
	n.Base = ch.child(n.Base)
	if w.err != nil {
		return nil, false, w.err
	}
	index, ok := n.Base.ResultUsage().Type.BaseType().CompositeAttributeIndex(n.Attribute)
	if !ok {
		return nil, false, fmt.Errorf("stuntgres: retired remapped field")
	}
	if row, constructor := n.Base.(plan.RowExpr); constructor {
		index = row.FieldSourceIndex(index)
		if index < 0 {
			return nil, false, fmt.Errorf("stuntgres: missing retained row field")
		}
	}
	w.changed = w.changed || index != n.Index
	n.Index = index
	n.Info = w.info
	rebound = n
	return w.result(node, rebound)
}

// arrayExpr is the plan.ArrayExpr case of mapExpressionWithProcedure.
func (w *retagWalker) arrayExpr(ch retagChildren, n plan.ArrayExpr, node expr.Expr) (expr.Expr, bool, error) {
	var rebound expr.Expr
	var elements []expr.Expr
	for i, old := range n.Elements {
		next, replaced, failure := ch.mapChild(old)
		if failure != nil {
			return nil, false, failure
		}
		if replaced {
			w.changed = true
			if elements == nil {
				elements = append([]expr.Expr(nil), n.Elements...)
			}
			elements[i] = next
		}
	}
	if !w.changed {
		return node, false, w.err
	}
	if elements != nil {
		n.Elements = elements
	}
	n.Info = w.info
	rebound = n
	return w.result(node, rebound)
}

// subqueryExpr is the plan.SubqueryExpr case of mapExpressionWithProcedure.
func (w *retagWalker) subqueryExpr(ch retagChildren, n plan.SubqueryExpr, node expr.Expr) (expr.Expr, bool, error) {
	var rebound expr.Expr
	if ch.queryMapper != nil {
		root, failure := ch.queryMapper(n.QueryPlan.Root)
		if failure != nil {
			return nil, false, failure
		}
		release := n.QueryPlan.ReleaseTree
		if w.mapper != nil {
			release, failure = w.mapper.remapRelease(release)
			if failure != nil {
				return nil, false, failure
			}
		}
		if root != n.QueryPlan.Root || release != n.QueryPlan.ReleaseTree {
			copy := *n.QueryPlan
			copy.Root, copy.ReleaseTree = root, release
			n.QueryPlan = &copy
			w.changed = true
			if ch.leaf != nil {
				// The visit is synchronous: collect into a local so that the
				// escaping callback does not capture the node's info.
				property := w.info.Property
				plan.VisitCTEQuery(root, func(plan.Node) {}, func(expr expr.Expr) {
					properties := expr.Properties()
					property.Volatility = max(property.Volatility, properties.Volatility)
					property.ParameterDependent = property.ParameterDependent || properties.ParameterDependent
					property.DomainDependent = property.DomainDependent || properties.DomainDependent
					property.RuntimeDomainConversion = property.RuntimeDomainConversion || properties.RuntimeDomainConversion
				}, true)
				w.info.Property = property
			}
		}
	}
	var comparisons []plan.ComparisonExpr
	for i, old := range n.Comparisons {
		next := ch.child(old)
		if w.err != nil {
			return nil, false, w.err
		}
		if w.changed && comparisons == nil {
			comparisons = append([]plan.ComparisonExpr(nil), n.Comparisons...)
		}
		if comparisons != nil {
			comparisons[i] = next.(plan.ComparisonExpr)
		}
	}
	var expansionChanged bool
	n.LeftExpansions, expansionChanged, w.err = plan.MapRowComparisonExpansions(n.LeftExpansions, ch.mapChild)
	if w.err != nil {
		return nil, false, w.err
	}
	w.changed = w.changed || expansionChanged
	if n.LeftConstructor != nil {
		n.LeftConstructor = ch.child(n.LeftConstructor)
		if w.err != nil {
			return nil, false, w.err
		}
	}
	if n.JSONArray != nil {
		copy := *n.JSONArray
		copy.Input = ch.child(copy.Input)
		if w.err != nil {
			return nil, false, w.err
		}
		copy.Plan, w.err = sqltype.BindJSONArrayAggregate(copy.Input.ResultUsage(), w.info.Usage, true)
		if w.err != nil {
			return nil, false, w.err
		}
		n.JSONArray = &copy
	}
	if n.Array != nil {
		rebuilt, failure := n.RebindArrayProvider(w.info.Usage)
		if failure != nil {
			return nil, false, failure
		}
		if rebuilt.Array.Plan.ArgumentType() != n.Array.Plan.ArgumentType() || rebuilt.Array.Plan.ResultUsage() != n.Array.Plan.ResultUsage() {
			w.changed = true
			n = rebuilt
		}
	}
	if !w.changed {
		return node, false, nil
	}
	if comparisons != nil {
		n.Comparisons = comparisons
	}
	if len(n.Ordering) != 0 {
		n.Ordering = make([]sqltype.Comparison, len(n.Comparisons))
		for i, c := range n.Comparisons {
			ref, conflict := c.Predicate.InputCollation()
			n.Ordering[i], w.err = sqltype.BindComparison(c.Left.ResultUsage().Type, c.Right.ResultUsage().Type, ref, conflict)
			if w.err != nil {
				return nil, false, w.err
			}
		}
	}
	if len(n.Membership) != 0 {
		old := n.Membership
		n.Membership = make([]plan.Grouping, len(n.Comparisons))
		mapper := ViewQueryRemapper{Context: w.context(), Catalog: w.view, Type: w.retainedType, Ref: func(ref ids.ObjectRef) ids.ObjectRef { return ref }, Procedure: w.procedure}
		for i, pair := range n.Comparisons {
			n.Membership[i] = old[i]
			n.Membership[i].Source.Usage = pair.Left.ResultUsage()
			if old[i].Procedure != nil {
				n.Membership[i].Procedure, w.err = w.procedure(old[i].Procedure)
				if w.err != nil {
					return nil, false, w.err
				}
			}
			if w.recipe != nil {
				n.Membership[i].RoutineRecipe = w.recipe
			}
			kernel, failure := pair.Predicate.EqualityGrouping()
			if failure != nil {
				return nil, false, failure
			}
			n.Membership[i].Grouping, w.err = mapper.remapSelectedGroupingKernel(kernel, old[i].Grouping)
			if w.err != nil {
				return nil, false, w.err
			}
		}
	}
	n.Info = w.info
	rebound = n
	return w.result(node, rebound)
}

// returningColumnExpr is the plan.ReturningColumnExpr case of mapExpressionWithProcedure.
func (w *retagWalker) returningColumnExpr(
	ch retagChildren,
	n plan.ReturningColumnExpr,
	node expr.Expr,
) (expr.Expr, bool, error) {
	var rebound expr.Expr
	if n.Value != nil {
		n.Value = ch.child(n.Value)
		n.Info = w.info
		rebound = n
		return w.result(node, rebound)
	}
	next := ch.child(n.ColumnExpr)
	column, ok := next.(plan.ColumnExpr)
	if !ok {
		return nil, false, fmt.Errorf("stuntgres: invalid RETURNING column remap")
	}
	n.ColumnExpr = column
	rebound = n
	return w.result(node, rebound)
}

// returningWholeRowExpr is the plan.ReturningWholeRowExpr case of mapExpressionWithProcedure.
func (w *retagWalker) returningWholeRowExpr(
	ch retagChildren,
	n plan.ReturningWholeRowExpr,
	node expr.Expr,
) (expr.Expr, bool, error) {
	var rebound expr.Expr
	if n.WholeSource.Target != (ids.ObjectRef{}) {
		var layout bool
		n.Members, _, layout = w.mutationRowMembers(ch, n.WholeSource, n.Usage.Type.BaseType(), n.Members, nil,
			func(column plan.ColumnExpr) expr.Expr {
				if n.Merge && n.Side == plan.MergeDefaultSide {
					return column
				}
				return plan.ReturningColumnExpr{ColumnExpr: column, Old: n.Old, Merge: n.Merge, Side: n.Side}
			})
		if w.err != nil {
			return nil, false, w.err
		}
		if layout {
			w.changed = true
			n.Info = w.info
			return w.result(node, n)
		}
	}
	var members []expr.Expr
	for i, member := range n.Members {
		next := ch.child(member)
		if w.changed && members == nil {
			members = append([]expr.Expr(nil), n.Members...)
		}
		if members != nil {
			members[i] = next
		}
	}
	if members != nil {
		n.Members = members
	}
	n.Info = w.info
	rebound = n
	return w.result(node, rebound)
}

// groupingExpr is the plan.GroupingExpr case of mapExpressionWithProcedure.
func (w *retagWalker) groupingExpr(ch retagChildren, n plan.GroupingExpr, node expr.Expr) (expr.Expr, bool, error) {
	var rebound expr.Expr
	var args []expr.Expr
	for i, arg := range n.Args {
		next, replaced, failure := ch.mapChild(arg)
		if failure != nil {
			return nil, false, failure
		}
		if replaced {
			w.changed = true
			if args == nil {
				args = append([]expr.Expr(nil), n.Args...)
			}
			args[i] = next
		}
	}
	if args != nil {
		n.Args = args
	}
	n.Info = w.info
	rebound = n
	return w.result(node, rebound)
}

// extensionPathsExpr is the plan.ExtensionPathsExpr case of mapExpressionWithProcedure.
func (w *retagWalker) extensionPathsExpr(
	ch retagChildren,
	n plan.ExtensionPathsExpr,
	node expr.Expr,
) (expr.Expr, bool, error) {
	var rebound expr.Expr
	n.Arg = ch.child(n.Arg)
	if w.err != nil {
		return node, false, w.err
	}
	if !w.changed {
		return node, false, nil
	}
	n.Info = w.info
	if err := n.Validate(); err != nil {
		return node, false, err
	}
	rebound = n
	return w.result(node, rebound)
}

// caseExpr is the plan.CaseExpr case of mapExpressionWithProcedure.
func (w *retagWalker) caseExpr(
	ch retagChildren,
	n plan.CaseExpr,
	node expr.Expr,
	collations []typedef.CollationRemapper,
) (expr.Expr, bool, error) {
	var rebound expr.Expr
	n.Test, n.Otherwise = ch.child(n.Test), ch.child(n.Otherwise)
	var arms []plan.CaseBranch
	for i, old := range n.Arms {
		arm := old
		arm.Test = ch.child(arm.Test)
		arm.Condition, arm.Result = ch.child(arm.Condition), ch.child(arm.Result)
		if arm.Routine != nil && w.view.State() != nil {
			current, ok := w.originalProcedure(arm.Routine)
			if w.err != nil {
				return nil, false, w.err
			}
			if !ok {
				return nil, false, fmt.Errorf("stuntgres: missing remapped CASE equality declaration")
			}
			if old.TestUsage.Type.IsISN() || old.Condition.ResultUsage().Type.IsISN() {
				if failure := remapIsnRoutine(
					w.view,
					w.reader,
					old.Routine,
					current,
					isnCapture{ref: old.RoutineRef, left: old.TestUsage.Type, right: old.Condition.ResultUsage().Type, op: "=", result: sqltype.Bool},
					w.retainedType,
				); failure != nil {
					return nil, false, failure
				}
			} else if old.TestUsage.Type.IsLtree() || old.Condition.ResultUsage().Type.IsLtree() {
				if failure := remapLtreeComparisonRoutine(
					w.view,
					w.reader,
					old.Routine,
					current,
					ltreeComparisonCapture{ref: old.RoutineRef, left: old.TestUsage.Type, right: old.Condition.ResultUsage().Type, name: "ltree_eq", result: sqltype.Bool},
					w.retainedType,
				); failure != nil {
					return nil, false, failure
				}
			} else if old.TestUsage.Type.IsHstore() || old.Condition.ResultUsage().Type.IsHstore() {
				if failure := remapHstoreComparisonRoutine(
					w.view,
					w.reader,
					old.Routine,
					current,
					hstoreComparisonCapture{ref: old.RoutineRef, left: old.TestUsage.Type, right: old.Condition.ResultUsage().Type, name: "hstore_eq", result: sqltype.Bool},
					w.retainedType,
				); failure != nil {
					return nil, false, failure
				}
			} else if old.TestUsage.Type.IsCube() || old.Condition.ResultUsage().Type.IsCube() || old.RoutineRef != (ids.ObjectRef{}) {
				if failure := remapCubeComparisonRoutine(
					w.view,
					w.reader,
					old.Routine,
					current,
					cubeComparisonCapture{ref: old.RoutineRef, left: old.TestUsage.Type, right: old.Condition.ResultUsage().Type, name: "cube_eq", result: sqltype.Bool},
					w.retainedType,
				); failure != nil {
					return nil, false, failure
				}
			}
			w.changed = w.changed || arm.Routine != current
			arm.Routine = current
		}
		ref, conflict := arm.Equality.InputCollation()
		ref = ch.comparisonCollation(ref)
		if n.Test != nil && w.err == nil {
			arm.TestUsage.Type = w.retainedType(arm.TestUsage.Type)
			if len(collations) != 0 && collations[0] != nil {
				arm.TestUsage.Collation, w.err = collations[0](arm.TestUsage.Collation)
				if w.err != nil {
					return nil, false, w.err
				}
			}
			arm.Equality, w.err = sqltype.BindComparison(arm.TestUsage.Type, arm.Condition.ResultUsage().Type, ref, conflict)
		}
		if w.changed && arms == nil {
			arms = append([]plan.CaseBranch(nil), n.Arms...)
		}
		if arms != nil {
			arms[i] = arm
		}
	}
	if !w.changed {
		return node, false, w.err
	}
	if arms != nil {
		n.Arms = arms
	}
	n.Info = w.info
	if err := n.ValidateStoredProvider(); err != nil {
		return nil, false, err
	}
	rebound = n
	return w.result(node, rebound)
}

// conditionalExpr is the plan.ConditionalExpr case of mapExpressionWithProcedure.
func (w *retagWalker) conditionalExpr(
	ch retagChildren,
	n plan.ConditionalExpr,
	node expr.Expr,
) (expr.Expr, bool, error) {
	var rebound expr.Expr
	ref, conflict := n.Comparison.InputCollation()
	ref = ch.comparisonCollation(ref)
	var args []expr.Expr
	for i, old := range n.Args {
		next := ch.child(old)
		if w.changed && args == nil {
			args = append([]expr.Expr(nil), n.Args...)
		}
		if args != nil {
			args[i] = next
		}
	}
	if !w.changed {
		return node, false, w.err
	}
	if args != nil {
		n.Args = args
	}
	if w.err == nil && n.Kind != parser.Coalesce {
		left, right := w.typ, w.typ
		if n.Kind == parser.NullIf {
			left, right = n.Args[0].ResultUsage().Type, n.Args[1].ResultUsage().Type
		}
		if n.Kind == parser.Greatest || n.Kind == parser.Least {
			n.Comparison, n.MissingOrdering, w.err = analyze.BindExtremaComparison(w.info.Usage, conflict)
		} else {
			n.Comparison, w.err = sqltype.BindComparison(left, right, ref, conflict)
		}
	}
	n.Info = w.info
	rebound = n
	return w.result(node, rebound)
}

// earthCheckExpr is the plan.EarthCheckExpr case of mapExpressionWithProcedure.
func (w *retagWalker) earthCheckExpr(ch retagChildren, n plan.EarthCheckExpr, node expr.Expr) (expr.Expr, bool, error) {
	var rebound expr.Expr
	if !n.Valid() {
		return nil, false, fmt.Errorf("stuntgres: invalid retagged earth CHECK")
	}
	if n, w.err = mapEarthCheckChildren(n, ch.mapChild); w.err != nil {
		return nil, false, w.err
	}
	if !w.changed {
		return node, false, nil
	}
	n.Info = w.info
	if !n.Valid() {
		return nil, false, fmt.Errorf("stuntgres: invalid earth CHECK generation")
	}
	if _, err := earthCheckSQL(w.view, n); err != nil {
		return nil, false, err
	}
	rebound = n
	return w.result(node, rebound)
}

// literalExpr is the plan.LiteralExpr case of mapExpressionWithProcedure.
func (w *retagWalker) literalExpr(
	n plan.LiteralExpr,
	node expr.Expr,
	collations []typedef.CollationRemapper,
) (expr.Expr, bool, error) {
	var rebound expr.Expr
	w.info.UnknownNull = n.UnknownNull
	w.info.RegclassRef = n.RegclassRef
	if n.UnknownInput != nil {
		if err := n.UnknownInput.Validate(n.Usage, n.Value); err != nil {
			return nil, false, err
		}
		chain, chainChanged, failure := expr.RetagTransparentInputCasts(n.UnknownInput.Chain, w.retainedType)
		if failure != nil {
			return nil, false, failure
		}
		if chainChanged {
			marker := *n.UnknownInput
			marker.Chain = chain
			n.UnknownInput = &marker
			w.changed = true
		}
		if n.UnknownInput.CastType != nil {
			target := w.retainedType(n.UnknownInput.CastType)
			if target == nil {
				return nil, false, fmt.Errorf("stuntgres: missing remapped unknown cast target")
			}
			if target != n.UnknownInput.CastType {
				marker := *n.UnknownInput
				marker.CastType = target
				n.UnknownInput = &marker
				w.changed = true
			}
		}
	}
	refresh := w.mapper != nil && w.mapper.constPending(n.ReleaseTree)
	if !w.changed && !refresh && (w.view.State() == nil || w.view.State().ACLItemImport() == nil || !n.Value.Type().ContainsACLItem()) {
		return node, false, nil
	}
	var collation typedef.CollationRemapper
	if len(collations) != 0 {
		collation = collations[0]
	}
	previous := n.Value
	var imports map[*sqltype.Descriptor]*sqltype.Descriptor
	var aclImport func(sqltype.Value) (sqltype.Value, error)
	if state := w.view.State(); state != nil {
		imports, aclImport = state.ScalarImports(), state.ACLItemImport()
	}
	n.Value, w.err = typedef.ReownDomainDatum(n.Value, w.typ, collation, imports, aclImport)
	if w.err != nil {
		return nil, false, w.err
	}
	w.changed = w.changed || refresh || n.Value != previous
	if !w.changed {
		return node, false, nil
	}
	n.Info = w.info
	rebound = n
	return w.result(node, rebound)
}

// coercionExpr is the plan.CoercionExpr case of mapExpressionWithProcedure.
func (w *retagWalker) coercionExpr(ch retagChildren, n plan.CoercionExpr, node expr.Expr) (expr.Expr, bool, error) {
	var rebound expr.Expr
	if n.XMLSerializeResult {
		if _, _, failure := plan.XMLSerialization(n); failure != nil {
			return nil, false, failure
		}
	}
	if _, failure := n.LogicalInputCast(); failure != nil {
		return nil, false, failure
	}
	n.Child = ch.child(n.Child)
	if n.UnknownInputCast != nil {
		chain, chainChanged, failure := expr.RetagTransparentInputCasts(n.UnknownInputCast.Transparent, w.retainedType)
		if failure != nil {
			return nil, false, failure
		}
		if chainChanged {
			marker := *n.UnknownInputCast
			marker.Transparent = chain
			n.UnknownInputCast = &marker
			w.changed = true
		}
		target := w.retainedType(n.UnknownInputCast.Target)
		if target == nil {
			return nil, false, fmt.Errorf("stuntgres: missing remapped logical input cast target")
		}
		if target != n.UnknownInputCast.Target || n.Child.ResultUsage() != n.UnknownInputCast.Source {
			marker := *n.UnknownInputCast
			marker.Target, marker.Source = target, n.Child.ResultUsage()
			n.UnknownInputCast = &marker
			w.changed = true
		}
	}
	if !w.changed {
		return node, false, w.err
	}
	// The bound expression already distinguishes semantic authority from
	// storage/formal destinations. Map that captured Usage and structure;
	// rederiving from the child would erase the destination contract.
	if w.changed && w.err == nil {
		n.Plan, w.err = n.Plan.Rebind(n.Child.ResultUsage(), w.info.Usage, n.Mode)
	}
	n.Info = w.info
	if w.err == nil {
		_, w.err = n.LogicalInputCast()
	}
	if w.err == nil && n.XMLSerializeResult {
		_, _, w.err = plan.XMLSerialization(n)
	}
	rebound = n
	return w.result(node, rebound)
}

// bitwiseExpr is the plan.BitwiseExpr case of mapExpressionWithProcedure.
func (w *retagWalker) bitwiseExpr(ch retagChildren, n plan.BitwiseExpr, node expr.Expr) (expr.Expr, bool, error) {
	var rebound expr.Expr
	n.Left, n.Right = ch.child(n.Left), ch.child(n.Right)
	if !w.changed {
		return node, false, w.err
	}
	if w.err == nil {
		var rt *sqltype.Descriptor
		if n.Right != nil {
			rt = n.Right.ResultUsage().Type
		}
		n.Provider, n.Bits, n.Network, n.MAC = sqltype.Bitwise{}, sqltype.BitStringBitwise{}, sqltype.NetworkBitwise{}, sqltype.MACBitwise{}
		if w.info.Usage.Type.ID() == sqltype.Macaddr || w.info.Usage.Type.ID() == sqltype.Macaddr8 {
			n.MAC, w.err = sqltype.BindMACBitwise(n.Operator, n.Left.ResultUsage().Type, rt)
		} else if w.info.Usage.Type.ID() == sqltype.Inet {
			n.Network, w.err = sqltype.BindNetworkBitwise(n.Operator, n.Left.ResultUsage().Type, rt)
		} else if w.info.Usage.Type.ID() == sqltype.Bit {
			n.Bits, w.err = sqltype.BindBitStringBitwise(n.Operator, n.Left.ResultUsage().Type, rt)
		} else {
			n.Provider, w.err = sqltype.BindBitwise(n.Operator, n.Left.ResultUsage().Type, rt)
		}
	}
	n.Info = w.info
	rebound = n
	return w.result(node, rebound)
}

// selectedOperatorExpr is the plan.SelectedOperatorExpr case of mapExpressionWithProcedure.
func (w *retagWalker) selectedOperatorExpr(
	ch retagChildren,
	n plan.SelectedOperatorExpr,
	node expr.Expr,
) (expr.Expr, bool, error) {
	var rebound expr.Expr
	n.Provider = ch.child(n.Provider)
	if w.err != nil {
		return nil, false, w.err
	}
	if w.view.State() != nil {
		if current, ok := w.view.Operator(n.Ref.Address); ok {
			if failure := catalog.ValidateInstalledClassOrigin(w.view, current); failure != nil {
				return nil, false, failure
			}
			w.changed = w.changed || current != n.Operator
			n.Operator = current
		}
	}
	if !w.changed {
		return node, false, w.err
	}
	n.Info = w.info
	rebound = n
	return w.result(node, rebound)
}

// arithmeticExpr is the plan.ArithmeticExpr case of mapExpressionWithProcedure.
func (w *retagWalker) arithmeticExpr(ch retagChildren, n plan.ArithmeticExpr, node expr.Expr) (expr.Expr, bool, error) {
	var rebound expr.Expr
	n.Left, n.Right = ch.child(n.Left), ch.child(n.Right)
	if !w.changed {
		return node, false, w.err
	}
	if w.err == nil {
		var rightType *sqltype.Descriptor
		if n.Right != nil {
			rightType = n.Right.ResultUsage().Type
		}
		n.Provider, w.err = sqltype.BindArithmetic(n.Operator, n.Left.ResultUsage().Type, rightType, w.info.Usage.Type)
	}
	n.Info = w.info
	rebound = n
	return w.result(node, rebound)
}

// likeExpr is the plan.LikeExpr case of mapExpressionWithProcedure.
func (w *retagWalker) likeExpr(ch retagChildren, n plan.LikeExpr, node expr.Expr) (expr.Expr, bool, error) {
	var rebound expr.Expr
	n.Left, n.Right = ch.child(n.Left), ch.child(n.Right)
	if !w.changed {
		return node, false, w.err
	}
	if w.err == nil {
		var collation expr.Info
		collation, w.err = analyze.CollatedInfo(w.view, expr.Info{Usage: n.Left.ResultUsage(), Pos: w.info.Pos}, n.Left, n.Right)
		if w.err == nil {
			n.Provider, w.err = sqltype.BindLike(n.Operator, n.Left.ResultUsage(), n.Right.ResultUsage(), w.info.Usage, collation.CollationConflict)
		}
	}
	n.Info = w.info
	rebound = n
	return w.result(node, rebound)
}

// rowComparisonExpr is the plan.RowComparisonExpr case of mapExpressionWithProcedure.
func (w *retagWalker) rowComparisonExpr(
	ch retagChildren,
	n plan.RowComparisonExpr,
	node expr.Expr,
) (expr.Expr, bool, error) {
	var rebound expr.Expr
	if n, _, w.err = mapRowComparisonChildren(n, ch.mapChild); w.err != nil {
		return nil, false, w.err
	}
	if !w.changed {
		return node, false, nil
	}
	if len(n.Ordering) != 0 {
		n.Ordering = make([]sqltype.Comparison, len(n.Comparisons))
		for i, pair := range n.Comparisons {
			ref, conflict := pair.Predicate.InputCollation()
			n.Ordering[i], w.err = sqltype.BindComparison(pair.Left.ResultUsage().Type, pair.Right.ResultUsage().Type, ref, conflict)
			if w.err != nil {
				return nil, false, w.err
			}
		}
	}
	n.Info = w.info
	rebound = n
	return w.result(node, rebound)
}

// scalarArrayComparisonExpr is the plan.ScalarArrayComparisonExpr case of
// mapExpressionWithProcedure.
func (w *retagWalker) scalarArrayComparisonExpr(
	ch retagChildren,
	n plan.ScalarArrayComparisonExpr,
	node expr.Expr,
) (expr.Expr, bool, error) {
	var rebound expr.Expr
	ref, conflict := n.Predicate.InputCollation()
	ref = ch.comparisonCollation(ref)
	var replaced bool
	n, replaced, w.err = plan.MapScalarArrayChildren(n, ch.mapChild)
	w.changed = w.changed || replaced
	if !w.changed {
		return node, false, w.err
	}
	if w.err == nil {
		operator, ok := analyze.ComparisonOperator(n.Operator)
		if !ok {
			return nil, false, fmt.Errorf("stuntgres: invalid array comparison operator")
		}
		n.Predicate, w.err = sqltype.BindComparisonPredicate(operator, n.Left.ResultUsage().Type, n.ElementType(), w.typ, ref, conflict)
	}
	n.Info = w.info
	rebound = n
	return w.result(node, rebound)
}

// comparisonExpr is the plan.ComparisonExpr case of mapExpressionWithProcedure.
func (w *retagWalker) comparisonExpr(ch retagChildren, n plan.ComparisonExpr, node expr.Expr) (expr.Expr, bool, error) {
	var rebound expr.Expr
	ref, conflict := n.Predicate.InputCollation()
	ref = ch.comparisonCollation(ref)
	n.Left, n.Right = ch.child(n.Left), ch.child(n.Right)
	if !w.changed {
		return node, false, w.err
	}
	if w.changed && w.err == nil {
		var operator sqltype.ComparisonOperator
		switch n.Operator {
		case "=":
			operator = sqltype.CompareEqual
		case "<>":
			operator = sqltype.CompareNotEqual
		case "<":
			operator = sqltype.CompareLess
		case "<=":
			operator = sqltype.CompareLessEqual
		case ">":
			operator = sqltype.CompareGreater
		case ">=":
			operator = sqltype.CompareGreaterEqual
		default:
			return nil, false, fmt.Errorf("stuntgres: invalid default comparison")
		}
		n.Predicate, w.err = sqltype.BindComparisonPredicate(operator, n.Left.ResultUsage().Type, n.Right.ResultUsage().Type, w.typ, ref, conflict)
	}
	n.Info = w.info
	rebound = n
	return w.result(node, rebound)
}

// distinctExpr is the plan.DistinctExpr case of mapExpressionWithProcedure.
func (w *retagWalker) distinctExpr(ch retagChildren, n plan.DistinctExpr, node expr.Expr) (expr.Expr, bool, error) {
	var rebound expr.Expr
	ref, conflict := n.Equality.InputCollation()
	ref = ch.comparisonCollation(ref)
	n.Left, n.Right = ch.child(n.Left), ch.child(n.Right)
	if !w.changed {
		return node, false, w.err
	}
	if w.changed && w.err == nil {
		n.Equality, w.err = sqltype.BindComparisonPredicate(sqltype.CompareEqual, n.Left.ResultUsage().Type, n.Right.ResultUsage().Type, w.typ, ref, conflict)
	}
	n.Info = w.info
	rebound = n
	return w.result(node, rebound)
}

// castRoutine is the functions.CastRoutine case of mapExpressionWithProcedure.
func (w *retagWalker) castRoutine(ch retagChildren, n functions.CastRoutine, node expr.Expr) (expr.Expr, bool, error) {
	var rebound expr.Expr
	mapped := ch.children(n.Children())
	if w.err != nil {
		return nil, false, w.err
	}
	if w.changed {
		if n.Usage.Type.IsISN() && w.info.Usage.Type.IsISN() {
			rebound, w.err = functions.NewCastRoutine(w.info, n.Name, n.Namespace, mapped, n.Volatility)
		} else {
			rebound, w.err = n.Rebuild(w.info, mapped)
		}
	}
	return w.result(node, rebound)
}

// callNode is the expr.Composite case of mapExpressionWithProcedure.
func (w *retagWalker) callNode(
	ch retagChildren,
	n expr.Composite,
	node expr.Expr,
	collations []typedef.CollationRemapper,
) (expr.Expr, bool, error) {
	var rebound expr.Expr
	// Last, so the explicit engine wrappers above keep precedence.
	var mapped []expr.Expr
	mapped, w.err = mapCompositeChildren(n, ch.mapChild)
	if w.err != nil {
		return node, false, w.err
	}
	if _, source := n.(expr.Source); w.substituteSources && source {
		if w.changed {
			rebound, w.err = expr.Substitute(n, w.info, mapped)
		}
	} else if hook, ok := n.(expr.Retaggable); ok {
		rebound, w.changed, w.err = hook.Retag(w.info, mapped, w.changed, retagEnvironment(w.view, w.retainedType, collations))
	} else if w.changed {
		rebound, w.err = n.Rebuild(w.info, mapped)
	}
	return w.result(node, rebound)
}

// checkMCVItemsDeclaration authenticates the captured routine declaration of a pg_mcv_list_items
// call before any mapper replaces it.
func checkMCVItemsDeclaration(
	view catalog.Read,
	reader catalog.DefinitionReader,
	call functions.StatisticsMCVItems,
) error {
	if err := call.ValidateStoredProvider(); err != nil {
		return err
	}
	captured, err := routine.ExpressionRoutineDescriptor(call)
	if err != nil {
		return err
	}
	if captured == nil ||
		captured.Address().ObjectID != 3427 ||
		captured.Builtin == nil ||
		captured.Builtin.Identity.ID != 3427 ||
		captured.Builtin.Identity.Namespace != ids.PGCatalogNamespaceOID ||
		captured.Builtin.Providers&functions.EmbeddedRoutineProvider == 0 {
		return fmt.Errorf("stuntgres: invalid MCV item routine declaration")
	}
	if view.State() != nil {
		// Authenticate the original even for an identity rewrite, before
		// any mapper can replace its declaration or type generations.
		descriptor, _ := catalog.DescriptorAt(view, reader, captured.Address())
		current, _ := descriptor.(*catalog.Procedure)
		if !routine.SameRoutineDeclaration(current, captured) {
			return fmt.Errorf("stuntgres: stale MCV item routine declaration")
		}
	}
	return nil
}

// remapRoutineReference replaces the node's captured routine by its remapped original and checks
// that the declaration still matches.
func (w *retagWalker) remapRoutineReference(node expr.Expr, collations []typedef.CollationRemapper) error {
	captured, failure := routine.ExpressionRoutineDescriptor(node)
	if failure != nil {
		return failure
	}
	if w.view.State() != nil {
		current, ok := w.originalProcedure(captured)
		if w.err != nil {
			return w.err
		}
		if capture, installed := isnCaptureOf(node); ok && installed {
			if failure := remapIsnRoutine(w.view, w.reader, captured, current, capture, w.retainedType); failure != nil {
				return failure
			}
		}
		if capture, installed := hstoreComparisonCaptureOf(node); ok && installed {
			if failure := remapHstoreComparisonRoutine(w.view, w.reader, captured, current, capture, w.retainedType); failure != nil {
				return failure
			}
		}
		if capture, installed := ltreeComparisonCaptureOf(node); ok && installed {
			if failure := remapLtreeComparisonRoutine(w.view, w.reader, captured, current, capture, w.retainedType); failure != nil {
				return failure
			}
		}
		if capture, isCube := cubeComparisonCaptureOf(node); ok && isCube {
			if failure := remapCubeComparisonRoutine(w.view, w.reader, captured, current, capture, w.retainedType); failure != nil {
				return failure
			}
		}
		if call, installed := node.(plan.GinEnumCompareExpr); installed && ok {
			if failure := remapGinEnumCompare(w.view, w.reader, captured, current, call, w.retainedType); failure != nil {
				return failure
			}
		}
		if capture, isCitext := citextComparisonCaptureOf(node); isCitext {
			if failure := remapCitextComparisonRoutine(w.view, w.reader, captured, current, capture, w.retainedType); failure != nil {
				return failure
			}
		}
		if capture, isCitext := citextPatternCaptureOf(node); isCitext {
			if failure := remapCitextPatternRoutine(w.view, w.reader, captured, current, capture, w.retainedType); failure != nil {
				return failure
			}
		}
		if call, isCitext := citextRegexpCallOf(node); isCitext {
			if failure := remapCitextRegexpRoutine(w.view, w.reader, captured, current, call, w.retainedType); failure != nil {
				return failure
			}
		}
		if call, isHstore := node.(functions.HstoreRecord); isHstore {
			if failure := remapHstoreRecordRoutine(w.view, w.reader, captured, current, call, w.retainedType); failure != nil {
				return failure
			}
		}
		if call, isHstore := node.(functions.HstoreConstruct); isHstore {
			if failure := remapHstoreConstructRoutine(w.view, w.reader, captured, current, call, w.retainedType); failure != nil {
				return failure
			}
		}
		if call, isHstore := node.(functions.HstoreRows); isHstore {
			if failure := remapHstoreRowsRoutine(w.view, w.reader, captured, current, call, w.retainedType); failure != nil {
				return failure
			}
		}
		if call, installed := node.(functions.PgTrgm); installed {
			if failure := remapPgTrgmRoutine(w.view, w.reader, captured, current, call, w.retainedType); failure != nil {
				return failure
			}
		}
		if call, isHstore := node.(functions.HstoreArray); isHstore {
			if failure := remapHstoreArrayRoutine(w.view, w.reader, captured, current, call, w.retainedType); failure != nil {
				return failure
			}
		}
		if call, installed := node.(functions.IntarraySort); installed {
			if failure := remapIntarraySortRoutine(w.view, w.reader, captured, current, call, w.retainedType); failure != nil {
				return failure
			}
		}
		if call, installed := node.(functions.IntarraySlice); installed {
			if failure := remapIntarraySliceRoutine(w.view, w.reader, captured, current, call, w.retainedType); failure != nil {
				return failure
			}
		}
		if call, installed := node.(functions.IntarraySet); installed {
			if failure := remapIntarraySetRoutine(w.view, w.reader, captured, current, call, w.retainedType); failure != nil {
				return failure
			}
		}
		if call, installed := node.(functions.IntarrayQuery); installed {
			if failure := remapIntarrayQueryRoutine(w.view, w.reader, captured, current, call, w.retainedType); failure != nil {
				return failure
			}
		}
		if call, isLtree := node.(functions.LtreeArray); isLtree {
			if failure := remapLtreeArrayRoutine(w.view, w.reader, captured, current, call, w.retainedType); failure != nil {
				return failure
			}
		}
		if call, isLtree := node.(functions.LtreeLtxtquery); isLtree {
			if failure := remapLtreeLtxtqueryRoutine(w.view, w.reader, captured, current, call, w.retainedType); failure != nil {
				return failure
			}
		}
		if call, isLtree := node.(functions.LtreeHierarchy); isLtree {
			if failure := remapLtreeHierarchyRoutine(w.view, w.reader, captured, current, call, w.retainedType); failure != nil {
				return failure
			}
		}
		if call, isLtree := node.(functions.LtreePath); isLtree {
			if failure := remapLtreePathRoutine(w.view, w.reader, captured, current, call, w.retainedType); failure != nil {
				return failure
			}
		}
		if call, isLtree := node.(functions.LtreeLquery); isLtree {
			if failure := remapLtreeLqueryRoutine(w.view, w.reader, captured, current, call, w.retainedType); failure != nil {
				return failure
			}
		}
		if call, isHstore := node.(functions.HstoreJSON); isHstore {
			if failure := remapHstoreJSONRoutine(w.view, w.reader, captured, current, call, w.retainedType); failure != nil {
				return failure
			}
		}
		if call, isCitext := citextStringCallOf(node); isCitext {
			if failure := remapCitextStringRoutine(w.view, w.reader, captured, current, call, w.retainedType); failure != nil {
				return failure
			}
		}
		sameSignature := ok && current.Signature == captured.Signature
		if captured.RangeConstructor != nil {
			sameSignature = ok &&
				current.RangeConstructor != nil &&
				current.RangeConstructor.Form == captured.RangeConstructor.Form &&
				current.RangeConstructor.Type == w.retainedType(captured.RangeConstructor.Type)
		}
		if ok && captured.SQL != nil {
			var collation typedef.CollationRemapper
			if len(collations) != 0 {
				collation = collations[0]
			}
			sameSignature, w.err = sameMappedSQLRoutine(current, captured, w.retainedType, collation)
			if w.err != nil {
				return w.err
			}
		} else if ok && !sameSignature {
			// Symbolic type-address mapping may change a provider's numeric
			// signature. Validate the mapped ORIGINAL against the target;
			// do not replace it with the target's newer descriptor.
			descriptor, _ := catalog.DescriptorAt(w.view, w.reader, current.Address())
			target, _ := descriptor.(*catalog.Procedure)
			sameSignature = routine.SameRoutineDeclaration(target, current)
		}
		if cube, cubeCall := node.(plan.InstalledCubeExpr); cubeCall {
			sameSignature = ok && sameMappedCubeSignature(cube, current, w.retainedType)
		} else if earth, earthCall := node.(plan.InstalledEarthExpr); earthCall {
			sameSignature = ok && sameMappedEarthSignature(earth, current, w.retainedType)
		} else if installed, spatialCall := node.(plan.InstalledCubeSpatialExpr); spatialCall {
			mapped := w.retainedType(installed.Args[0].ResultUsage().Type)
			sameSignature = ok &&
				extension.CubeProviderOf(current) == extension.StockCube &&
				extension.CubeProviderOf(captured) == extension.StockCube &&
				mapped != nil &&
				mapped.IsCube() &&
				current.Signature == extension.CubeBinarySignature(mapped.ID())
		} else if installed, intervalCall := node.(plan.InstalledSegIntervalExpr); intervalCall {
			mapped := w.retainedType(installed.Args[0].ResultUsage().Type)
			sameSignature = ok &&
				extension.SegProviderOf(current) == extension.StockSeg &&
				extension.SegProviderOf(captured) == extension.StockSeg &&
				mapped != nil &&
				mapped.IsSeg() &&
				current.Signature == extension.SegBinarySignature(mapped.ID())
		}
		if !ok ||
			!sameSignature ||
			current.RoutineKind != captured.RoutineKind ||
			current.Builtin != captured.Builtin ||
			current.Implementation != captured.Implementation ||
			current.AccessMethod != captured.AccessMethod ||
			current.Conversion != captured.Conversion ||
			current.Foreign != captured.Foreign {
			return fmt.Errorf("stuntgres: missing remapped routine declaration")
		}
		w.changed = w.changed || current != captured
		w.info.RoutineReference = current
	}
	// A catalog-free structural rewrite preserves this already-owned
	// identity. It neither relocates the callable nor admits its execution.
	return nil
}

// remapInfoCollations remaps the result, left and right collations of the node's info.
func (w *retagWalker) remapInfoCollations(node expr.Expr, collations []typedef.CollationRemapper) error {
	w.info.Usage.Collation, w.err = collations[0](w.info.Usage.Collation)
	if w.err != nil {
		return w.err
	}
	w.changed = w.changed || w.info.Usage.Collation != node.ResultUsage().Collation
	w.info.CollationLeft, w.err = collations[0](w.info.CollationLeft)
	if w.err != nil {
		return w.err
	}
	w.info.CollationRight, w.err = collations[0](w.info.CollationRight)
	if w.err != nil {
		return w.err
	}
	oldInfo := expr.InfoOf(node)
	w.changed = w.changed || w.info.CollationLeft != oldInfo.CollationLeft || w.info.CollationRight != oldInfo.CollationRight
	return nil
}

// result ends every case of mapExpressionWithProcedure: the first error, the original node when
// nothing changed, else the rebound node.
func (w *retagWalker) result(node expr.Expr, rebound expr.Expr) (expr.Expr, bool, error) {
	if w.err != nil {
		return nil, false, w.err
	}
	if !w.changed {
		return node, false, nil
	}
	return rebound, true, nil
}

// context is the operation's request context, which a traversal without a
// mapper does not have.
func (w *retagWalker) context() context.Context {
	if w.mapper == nil {
		return nil
	}
	return w.mapper.Context
}

func (w *retagWalker) originalProcedure(original *catalog.Procedure) (*catalog.Procedure, bool) {
	var next *catalog.Procedure
	next, w.err = w.procedure(original)
	return next, w.err == nil && next != nil
}

// mapCompositeChildren maps a protocol node's children, copying the slice only
// when a child is replaced.
func mapCompositeChildren(node expr.Composite, mapChild func(expr.Expr) (expr.Expr, bool, error)) ([]expr.Expr, error) {
	children := node.Children()
	var mapped []expr.Expr
	for i, old := range children {
		next, replaced, err := mapChild(old)
		if err != nil {
			return nil, err
		}
		if replaced {
			if mapped == nil {
				mapped = append([]expr.Expr(nil), children...)
			}
			mapped[i] = next
		}
	}
	if mapped == nil {
		return children, nil
	}
	return mapped, nil
}

// retagEnvironment gives Retaggable nodes the retained descriptors, the stored
// collation remap and collation derivation over the catalog view.
func retagEnvironment(view catalog.Read, retainedType func(*sqltype.Descriptor) *sqltype.Descriptor, collations []typedef.CollationRemapper) expr.Retag {
	remap := func(ref sqltype.CollationRef) (sqltype.CollationRef, error) { return ref, nil }
	if len(collations) != 0 && collations[0] != nil {
		remap = collations[0]
	}
	return expr.Retag{
		Type:      retainedType,
		Collation: remap,
		Collated: func(info expr.Info, inputs ...expr.Expr) (expr.Info, error) {
			return analyze.CollatedInfo(view, info, inputs...)
		},
	}
}
