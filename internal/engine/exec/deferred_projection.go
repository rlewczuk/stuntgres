package exec

import (
	"context"
	"slices"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/functions"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// A simple FROM subquery or view has no evaluation boundary of its own: its
// computed outputs are evaluated where the enclosing query reads them, for the
// rows that reach that read. deferredProjection is the execution-private
// producer of such outputs. Each published row carries untyped cells that
// borrow the admitted input row; the reading frame resolves them.
type deferredProjection struct {
	project *plan.ProjectNode
	*deferredFields
	evaluation Context
	rows       []sqltype.DeferredRow // Unused tail of the current allocation.
	allocated  int
}

// deferredFields is the analysis of one projection; nil fields means that the
// projection is evaluated as a whole.
type deferredFields struct {
	fields          []deferredField
	deferred, outer bool
}

type deferredField struct {
	// slot is the input column that the field only relabels, or -1.
	slot     int
	deferred bool
	// strict fields are NULL whenever their input row is null-extended, so
	// evaluation may follow an enclosing outer join.
	strict bool
	inputs []int // Strict fields: the input columns, which may be non-strict cells.
	// routine fields call catalog routines, whose effects a repeated read repeats.
	routine bool
	unread  bool
	// outer fields read an enclosing FROM item as well.
	outer bool
}

// deferral is shared by one projection and the FROM subqueries and views below
// it. active means that some producer publishes unevaluated fields in its rows.
type deferral struct {
	active bool
	*deferralAnalysis
}

// deferralAnalysis depends only on the immutable plan; the invocations of a
// subquery share it through their execution owner.
type deferralAnalysis struct {
	fields map[deferredKey]*deferredFields
}

type deferredKey struct {
	project *plan.ProjectNode
	whole   bool
	demand  *bool // Identifies the reading FROM item.
}

func (s *State) sharedDeferral() *deferral {
	if s.deferral == nil {
		var analysis *deferralAnalysis
		if owner := s.hashOwner; owner != nil && owner != s {
			analysis = owner.sharedDeferral().deferralAnalysis
		} else {
			analysis = &deferralAnalysis{}
		}
		s.deferral = &deferral{deferralAnalysis: analysis}
	}
	return s.deferral
}

func (s *State) deferring() bool { return s.deferral != nil && s.deferral.active }

// enclose gives inner, a FROM subquery or view of s, the demand of its reader,
// which whole recorded when that leaf was opened.
func (s *State) enclose(inner *State, whole bool) {
	inner.deferral, inner.enclosed, inner.enclosingWhole = s.sharedDeferral(), true, whole
}

// openProjectDemand records whether n reads each field of each admitted row of
// its inputs. Nothing is then gained by deferring their evaluation.
func (s *State) openProjectDemand(n *plan.ProjectNode) {
	s.project, s.lateral = n, nil
	if s.whole = !s.enclosed || s.enclosingWhole; !s.whole {
		return
	}
	leaf := projectionLeaf(n)
	join, lateral := leaf.(*plan.JoinNode)
	s.whole = leaf != nil && !lateral
	if lateral {
		s.lateral = join
	}
}

// projectionLeaf returns the input whose rows all reach n and its unconditional
// reads: a FROM leaf or, for its dependent side, a lateral join. Otherwise nil.
func projectionLeaf(n *plan.ProjectNode) plan.Node {
	conditional := false
	inspect := func(expression expr.Expr) {
		plan.WalkExpression(expression, func(node expr.Expr) {
			switch node.(type) {
			case plan.CaseExpr, plan.ConditionalExpr, plan.SubqueryExpr, plan.FieldExpr:
				conditional = true
			}
		})
	}
	var node plan.Node = n
	for !conditional {
		plan.QueryExpressions(node, inspect)
		switch n := node.(type) {
		case *plan.ProjectNode:
			node = n.Child
		case *plan.SortNode:
			node = n.Child
		case *plan.LimitNode:
			node = n.Child
		case *plan.DistinctNode:
			node = n.Child
		case *plan.AggregateNode:
			for _, call := range n.Calls {
				conditional = conditional || call.Filter != nil
			}
			node = n.Child
		case *plan.JoinNode:
			if !conditional && n.CorrelatedRight && n.Predicate == nil && (n.Kind == parser.JoinInner || n.Kind == parser.JoinLeft) {
				return n
			}
			return nil
		case *plan.SourceNode, *plan.DerivedNode:
			if !conditional {
				return node
			}
			return nil
		default:
			return nil
		}
	}
	return nil
}

// newDeferredProjection returns nil when the projection must be evaluated as a
// whole. Opening must follow the inner stage, whose evaluation it copies.
// demand, if known, marks the fields that some reader names. canonical is the
// retained plan node of project, whose restricted copies last one opening.
func newDeferredProjection(state *State, whole bool, canonical, project *plan.ProjectNode, inner *Stage, demand []bool) *deferredProjection {
	if whole && !slices.Contains(demand, false) {
		return nil
	}
	shared := state.sharedDeferral()
	key := deferredKey{project: canonical, whole: whole}
	if len(demand) != 0 {
		key.demand = &demand[0]
	}
	analysis := shared.fields[key]
	if analysis == nil {
		analysis = analyzeDeferredFields(project, inner, demand, whole)
		if shared.fields == nil {
			shared.fields = make(map[deferredKey]*deferredFields)
		}
		shared.fields[key] = analysis
	}
	if analysis.fields == nil {
		return nil
	}
	p := &deferredProjection{project: project, deferredFields: analysis, evaluation: inner.Evaluation}
	if analysis.outer {
		// The enclosing invocation advances its borrowed frames while joined
		// rows of this invocation remain readable.
		p.evaluation.Outer = retainInvocationFrames(p.evaluation.Outer)
	}
	shared.active = shared.active || analysis.deferred
	return p
}

func analyzeDeferredFields(project *plan.ProjectNode, inner *Stage, demand []bool, whole bool) *deferredFields {
	result := &deferredFields{}
	if !simpleProjection(project) {
		return result
	}
	frame, carried := inner.Evaluation.Frame, false
	fields := make([]deferredField, len(inner.Expressions))
	for i, expression := range inner.Expressions {
		field := &fields[i]
		field.slot = -1
		field.unread = i < len(demand) && !demand[i]
		if whole && !field.unread {
			continue
		}
		switch e := expression.(type) {
		case plan.LiteralExpr, plan.ParameterExpr:
			continue
		case plan.ColumnExpr:
			if e.Virtual == nil && !e.MergeSource && e.Scope == 1 && e.Frame == frame {
				field.slot = e.Slot
				carried = true
				continue
			}
		}
		// A subquery reads only this frame when no frame encloses it.
		local, ok := deferrableExpression(expression, frame, func(plan.SubqueryExpr) bool { return inner.Evaluation.Outer == nil })
		if !ok {
			continue
		}
		field.deferred, field.outer = true, !local
		if field.strict = local && strictProjection(expression); field.strict {
			plan.WalkExpression(expression, func(node expr.Expr) {
				if column, ok := node.(plan.ColumnExpr); ok {
					field.inputs = append(field.inputs, column.Slot)
				}
			})
		}
		field.routine = callsRoutine(expression)
		result.deferred, result.outer = true, result.outer || !local
	}
	if carried || result.deferred {
		result.fields = fields
	}
	return result
}

// simpleProjection reports whether the subquery under an enclosing FROM has no
// barrier that fixes when its target list is evaluated.
func simpleProjection(project *plan.ProjectNode) bool {
	if project.CTEOwner || project.FrozenValues || project.RuleInvocation || project.HasTargetSet {
		return false
	}
	for _, expression := range project.Expressions {
		if volatileExpression(expression) {
			return false
		}
	}
	node := project.Child
	for {
		switch n := node.(type) {
		case *plan.FilterNode:
			node = n.Child
		case *plan.SourceNode, *plan.JoinNode, *plan.DerivedNode, *plan.SingletonNode, *plan.ValuesNode, *plan.FunctionFromNode, *plan.NamedRelationScanNode:
			return true
		case *plan.ProjectNode:
			return n.FrozenValues
		default:
			return false
		}
	}
}

func volatileExpression(expression expr.Expr) bool {
	if expression.Properties().Volatility == expr.Volatile {
		return true
	}
	found := false
	plan.WalkExpression(expression, func(node expr.Expr) {
		query, ok := node.(plan.SubqueryExpr)
		if !ok || query.QueryPlan == nil || found {
			return
		}
		plan.VisitExecutableQuery(query.QueryPlan.Root, func(plan.Node) {}, func(inner expr.Expr) {
			found = found || inner.Properties().Volatility == expr.Volatile
		})
	})
	return found
}

// deferrableExpression accepts an expression whose value depends only on its
// input row, on enclosing column frames and on the statement. local reports
// that it reads no enclosing frame.
func deferrableExpression(expression expr.Expr, frame uint32, query func(plan.SubqueryExpr) bool) (local, ok bool) {
	if expression.Properties().DomainDependent {
		return false, false
	}
	// Each stage-dependent node but a subquery is refused below.
	local, ok = true, true
	plan.WalkExpression(expression, func(node expr.Expr) {
		switch e := node.(type) {
		case plan.ColumnExpr:
			if e.Virtual != nil || e.MergeSource {
				ok = false
			}
			local = local && e.Scope == 1 && e.Frame == frame
		case plan.RowExpr:
			// Whole rows read the presence flags of the admitted occurrence.
			if e.PresenceSlot != 0 || e.MergeSource || e.ReturningWhole || e.RuleSide != 0 {
				ok = false
			}
		case plan.SubqueryExpr:
			ok = ok && query(e)
		case plan.SystemAttributeExpr, plan.GroupExpr, plan.GroupingExpr, plan.AggregateExpr, *plan.WindowExpr,
			plan.CachedOrderExpr, plan.ReturningColumnExpr, plan.ReturningWholeRowExpr, plan.MergeActionExpr, plan.UpdateOutputExpr,
			plan.DomainValueExpr, plan.AssignmentValueExpr, plan.ViewQualificationExpr:
			ok = false
		case plan.LiteralExpr, plan.ParameterExpr, plan.SelectedOperatorExpr, plan.FieldExpr, plan.ArrayExpr, plan.SubscriptExpr, plan.CoercionExpr,
			plan.CollationExpr, plan.ArithmeticExpr, plan.BitwiseExpr, plan.RowComparisonExpr, plan.ScalarArrayComparisonExpr, plan.ComparisonExpr,
			plan.LikeExpr, plan.LogicalExpr, plan.DistinctExpr, plan.NullTestExpr, plan.TruthTestExpr, plan.ConditionalExpr, plan.CaseExpr,
			plan.InstalledTextExpr, plan.ExtensionPathsExpr, plan.EarthCheckExpr, functions.Timezone, expr.Composite:
		default:
			ok = false // Nothing declares what an unlisted node reads.
		}
	})
	return local, ok
}

// strictProjection is conservative: it accepts only operators and conversions
// that PostgreSQL declares strict, over at least one input column.
func strictProjection(expression expr.Expr) bool {
	strict, column := true, false
	plan.WalkExpression(expression, func(node expr.Expr) {
		switch node.(type) {
		case plan.ColumnExpr:
			column = true
		case plan.LiteralExpr, plan.ParameterExpr, plan.ArithmeticExpr, plan.BitwiseExpr, plan.CoercionExpr, plan.CollationExpr, plan.ComparisonExpr, plan.LikeExpr, plan.SelectedOperatorExpr:
		default:
			strict = false
		}
	})
	return strict && column
}

func callsRoutine(expression expr.Expr) bool {
	found := false
	plan.WalkExpression(expression, func(node expr.Expr) {
		switch e := node.(type) {
		case plan.SQLRoutineExpr, *plan.SQLRoutineExpr:
			found = true
		case plan.CoercionExpr:
			found = found || e.Plan.EvaluationFunctionCount() != 0
		case interface {
			CallRoutineReference() expr.RoutineReference
		}:
			found = found || e.CallRoutineReference() != nil
		}
	})
	return found
}

func retainInvocationFrames(c *Context) *Context {
	if c == nil {
		return nil
	}
	retained := *c
	retained.Row = slices.Clone(c.Row)
	retained.OrderValues = slices.Clone(c.OrderValues)
	retained.Presence = slices.Clone(c.Presence)
	retained.QueryRow.Occurrences = slices.Clone(c.QueryRow.Occurrences)
	retained.QueryRow.Provenance = slices.Clone(c.QueryRow.Provenance)
	retained.Outer = retainInvocationFrames(c.Outer)
	return &retained
}

func (p *deferredProjection) newRow(row []sqltype.Value) *sqltype.DeferredRow {
	if len(p.rows) == 0 {
		p.allocated = min(max(1, p.allocated*2), 64)
		p.rows = make([]sqltype.DeferredRow, p.allocated)
	}
	shared := &p.rows[0]
	p.rows = p.rows[1:]
	shared.Resolver, shared.Row = p, row
	return shared
}

// deferredInput is the admission of one input row, shared by its cells.
type deferredInput struct {
	projection *deferredProjection
	source     *Source
	row        []sqltype.Value
	shared     *sqltype.DeferredRow
}

func (p *deferredProjection) admit(source *Source, row []sqltype.Value) deferredInput {
	return deferredInput{projection: p, source: source, row: row}
}

// cell returns the published cell of one field without evaluating it, or false
// when the field must be evaluated now.
func (in *deferredInput) cell(field int) (sqltype.Value, bool) {
	if in.projection == nil {
		return sqltype.Value{}, false
	}
	f := in.projection.fields[field]
	if !f.deferred {
		if f.slot >= 0 && f.slot < len(in.row) && in.row[f.slot].IsDeferred() {
			return in.row[f.slot], true
		}
		return sqltype.Value{}, false
	}
	if in.shared == nil {
		row := in.row
		switch in.source.Kind {
		case SourceLayout, SourceWindow, SourceInheritance:
			row = slices.Clone(row) // Capture-owned mapping scratch.
		case SourceMaterialized:
			in.source.lent = true
		}
		in.shared = in.projection.newRow(row)
	}
	return sqltype.Deferred(in.shared, field), true
}

func (p *deferredProjection) ResolveDeferred(ctx context.Context, row []sqltype.Value, field int) (sqltype.Value, error) {
	evaluation := &p.evaluation
	savedRow, savedContext := evaluation.Row, evaluation.Context
	defer func() { evaluation.Row, evaluation.Context = savedRow, savedContext }()
	evaluation.setContext(ctx)
	evaluation.Row = row
	value, err := p.project.Expressions[field].Eval(evaluation)
	if err != nil {
		return sqltype.Value{}, err
	}
	return value, ValidateProducedValue(value, p.project.Schema()[field].Usage)
}

// resolveProjected reads a deferred slot of the owner frame. A nested frame
// keeps the value, as PostgreSQL passes it one parameter per outer row; so does
// any reader when repeating the evaluation could not be observed.
func resolveProjected(reader, owner *Context, slot int) (*sqltype.Value, error) {
	cell := &owner.Row[slot]
	row, field := cell.DeferredRow()
	value, err := row.Resolver.ResolveDeferred(reader.Context, row.Row, field)
	if err != nil {
		return nil, err
	}
	if p, ok := row.Resolver.(*deferredProjection); ok && reader == owner && p.fields[field].routine {
		return repeatedValue(value), nil
	}
	*cell = value
	return cell, nil
}

// Inlined, it would move every resolved value to the heap.
//
//go:noinline
func repeatedValue(value sqltype.Value) *sqltype.Value { return &value }

// settleNullable resolves the fields whose value on a null-extended row is not
// NULL by strictness: those are fixed before the join that may extend them. A
// row that the join's own restriction excludes fixes only its lateral fields.
func settleNullable(ctx context.Context, row []sqltype.Value, excluded bool) error {
	for i := range row {
		if !row[i].IsDeferred() {
			continue
		}
		deferred, field := row[i].DeferredRow()
		if p, ok := deferred.Resolver.(*deferredProjection); ok && (p.strictOver(deferred.Row, field) || p.fields[field].unread || excluded && !p.fields[field].outer) {
			continue
		}
		value, err := row[i].ResolveDeferred(ctx)
		if err != nil {
			return err
		}
		row[i] = value
	}
	return nil
}

// strictOver reports whether the flattened expression of a field is strict.
func (p *deferredProjection) strictOver(row []sqltype.Value, field int) bool {
	if !p.fields[field].strict {
		return false
	}
	for _, slot := range p.fields[field].inputs {
		input, inner := row[slot].DeferredRow()
		if input == nil {
			continue
		}
		if q, ok := input.Resolver.(*deferredProjection); !ok || !q.strictOver(input.Row, inner) {
			return false
		}
	}
	return true
}

func settleRow(ctx context.Context, row []sqltype.Value) error {
	for i := range row {
		if row[i].IsDeferred() {
			value, err := row[i].ResolveDeferred(ctx)
			if err != nil {
				return err
			}
			row[i] = value
		}
	}
	return nil
}

// settleSlot resolves one slot of a captured row in the storage that owns it,
// through the layouts that only map it.
func (s *Source) settleSlot(ctx context.Context, index, slot int) error {
	if index == AbsentQueryIndex {
		return nil
	}
	switch s.Kind {
	case SourceLayout:
		if s.Layout[slot] < 0 {
			return nil
		}
		return s.Input.settleSlot(ctx, s.InputIndex(index), s.Layout[slot])
	case SourceWindow:
		if slot >= len(s.Scratch)-s.Window.width {
			return nil
		}
		return s.Input.settleSlot(ctx, s.InputIndex(index), slot)
	case SourceMaterialized:
		if s.Anonymous == nil {
			return settleRow(ctx, s.Row(index)[slot:slot+1])
		}
	}
	return nil
}

// dropDeferred clears the fields that no reader of a retained result names.
func (s *Source) dropDeferred() {
	for source := s; source != nil; source = source.Input {
		for i := range source.Flat.Values {
			if source.Flat.Values[i].IsDeferred() {
				source.Flat.Values[i] = sqltype.Value{}
			}
		}
	}
}
