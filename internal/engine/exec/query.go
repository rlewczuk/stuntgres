package exec

import (
	"context"
	"fmt"
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"

	"stuntgres/internal/sqltype"
)

type RowCursor interface {
	Schema() []catalog.Column
	Next(context.Context, []sqltype.Value) (bool, error)
	Close() error
}

type RowResult interface {
	RowCursor
	RegclassText(sqltype.Value) (string, error)
	OutputEnvironment() sqltype.OutputEnvironment
}

func QueryPredicateRejectsAll(c *Context, expr expr.Expr) (bool, error) {
	value, known, err := plan.QueryPredicateProofValue(c, expr)
	if err != nil || !known {
		return false, err
	}
	truth, err := plan.TruthOf(value)
	return err == nil && truth != plan.True, err
}

// Unlike a bool sort callback, every comparison can stop production with its
// original error. One scratch buffer serves every merge level.
func MergeQueryIndices(ctx context.Context, indices []int, compare func(int, int) (int, error)) error {
	if err := sampleCheckpoint(ctx); err != nil {
		return err
	}
	if len(indices) < 2 {
		return nil
	}
	scratch := make([]int, len(indices))
	var merge func(int, int) error
	merge = func(lo, hi int) error {
		if err := sampleCheckpoint(ctx); err != nil {
			return err
		}
		if hi-lo < 2 {
			return nil
		}
		mid := lo + (hi-lo)/2
		if err := merge(lo, mid); err != nil {
			return err
		}
		if err := merge(mid, hi); err != nil {
			return err
		}
		i, j, k := lo, mid, lo
		for i < mid && j < hi {
			if err := sampleCheckpoint(ctx); err != nil {
				return err
			}
			order, err := compare(indices[i], indices[j])
			if err != nil {
				return err
			}
			if err := sampleCheckpoint(ctx); err != nil {
				return err
			}
			if order <= 0 {
				scratch[k] = indices[i]
				i++
			} else {
				scratch[k] = indices[j]
				j++
			}
			k++
		}
		if err := sampleCheckpoint(ctx); err != nil {
			return err
		}
		k += copy(scratch[k:hi], indices[i:mid])
		copy(scratch[k:hi], indices[j:hi])
		copy(indices[lo:hi], scratch[lo:hi])
		return sampleCheckpoint(ctx)
	}
	return merge(0, len(indices))
}

// SELECT and INSERT settle residual qualified marks at the eager publication
// frontier. A nested scalar bridge is not a publication frontier.
func OpenQueryProjectStage(ctx context.Context, state *State, project *plan.ProjectNode) (Stage, error) {
	if err := state.validateRoutineSourceCatalog(); err != nil {
		if canceled := ctx.Err(); canceled != nil {
			err = canceled
		}
		return Stage{}, state.FinishSources(err)
	}
	child, err := OpenNode(ctx, state, project)
	if err != nil {
		return Stage{}, state.FinishSources(err)
	}
	settled, err := SettlePendingQueryMarks(ctx, state, project.Child, child)
	if err != nil {
		_ = child.Close()
		return Stage{}, state.FinishSources(err)
	}
	if state.SourceMode != SourceBorrowed {
		finish := settled.Finish
		settled.Finish = func() error {
			var failure error
			if finish != nil {
				failure = finish()
			}
			return state.FinishSources(failure)
		}
	}
	return settled, nil
}

func Finalize(ctx context.Context, root plan.Node, source *Source, parameters []sqltype.Value) (RowResult, int, error) {
	AdmitScan(root, source)
	return finalizeAdmittedQuery(ctx, root, source, parameters, 0)
}

