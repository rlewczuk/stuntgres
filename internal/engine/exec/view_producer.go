package exec

import (
	"context"
	"fmt"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
)

// Reserve the eventual output row once. Flat exposes only complete published
// tuples, even while Eval runs or a private budget unwinds the caller.
func (s *Source) beginProjection(ordinal int) {
	start := len(s.Flat)
	s.Flat = appendZeroFlat(s.Flat, s.FlatWidth)[:start]
	s.projectionPending, s.projectionOrdinal, s.projectionFields = true, ordinal, 0
}

// s.deferred, if any, leaves its fields for the enclosing readers to evaluate.
func (s *Source) projectPending(ctx context.Context, inner *Stage, schema []catalog.Column) error {
	i := s.projectionOrdinal
	inner.Evaluation.setContext(ctx)
	inner.Evaluation.BindQueryRow(inner.Source, inner.Index(i))
	inner.Evaluation.OrderValues = inner.OrderRow(i)
	start := len(s.Flat)
	row := s.Flat[:start+s.FlatWidth][start:]
	input := s.deferred.admit(inner.Source, inner.Evaluation.Row)
	for s.projectionFields < len(inner.Expressions) {
		if err := sampleCheckpoint(ctx); err != nil {
			return err
		}
		j := s.projectionFields
		if value, ok := input.cell(j); ok {
			row[j] = value
			s.projectionFields++
			continue
		}
		value, err := inner.Expressions[j].Eval(&inner.Evaluation)
		if err != nil {
			return err
		}
		if err := ValidateProducedValue(value, schema[j].Usage); err != nil {
			return err
		}
		// A successful whole field, including typed NULL, must survive the
		// checkpoint following its effects. An Eval error completes no field.
		row[j] = value
		s.projectionFields++
		if err := sampleCheckpoint(ctx); err != nil {
			return err
		}
	}
	return sampleCheckpoint(ctx)
}

func (s *Source) publishProjection() {
	s.Flat = s.Flat[:len(s.Flat)+s.FlatWidth]
	s.FlatCount++
	s.projectionPending, s.projectionOrdinal, s.projectionFields = false, 0, 0
}

func (s *Source) discardProjection() {
	if s.projectionPending {
		start := len(s.Flat)
		clear(s.Flat[:start+s.FlatWidth][start:])
		s.projectionPending, s.projectionOrdinal, s.projectionFields = false, 0, 0
	}
}

func QueryTreeOccurrences(node plan.Node, inputs *Source, dst []int) []int {
	switch n := node.(type) {
	case *plan.SourceNode:
		return AppendQueryOccurrences(dst, QuerySourceAt(inputs, n.Occurrence))
	case *plan.SingletonNode, *plan.ValuesNode, *plan.FunctionFromNode, *plan.WorktableScanNode, *plan.NamedRelationScanNode:
		return dst
	case *plan.JoinNode:
		return QueryTreeOccurrences(n.Right, inputs, QueryTreeOccurrences(n.Left, inputs, dst))
	case *plan.DerivedNode:
		if n.CTE != nil {
			return dst
		}
		return QueryTreeOccurrences(n.Query.Root, inputs, dst)
	case *plan.ProjectNode:
		return QueryTreeOccurrences(n.Child, inputs, dst)
	case *plan.SetProjectNode:
		return QueryTreeOccurrences(n.Child, inputs, dst)
	case *plan.FilterNode:
		return QueryTreeOccurrences(n.Child, inputs, dst)
	case *plan.SortNode:
		return QueryTreeOccurrences(n.Child, inputs, dst)
	case *plan.WindowNode:
		return dst // Windows consume their input and cannot carry row marks.
	case *plan.AggregateNode, *plan.DistinctNode, *plan.DistinctOnNode, *plan.SetNode, *plan.RecursiveUnionNode:
		return dst
	case *plan.RowLockNode:
		return QueryTreeOccurrences(n.Child, inputs, dst)
	case *plan.EvaluationNode:
		return QueryTreeOccurrences(n.Child, inputs, dst)
	case *plan.LimitNode:
		return QueryTreeOccurrences(n.Child, inputs, dst)
	}
	panic("invalid view producer tree")
}

func OpenSourceStage(ctx context.Context, state *State, source *Source, schema []catalog.Column) (Stage, error) {
	return openSourceStage(ctx, state, source, schema, nil)
}

