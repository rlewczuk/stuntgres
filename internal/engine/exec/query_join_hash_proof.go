package exec

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// Lexical frames take precedence over the borrowed join frame. The same slot
// number in a child query is not evidence of a dependency on the left input.
type joinKeyFrame struct {
	outer *joinKeyFrame
	id    uint32
	width int
	join  bool
}

type joinKeyProof struct {
	read      catalog.Read
	target    uint32
	leftWidth int
	grounded  bool
}

func (p *joinKeyProof) column(c plan.ColumnExpr, frame *joinKeyFrame) bool {
	if c.Scope != 1 || c.Frame == 0 || c.Slot < 0 || c.Virtual != nil || c.MergeSource {
		return false
	}
	for f := frame; f != nil; f = f.outer {
		if c.Frame != f.id {
			continue
		}
		if !f.join {
			return c.Slot < f.width
		}
		if c.Slot >= p.leftWidth {
			return false
		}
		p.grounded = true
		return true
	}
	// Bound query IDs are allocated on entry, before all descendants. An
	// ordinary read from before the join's lexical scope can only resolve in
	// its fixed outer chain; it cannot establish a read of the join itself.
	return c.Frame < p.target
}

func (p *joinKeyProof) expression(root expr.Expr, frame joinKeyFrame) bool {
	if root == nil {
		return false
	}
	ok := true
	plan.WalkExpression(root, func(e expr.Expr) {
		if ok {
			ok = p.expressionNode(e, &frame)
		}
	})
	return ok
}

func (p *joinKeyProof) expressionNode(e expr.Expr, frame *joinKeyFrame) bool {
	props := e.Properties()
	if props.Volatility >= expr.Volatile || props.DomainDependent || props.RuntimeDomainConversion {
		return false
	}
	// Admit only nodes whose runtime reads are represented by the walk or
	// explicitly proved below. Stage dependence may propagate from sublinks;
	// opaque stage readers themselves are not on this list.
	switch n := e.(type) {
	case plan.ColumnExpr:
		return !props.StageDependent && p.column(n, frame)
	case plan.LiteralExpr, plan.ParameterExpr:
		return !props.StageDependent
	case plan.CoercionExpr:
		return n.Child != nil && n.Plan.PairInvariant() && joinKeyBuiltinCall(n.Info)
	case functions.CastRoutine:
		return p.integerCast(n)
	case plan.CollationExpr:
		return n.Child != nil
	case plan.NullTestExpr:
		return n.Child != nil
	case plan.TruthTestExpr:
		return n.Child != nil
	case plan.ArithmeticExpr:
		return n.Left != nil && joinBuiltinNamespace(n.Namespace) && joinKeyBuiltinCall(n.Info)
	case plan.BitwiseExpr:
		return n.Left != nil && joinBuiltinNamespace(n.Namespace) && joinKeyBuiltinCall(n.Info)
	case plan.ComparisonExpr:
		return joinKeyBuiltinComparison(n)
	case plan.LogicalExpr:
		return n.Left != nil && n.Op <= parser.LogicalNot && (n.Op == parser.LogicalNot) == (n.Right == nil)
	case plan.SubqueryExpr:
		if n.Kind != parser.SubqueryScalar || n.CTEEdge || n.UpdateWidth != 0 || n.JSONArray != nil || n.Array != nil ||
			len(n.Comparisons) != 0 || len(n.Membership) != 0 || n.QueryPlan == nil {
			return false
		}
		project, ok := n.QueryPlan.Root.(*plan.ProjectNode)
		return ok && project != nil && len(project.Schema()) == 1 && p.project(project, frame)
	default:
		return false
	}
}

func joinBuiltinNamespace(namespace string) bool { return namespace == "" || namespace == "pg_catalog" }

// The integer plan identifies the released static pg_cast edge. Only its
// actual routine descriptor is captured in the catalog read.
func (p *joinKeyProof) integerCast(n functions.CastRoutine) bool {
	if n.Count != 1 || n.Args[0] == nil || n.Volatility != expr.Immutable || n.Namespace != "pg_catalog" ||
		n.RoutineReference == nil || !joinKeyBuiltinCall(n.Info) || p.read.State() == nil || p.read.Domain() == nil {
		return false
	}
	edge, ok := n.Plan.BuiltinIntegerCast()
	if !ok || edge.Source != n.Formals[0] || edge.Target != n.Result {
		return false
	}
	source, target := n.Plan.Usages()
	if source != n.Args[0].ResultUsage() || target != n.ResultUsage() {
		return false
	}
	d := n.RoutineReference.(*catalog.Procedure)
	address := ids.ObjectAddress{ClassID: ids.ProcedureClassID, ObjectID: ids.OID(edge.Function)}
	if d.Address() != address || d.Builtin.Identity.ID != address.ObjectID || d.Builtin.Identity.Namespace != ids.PGCatalogNamespaceOID ||
		d.Builtin.Providers&functions.CastRoutineProvider == 0 || d.Builtin.Result != ids.OID(edge.Target) || !d.Strict || d.Volatility != expr.Immutable {
		return false
	}
	current, ok := p.read.Procedure(address)
	return ok && current == d
}

// Core fmgr call boundaries are not installed SQL bodies, index callbacks or
// stored recipe authorities. Their arguments remain subject to the key proof.
func joinKeyBuiltinCall(info expr.Info) bool {
	if info.RoutineRecipeReference != nil {
		return false
	}
	if info.RoutineReference == nil {
		return true
	}
	p, ok := info.RoutineReference.(*catalog.Procedure)
	return ok && p != nil && p.Builtin != nil && p.Builtin.Volatility < expr.Volatile &&
		p.Volatility < expr.Volatile && p.DeclarationBody == nil && routine.FmgrBuiltin(p)
}

