package exec

import (
	"stuntgres/internal/engine/access"
	"stuntgres/internal/engine/authorization"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/extension"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/engine/routine"
	"stuntgres/internal/engine/settings"
	"stuntgres/internal/engine/storage"
	"stuntgres/internal/sqltype"
)

type CapturedTrigramIndex struct {
	Address   ids.ObjectAddress
	Name      string
	Method    catalog.IndexMethod
	Root      *storage.IndexRoot
	Keys      []CapturedTrigramKey
	ReadLease SourceReadLease
}

type CapturedTrigramKey struct {
	Ordinal, Slot int
	Attribute     int32
	Usage         sqltype.Usage
	Bindings      extension.PgTrgmIndexBindings
}

// TrigramQuery is a single physical leaf, optionally filtered and ordered.
// This describes the analyzed shape, not a captured right-hand datum.
type TrigramQuery struct {
	Source           *plan.SourceNode
	Filter           *plan.FilterNode
	Order            *plan.SortNode
	search, distance trigramClause
}

type trigramClause struct {
	usage     sqltype.Usage
	attribute int32
	slot      int
	value     expr.Expr
	procedure *catalog.Procedure
	strategy  int16 // Fixed builtin strategy, or zero for a selected installed operator.
	selected  *catalog.Operator
	reference ids.ObjectRef
	reverse   bool
	threshold string
}

type trigramScan struct {
	source   *plan.SourceNode
	filter   *plan.FilterNode
	order    *plan.SortNode
	clause   trigramClause
	ordinal  int
	strategy int16
}

// The bounded path is a preference for eligible index access when sequential
// scans are discouraged, not an estimate of selectivity or a GiST tree model.
func TrigramQueryFor(root plan.Node, methods settings.PlannerMethods) (q TrigramQuery) {
	if !methods.NoSeqScan || methods.NoIndexScan {
		return q
	}
	project, ok := root.(*plan.ProjectNode)
	if !ok || project.CTEOwner || project.HasTargetSet || project.FrozenValues || project.RuleInvocation {
		return q
	}
	frame := project.Frame
	if frame == 0 {
		frame = 1
	}
	child := project.Child
	if limit, ok := child.(*plan.LimitNode); ok && !limit.PresenceOnly {
		child = limit.Child
	}
	if order, ok := child.(*plan.SortNode); ok && !order.PresenceOnly {
		q.Order, child = order, order.Child
	}
	thresholdSafe := trigramReadOnlyTargets(project.Expressions)
	if evaluation, ok := child.(*plan.EvaluationNode); ok {
		thresholdSafe = thresholdSafe && trigramReadOnlyTargets(evaluation.Expressions)
		child = evaluation.Child
	}
	if filter, ok := child.(*plan.FilterNode); ok {
		q.Filter, child = filter, filter.Child
	}
	q.Source, ok = child.(*plan.SourceNode)
	if !ok || q.Source.Sample != nil {
		return TrigramQuery{}
	}
	if q.Filter != nil {
		q.search = trigramSearchClause(q.Filter, q.Source.Ref, frame)
		if q.search.threshold != "" && !thresholdSafe {
			// A streaming target can change the setting between tuples. Never
			// turn that query into a one-threshold posting probe.
			q.search = trigramClause{}
		}
	}
	if q.Order != nil && len(q.Order.Keys) != 0 && !q.Order.Keys[0].Desc &&
		q.Order.Keys[0].Cache >= 0 && (q.Order.Child == q.Source || q.Filter != nil) {
		q.distance = trigramSelectedClause(q.Order.Keys[0].Expression, q.Source.Ref, frame, true)
	}
	if q.search.value == nil && q.distance.value == nil {
		return TrigramQuery{}
	}
	return q
}

func trigramReadOnlyTargets(nodes []expr.Expr) bool {
	for _, node := range nodes {
		switch e := node.(type) {
		case plan.ColumnExpr:
			if e.Virtual != nil || e.MergeSource {
				return false
			}
		case plan.LiteralExpr, plan.ParameterExpr, plan.CachedOrderExpr:
		default:
			return false
		}
	}
	return true
}