// The actual source node owns foreign occurrence/async identity even when a
// frozen layout wraps its physical source. Keep that identity through Input.
func openSourceStage(ctx context.Context, state *State, source *Source, schema []catalog.Column, node *plan.SourceNode) (Stage, error) {
	if source.Input != nil {
		child, err := openSourceStage(ctx, state, source.Input, schema, node)
		if err != nil {
			return Stage{}, err
		}
		out := ProducingStage(&child, schema)
		out.Source = source
		out.Produce = func(ctx context.Context, out *Stage) (bool, error) {
			i, present, err := child.NextOccurrence(ctx)
			if err != nil || !present {
				return present, err
			}
			out.Selection = append(out.Selection, child.Index(i))
			return true, ctx.Err()
		}
		return out, nil
	}
	if source.Foreign != nil {
		if node == nil {
			return Stage{}, fmt.Errorf("stuntgres: foreign source requires its query occurrence")
		}
		return OpenForeignStage(ctx, state, source, node)
	}
	if source.NestedRoot == nil {
		child := Stage{Source: source, Columns: schema}
		if source.RLS != nil {
			return openRowSecurityStage(ctx, state, child), nil
		}
		return child, nil
	}
	// Materialize the current definition's complete row before an enclosing
	// frozen-slot bridge selects the attributes retained by a dependent view.
	producedSchema := source.NestedRoot.Schema()
	// Explicit borrowed invocations retain the source-owned producer and read
	// its identity range. One-shot/rowstream owners keep required close vetoes.
	out := Stage{Source: source, Columns: schema, scanRange: true, scanEnd: source.FlatCount, Pending: pendingSourceMarks(source, nil)}
	if state.SourceMode != SourceBorrowed {
		out.Finish = func() error {
			source.discardProjection()
			if source.NestedStage != nil {
				return source.NestedStage.Close()
			}
			return nil
		}
	}
	out.Reset = func(ctx context.Context, out *Stage) (bool, error) {
		if source.NestedStage == nil {
			return false, nil
		}
		if source.NestedStage.Terminal != nil {
			return false, source.NestedStage.Terminal
		}
		position := source.NestedStage.Position
		changed, err := source.NestedStage.Rewind(ctx)
		if err != nil {
			return false, err
		}
		if !changed {
			// Retained view rows still own the child's next-uncaptured frontier.
			source.NestedStage.Position = position
			return false, nil
		}
		source.discardProjection()
		if !source.lent {
			clear(source.Flat)
		}
		source.resetFlat()
		out.scanEnd, out.Done = 0, false
		if source.Lineage != nil {
			source.Lineage.Selection = source.Lineage.Selection[:0]
			source.Lineage.cacheOccurrences = source.Lineage.cacheOccurrences[:0]
		}
		return true, nil
	}
	out.onFailure = func(err error) error {
		source.discardProjection()
		if source.NestedStage != nil {
			return source.NestedStage.fail(err)
		}
		return err
	}
	// A borrowed short-circuiting reader replays stable captured rows, resuming
	// only the next-uncaptured frontier until its actual owner completes.
	if source.NestedStage != nil {
		source.NestedStage.projectionOutput = source
		if source.deferred != nil {
			state.sharedDeferral().active = true
		}
		if source.NestedStage.Terminal != nil {
			return Stage{}, source.NestedStage.Terminal
		}
		if _, err := out.Rewind(ctx); err != nil {
			return Stage{}, err
		}
		out.scanEnd = source.FlatCount
	}
	whole := state.whole // Production may follow the opening of the projection.
	var restricted *plan.ProjectNode
	if node != nil {
		restricted = state.restricted[node]
	}
	out.Produce = func(ctx context.Context, out *Stage) (bool, error) {
		if source.NestedStage == nil {
			project, ok := source.NestedRoot.(*plan.ProjectNode)
			if restricted != nil {
				project = restricted
			}
			if !ok {
				return false, fmt.Errorf("stuntgres: view lacks final projection")
			}
			innerState := &State{
				Source:        source.NestedInputs,
				SourceMode:    state.SourceMode,
				Locking:       source.Locks.RowMarked(),
				IdentityReads: state.IdentityReads,
				Input:         state.Input,
				Output:        state.Output,
				inherited:     source.Inherited,
				Retain:        state.Retain || state.SourceMode == SourceBorrowed,
				hashOwner:     state.membershipOwner(),
			}
			innerState.inheritAsyncAdmission(state)
			state.enclose(innerState, whole)
			innerState.sharedReads = state.sharedReads
			inner, err := OpenNode(ctx, innerState, project)
			if err != nil {
				return false, err
			}
			// Local view marks still belong to the enclosing qualification
			// frontier. Foreign marks must settle before this producer consumes
			// their tuple in its projection; otherwise outer EPQ would first
			// observe the stale projected value and then evaluate it again.
			// Keep the reader's complete pending manifest for outer demand.
			pending := pendingForeignQueryMarks(inner.Pending, source.Locks)
			if len(pending) != 0 {
				inner.Pending = pending
				inner, err = SettlePendingQueryMarks(ctx, innerState, project.Child, inner)
				if err != nil {
					return false, err
				}
			}
			for _, expression := range inner.Expressions {
				if expression.Properties().Volatility != expr.Volatile {
					continue
				}
				reset := inner.Reset
				inner.Reset = func(ctx context.Context, stage *Stage) (bool, error) {
					if reset != nil {
						if _, err := reset(ctx, stage); err != nil {
							return false, err
						}
					}
					// Reuse captured physical occurrences, but reevaluate demanded
					// volatile outputs for the next invocation.
					return true, ctx.Err()
				}
				break
			}
			if !source.Barrier {
				source.deferred = newDeferredProjection(state, whole, source.NestedRoot.(*plan.ProjectNode), project, &inner, nil)
			}
			source.NestedStage = &inner
			inner.projectionOutput = source
			if source.Lineage != nil {
				source.Lineage.Stage = inner.Source
				source.Lineage.state = innerState
			}
		}
		inner := source.NestedStage
		defer func() { inner.Evaluation.Context = nil }()
		if !source.projectionPending {
			i, present, err := inner.NextOccurrence(ctx)
			if err != nil || !present {
				return present, err
			}
			source.beginProjection(i)
		}
		if err := source.projectPending(ctx, inner, producedSchema); err != nil {
			return false, err
		}
		i := source.projectionOrdinal
		if source.Lineage != nil {
			lineage := source.Lineage
			lineage.Stage = inner.Source
			lineage.Selection = append(lineage.Selection, inner.Index(i))
			lineage.CacheWidth, lineage.orderValues = inner.CacheWidth, inner.OrderValues
			if inner.CacheWidth != 0 {
				lineage.cacheOccurrences = append(lineage.cacheOccurrences, inner.orderOccurrence(i))
			}
		}
		source.publishProjection()
		out.scanEnd = source.FlatCount
		return true, ctx.Err()
	}
	return out, nil
}