func joinKeyBuiltinComparison(c plan.ComparisonExpr) bool {
	if c.Left == nil || c.Right == nil || c.RoutineRef != (ids.ObjectRef{}) || c.Named ||
		!joinBuiltinNamespace(c.Namespace) || !joinKeyBuiltinCall(c.Info) {
		return false
	}
	// Scalar builtin operands cannot dispatch composite/array/range or
	// installed index support. Valid retained collations here are deterministic.
	for _, operand := range [2]expr.Expr{c.Left, c.Right} {
		t := operand.ResultUsage().Type
		if !t.IsBuiltin() || t.IsArray() || t.IsComposite() || t.IsRange() || t.IsMultirange() {
			return false
		}
	}
	collation, indeterminate := c.Predicate.InputCollation()
	return !indeterminate && (collation == (sqltype.CollationRef{}) || collation.Valid())
}

func (p *joinKeyProof) project(n *plan.ProjectNode, outer *joinKeyFrame) bool {
	frame := n.Frame
	if frame == 0 {
		frame = 1 // fresh scalar/derived State.Evaluation default
	}
	return p.projection(n, joinKeyFrame{id: frame, outer: outer})
}

func (p *joinKeyProof) projection(n *plan.ProjectNode, frame joinKeyFrame) bool {
	if n.CTEOwner || n.HasTargetSet || n.RuleInvocation || len(n.Expressions) != len(n.Schema()) {
		return false
	}
	for _, output := range n.Expressions {
		if output == nil {
			return false
		}
	}
	child, _ := plan.QueryInputs(n)
	if !p.node(child, frame) {
		return false
	}
	frame.width = len(child.Schema())
	return p.expressions(n, frame)
}

func (p *joinKeyProof) node(node plan.Node, frame joinKeyFrame) bool {
	switch n := node.(type) {
	case *plan.SingletonNode:
		return n != nil
	case *plan.SourceNode:
		return n != nil && p.source(n)
	case *plan.ValuesNode:
		// VALUES cells have an evaluation frame but no current row.
		if n == nil {
			return false
		}
		for _, row := range n.Rows {
			if len(row) != len(n.Schema()) {
				return false
			}
			for _, value := range row {
				if value == nil {
					return false
				}
			}
		}
		return p.expressions(n, frame)
	case *plan.ProjectNode:
		// Non-lateral VALUES may appear as a same-frame FROM projection.
		return n != nil && n.FrozenValues && (n.Frame == 0 || n.Frame == frame.id) && p.projection(n, frame)
	case *plan.FilterNode:
		if n == nil || n.Predicate == nil {
			return false
		}
		child, _ := plan.QueryInputs(n)
		if !p.node(child, frame) {
			return false
		}
		frame.width = len(child.Schema())
		return p.expressions(n, frame)
	case *plan.LimitNode:
		if n == nil || n.WithTies {
			return false
		}
		child, _ := plan.QueryInputs(n)
		return p.expressions(n, frame) && p.node(child, frame)
	case *plan.JoinNode:
		if n == nil || n.Frame != frame.id || n.CorrelatedRight || n.CorrelationPrefix != 0 ||
			n.CorrelationIdentityPrefix || len(n.Correlations) != 0 || n.OutputSlots != nil {
			return false
		}
		left, right := plan.QueryInputs(n)
		if !p.node(left, frame) || !p.node(right, frame) || len(left.Schema()) != n.LeftWidth || len(right.Schema()) != n.RightWidth {
			return false
		}
		frame.width = n.LeftWidth + n.RightWidth
		return p.expressions(n, frame)
	case *plan.DerivedNode:
		if n == nil || n.Query == nil || n.CTE != nil || n.Table != nil || n.Lateral || len(n.Correlations) != 0 {
			return false
		}
		child, _ := plan.QueryInputs(n)
		project, ok := child.(*plan.ProjectNode)
		// A non-lateral derived stage skips the enclosing local FROM frame.
		return ok && project != nil && p.project(project, frame.outer)
	default:
		// Includes sampled/locking frontiers, CTE and named scans,
		// aggregates and stage-cached or opaque providers.
		return false
	}
}

func (p *joinKeyProof) expressions(node plan.Node, frame joinKeyFrame) bool {
	ok := true
	plan.QueryExpressions(node, func(e expr.Expr) {
		if ok && e != nil {
			ok = p.expression(e, frame)
		}
	})
	return ok
}

func (p *joinKeyProof) source(n *plan.SourceNode) bool {
	domain := p.read.Domain()
	if n.Sample != nil || n.Occurrence < 0 || n.Ref.Address.ClassID != ids.RelationClassID || n.Ref.Address.SubID != 0 ||
		p.read.State() == nil || domain == nil || n.Ref.Domain() != domain || n.Ref.Epoch != p.read.Epoch() {
		return false
	}
	d, ok := p.read.Relation(n.Ref.Address)
	if !ok || d == nil || d.Address() != n.Ref.Address || d.VirtualView || d.CatalogView || d.Foreign != nil ||
		d.Security.RLSEnabled || d.Security.RLSForced || d.Partition != nil || d.Membership != nil || d.Inheritance != nil || d.History.HasSubclasses {
		return false
	}
	if d.RelationKind.Stored() {
		return true
	}
	// These two bootstrap producers read the captured catalog rather than
	// live facilities such as pg_sequences or runtime statistics.
	oid := d.Address().ObjectID
	return d.RelationKind == catalog.CatalogRelation && d.Namespace() == (ids.ObjectAddress{ClassID: ids.NamespaceClassID, ObjectID: ids.PGCatalogNamespaceOID}) &&
		(oid == ids.RelationClassID || oid == ids.NamespaceClassID)
}
