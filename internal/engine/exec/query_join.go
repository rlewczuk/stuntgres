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
	var correlationRow []sqltype.Value
	var correlationMoves []presenceCopy
	var correlationPresence []bool
	correlation := state.Evaluation(nil)
	correlation.Context = nil
	if n.CorrelatedRight {
		correlationRow = make([]sqltype.Value, n.CorrelationPrefix+n.LeftWidth)
		correlation.Frame = n.Frame
		correlation.Row = correlationRow
		correlation.PresenceSlots = left.Source.Presence.Slots
		if n.CorrelationPrefix > 0 || n.CorrelationIdentityPrefix {
			// Prefix and local-left slots share the bound query frame but
			// may have different packed indices. Compile their union once.
			prefix := Source{Presence: SourcePresence{Slots: state.Invocation.PresenceSlots}}
			layout := Source{}
			correlationMoves, correlationPresence = joinPresence(&layout, &prefix, left.Source, 0)
			correlation.PresenceSlots = layout.Presence.Slots
			correlation.Presence = correlationPresence
		}
	}
	invocation := *state
	invocation.foreignOwner = foreignOwner
	if n.CorrelatedRight {
		invocation.whole = state.lateral == n && n.Predicate == nil
		invocation.SourceMode = state.subquerySourceMode()
		invocation.Invocation = &correlation
		invocation.inheritAsyncAdmission(state)
	}
	rightIdentity := false
	frame := make([]sqltype.Value, width)
	source := &Source{Flat: FlatRows{Width: width}, Kind: SourceMaterialized, Authority: state.Source.Authority, Host: state.Source.Host}
	presenceMoves, presence := joinPresence(source, left.Source, right.Source, n.PresenceSlot)
	locking := queryLocking(state)
	identity := retainsQueryIdentity(state)
	if identity {
		source.Identity.Occurrences = AppendQueryOccurrences(source.Identity.Occurrences, left.Source)
		source.Identity.Occurrences = AppendQueryOccurrences(source.Identity.Occurrences, right.Source)
	}
	if locking && state.Source.Locks != nil && !n.CorrelatedRight {
		source.Join.Left, source.Join.Right = left.Source, right.Source
	}
	out := Stage{Source: source, Columns: n.Schema(), Selection: []int{}}
	if len(left.Pending)+len(right.Pending) > 0 {
		out.Pending = make([]queryPendingMark, len(left.Pending)+len(right.Pending))
		copy(out.Pending, left.Pending)
		copy(out.Pending[len(left.Pending):], right.Pending)
	}
	evaluation := state.Evaluation(nil)
	evaluation.Context = nil
	evaluation.Row = frame
	if identity {
		evaluation.QueryRow.Occurrences = source.Identity.Occurrences
		evaluation.QueryRow.Provenance = make([]int, 0, len(source.Identity.Occurrences))
	}
	bindIdentity := func(li, ri int) {
		if identity {
			evaluation.QueryRow.Provenance = AppendQueryProvenance(evaluation.QueryRow.Provenance[:0], left.Source, li)
			evaluation.QueryRow.Provenance = AppendQueryProvenance(evaluation.QueryRow.Provenance, right.Source, ri)
		}
	}
	evaluation.PresenceSlots, evaluation.Presence = source.Presence.Slots, presence
	predicate := n.Predicate
	var hash *joinHash
	var memoKeys []expr.Expr
	if !state.Methods.NoHashJoin {
		hash, predicate = newJoinHash(n, &evaluation)
		if hash != nil && hash.generalized {
			// Keep the private predicate and its memo ownership even if the
			// right build fails and execution stays on the ordinary scan.
			memoKeys = hash.left
		}
	}
	qualification := NewQualification(predicate)
	out.Finish = func() error {
		clearJoinKeyMemos(memoKeys)
		err := left.Close()
		other := right.Close()
		if err != nil {
			return err
		}
		return other
	}
	var candidates []int
	candidate, scan := 0, true
	probeAfterFirst := false
	leftOccurrence, rightOccurrence := -1, 0
	leftMatched, tail := false, false
	var rightMatched []bool
	preserveLeft := n.Kind == parser.JoinLeft || n.Kind == parser.JoinFull
	preserveRight := n.Kind == parser.JoinRight || n.Kind == parser.JoinFull
	nullableLeft, nullableRight := preserveRight, preserveLeft
	if state.reduced[canonicalJoin(n)] {
		nullableLeft, nullableRight = false, false
	}
	nullFrame := func(start, count int) {
		for i := start; i < start+count; i++ {
			frame[i] = sqltype.ResultNull(n.Schema()[i].Usage)
		}
	}
	emit := func(ctx context.Context, out *Stage, li, ri int) (bool, error) {
		evaluation.setContext(ctx)
		bindIdentity(li, ri)
		fillJoinPresence(presence, presenceMoves, left.Source.PresenceRow(li), right.Source.PresenceRow(ri))
		for k, expr := range n.Merges {
			value, err := expr.Eval(&evaluation)
			if err != nil {
				return false, err
			}
			if err := ValidateProducedValue(value, n.Schema()[n.LeftWidth+n.RightWidth+k].Usage); err != nil {
				return false, err
			}
			if err := sampleCheckpoint(ctx); err != nil {
				return false, err
			}
			frame[n.LeftWidth+n.RightWidth+k] = value
		}
		maxInt := int(^uint(0) >> 1)
		if source.Flat.Count == maxInt || len(source.Flat.Values) > maxInt-width || len(source.Presence.flat) > maxInt-len(presence) {
			return false, fmt.Errorf("stuntgres: join result is too large")
		}
		if n.OutputSlots == nil {
			source.Flat.Values = appendFlat(source.Flat.Values, frame...)
		} else {
			base := len(source.Flat.Values)
			source.Flat.Values = growFlat(source.Flat.Values, width)[:base+width]
			for i, slot := range n.OutputSlots {
				source.Flat.Values[base+i] = frame[slot]
			}
		}
		source.Presence.flat = append(source.Presence.flat, presence...)
		if identity {
			source.Identity.Provenance = append(source.Identity.Provenance, evaluation.QueryRow.Provenance...)
		}
		if locking && state.Source.Locks != nil {
			source.Identity.Versions = AppendQueryVersions(source.Identity.Versions, left.Source, li, state.Source.Locks)
			source.Identity.Versions = AppendQueryVersions(source.Identity.Versions, right.Source, ri, state.Source.Locks)
			if !n.CorrelatedRight {
				source.Join.Pairs = append(source.Join.Pairs, QueryPair{Left: li, Right: ri})
			}
		}
		if identity && n.CorrelatedRight {
			source.Join.invocationLineage = append(source.Join.invocationLineage, queryInvocationLineage{left.Source, right.Source, li, ri})
		}
		out.Selection = append(out.Selection, source.Flat.Count)
		source.Flat.Count++
		return true, ctx.Err()
	}
	out.Produce = func(ctx context.Context, out *Stage) (bool, error) {
		defer func() {
			evaluation.Context = nil
			correlation.Context = nil
		}()
		for {
			if err := sampleCheckpoint(ctx); err != nil {
				return false, err
			}
			if !tail && leftOccurrence < 0 {
				i, present, err := left.NextOccurrence(ctx)
				if err != nil {
					return false, err
				}
				if !present {
					if !preserveRight {
						return false, nil
					}
					tail, rightOccurrence = true, 0
					nullFrame(0, n.LeftWidth)
				} else {
					leftOccurrence, rightOccurrence, leftMatched = i, 0, false
					row := left.Source.Row(left.Index(i))
					if len(row) != n.LeftWidth {
						return false, fmt.Errorf("stuntgres: invalid left join frame")
					}
					if nullableLeft && state.deferring() {
						if err := settleNullable(ctx, row, false); err != nil {
							return false, err
						}
					}
					copy(frame, row)
					if n.CorrelatedRight {
						if err := right.Close(); err != nil {
							return false, err
						}
						correlation.setContext(ctx)
						if n.CorrelationPrefix > 0 {
							copy(correlationRow, state.Invocation.Row[:n.CorrelationPrefix])
						}
						copy(correlationRow[n.CorrelationPrefix:], row)
						if n.CorrelationPrefix > 0 || n.CorrelationIdentityPrefix {
							fillJoinPresence(correlationPresence, correlationMoves, state.Invocation.Presence, left.Source.PresenceRow(left.Index(i)))
						} else {
							correlation.Presence = left.Source.PresenceRow(left.Index(i))
						}
						if identity {
							correlation.QueryRow.Occurrences = correlation.QueryRow.Occurrences[:0]
							correlation.QueryRow.Provenance = correlation.QueryRow.Provenance[:0]
							if n.CorrelationPrefix > 0 || n.CorrelationIdentityPrefix {
								correlation.QueryRow.Occurrences = append(correlation.QueryRow.Occurrences, state.Invocation.QueryRow.Occurrences...)
								correlation.QueryRow.Provenance = append(correlation.QueryRow.Provenance, state.Invocation.QueryRow.Provenance...)
							}
							correlation.QueryRow.Occurrences = AppendQueryOccurrences(correlation.QueryRow.Occurrences, left.Source)
							correlation.QueryRow.Provenance = AppendQueryProvenance(correlation.QueryRow.Provenance, left.Source, left.Index(i))
						}
						right, err = OpenNode(ctx, &invocation, n.Right)
						if err != nil {
							return false, err
						}
						if len(right.Pending) != 0 {
							settled, failure := SettlePendingQueryMarks(ctx, &invocation, n.Right, right)
							if failure != nil {
								right.Close()
								return false, failure
							}
							right = settled
						}
						if identity && !rightIdentity {
							source.Identity.Occurrences = AppendQueryOccurrences(source.Identity.Occurrences, right.Source)
							evaluation.QueryRow.Occurrences = source.Identity.Occurrences
							rightIdentity = true
						}
					}
					if hash != nil && hash.ready {
						if hash.generalized {
							// Demand occurrence zero in the normal scan, with
							// its real right tuple and the original predicate order.
							scan, probeAfterFirst = true, true
						} else {
							candidates, scan, err = hash.candidates(ctx, &evaluation)
							if err != nil {
								return false, err
							}
							candidate = 0
						}
					}
				}
			}
			if probeAfterFirst && rightOccurrence == 1 {
				// If pair zero matched, we already returned it at the
				// ordinary yield boundary. Never probe or visit it again.
				probeAfterFirst = false
				var err error
				candidates, scan, err = hash.candidates(ctx, &evaluation)
				if err != nil {
					return false, err
				}
				candidate = 0
				if len(candidates) != 0 && candidates[0] == 0 {
					candidate = 1
				}
			}
			j, present := rightOccurrence, false
			if !tail && !scan {
				if candidate < len(candidates) {
					j, present = candidates[candidate], true
					candidate++
				}
			} else {
				var err error
				right.observeStart()
				present, err = right.ensure(ctx, rightOccurrence)
				if present {
					right.observeOutput(rightOccurrence)
				}
				right.observeEnd()
				if err != nil {
					return false, err
				}
				if present {
					rightOccurrence++
				}
			}
			if !present {
				if tail {
					return false, nil
				}
				if hash != nil && !hash.ready {
					// The first left row has produced every right occurrence.
					if hash.generalized && rightOccurrence == 0 {
						// Right EOF, not merely an empty hash table (all NULLs).
						hash = nil
					} else {
						built, err := hash.build(ctx, &evaluation, frame, n.LeftWidth, &right, rightOccurrence)
						if err != nil {
							return false, err
						}
						if !built {
							hash = nil
						}
					}
				}
				clearJoinKeyMemos(memoKeys)
				li := left.Index(leftOccurrence)
				leftOccurrence = -1
				if preserveLeft && !leftMatched {
					nullFrame(n.LeftWidth, n.RightWidth)
					return emit(ctx, out, li, AbsentQueryIndex)
				}
				continue
			}
			if preserveRight && j == len(rightMatched) {
				rightMatched = append(rightMatched, false)
			}
			if tail && rightMatched[j] {
				continue
			}
			row := right.Source.Row(right.Index(j))
			if len(row) != n.RightWidth {
				return false, fmt.Errorf("stuntgres: invalid right join frame")
			}
			if hash != nil && !hash.ready && !hash.generalized && len(qualification.conjuncts) == 1 && state.deferring() {
				hash.settleRight(ctx, &right, j, n.LeftWidth) // The only conjunct reads the key.
			}
			copy(frame[n.LeftWidth:], row)
			if nullableRight && state.deferring() {
				evaluation.setContext(ctx)
				if err := qualification.settleNullable(&evaluation, row, n, preserveRight); err != nil {
					return false, err
				}
				copy(frame[n.LeftWidth:], row)
			}
			if tail {
				return emit(ctx, out, AbsentQueryIndex, right.Index(j))
			}
			evaluation.setContext(ctx)
			bindIdentity(left.Index(leftOccurrence), right.Index(j))
			fillJoinPresence(presence, presenceMoves, left.Source.PresenceRow(left.Index(leftOccurrence)), right.Source.PresenceRow(right.Index(j)))
			if predicate != nil {
				matches, err := qualification.matches(&evaluation, state.deferring())
				if err != nil {
					return false, err
				}
				if state.deferring() {
					KeepResolved(row, frame[n.LeftWidth:])
				}
				if !matches {
					continue
				}
			}
			leftMatched = true
			if preserveRight {
				rightMatched[j] = true
			}
			return emit(ctx, out, left.Index(leftOccurrence), right.Index(j))
		}
	}
	return out, nil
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
