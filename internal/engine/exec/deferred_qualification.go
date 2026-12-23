package exec

import (
	"context"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// Qualification evaluates a WHERE or ON predicate. Over rows with unevaluated
// projected fields, the conjuncts that read none of them decide first, as in
// PostgreSQL's cost order: a conjunct's cost includes its fields' expressions.
type Qualification struct {
	predicate expr.Expr
	conjuncts []qualificationConjunct
}

type qualificationConjunct struct {
	expression expr.Expr
	columns    []plan.ColumnExpr
	query      bool
	// late records, for the current evaluation, that the first pass put the
	// conjunct off: the second must not ask again, as an earlier late
	// conjunct may by then have resolved its fields.
	late bool
}

func NewQualification(predicate expr.Expr) *Qualification {
	q := &Qualification{predicate: predicate}
	q.split(predicate)
	return q
}

func (q *Qualification) split(predicate expr.Expr) {
	if predicate == nil {
		return
	}
	if logical, ok := predicate.(plan.LogicalExpr); ok && logical.Op == parser.LogicalAnd {
		q.split(logical.Left)
		q.split(logical.Right)
		return
	}
	conjunct := qualificationConjunct{expression: predicate}
	plan.WalkExpression(predicate, func(node expr.Expr) {
		switch e := node.(type) {
		case plan.ColumnExpr:
			conjunct.columns = append(conjunct.columns, e)
		case plan.SubqueryExpr:
			conjunct.query = true
		}
	})
	q.conjuncts = append(q.conjuncts, conjunct)
}

// Matches detects the unevaluated fields of the row itself.
func (q *Qualification) Matches(c *Context) (bool, error) {
	if len(q.conjuncts) > 1 {
		for i := range q.conjuncts {
			if q.conjuncts[i].readsCell(c) || q.conjuncts[i].query && deferredRow(c.Row) {
				return q.matches(c, true)
			}
		}
	}
	return UpdateMatches(c, q.predicate)
}

func (q *Qualification) matches(c *Context, deferral bool) (bool, error) {
	if !deferral || len(q.conjuncts) < 2 {
		return UpdateMatches(c, q.predicate)
	}
	for _, late := range [2]bool{false, true} {
		for i := range q.conjuncts {
			conjunct := &q.conjuncts[i]
			if !late {
				conjunct.late = conjunct.readsDeferred(c)
			}
			if conjunct.late != late {
				continue
			}
			matches, err := UpdateMatches(c, conjunct.expression)
			if err != nil || !matches {
				return false, err
			}
		}
	}
	return true, c.Context.Err()
}

// settleNullable fixes the non-strict fields of a right row that a LEFT or FULL
// join may null-extend, unless a right-only ON conjunct already excludes it.
func (q *Qualification) settleNullable(c *Context, row []sqltype.Value, n *plan.JoinNode, full bool) error {
	if !deferredRow(row) {
		return nil
	}
	for i := range q.conjuncts {
		conjunct := &q.conjuncts[i]
		if full || conjunct.query || volatileExpression(conjunct.expression) || !conjunct.within(c, n.LeftWidth, n.LeftWidth+n.RightWidth) {
			continue
		}
		matches, err := UpdateMatches(c, conjunct.expression)
		if err != nil {
			return err
		}
		if !matches {
			return settleNullable(c.Context, row, true)
		}
	}
	return settleNullable(c.Context, row, false)
}

func (q *qualificationConjunct) within(c *Context, low, high int) bool {
	for _, column := range q.columns {
		if column.Scope != c.Scope || column.Frame != c.Frame || column.Slot < low || column.Slot >= high {
			return false
		}
	}
	return len(q.columns) != 0
}

func deferredRow(row []sqltype.Value) bool {
	for i := range row {
		if row[i].IsDeferred() {
			return true
		}
	}
	return false
}

func (q *qualificationConjunct) readsDeferred(c *Context) bool {
	return q.query || q.readsCell(c)
}

func (q *qualificationConjunct) readsCell(c *Context) bool {
	for _, column := range q.columns {
		if column.Scope == c.Scope && column.Frame == c.Frame && column.Slot < len(c.Row) && c.Row[column.Slot].IsDeferred() {
			return true
		}
	}
	return false
}

// settleSortInput resolves the sort keys and, as PostgreSQL computes the
// ordered target list below the sort, the projected columns.
func settleSortInput(ctx context.Context, state *State, n *plan.SortNode, child *Stage) error {
	var slots []int
	for _, key := range n.Keys {
		if key.Cache < 0 {
			slots = append(slots, key.Slot)
		}
	}
	if state.project != nil {
		for _, expression := range state.project.Expressions {
			if column, ok := expression.(plan.ColumnExpr); ok && column.Virtual == nil && column.Scope == 1 {
				slots = append(slots, column.Slot)
			}
		}
	}
	for _, index := range child.Selection {
		for _, slot := range slots {
			if err := child.Source.settleSlot(ctx, index, slot); err != nil {
				return err
			}
		}
	}
	return nil
}

// KeepResolved returns the fields that a reader resolved in frame, a copy of
// row, to the row that later pairs copy again.
func KeepResolved(row, frame []sqltype.Value) {
	for i := range row {
		if row[i].IsDeferred() && !frame[i].IsDeferred() {
			row[i] = frame[i]
		}
	}
}
