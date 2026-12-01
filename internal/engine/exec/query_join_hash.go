package exec

import (
	"context"
	"errors"

	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqltype"
)

// joinHash indexes the right input when the whole predicate is a conjunction of
// hash equalities. The first left occurrence still visits every right row in
// order. A computed left key is first demanded by the actual ON predicate, not
// by hash preparation; the index can only prune pairs after that demand.
type joinHash struct {
	left, right []expr.Expr
	groupings   []sqltype.Grouping
	buckets     map[uint64][]int // right occurrences, ascending
	ready       bool
	generalized bool
}

func newJoinHash(n *plan.JoinNode, evaluation *Context) (*joinHash, expr.Expr) {
	if n.Predicate == nil || n.CorrelatedRight {
		return nil, n.Predicate
	}
	h := &joinHash{}
	a := joinHashAdmission{frame: evaluation.Frame, leftWidth: n.LeftWidth, rightWidth: n.RightWidth, read: evaluation.Catalog, runtime: h}
	predicate, ok := a.walk(n.Predicate)
	if !ok {
		return nil, n.Predicate
	}
	if predicate == nil {
		predicate = n.Predicate
	}
	h.generalized = a.generalized
	return h, predicate
}

// HashJoinEligible is metadata-only: no expression or provider is invoked.
// Execution, EXPLAIN and FULL legality use the same predicate/frame proof.
func HashJoinEligible(n *plan.JoinNode, frame uint32, read catalog.Read) bool {
	if n == nil || n.Predicate == nil || n.CorrelatedRight {
		return false
	}
	a := joinHashAdmission{frame: frame, leftWidth: n.LeftWidth, rightWidth: n.RightWidth, read: read}
	_, ok := a.walk(n.Predicate)
	return ok
}

type joinHashAdmission struct {
	frame                  uint32
	leftWidth, rightWidth  int
	read                   catalog.Read
	runtime                *joinHash // nil for metadata-only callers
	generalized, plainOnly bool
}

// walk admits the whole predicate, optionally returning only the changed
// nodes. Preserve the original AND tree and each equality's written order.
func (a *joinHashAdmission) walk(e expr.Expr) (expr.Expr, bool) {
	switch c := e.(type) {
	case plan.LogicalExpr:
		if c.Op != parser.LogicalAnd {
			return nil, false
		}
		left, ok := a.walk(c.Left)
		if !ok {
			return nil, false
		}
		right, ok := a.walk(c.Right)
		if !ok {
			return nil, false
		}
		if left == nil && right == nil {
			return nil, true
		}
		if left != nil {
			c.Left = left
		}
		if right != nil {
			c.Right = right
		}
		return c, true
	case plan.ComparisonExpr:
		return a.comparison(c)
	default:
		return nil, false
	}
}

func (a *joinHashAdmission) comparison(c plan.ComparisonExpr) (expr.Expr, bool) {
	if c.Operator != "=" || c.RoutineRef != (ids.ObjectRef{}) || !joinBuiltinNamespace(c.Namespace) || c.Properties().Volatility >= expr.Volatile {
		return nil, false
	}
	left, right := c.Left, c.Right
	reversed := !joinKey(a.frame, right, a.leftWidth, a.rightWidth)
	if reversed {
		left, right = right, left
		if !joinKey(a.frame, right, a.leftWidth, a.rightWidth) {
			return nil, false
		}
	}
	if left == nil {
		return nil, false
	}
	plain := joinKey(a.frame, left, 0, a.leftWidth)
	// A generalized conjunction must use only deterministic, callback-free
	// comparisons, including any old plain components. Do not narrow the
	// existing all-plain strategy or consult the catalog on that route.
	if !a.plainOnly && !joinKeyBuiltinComparison(c) {
		a.plainOnly = true
	}
	if a.plainOnly && (a.generalized || !plain) {
		return nil, false
	}
	if !plain {
		proof := joinKeyProof{read: a.read, target: a.frame, leftWidth: a.leftWidth}
		if !proof.expression(left, joinKeyFrame{id: a.frame, join: true}) || !proof.grounded {
			return nil, false
		}
		a.generalized = true
	}
	grouping, err := c.Predicate.EqualityGrouping()
	if err != nil {
		return nil, false
	}
	if a.runtime == nil {
		return nil, true
	}
	if !plain {
		left = &joinKeyMemo{Expr: left}
	}
	h := a.runtime
	h.left = append(h.left, left)
	h.right = append(h.right, right)
	h.groupings = append(h.groupings, grouping)
	if plain {
		return nil, true
	}
	if reversed {
		c.Right = left
	} else {
		c.Left = left
	}
	return c, true
}

// joinKey accepts a plain column of the join's own frame in [start,
// start+width), maybe under casts to oid from OID types, which only relabel it.
func joinKey(frame uint32, e expr.Expr, start, width int) bool {
	for {
		coercion, ok := e.(plan.CoercionExpr)
		if !ok {
			break
		}
		if coercion.Child == nil || !oidKeyType(coercion.ResultUsage().Type) || !oidKeyType(coercion.Child.ResultUsage().Type) {
			return false
		}
		e = coercion.Child
	}
	c, ok := e.(plan.ColumnExpr)
	return ok && c.Virtual == nil && !c.MergeSource && c.Scope == 1 && c.Frame == frame && c.Slot >= start && c.Slot-start < width
}

