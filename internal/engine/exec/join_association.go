package exec

import (
	"fmt"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

const (
	associationUnknown uint8 = iota
	associationForbidden
	associationOrdinary
)

func (s *State) associationContext() bool {
	return s.Source != nil && !retainsQueryIdentity(s) && s.Outer == nil && s.Invocation == nil &&
		s.inherited.Mode == 0 && s.Ctes == nil && s.ClosedEvaluation == nil && !s.asyncInvocation &&
		s.hashOwner == nil && s.asyncFrontier == nil && !s.ScanRange && s.scanCounts == nil &&
		s.aggregatePartials == nil && s.aggregateAdmission == nil && s.foreignParallelMaximum == 0
}

func (s *State) associationEvaluation() (Context, bool) {
	if !s.associationContext() || s.Source.Authority == nil {
		return Context{}, false
	}
	a := s.Source.Authority
	c := s.Evaluation(nil)
	active, err := routineSimulationActive(&c)
	valid := a.Host != nil && a.RoutineCatalog.CatalogOwner() != nil && !active && err == nil && c.routineSourceError == nil &&
		c.Query == s && c.LiveHost() == a.Host && c.Catalog == a.RoutineCatalog && c.RoutineInitialization == a.RoutineInitialization &&
		!c.RoutineInitialization.Active() && !c.ControlLiteralAuthority.present() && c.nativeAggregate.self == nil && !c.RoutineRecipe && c.RoutineChecks == nil
	return c, valid
}

func (s *State) associationFilter(n *plan.FilterNode) bool {
	if s.associationAdmission != associationOrdinary || s.associationRoot == nil || s.Frame != s.associationRoot.Frame {
		return false
	}
	var node plan.Node = s.associationRoot.Child
	if sort, ok := node.(*plan.SortNode); ok {
		node = sort.Child
	}
	return node == n && !n.NoJoinAssociation && s.associationContext()
}

// This is executable demand, not analysis ancestry or a purity claim about CASE.
func associationDemand(e expr.Expr, frame uint32, schema plan.QuerySchema, cache []sqltype.Usage) bool {
	if e == nil {
		return true
	}
	usage := e.ResultUsage()
	if _, demand := e.(expr.ExecutionDemand); demand || usage.Type == nil || !usage.Type.IsBuiltin() || !usage.Type.Concrete() || usage.Type.IsDomain() ||
		e.CollationIndeterminate() || e.Properties().DomainDependent || e.Properties().RuntimeDomainConversion || e.Properties().Volatility == expr.Volatile {
		return false
	}
	switch n := e.(type) {
	case plan.ColumnExpr:
		return n.Scope == 1 && n.Frame == frame && n.Slot >= 0 && n.Slot < len(schema) &&
			n.ResultUsage() == schema[n.Slot].Usage && n.Virtual == nil && n.VirtualOwner == nil &&
			n.VirtualAttribute == 0 && n.RowStart == 0 && n.RowWidth == 0 && !n.MergeSource && n.Origin.Address.SubID >= 0
	case plan.LiteralExpr, plan.ParameterExpr, plan.CaseTestExpr:
		return true
	case functions.Identity:
		return n.Kind <= functions.IdentityCurrentSchema
	case plan.CachedOrderExpr:
		return n.Slot >= 0 && n.Slot < len(cache) && usage == cache[n.Slot]
	case plan.LogicalExpr:
		if n.QueryRight {
			return false
		}
	case plan.CoercionExpr:
		if n.Child == nil || n.UnknownInputCast != nil {
			return false
		}
	case plan.SubscriptExpr:
		if n.Handler != plan.ArraySubscripts || n.Slice || n.Base == nil || n.Base.ResultUsage().Type == nil || !n.Base.ResultUsage().Type.IsArray() || n.Base.ResultUsage().Type.Element() != usage.Type || len(n.Subscripts) == 0 || len(n.Subscripts) > 6 {
			return false
		}
		for _, bound := range n.Subscripts {
			if bound.Slice || bound.Lower != nil || bound.Upper == nil || bound.Upper.ResultUsage().Type == nil || bound.Upper.ResultUsage().Type.ID() != sqltype.Int4 {
				return false
			}
		}
	case plan.CollationExpr:
		if n.Child == nil || n.Child.ResultUsage().Type != usage.Type || n.Child.ResultUsage().Typmod != usage.Typmod || !usage.Collation.Valid() {
			return false
		}
	case plan.ComparisonExpr, plan.SelectedOperatorExpr, plan.CaseExpr:
	default:
		return false
	}
	valid := true
	plan.ExpressionChildren(e, func(child expr.Expr) {
		valid = associationDemand(child, frame, schema, cache) && valid
	})
	return valid
}

func (s *State) admitAssociation(root *plan.ProjectNode) {
	if s.associationAdmission != associationUnknown {
		s.associationAdmission = associationForbidden
		return
	}
	s.associationAdmission = associationForbidden
	if !s.associationContext() || root.Child == nil || root.RuleInvocation || root.CTEOwner || root.HasTargetSet || root.FrozenValues || root.Frame == 0 {
		return
	}
	if _, current := s.associationEvaluation(); !current || len(s.Source.Sources) == 0 || s.Source.Sources[0] != s.Source {
		return
	}
	var cache []sqltype.Usage
	if sort, ok := root.Child.(*plan.SortNode); ok {
		if sort.CacheWidth < len(sort.Outputs) || sort.CacheWidth > len(sort.Keys)+len(sort.Outputs) {
			return
		}
		cache = make([]sqltype.Usage, sort.CacheWidth)
		for _, key := range sort.Keys {
			if key.Expression == nil || key.Ordering != nil || !key.Comparison.OrderingBound() || key.PeerDemand ||
				key.EqualityProcedure != nil || key.EqualityRecipe != nil || key.EqualityRoutine != (ids.ObjectRef{}) || key.Cache < -1 || key.Cache >= len(cache) {
				return
			}
			if key.Cache >= 0 {
				usage := key.Expression.ResultUsage()
				if cache[key.Cache].Type != nil && cache[key.Cache] != usage {
					return
				}
				cache[key.Cache] = usage
			}
		}
		for i, output := range sort.Outputs {
			if output == nil || cache[len(cache)-len(sort.Outputs)+i].Type != nil {
				return
			}
			cache[len(cache)-len(sort.Outputs)+i] = output.ResultUsage()
		}
	}
	valid := true
	schema := plan.QuerySchema(root.Child.Schema())
	var visit func(plan.Node)
	visit = func(node plan.Node) {
		switch n := node.(type) {
		case *plan.ProjectNode:
			if n != root {
				valid = false
				return
			}
			for _, e := range n.Expressions {
				valid = associationDemand(e, root.Frame, schema, cache) && valid
			}
		case *plan.SourceNode:
			valid = s.associationPlain(n) && valid
		case *plan.FilterNode:
			valid = !n.NoJoinAssociation && valid
		case *plan.SortNode:
			valid = n == root.Child && n.CacheWidth == len(cache) && !n.PresenceOnly && valid
		case *plan.JoinNode:
			valid = n.Kind == parser.JoinInner && n.Comma && n.OutputSlots == nil && n.RangeName == "" && len(n.ColumnAliases) == 0 &&
				n.Frame == root.Frame && !n.CorrelatedRight && n.CorrelationPrefix == 0 && !n.CorrelationIdentityPrefix && len(n.Correlations) == 0 &&
				len(n.Merges) == 0 && n.PresenceSlot == 0 && n.Left != nil && n.Right != nil && n.LeftWidth == len(n.Left.Schema()) &&
				n.RightWidth == len(n.Right.Schema()) && n.LeftWidth <= len(n.Schema()) && n.RightWidth == len(n.Schema())-n.LeftWidth && valid
			for i := 0; valid && i < len(n.Schema()); i++ {
				child, slot := n.Left.Schema(), i
				if i >= n.LeftWidth {
					child, slot = n.Right.Schema(), i-n.LeftWidth
				}
				valid = n.Schema()[i].Usage == child[slot].Usage
			}
		case *plan.FunctionFromNode:
			if n.Frame != root.Frame || n.Correlated || len(n.Correlations) != 0 || n.PresenceSlot != 0 {
				valid = false
			}
			for _, call := range n.Calls {
				series, ok := call.(plan.SeriesExpr)
				if !ok || series.Usage.Type == nil || (series.Usage.Type.ID() != sqltype.Int4 && series.Usage.Type.ID() != sqltype.Int8) || len(series.Args) < 2 || len(series.Args) > 3 {
					valid = false
					continue
				}
				for _, arg := range series.Args {
					valid = arg != nil && arg.ResultUsage().Type == series.Usage.Type && associationDemand(arg, root.Frame, nil, nil) && valid
				}
			}
			return
		default:
			valid = false
			return
		}
		if node != root {
			plan.QueryExpressions(node, func(e expr.Expr) { valid = associationDemand(e, root.Frame, schema, cache) && valid })
		}
		left, right := plan.QueryInputs(node)
		if left != nil {
			visit(left)
		}
		if right != nil {
			visit(right)
		}
	}
	visit(root)
	if valid {
		s.associationAdmission, s.associationRoot = associationOrdinary, root
	}
}

func (s *State) associationPlain(n *plan.SourceNode) bool {
	if s.Source == nil || n == nil || n.Sample != nil || n.PresenceSlot != 0 || n.Occurrence < 0 || n.Occurrence >= len(s.Source.Sources) {
		return false
	}
	c := s.Source.Sources[n.Occurrence]
	a := s.Source.Authority
	if a == nil || c == nil || c.Authority != a || c.Host != nil {
		return false
	}
	return associationCapturedData(n, c, a.RoutineCatalog)
}

// This validates candidate data only; current owner admission stays with State.
func associationCapturedData(n *plan.SourceNode, c *Source, read catalog.Read) bool {
	if c.Ref != n.Ref || c.Identity.Occurrence != n.Occurrence || c.Ref.Domain() != read.Domain() || c.Ref.Epoch != read.Epoch() {
		return false
	}
	relation, exists := read.Relation(n.Ref.Address)
	if !exists || relation.RelationKind != catalog.CatalogRelation || len(relation.Columns) != len(n.Schema()) || c.Planner.Columns != len(n.Schema()) {
		return false
	}
	if c.View != nil && c.View.Catalog() != read {
		return false
	}
	for i, column := range relation.Columns {
		if column.Usage != n.Schema()[i].Usage {
			return false
		}
	}
	if c.Anonymous == nil || (c.Kind != SourceAnonymous && c.Kind != SourceMaterialized) ||
		c.Kind == SourceMaterialized && (c.Flat.Width != len(n.Schema()) || c.Flat.Count != len(c.Anonymous)) {
		return false
	}
	return c.Foreign == nil &&
		c.PGSequences == nil &&
		c.Input == nil &&
		c.Nested.Root == nil &&
		c.Nested.Inputs == nil &&
		c.Nested.Stage == nil &&
		c.Inheritance.Segments == nil &&
		c.Inheritance.Pruner == nil &&
		c.RowSecurity.Program == nil &&
		!c.RowSecurity.Denied &&
		c.Heap.ReadLease == nil &&
		c.Heap.PartialMask == nil &&
		len(c.Heap.HashIndexes) == 0 &&
		len(c.Heap.BloomIndexes) == 0 &&
		len(c.IntarrayGiSTIndexes) == 0 &&
		len(c.TrigramIndexes) == 0 &&
		c.trigramScan == nil &&
		len(c.LtreeArrayGiSTIndexes) == 0 &&
		c.ltreeArrayGiSTScan == nil &&
		c.Locks == nil &&
		c.Lineage == nil &&
		c.Nested.Inherited.Mode == 0 &&
		c.Manifest.Ref == (ids.ObjectRef{}) &&
		c.Manifest.Recipe == nil &&
		len(c.Manifest.Checks) == 0 &&
		len(c.Identity.Provenance) == 0 &&
		len(c.Identity.Versions) == 0 &&
		c.Identity.VersionValid == nil &&
		c.Join.Left == nil &&
		c.Join.Right == nil &&
		c.Join.Pairs == nil &&
		c.Join.invocationLineage == nil &&
		len(c.Identity.PhysicalRefs) == 0 &&
		len(c.Presence.Slots) == 0 &&
		len(c.Identity.Occurrences) == 0 &&
		c.Heap.Committed == nil &&
		c.Heap.Own == nil &&
		c.Heap.Repaired == nil &&
		c.Heap.Headers == nil &&
		c.Identity.RawXmax == nil &&
		c.Heap.Visible == nil &&
		!c.Heap.NeedsBirthFilter &&
		c.Flat.Values == nil &&
		c.Layout == nil &&
		c.Scratch == nil &&
		c.Inheritance.Ends == nil &&
		c.Window.Values == nil &&
		c.Window.Indices == nil &&
		c.Presence.Count == 0 &&
		c.Presence.Constant == nil &&
		c.Presence.flat == nil &&
		!c.Flat.projectionPending
}

func (s *State) associationCall(e expr.Expr) bool {
	return s.associationRoot != nil && s.Frame == s.associationRoot.Frame && s.joinRestrictionCall(e)
}

// Restriction shares current-call admission, not association's root/prefix proof.
// It is evaluated during synchronous opening and is never retained on a plan.
func (s *State) joinRestrictionCall(e expr.Expr) bool {
	n, ok := e.(plan.ComparisonExpr)
	if !ok || n.Left == nil || n.Right == nil || n.RoutineRecipeReference != nil || !s.associationContext() {
		return false
	}
	c, current := s.associationEvaluation()
	if !current || c.Frame != s.Frame || n.Source.Frame != s.Frame || n.Occurrence == 0 {
		return false
	}
	formal := func(t *sqltype.Descriptor) ids.OID {
		if t == nil || !t.IsBuiltin() || t.IsDomain() || t.IsArray() {
			return 0
		}
		id := t.ID()
		if id == sqltype.Regclass || id == sqltype.Regtype || id == sqltype.Regrole || sqltype.IsRoutineAlias(id) || sqltype.IsOperatorAlias(id) || sqltype.IsRegObjectAlias(id) || sqltype.IsRegTS(id) {
			id = sqltype.Oid
		}
		return ids.OID(id)
	}
	op := n.Operator
	if op == "!=" {
		op = "<>"
	}
	canonical := routine.OperatorRoutine(op, formal(n.Left.ResultUsage().Type), formal(n.Right.ResultUsage().Type))
	p, ok := n.RoutineReference.(*catalog.Procedure)
	if !ok || p == nil || canonical == nil || p.Builtin != canonical || !routine.FmgrBuiltin(p) || p.DeclarationBody != nil {
		return false
	}
	selected, err := routine.ValidateStoredRoutineDescriptor(c.Catalog, p)
	return err == nil && selected.Builtin == canonical && selected.DeclarationBody == nil && selected.Revision() == p.Revision()
}

func validateAssociationOutput(s *State, n *plan.JoinNode) error {
	if n.OutputSlots == nil {
		return nil
	}
	invalid := func() error { return fmt.Errorf("stuntgres: invalid join output permutation") }
	if !s.associationContext() || n.Kind != parser.JoinInner || n.Left == nil || n.Right == nil || len(n.Merges) != 0 ||
		n.CorrelatedRight || n.CorrelationPrefix != 0 || n.CorrelationIdentityPrefix || len(n.Correlations) != 0 || n.PresenceSlot != 0 ||
		n.LeftWidth < 0 || n.RightWidth < 0 || len(n.Left.Schema()) != n.LeftWidth || len(n.Right.Schema()) != n.RightWidth ||
		n.LeftWidth > len(n.Schema()) || n.RightWidth != len(n.Schema())-n.LeftWidth || len(n.OutputSlots) != len(n.Schema()) || queryHasMandatoryPhysicalFrontier(n, s.Source) {
		return invalid()
	}
	seen := make([]bool, len(n.OutputSlots))
	for i, slot := range n.OutputSlots {
		if slot < 0 || slot >= len(seen) || seen[slot] {
			return invalid()
		}
		seen[slot] = true
		columns, index := n.Left.Schema(), slot
		if slot >= n.LeftWidth {
			columns, index = n.Right.Schema(), slot-n.LeftWidth
		}
		if n.Schema()[i].Usage != columns[index].Usage {
			return invalid()
		}
	}
	return nil
}