func finalizeAdmittedQuery(ctx context.Context, root plan.Node, source *Source, parameters []sqltype.Value, foreignMaximum int) (RowResult, int, error) {
	keep := false
	defer func() {
		_ = FinishForeignSources(ctx, source)
		if !keep {
			source.Close()
		}
	}()
	project, ok := root.(*plan.ProjectNode)
	if !ok {
		return nil, 0, fmt.Errorf("stuntgres: query lacks final projection")
	}
	state := &State{Source: source, SourceMode: SourceReusable, Parameters: parameters, Locking: source.Locks != nil, HashFilter: HashQueryFilter(root)}
	if InParallelOperation(ctx) {
		state.ExecutionContext = ctx
	}
	state.foreignParallelMaximum = foreignMaximum
	defer state.ReleaseMemberships()
	if host := source.LiveHost(); host != nil {
		state.Input, state.Output = host.Environments()
	}
	stage, err := OpenQueryProjectStage(ctx, state, project)
	if err != nil {
		return nil, 0, err
	}
	defer stage.Close()
	if err := stage.Drain(ctx); err != nil {
		return nil, 0, err
	}
	r := NewFinalRows(project.Schema(), stage.Count())
	r.Output = state.Output
	var slots []int
	direct := true
	frame := project.Frame
	if frame == 0 {
		frame = 1
	}
	for _, expr := range project.Expressions {
		column, ok := expr.(plan.ColumnExpr)
		if !ok || column.Virtual != nil {
			direct = false
			break
		}
		if column.Scope != 1 || column.Frame != frame || column.Slot < 0 || column.Slot >= len(project.Child.Schema()) {
			return nil, 0, fmt.Errorf("stuntgres: invalid query projection frame")
		}
	}
	width := len(project.Schema())
	if width != len(project.Expressions) {
		return nil, 0, fmt.Errorf("stuntgres: invalid query projection width")
	}
	if !direct {
		r.Values = make([]sqltype.Value, r.Count*width)
	}
	if direct {
		slots = make([]int, len(project.Expressions))
		for i, expr := range project.Expressions {
			slots[i] = expr.(plan.ColumnExpr).Slot
		}
		evaluation := state.Evaluation(ctx)
		for i := range r.Count {
			if err := ctx.Err(); err != nil {
				return nil, 0, err
			}
			if state.deferring() {
				for _, slot := range slots {
					if err := stage.Source.settleSlot(ctx, stage.Index(i), slot); err != nil {
						return nil, 0, err
					}
				}
			}
			evaluation.BindQueryRow(stage.Source, stage.Index(i))
			for j, expr := range project.Expressions {
				value, err := expr.Eval(&evaluation)
				if err != nil {
					return nil, 0, err
				}
				if !value.ValidResult(r.Columns[j].Usage) {
					return nil, 0, fmt.Errorf("stuntgres: invalid finalized query value")
				}
			}
		}
	} else {
		for i := range r.Count {
			present, err := stage.Next(ctx, r.Values[i*width:(i+1)*width])
			if err != nil {
				return nil, 0, err
			}
			if !present {
				return nil, 0, fmt.Errorf("stuntgres: early projection EOF")
			}
		}
	}
	selection := stage.Selection
	if stage.Permutation != nil && direct {
		// Final physical output identity is distinct from sort-cache identity.
		selection = stage.Permutation
		if stage.Selection != nil {
			for i, occurrence := range selection {
				selection[i] = stage.Selection[occurrence]
			}
		}
	}
	stageSource := stage.Source
	if err := stage.Close(); err != nil {
		return nil, 0, err
	}
	if err := FinishForeignSources(ctx, source); err != nil {
		return nil, 0, err
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	if direct && r.Count > 0 {
		if state.deferring() {
			// Unevaluated fields borrow producers that do not cross this boundary.
			stageSource.dropDeferred()
		}
		r.Source, r.Selection, r.Slots = stageSource, selection, slots
		keep = true
		if stageSource != source && !querySourceRetains(stageSource, source) {
			if querySourceRetains(source, stageSource) {
				r.owner = source
				detachQuerySource(source)
			} else {
				source.Close()
			}
		}
	}
	if !direct || r.Count == 0 {
		stageSource.Close()
	}
	detachQuerySource(stageSource)
	return r, r.Count, nil
}

func querySourceRetains(source, target *Source) bool {
	if source == target {
		return true
	}
	if source == nil {
		return false
	}
	if querySourceRetains(source.Input, target) {
		return true
	}
	for _, child := range source.Sources {
		if child != source && querySourceRetains(child, target) {
			return true
		}
	}
	return false
}