func oidKeyType(t *sqltype.Descriptor) bool {
	if t == nil {
		return false
	}
	id := t.ID()
	return id == sqltype.Oid || id == sqltype.Regclass || id == sqltype.Regtype || id == sqltype.Regrole ||
		sqltype.IsOperatorAlias(id) || sqltype.IsRoutineAlias(id) || sqltype.IsRegObjectAlias(id) || sqltype.IsRegTS(id)
}

// Each wrapper is private to one open stage and one lexical key occurrence.
// Cache successful typed NULL values as well as non-NULL values; never retain
// an evaluation, or memoize an error.
type joinKeyMemo struct {
	expr.Expr
	value   sqltype.Value
	present bool
}

func (m *joinKeyMemo) Eval(ctx expr.Context) (sqltype.Value, error) {
	if m.present {
		if _, err := plan.BeginEvaluation(ctx); err != nil {
			return sqltype.Value{}, err
		}
		return m.value, nil
	}
	value, err := m.Expr.Eval(ctx)
	if err == nil {
		m.value, m.present = value, true
	}
	return value, err
}

func clearJoinKeyMemos(keys []expr.Expr) {
	for _, key := range keys {
		if memo, ok := key.(*joinKeyMemo); ok {
			memo.value, memo.present = sqltype.Value{}, false
		}
	}
}

var errJoinKeyUndemanded = errors.New("stuntgres: join key was not demanded")

// key hashes keys over evaluation's frame. A generalized probe may use only
// memo values already obtained from a real pair, never evaluate a missed memo.
func (h *joinHash) key(evaluation *Context, keys []expr.Expr, probe bool) (hash uint64, null bool, err error) {
	hash = 14695981039346656037
	memoOnly := h.generalized && probe
	for i, key := range keys {
		var value sqltype.Value
		var memo *joinKeyMemo
		if memoOnly {
			memo, _ = key.(*joinKeyMemo)
		}
		if memo != nil {
			if !memo.present {
				if err := EvaluationContext(evaluation); err != nil {
					return 0, false, err
				}
				return 0, false, errJoinKeyUndemanded
			}
			value = memo.value
		} else {
			value, err = key.Eval(evaluation)
			if err != nil {
				return 0, false, err
			}
		}
		if err := EvaluationContext(evaluation); err != nil {
			return 0, false, err
		}
		value, err = h.groupings[i].PrepareKey(evaluation.Context, value)
		if err != nil {
			return 0, false, err
		}
		if err := EvaluationContext(evaluation); err != nil {
			return 0, false, err
		}
		if value.IsNull() {
			if !h.generalized {
				return 0, true, nil
			}
			// Check the remaining components even when this tuple cannot
			// match, so NULL cannot conceal a later grouping failure.
			null = true
			continue
		}
		part, err := h.groupings[i].Hash(evaluation.Context, value)
		if err != nil {
			return 0, false, err
		}
		if err := EvaluationContext(evaluation); err != nil {
			return 0, false, err
		}
		hash = (hash ^ part) * 1099511628211
	}
	return hash, null, nil
}

// build indexes the count right occurrences the first left row produced,
// copying each into the right part of frame. It reports false, leaving the
// join on the full scan, when a key fails.
func (h *joinHash) build(ctx context.Context, evaluation *Context, frame []sqltype.Value, leftWidth int, right *Stage, count int) (bool, error) {
	evaluation.setContext(ctx)
	h.buckets = make(map[uint64][]int)
	for j := range count {
		if err := sampleCheckpoint(ctx); err != nil {
			return false, err
		}
		h.settleRight(ctx, right, j, leftWidth)
		copy(frame[leftWidth:], right.Source.Row(right.Index(j)))
		hash, null, err := h.key(evaluation, h.right, false)
		if err != nil {
			h.buckets = nil
			if _, exhausted := err.(*sampleBudget); exhausted {
				return false, err
			}
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
				return false, err
			}
			return false, nil
		}
		if !null {
			h.buckets[hash] = append(h.buckets[hash], j)
		}
	}
	h.ready = true
	return true, nil
}

// candidates returns the right occurrences the left row in evaluation's frame
// can match; scan reports a failed key, so every right row must be visited.
func (h *joinHash) candidates(ctx context.Context, evaluation *Context) (matches []int, scan bool, err error) {
	evaluation.setContext(ctx)
	hash, null, err := h.key(evaluation, h.left, true)
	if err != nil {
		if _, exhausted := err.(*sampleBudget); exhausted {
			return nil, false, err
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
			return nil, false, err
		}
		return nil, true, nil
	}
	if null {
		return nil, false, nil
	}
	return h.buckets[hash], false, nil
}

// settleRight keeps the plain key columns of a right row, which every probe of
// its bucket reads again. A failure recurs in key, which owns its consequence.
func (h *joinHash) settleRight(ctx context.Context, right *Stage, occurrence, leftWidth int) {
	for _, key := range h.right {
		for coercion, ok := key.(plan.CoercionExpr); ok; coercion, ok = key.(plan.CoercionExpr) {
			key = coercion.Child
		}
		if column, ok := key.(plan.ColumnExpr); ok {
			_ = right.Source.settleSlot(ctx, right.Index(occurrence), column.Slot-leftWidth)
		}
	}
}
