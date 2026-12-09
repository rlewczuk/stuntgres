package exec

import (
	"context"
	"errors"

	"stuntgres/internal/engine/expr"
	"stuntgres/internal/engine/ids"
	"stuntgres/internal/engine/plan"
	"stuntgres/internal/parser"
	"stuntgres/internal/sqlstate"
	"stuntgres/internal/sqltype"
)

// CatalogRootSet indexes the immutable anonymous rows of a served catalog cell.
type CatalogRootSet interface {
	Probe(ctx context.Context, slots []int, values []sqltype.Value) ([]int, bool, error)
	Covers(rows [][]sqltype.Value) bool
}

// catalogRootCandidates narrows a WHERE over a served catalog capture using its
// declared logical catalog index roots (or non-leading oid position list), in
// ascending row order. Every conjunct in the AND chain must be a safe
// same-usage column = statement constant equality with a deterministic
// collation so skipping rows cannot suppress an error from another conjunct.
// A NULL constant produces an empty selection; a probe error falls back to the
// full scan so the filter raises it in place, except root-build uniqueness
// (23505) and context errors which are returned directly.
func catalogRootCandidates(ctx context.Context, state *State, n *plan.FilterNode, child *Stage) (*candidateSelection, error) {
	if _, ok := n.Child.(*plan.SourceNode); !ok {
		return nil, nil
	}
	source := child.Source
	if source == nil ||
		source.CatalogRoots == nil ||
		!source.CatalogRoots.Covers(source.Anonymous) ||
		child.Produce != nil ||
		child.Selection != nil ||
		child.Permutation != nil ||
		child.scanRange {
		return nil, nil
	}
	if source.Heap.Visible != nil ||
		source.RowSecurity.Program != nil ||
		source.RowSecurity.Denied ||
		source.Heap.PartialMask != nil ||
		source.Kind == SourceWindow ||
		source.Kind == SourceMaterialized ||
		source.Input != nil ||
		source.Inheritance.Segments != nil ||
		source.Kind == SourceSingleton {
		return nil, nil
	}
	conjuncts, ok := catalogKeyConjuncts(nil, n.Predicate)
	if !ok || len(conjuncts) == 0 {
		return nil, nil
	}
	evaluation := state.Evaluation(ctx)
	defer func() { evaluation.Context = nil }()
	slots := make([]int, 0, len(conjuncts))
	values := make([]sqltype.Value, 0, len(conjuncts))
	empty := false
	for _, conjunct := range conjuncts {
		column, probe, ok := catalogKeyEquality(&evaluation, source, conjunct)
		if !ok {
			return nil, nil
		}
		usage := column.ResultUsage()
		if !catalogKeyPlainEquality(usage.Type) {
			return nil, nil
		}
		value, err := probe.Eval(&evaluation)
		if err != nil || value.Type() != usage.Type {
			return nil, nil
		}
		if value.IsNull() {
			empty = true
			continue
		}
		slots = append(slots, column.Slot)
		values = append(values, value)
	}
	if empty {
		return &candidateSelection{Occurrences: []int{}}, nil
	}
	positions, ok, err := source.CatalogRoots.Probe(ctx, slots, values)
	if err != nil {
		if catalogRootFatalError(err) {
			return nil, err
		}
		return nil, nil
	}
	if !ok {
		return nil, nil
	}
	if positions == nil {
		positions = []int{}
	}
	return &candidateSelection{Occurrences: positions}, nil
}

func catalogRootFatalError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var sqlErr *sqlstate.Error
	return errors.As(err, &sqlErr) && sqlErr.Code == "23505"
}

// catalogKeyConjuncts appends the operands of an AND chain to out; false means
// an operand owns a query, whose evaluation the chain must keep.
func catalogKeyConjuncts(out []expr.Expr, e expr.Expr) ([]expr.Expr, bool) {
	logical, ok := e.(plan.LogicalExpr)
	if !ok || logical.Op != parser.LogicalAnd {
		return append(out, e), true
	}
	if logical.QueryRight || logical.Right == nil {
		return nil, false
	}
	if out, ok = catalogKeyConjuncts(out, logical.Left); !ok {
		return nil, false
	}
	return catalogKeyConjuncts(out, logical.Right)
}

// catalogKeyEquality matches column = constant over source's own rows, where
// the constant has the column's exact usage and the operator is that type's
// equality under a deterministic comparison collation.
func catalogKeyEquality(evaluation *Context, source *Source, e expr.Expr) (plan.ColumnExpr, expr.Expr, bool) {
	predicate, ok := e.(plan.ComparisonExpr)
	if !ok ||
		predicate.Properties().Volatility == expr.Volatile ||
		predicate.RoutineRef != (ids.ObjectRef{}) ||
		predicate.Operator != "=" ||
		predicate.Namespace != "" && predicate.Namespace != "pg_catalog" {
		return plan.ColumnExpr{}, nil, false
	}
	column, ok := predicate.Left.(plan.ColumnExpr)
	probe := predicate.Right
	if !ok {
		column, ok = predicate.Right.(plan.ColumnExpr)
		probe = predicate.Left
	}
	if !ok ||
		column.Virtual != nil ||
		column.MergeSource ||
		column.Scope != evaluation.Scope ||
		column.Frame != evaluation.Frame ||
		column.Origin.Domain() != source.Ref.Domain() ||
		column.Origin.Epoch != source.Ref.Epoch ||
		column.Origin.Address.ClassID != source.Ref.Address.ClassID ||
		column.Origin.Address.ObjectID != source.Ref.Address.ObjectID {
		return plan.ColumnExpr{}, nil, false
	}
	usage := column.ResultUsage()
	if !statementConstant(probe) || probe.ResultUsage() != usage || !predicate.Predicate.EqualityFor(usage) {
		return plan.ColumnExpr{}, nil, false
	}
	if coll, indeterminate := predicate.Predicate.InputCollation(); indeterminate || coll != usage.Collation || (coll != (sqltype.CollationRef{}) && !coll.Valid()) {
		return plan.ColumnExpr{}, nil, false
	}
	return column, probe, true
}

// catalogKeyPlainEquality admits the concrete catalog column types whose
// equality between two values of the type cannot fail.
func catalogKeyPlainEquality(t *sqltype.Descriptor) bool {
	if t == nil || t.IsDomain() || !t.Concrete() {
		return false
	}
	switch t.ID() {
	case sqltype.Bool, sqltype.Char, sqltype.Name, sqltype.Int2, sqltype.Int4, sqltype.Int8, sqltype.Float4, sqltype.Text, sqltype.Oid, sqltype.OidVector:
		return true
	}
	return false
}

// statementConstant admits a literal or parameter, optionally under casts that
// neither read rows nor check domains and are not volatile.
func statementConstant(e expr.Expr) bool {
	for {
		switch c := e.(type) {
		case plan.LiteralExpr, plan.ParameterExpr:
			return true
		case plan.CoercionExpr:
			p := c.Properties()
			if c.Plan.ChecksDomain() || p.Volatility == expr.Volatile || p.RowDependent || p.StageDependent || p.DomainDependent || p.RuntimeDomainConversion {
				return false
			}
			e = c.Child
		default:
			return false
		}
	}
}