func trigramSearchClause(filter *plan.FilterNode, ref ids.ObjectRef, frame uint32) trigramClause {
	predicate := filter.Predicate
	var c trigramClause
	var col plan.ColumnExpr
	switch e := predicate.(type) {
	case plan.ComparisonExpr:
		if e.Named {
			return c
		}
		column, probe, ok := plan.HashFilterProbe(filter, ref, 1, frame)
		if !ok {
			return c
		}
		col, c.value, c.strategy = column, probe, 11
	case plan.LikeExpr:
		if e.Namespace != "" && e.Namespace != "pg_catalog" || e.CollationIndeterminate() {
			return c
		}
		switch e.Operator {
		case "~~":
			c.strategy = 3
		case "~~*":
			c.strategy = 4
		default:
			return c
		}
		col, _ = e.Left.(plan.ColumnExpr)
		c.value = e.Right
	case functions.Posix:
		if e.Namespace != "" && e.Namespace != "pg_catalog" || e.Provider.Conflict() || e.Provider.Operator() != e.Operator {
			return c
		}
		switch e.Operator {
		case "~":
			c.strategy = 5
		case "~*":
			c.strategy = 6
		default:
			return c
		}
		col, _ = e.Left.(plan.ColumnExpr)
		c.value = e.Right
		if e.Provider.Collation() != col.ResultUsage().Collation {
			return trigramClause{}
		}
	default:
		return trigramSelectedClause(predicate, ref, frame, false)
	}
	if !c.bindOperands(col, ref, frame) {
		return trigramClause{}
	}
	c.procedure, _ = routine.ExpressionRoutineDescriptor(predicate)
	if c.procedure == nil {
		return trigramClause{}
	}
	return c
}

func trigramSelectedClause(node expr.Expr, ref ids.ObjectRef, frame uint32, distance bool) trigramClause {
	e, ok := node.(plan.SelectedOperatorExpr)
	if !ok || e.Operator == nil || e.CollationIndeterminate() {
		return trigramClause{}
	}
	call, ok := e.Provider.(functions.PgTrgm)
	if !ok || call.Validate() != nil || len(call.Args) != 2 {
		return trigramClause{}
	}
	member := functions.PgTrgmMembers[call.Member]
	if member.Distance != distance || (!distance && member.Threshold == "") {
		return trigramClause{}
	}
	c := trigramClause{selected: e.Operator, reference: e.Ref, value: call.Args[1], threshold: member.Threshold}
	col, ok := call.Args[0].(plan.ColumnExpr)
	if !ok {
		col, _ = call.Args[1].(plan.ColumnExpr)
		c.value, c.reverse = call.Args[0], true
	}
	if !c.bindOperands(col, ref, frame) {
		return trigramClause{}
	}
	c.procedure, _ = routine.ExpressionRoutineDescriptor(call)
	if c.procedure == nil || call.Ref.Address != c.procedure.Address() || call.Ref.Domain() != ref.Domain() || call.Ref.Epoch != ref.Epoch ||
		!c.procedure.Origin.Valid(call.Ref.Address) || c.procedure.Origin.Declaration != int(call.Member) {
		return trigramClause{}
	}
	return c
}

func (c *trigramClause) bindOperands(col plan.ColumnExpr, ref ids.ObjectRef, frame uint32) bool {
	origin := col.Origin
	usage := col.ResultUsage()
	if col.Virtual != nil || col.MergeSource || col.Scope != 1 || col.Frame != frame || origin.Domain() != ref.Domain() || origin.Epoch != ref.Epoch ||
		origin.Address.ClassID != ref.Address.ClassID || origin.Address.ObjectID != ref.Address.ObjectID || origin.Address.SubID <= 0 ||
		usage.Type == nil || usage.Type.ID() != sqltype.Text || !usage.Collation.Valid() || usage.Collation.Unicode() || col.CollationIndeterminate() {
		return false
	}
	c.usage, c.attribute, c.slot = usage, origin.Address.SubID, col.Slot
	switch v := c.value.(type) {
	case plan.LiteralExpr:
		return !v.CollationIndeterminate() && v.ResultUsage() == usage && v.Value.Type() == usage.Type
	case plan.ParameterExpr:
		return !v.CollationIndeterminate() && v.ResultUsage() == usage && v.Number > 0
	default:
		return false
	}
}

// Neither declaration checks nor this ACL-only check enters a routine body,
// initializes the module, or reports an error on behalf of the scalar path.
func (c trigramClause) authorized(auth RoutineAccess) bool {
	if c.procedure == nil || !auth.Live() || auth.CatalogOwner == nil || auth.CatalogOwner.Sepgsql != nil {
		return false
	}
	p, err := routine.ValidateRoutineDescriptor(auth.Catalog, auth.Roles, c.procedure)
	if err != nil || !p.Strict || p.SecurityDefiner || p.Configuration != nil || len(p.Body) != 0 || p.DeclarationBody != nil {
		return false
	}
	if c.strategy == 0 && (p.Implementation != extension.StockPgTrgm || extension.StockPgTrgm.ValidateProcedure(auth.Catalog, p) != nil) {
		return false
	}
	return auth.Check(access.Requirement{
		Object:     auth.Catalog.Domain().Ref(auth.Catalog.Epoch(), p.Address()),
		Privileges: authorization.ExecutePrivilege, RoutineACLOnly: true,
	}) == nil
}

