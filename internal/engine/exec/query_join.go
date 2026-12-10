package exec

import (
	"context"
	"fmt"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

func OpenJoinNode(ctx context.Context, state *State, n *plan.JoinNode) (Stage, error) {
	if err := validateAssociationOutput(state, n); err != nil {
		return Stage{}, err
	}
	foreignOwner := n // Private coercion rewrites must not create new scan owners.
	if n.ScanOwner != nil {
		foreignOwner = n.ScanOwner
	}
	// Admission/preflight is independent of operand population. Opening both
	// children must validate their row-independent coercions even when the
	// other operand yields no candidate; this does not produce either child.
	if n.Predicate != nil {
		evaluation := state.Evaluation(ctx)
		predicate, changed, err := PreflightCoercions(&evaluation, n.Predicate)
		if err != nil {
			return Stage{}, err
		}
		if changed {
			copy := *n
			copy.Predicate = predicate
			n = &copy
		}
	}
	if err := initializeJoinEquality(ctx, n.Predicate, n.LeftWidth); err != nil {
		return Stage{}, err
	}
	defer restrictInputs(state, n, n.Predicate, onReach)()
	left, err := OpenNode(ctx, state, n.Left)
	if err != nil {
		return Stage{}, err
	}
	right := Stage{
		Source:    &Source{Flat: FlatRows{Width: n.RightWidth}, Kind: SourceMaterialized, Authority: state.Source.Authority, Host: state.Source.Host},
		Columns:   n.Right.Schema(),
		Selection: []int{},
	}
	if n.CorrelatedRight {
		establishDeferredPresence(right.Source, n.Right)
	} else {
		right, err = OpenNode(ctx, state, n.Right)
		if err != nil {
			left.Close()
			return Stage{}, err
		}
	}
	width := len(n.Schema())
	if n.LeftWidth < 0 || n.RightWidth < 0 || n.LeftWidth > width || n.RightWidth > width-n.LeftWidth || len(n.Merges) != width-n.LeftWidth-n.RightWidth {
		left.Close()
		right.Close()
		return Stage{}, fmt.Errorf("stuntgres: invalid join frame width")
	}
	if n.Kind != parser.JoinInner {
		settledLeft, failure := SettlePendingQueryMarks(ctx, state, n.Left, left)
		if failure != nil {
			left.Close()
			right.Close()
			return Stage{}, failure
		}
		left = settledLeft
		if !n.CorrelatedRight {
			settledRight, failure := SettlePendingQueryMarks(ctx, state, n.Right, right)
			if failure != nil {
				left.Close()
				right.Close()
				return Stage{}, failure
			}
			right = settledRight
		}
	}
	if n.CorrelatedRight && (n.Kind == parser.JoinRight || n.Kind == parser.JoinFull || n.CorrelationPrefix < 0) {
		left.Close()
		right.Close()
		return Stage{}, fmt.Errorf("stuntgres: invalid correlated join layout")
	}
	if n.CorrelatedRight &&
		(n.CorrelationPrefix > 0 || n.CorrelationIdentityPrefix) &&
		(state.Invocation == nil || state.Invocation.Scope != 1 || state.Invocation.Frame != n.Frame || len(state.Invocation.Row) < n.CorrelationPrefix) {
		left.Close()
		right.Close()
		return Stage{}, fmt.Errorf("stuntgres: missing inherited FROM invocation frame")
	}
	return newJoinRunner(state, n, foreignOwner, left, right, width), nil
}

type joinRunner struct {
	state *State
	node  *plan.JoinNode
	width int

	left   Stage
	right  Stage
	source *Source

	frame         []sqltype.Value
	evaluation    Context
	predicate     expr.Expr
	qualification *Qualification
	memoKeys      []expr.Expr
	presenceMoves []presenceCopy
	presence      []bool

	correlation         Context
	correlationRow      []sqltype.Value
	correlationMoves    []presenceCopy
	correlationPresence []bool
	invocation          State
	rightIdentity       bool

	locking       bool
	identity      bool
	preserveLeft  bool
	preserveRight bool
	nullableLeft  bool
	nullableRight bool

	hash            *joinHash
	candidates      []int
	candidate       int
	scan            bool
	probeAfterFirst bool
	leftOccurrence  int
	rightOccurrence int
	leftMatched     bool
	tail            bool
	rightMatched    []bool
}

func newJoinRunner(state *State, n, foreignOwner *plan.JoinNode, left, right Stage, width int) Stage {
	frame := make([]sqltype.Value, width)
	source := &Source{Flat: FlatRows{Width: width}, Kind: SourceMaterialized, Authority: state.Source.Authority, Host: state.Source.Host}
	presenceMoves, presence := joinPresence(source, left.Source, right.Source, n.PresenceSlot)
	locking := queryLocking(state)
	identity := retainsQueryIdentity(state)
	preserveLeft := n.Kind == parser.JoinLeft || n.Kind == parser.JoinFull
	preserveRight := n.Kind == parser.JoinRight || n.Kind == parser.JoinFull
	nullableLeft, nullableRight := preserveRight, preserveLeft
	if state.reduced[canonicalJoin(n)] {
		nullableLeft, nullableRight = false, false
	}
	r := &joinRunner{
		state:          state,
		node:           n,
		width:          width,
		left:           left,
		right:          right,
		source:         source,
		frame:          frame,
		evaluation:     state.Evaluation(nil),
		predicate:      n.Predicate,
		presenceMoves:  presenceMoves,
		presence:       presence,
		correlation:    state.Evaluation(nil),
		invocation:     *state,
		locking:        locking,
		identity:       identity,
		preserveLeft:   preserveLeft,
		preserveRight:  preserveRight,
		nullableLeft:   nullableLeft,
		nullableRight:  nullableRight,
		scan:           true,
		leftOccurrence: -1,
	}
	r.correlation.Context = nil
	if n.CorrelatedRight {
		r.correlationRow = make([]sqltype.Value, n.CorrelationPrefix+n.LeftWidth)
		r.correlation.Frame = n.Frame
		r.correlation.Row = r.correlationRow
		r.correlation.PresenceSlots = left.Source.Presence.Slots
		if n.CorrelationPrefix > 0 || n.CorrelationIdentityPrefix {
			// Prefix and local-left slots share the bound query frame but
			// may have different packed indices. Compile their union once.
			prefix := Source{Presence: SourcePresence{Slots: state.Invocation.PresenceSlots}}
			layout := Source{}
			r.correlationMoves, r.correlationPresence = joinPresence(&layout, &prefix, left.Source, 0)
			r.correlation.PresenceSlots = layout.Presence.Slots
			r.correlation.Presence = r.correlationPresence
		}
	}
	r.invocation.foreignOwner = foreignOwner
	if n.CorrelatedRight {
		r.invocation.whole = state.lateral == n && n.Predicate == nil
		r.invocation.SourceMode = state.subquerySourceMode()
		r.invocation.Invocation = &r.correlation
		r.invocation.inheritAsyncAdmission(state)
	}
	if r.identity {
		r.source.Identity.Occurrences = AppendQueryOccurrences(r.source.Identity.Occurrences, r.left.Source)
		r.source.Identity.Occurrences = AppendQueryOccurrences(r.source.Identity.Occurrences, r.right.Source)
	}
	if r.locking && state.Source.Locks != nil && !n.CorrelatedRight {
		r.source.Join.Left, r.source.Join.Right = r.left.Source, r.right.Source
	}
	out := Stage{
		Source:    r.source,
		Columns:   n.Schema(),
		Selection: []int{},
		Finish:    r.finish,
		Produce:   r.produce,
	}
	if len(r.left.Pending)+len(r.right.Pending) > 0 {
		out.Pending = make([]queryPendingMark, len(r.left.Pending)+len(r.right.Pending))
		copy(out.Pending, r.left.Pending)
		copy(out.Pending[len(r.left.Pending):], r.right.Pending)
	}
	r.evaluation.Context = nil
	r.evaluation.Row = r.frame
	if r.identity {
		r.evaluation.QueryRow.Occurrences = r.source.Identity.Occurrences
		r.evaluation.QueryRow.Provenance = make([]int, 0, len(r.source.Identity.Occurrences))
	}
	r.evaluation.PresenceSlots, r.evaluation.Presence = r.source.Presence.Slots, r.presence
	if !state.Methods.NoHashJoin {
		r.hash, r.predicate = newJoinHash(n, &r.evaluation)
		if r.hash != nil && r.hash.generalized {
			// Keep the private predicate and its memo ownership even if the
			// right build fails and execution stays on the ordinary scan.
			r.memoKeys = r.hash.left
		}
	}
	r.qualification = NewQualification(r.predicate)
	return out
}

func (r *joinRunner) finish() error {
	clearJoinKeyMemos(r.memoKeys)
	err := r.left.Close()
	other := r.right.Close()
	if err != nil {
		return err
	}
	return other
}

func (r *joinRunner) bindIdentity(li, ri int) {
	if r.identity {
		r.evaluation.QueryRow.Provenance = AppendQueryProvenance(r.evaluation.QueryRow.Provenance[:0], r.left.Source, li)
		r.evaluation.QueryRow.Provenance = AppendQueryProvenance(r.evaluation.QueryRow.Provenance, r.right.Source, ri)
	}
}

func (r *joinRunner) nullFrame(start, count int) {
	for i := start; i < start+count; i++ {
		r.frame[i] = sqltype.ResultNull(r.node.Schema()[i].Usage)
	}
}

func (r *joinRunner) emit(ctx context.Context, out *Stage, li, ri int) (bool, error) {
	n := r.node
	r.evaluation.setContext(ctx)
	r.bindIdentity(li, ri)
	fillJoinPresence(r.presence, r.presenceMoves, r.left.Source.PresenceRow(li), r.right.Source.PresenceRow(ri))
	for k, expr := range n.Merges {
		value, err := expr.Eval(&r.evaluation)
		if err != nil {
			return false, err
		}
		if err := ValidateProducedValue(value, n.Schema()[n.LeftWidth+n.RightWidth+k].Usage); err != nil {
			return false, err
		}
		if err := sampleCheckpoint(ctx); err != nil {
			return false, err
		}
		r.frame[n.LeftWidth+n.RightWidth+k] = value
	}
	maxInt := int(^uint(0) >> 1)
	if r.source.Flat.Count == maxInt || len(r.source.Flat.Values) > maxInt-r.width || len(r.source.Presence.flat) > maxInt-len(r.presence) {
		return false, fmt.Errorf("stuntgres: join result is too large")
	}
	if n.OutputSlots == nil {
		r.source.Flat.Values = appendFlat(r.source.Flat.Values, r.frame...)
	} else {
		base := len(r.source.Flat.Values)
		r.source.Flat.Values = growFlat(r.source.Flat.Values, r.width)[:base+r.width]
		for i, slot := range n.OutputSlots {
			r.source.Flat.Values[base+i] = r.frame[slot]
		}
	}
	r.source.Presence.flat = append(r.source.Presence.flat, r.presence...)
	if r.identity {
		r.source.Identity.Provenance = append(r.source.Identity.Provenance, r.evaluation.QueryRow.Provenance...)
	}
	if r.locking && r.state.Source.Locks != nil {
		r.source.Identity.Versions = AppendQueryVersions(r.source.Identity.Versions, r.left.Source, li, r.state.Source.Locks)
		r.source.Identity.Versions = AppendQueryVersions(r.source.Identity.Versions, r.right.Source, ri, r.state.Source.Locks)
		if !n.CorrelatedRight {
			r.source.Join.Pairs = append(r.source.Join.Pairs, QueryPair{Left: li, Right: ri})
		}
	}
	if r.identity && n.CorrelatedRight {
		r.source.Join.invocationLineage = append(r.source.Join.invocationLineage, queryInvocationLineage{r.left.Source, r.right.Source, li, ri})
	}
	out.Selection = append(out.Selection, r.source.Flat.Count)
	r.source.Flat.Count++
	return true, ctx.Err()
}

func (r *joinRunner) produce(ctx context.Context, out *Stage) (bool, error) {
	defer func() {
		r.evaluation.Context = nil
		r.correlation.Context = nil
	}()
	for {
		if err := sampleCheckpoint(ctx); err != nil {
			return false, err
		}
		if !r.tail && r.leftOccurrence < 0 {
			ok, err := r.nextLeft(ctx)
			if err != nil || !ok {
				return false, err
			}
		}
		j, present, err := r.nextRightCandidate(ctx)
		if err != nil {
			return false, err
		}
		if !present {
			if r.tail {
				return false, nil
			}
			if r.hash != nil && !r.hash.ready {
				// The first left row has produced every right occurrence.
				if r.hash.generalized && r.rightOccurrence == 0 {
					// Right EOF, not merely an empty hash table (all NULLs).
					r.hash = nil
				} else {
					built, err := r.hash.build(ctx, &r.evaluation, r.frame, r.node.LeftWidth, &r.right, r.rightOccurrence)
					if err != nil {
						return false, err
					}
					if !built {
						r.hash = nil
					}
				}
			}
			clearJoinKeyMemos(r.memoKeys)
			li := r.left.Index(r.leftOccurrence)
			r.leftOccurrence = -1
			if r.preserveLeft && !r.leftMatched {
				r.nullFrame(r.node.LeftWidth, r.node.RightWidth)
				return r.emit(ctx, out, li, AbsentQueryIndex)
			}
			continue
		}
		if r.preserveRight && j == len(r.rightMatched) {
			r.rightMatched = append(r.rightMatched, false)
		}
		if r.tail {
			emitted, err := r.emitTail(ctx, out, j)
			if err != nil || emitted {
				return emitted, err
			}
			continue
		}
		row, err := r.prepareRightRow(ctx, j)
		if err != nil {
			return false, err
		}
		r.evaluation.setContext(ctx)
		r.bindIdentity(r.left.Index(r.leftOccurrence), r.right.Index(j))
		fillJoinPresence(r.presence, r.presenceMoves, r.left.Source.PresenceRow(r.left.Index(r.leftOccurrence)), r.right.Source.PresenceRow(r.right.Index(j)))
		if r.predicate != nil {
			matches, err := r.qualification.matches(&r.evaluation, r.state.deferring())
			if err != nil {
				return false, err
			}
			if r.state.deferring() {
				KeepResolved(row, r.frame[r.node.LeftWidth:])
			}
			if !matches {
				continue
			}
		}
		r.leftMatched = true
		if r.preserveRight {
			r.rightMatched[j] = true
		}
		return r.emit(ctx, out, r.left.Index(r.leftOccurrence), r.right.Index(j))
	}
}

func (r *joinRunner) nextLeft(ctx context.Context) (bool, error) {
	i, present, err := r.left.NextOccurrence(ctx)
	if err != nil {
		return false, err
	}
	if !present {
		if !r.preserveRight {
			return false, nil
		}
		r.tail, r.rightOccurrence = true, 0
		r.nullFrame(0, r.node.LeftWidth)
		return true, nil
	}
	r.leftOccurrence, r.rightOccurrence, r.leftMatched = i, 0, false
	row := r.left.Source.Row(r.left.Index(i))
	if len(row) != r.node.LeftWidth {
		return false, fmt.Errorf("stuntgres: invalid left join frame")
	}
	if r.nullableLeft && r.state.deferring() {
		if err := settleNullable(ctx, row, false); err != nil {
			return false, err
		}
	}
	copy(r.frame, row)
	if r.node.CorrelatedRight {
		if err := r.reopenCorrelatedRight(ctx, i, row); err != nil {
			return false, err
		}
	}
	if r.hash != nil && r.hash.ready {
		if r.hash.generalized {
			// Demand occurrence zero in the normal scan, with
			// its real right tuple and the original predicate order.
			r.scan, r.probeAfterFirst = true, true
		} else {
			r.candidates, r.scan, err = r.hash.candidates(ctx, &r.evaluation)
			if err != nil {
				return false, err
			}
			r.candidate = 0
		}
	}
	return true, nil
}

func (r *joinRunner) reopenCorrelatedRight(ctx context.Context, leftOcc int, row []sqltype.Value) error {
	n := r.node
	if err := r.right.Close(); err != nil {
		return err
	}
	r.correlation.setContext(ctx)
	if n.CorrelationPrefix > 0 {
		copy(r.correlationRow, r.state.Invocation.Row[:n.CorrelationPrefix])
	}
	copy(r.correlationRow[n.CorrelationPrefix:], row)
	if n.CorrelationPrefix > 0 || n.CorrelationIdentityPrefix {
		fillJoinPresence(r.correlationPresence, r.correlationMoves, r.state.Invocation.Presence, r.left.Source.PresenceRow(r.left.Index(leftOcc)))
	} else {
		r.correlation.Presence = r.left.Source.PresenceRow(r.left.Index(leftOcc))
	}
	if r.identity {
		r.correlation.QueryRow.Occurrences = r.correlation.QueryRow.Occurrences[:0]
		r.correlation.QueryRow.Provenance = r.correlation.QueryRow.Provenance[:0]
		if n.CorrelationPrefix > 0 || n.CorrelationIdentityPrefix {
			r.correlation.QueryRow.Occurrences = append(r.correlation.QueryRow.Occurrences, r.state.Invocation.QueryRow.Occurrences...)
			r.correlation.QueryRow.Provenance = append(r.correlation.QueryRow.Provenance, r.state.Invocation.QueryRow.Provenance...)
		}
		r.correlation.QueryRow.Occurrences = AppendQueryOccurrences(r.correlation.QueryRow.Occurrences, r.left.Source)
		r.correlation.QueryRow.Provenance = AppendQueryProvenance(r.correlation.QueryRow.Provenance, r.left.Source, r.left.Index(leftOcc))
	}
	var err error
	r.right, err = OpenNode(ctx, &r.invocation, n.Right)
	if err != nil {
		return err
	}
	if len(r.right.Pending) != 0 {
		settled, failure := SettlePendingQueryMarks(ctx, &r.invocation, n.Right, r.right)
		if failure != nil {
			r.right.Close()
			return failure
		}
		r.right = settled
	}
	if r.identity && !r.rightIdentity {
		r.source.Identity.Occurrences = AppendQueryOccurrences(r.source.Identity.Occurrences, r.right.Source)
		r.evaluation.QueryRow.Occurrences = r.source.Identity.Occurrences
		r.rightIdentity = true
	}
	return nil
}

func (r *joinRunner) nextRightCandidate(ctx context.Context) (int, bool, error) {
	if r.probeAfterFirst && r.rightOccurrence == 1 {
		// If pair zero matched, we already returned it at the
		// ordinary yield boundary. Never probe or visit it again.
		r.probeAfterFirst = false
		var err error
		r.candidates, r.scan, err = r.hash.candidates(ctx, &r.evaluation)
		if err != nil {
			return 0, false, err
		}
		r.candidate = 0
		if len(r.candidates) != 0 && r.candidates[0] == 0 {
			r.candidate = 1
		}
	}
	j, present := r.rightOccurrence, false
	if !r.tail && !r.scan {
		if r.candidate < len(r.candidates) {
			j, present = r.candidates[r.candidate], true
			r.candidate++
		}
		return j, present, nil
	}
	r.right.observeStart()
	present, err := r.right.ensure(ctx, r.rightOccurrence)
	if present {
		r.right.observeOutput(r.rightOccurrence)
	}
	r.right.observeEnd()
	if err != nil {
		return 0, false, err
	}
	if present {
		r.rightOccurrence++
	}
	return j, present, nil
}

func (r *joinRunner) prepareRightRow(ctx context.Context, j int) ([]sqltype.Value, error) {
	n := r.node
	row := r.right.Source.Row(r.right.Index(j))
	if len(row) != n.RightWidth {
		return nil, fmt.Errorf("stuntgres: invalid right join frame")
	}
	if r.hash != nil && !r.hash.ready && !r.hash.generalized && len(r.qualification.conjuncts) == 1 && r.state.deferring() {
		r.hash.settleRight(ctx, &r.right, j, n.LeftWidth) // The only conjunct reads the key.
	}
	copy(r.frame[n.LeftWidth:], row)
	if r.nullableRight && r.state.deferring() {
		r.evaluation.setContext(ctx)
		if err := r.qualification.settleNullable(&r.evaluation, row, n, r.preserveRight); err != nil {
			return nil, err
		}
		copy(r.frame[n.LeftWidth:], row)
	}
	return row, nil
}

func (r *joinRunner) emitTail(ctx context.Context, out *Stage, j int) (bool, error) {
	if r.rightMatched[j] {
		return false, nil
	}
	if _, err := r.prepareRightRow(ctx, j); err != nil {
		return false, err
	}
	return r.emit(ctx, out, AbsentQueryIndex, r.right.Index(j))
}

// Rowmarks retain effective versions and recheck pairs. Expression identity
// demand additionally retains provenance, including inherited nested demand.
// A cursor's locator-only manifest does not make a join simply updatable.
func queryLocking(state *State) bool { return state.Locking || state.Source.Locks.RowMarked() }

func retainsQueryIdentity(state *State) bool {
	return queryLocking(state) || state.IdentityReads
}

// Only top-level conjunctive equality keys spanning the two inputs initialize
// a join strategy. Comparisons inside branches remain ordinary scalar demand.
func initializeJoinEquality(ctx context.Context, bound expr.Expr, leftWidth int) error {
	if bound == nil {
		return nil
	}
	if logical, ok := bound.(plan.LogicalExpr); ok && logical.Op == parser.LogicalAnd {
		if err := initializeJoinEquality(ctx, logical.Left, leftWidth); err != nil {
			return err
		}
		return initializeJoinEquality(ctx, logical.Right, leftWidth)
	}
	comparison, ok := bound.(plan.ComparisonExpr)
	if !ok || comparison.Operator != "=" {
		return nil
	}
	side := func(bound expr.Expr) int {
		result := 0
		plan.WalkExpression(bound, func(node expr.Expr) {
			column, ok := node.(plan.ColumnExpr)
			if !ok || column.Scope != 1 {
				return
			}
			value := 1
			if column.Slot < leftWidth {
				value = -1
			}
			if result == 0 {
				result = value
			} else if result != value {
				result = 2
			}
		})
		return result
	}
	left, right := side(comparison.Left), side(comparison.Right)
	if left*right != -1 {
		return nil
	}
	return comparison.Predicate.DemandCollation(ctx)
}

// Each dependent invocation owns a different execution-private right source.
// Keep only identity pointers/ordinals, not duplicate row values or regex state.
type queryInvocationLineage struct {
	left, right           *Source
	leftIndex, rightIndex int
}

func setQueryInvocationLineage(source *Source, index int) {
	if index == AbsentQueryIndex {
		if len(source.Join.invocationLineage) != 0 {
			lineage := source.Join.invocationLineage[0]
			SetQueryLineage(lineage.left, index)
			SetQueryLineage(lineage.right, index)
		}
		return
	}
	lineage := source.Join.invocationLineage[index]
	SetQueryLineage(lineage.left, lineage.leftIndex)
	SetQueryLineage(lineage.right, lineage.rightIndex)
}

func UpdateMatches(eval *Context, predicate expr.Expr) (bool, error) {
	if predicate == nil {
		return true, eval.Context.Err()
	}
	value, err := predicate.Eval(eval)
	if err != nil {
		return false, err
	}
	truth, err := plan.TruthOf(value)
	return truth == plan.True, err
}