func (c trigramClause) operator(read catalog.Read) (ids.OID, bool) {
	if c.reference.Domain() != read.Domain() || c.reference.Epoch != read.Epoch() {
		return 0, false
	}
	op, ok := read.Operator(c.reference.Address)
	if !ok || op != c.selected || op.Function != c.procedure.Address().ObjectID || !op.Origin.Valid(op.Address()) ||
		op.Origin.Installation != c.procedure.Origin.Installation {
		return 0, false
	}
	if !c.reverse {
		return op.Address().ObjectID, true
	}
	other, ok := read.Operator(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: op.Commutator})
	if !ok || other.Commutator != op.Address().ObjectID || other.Extension != op.Extension || other.Left != op.Right ||
		other.Right != op.Left || other.Result != op.Result || !other.Origin.Valid(other.Address()) || other.Origin.Installation != op.Origin.Installation {
		return 0, false
	}
	return other.Address().ObjectID, true
}

func (c trigramClause) match(read catalog.Read, key *CapturedTrigramKey, op ids.OID, purpose byte) int16 {
	if key.Attribute != c.attribute || key.Slot != c.slot || key.Usage != c.usage {
		return 0
	}
	if c.strategy != 0 {
		member := key.Bindings.Strategies[c.strategy]
		if member == nil || member.Purpose != purpose {
			return 0
		}
		builtin, ok := read.Operator(ids.ObjectAddress{ClassID: ids.OperatorClassID, ObjectID: member.Operator})
		if ok && routine.OperatorSeeded(builtin) && builtin.Function == c.procedure.Address().ObjectID {
			return c.strategy
		}
		return 0
	}
	for _, member := range key.Bindings.Strategies {
		if member != nil && member.Operator == op && member.Purpose == purpose {
			return member.Number
		}
	}
	return 0
}

// ChooseTrigramScan is metadata-only and shared with EXPLAIN. Search is one
// whole predicate; the ordering path never grants permission to prune rows.
func ChooseTrigramScan(current plan.ScanDecision, q TrigramQuery, auth RoutineAccess, methods settings.PlannerMethods, indexes []CapturedTrigramIndex) (plan.ScanDecision, trigramScan) {
	if q.Source == nil || !methods.NoSeqScan || methods.NoIndexScan || len(indexes) == 0 {
		return current, trigramScan{}
	}
	choose := func(c trigramClause, purpose byte) (plan.ScanDecision, trigramScan, bool) {
		if c.value == nil || !c.authorized(auth) {
			return current, trigramScan{}, false
		}
		var op ids.OID
		if c.strategy == 0 {
			var ok bool
			op, ok = c.operator(auth.Catalog)
			if !ok {
				return current, trigramScan{}, false
			}
		}
		for _, index := range indexes {
			method := plan.GiSTTrigramCandidates
			if purpose == 'o' {
				if index.Method != catalog.GistMethod {
					continue
				}
				method = plan.GiSTTrigramOrder
			} else if index.Method == catalog.GinMethod {
				if methods.NoBitmapScan {
					continue
				}
				method = plan.GINTrigramCandidates
			}
			for i := range index.Keys {
				key := &index.Keys[i]
				strategy := c.match(auth.Catalog, key, op, purpose)
				if strategy != 0 && (purpose != 'o' || key.Bindings.Support[8] != nil) && (index.Method != catalog.GinMethod || key.Bindings.Support[6] != nil) {
					decision := current
					decision.Method, decision.Index, decision.IndexName = method, index.Address, index.Name
					return decision, trigramScan{source: q.Source, filter: q.Filter, order: q.Order, clause: c, ordinal: key.Ordinal, strategy: strategy}, true
				}
			}
		}
		return current, trigramScan{}, false
	}
	if order, scan, ok := choose(q.distance, 'o'); ok {
		return order, scan
	}
	if current.Method == plan.FullScan {
		if search, scan, ok := choose(q.search, 's'); ok {
			return search, scan
		}
	}
	return current, trigramScan{}
}
